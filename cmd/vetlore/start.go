package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"vetlore/internal/config"
	"vetlore/internal/proxy"
	"vetlore/internal/run"
)

// startCmd checks everything first, then builds and starts the app, server,
// proxy and device in a background process, and returns once it is ready.
func startCmd(args []string) {
	fs := flag.NewFlagSet("start", flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfig(), "properties file")
	appRef := fs.String("app-ref", "", "app branch or commit (default: the app repository's current branch)")
	serverRef := fs.String("server-ref", "", "server branch or commit (local server only; default: current branch)")
	serverMode := fs.String("server-mode", "", "local or dev (default: server.mode in the config, else local)")
	keep := fs.Bool("keep-source", false, "keep the code copies after stop")
	child := fs.Bool("child", false, "internal: run in this process")
	parseAnywhere(fs, args)
	cfg := mustConfig(*cfgPath)
	if *serverMode != "" {
		cfg.Set("server.mode", *serverMode)
	}
	c := proxy.Client{Addr: controlAddr(cfg)}

	if *child {
		startChild(cfg, *appRef, *serverRef, *keep)
		return
	}
	if c.Running() {
		if st, err := run.ReadState(cfg); err == nil {
			fmt.Printf("✓ already running since %s (app %s). `vetlore status` shows it; `vetlore stop` stops it.\n", st.Started.Format("15:04"), st.AppRef)
		} else {
			fmt.Println("✓ a vetlore proxy is already running; `vetlore stop` stops it, then run `vetlore start` again.")
		}
		return
	}

	// 1. everything that can be checked in seconds, all at once
	ctx := context.Background()
	problems := 0
	for _, it := range run.Preflight(ctx, cfg, *appRef, *serverRef) {
		if it.OK {
			fmt.Printf("✓ %-11s %s\n", it.What, it.Detail)
			continue
		}
		problems++
		fmt.Printf("✗ %-11s %s\n%s    fix: %s\n", it.What, it.Problem.Reason, strings.Repeat(" ", 2), it.Problem.Fix)
	}
	if problems > 0 {
		fmt.Printf("%d problem(s); nothing was started.\n", problems)
		os.Exit(1)
	}

	// 2. the slow part runs in a background process that keeps it all up
	self, err := os.Executable()
	if err != nil {
		fail(err)
	}
	cfgAbs, _ := filepath.Abs(*cfgPath)
	childArgs := []string{"start", "--child", "--config", cfgAbs}
	if *serverMode != "" {
		childArgs = append(childArgs, "--server-mode", *serverMode)
	}
	if *appRef != "" {
		childArgs = append(childArgs, "--app-ref", *appRef)
	}
	if *serverRef != "" {
		childArgs = append(childArgs, "--server-ref", *serverRef)
	}
	if *keep {
		childArgs = append(childArgs, "--keep-source")
	}
	runs := cfg.Resolve(orDefault(cfg.Get("runs.dir"), "../runs"))
	os.MkdirAll(runs, 0o755)
	logPath := filepath.Join(runs, "start.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		fail(err)
	}
	cmd := exec.Command(self, childArgs...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		fail(err)
	}
	logFile.Close()
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()

	// Ctrl-C here stops the background process too.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)

	start := time.Now()
	printed := 0
	show := func() string {
		b, _ := os.ReadFile(logPath)
		if len(b) > printed {
			os.Stdout.Write(b[printed:])
			printed = len(b)
		}
		return string(b)
	}
	for {
		select {
		case <-exited:
			show()
			fmt.Printf("stopped what was started. Full output: %s\n", logPath)
			os.Exit(1)
		case <-sig:
			fmt.Println("\n… stopping")
			cmd.Process.Signal(os.Interrupt)
			<-exited
			show()
			os.Exit(1)
		case <-time.After(300 * time.Millisecond):
		}
		if strings.Contains(show(), "✓ ready") {
			fmt.Printf("  (%s; running in the background, output %s)\n", time.Since(start).Round(time.Second), logPath)
			return
		}
	}
}

func startChild(cfg *config.Config, appRef, serverRef string, keep bool) {
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, shutdown := context.WithCancel(sigCtx)
	defer shutdown()

	addr := controlAddr(cfg)
	env, err := run.StartEnv(ctx, cfg, appRef, serverRef, addr, keep)
	if err != nil {
		fmt.Printf("✗ %v\n", err)
		if h := hintFor(err.Error(), appRef); h != "" {
			fmt.Println("    fix: " + h)
		}
		os.Exit(1)
	}
	env.Proxy.OnShutdown = shutdown
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		env.Close()
		fmt.Printf("✗ control port %s: %v\n", addr, err)
		os.Exit(1)
	}
	srv := &http.Server{Handler: env.Proxy.ControlHandler()}
	go srv.Serve(ln)

	st := env.State
	fmt.Printf(`✓ ready
  app:     %s  %s  (%s on %s %s)
  server:  %s  %s
  proxy:   the app's server address goes through the proxy; every request is recorded
  next:    Claude Code: /vetlore-qa <prd.md>    Codex: $vetlore-qa <prd.md>
           by hand: vetlore requests | inject | device | app <ref> | status
  stop:    vetlore stop
`, st.AppRef, st.AppCommit, st.AppID, st.Platform, st.Device, st.ServerURL, st.ServerCommit)

	<-ctx.Done()
	// Keep the control port open until everything is stopped, so that
	// `vetlore stop` returns only after the cleanup.
	env.Close()
	fmt.Println("✓ stopped; device settings restored")
	srv.Close()
}

// hintFor turns a start failure into what to do about it.
func hintFor(msg, appRef string) string {
	switch {
	case strings.Contains(msg, "app qa_patch"):
		return "the QA patch no longer applies to this app version; run `vetlore appqa" + refFlag(appRef) + "` again."
	case strings.Contains(msg, "app prepare"):
		return "the app prepare script failed (message above); check app.<platform>.prepare."
	case strings.Contains(msg, "app build"):
		return "the app did not build (log lines above). Check that this branch builds, and app.<platform>.build."
	case strings.Contains(msg, "db start"):
		return "the database did not start; check server.db.start and that Docker is running."
	case strings.Contains(msg, "server did not start"):
		return "the server did not become healthy (log lines above); check server.env, server.run and server.health."
	case strings.Contains(msg, "install"):
		return "the app could not be installed; uninstall the old app from the device, or check that the device has space."
	case strings.Contains(msg, "checkout"):
		return "the branch is not in the repository; check the name or run `git fetch` there."
	case strings.Contains(msg, "precheck"):
		return "the app's requests do not reach the proxy; run `vetlore appqa` again so the QA build points to proxy.app_port."
	}
	return ""
}

func refFlag(ref string) string {
	if ref == "" {
		return ""
	}
	return " --app-ref " + ref
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// stopCmd stops what `vetlore start` (or `vetlore proxy`) started.
func stopCmd(args []string) {
	fs := flag.NewFlagSet("stop", flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfig(), "properties file")
	parseAnywhere(fs, args)
	cfg := mustConfig(*cfgPath)
	c := proxy.Client{Addr: controlAddr(cfg)}
	if !c.Running() {
		run.ClearState(cfg) // a process that died may have left its state behind
		fmt.Println("nothing is running")
		return
	}
	fmt.Println("… stopping (server, database, proxy, device settings)")
	if err := c.Shutdown(); err != nil {
		fail(err)
	}
	for i := 0; i < 600 && c.Running(); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if c.Running() {
		fail(fmt.Errorf("still running after 60s"))
	}
	fmt.Println("✓ stopped; device settings restored")
}

// statusCmd shows what is running.
func statusCmd(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfig(), "properties file")
	parseAnywhere(fs, args)
	cfg := mustConfig(*cfgPath)
	c := proxy.Client{Addr: controlAddr(cfg)}
	if !c.Running() {
		fmt.Println("nothing is running (start with `vetlore start`)")
		os.Exit(1)
	}
	faults, _ := c.Faults()
	st, err := run.ReadState(cfg)
	if err != nil {
		fmt.Printf("✓ a proxy is running (control %s), started with `vetlore proxy`; %d fault(s)\n", c.Addr, len(faults))
		return
	}
	fmt.Printf(`✓ running since %s
  app:     %s  %s  (%s on %s %s)
  server:  %s  %s
  faults:  %d active
  app code:    %s
  server code: %s
  requests:    %s
  notes:       %s
`, st.Started.Format("15:04:05"), st.AppRef, st.AppCommit, st.AppID, st.Platform, st.Device,
		st.ServerURL, st.ServerCommit, len(faults), st.AppRepo, orDefault(st.ServerDir, "(none)"), st.Requests,
		orDefault(cfg.Path("ai.notes"), "(none; set ai.notes in the config)"))
}

// appCmd installs another build of the app into the running environment.
func appCmd(args []string) {
	fs := flag.NewFlagSet("app", flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfig(), "properties file")
	pos := parseAnywhere(fs, args)
	if len(pos) != 1 {
		fail(fmt.Errorf("usage: vetlore app <branch or commit>   (installs that QA build; the app's data is kept)"))
	}
	cfg := mustConfig(*cfgPath)
	if !(proxy.Client{Addr: controlAddr(cfg)}).Running() {
		fail(fmt.Errorf("nothing is running; start with `vetlore start`"))
	}
	commit, err := run.InstallApp(context.Background(), cfg, pos[0])
	if err != nil {
		fmt.Printf("✗ %v\n", err)
		if h := hintFor(err.Error(), pos[0]); h != "" {
			fmt.Println("    fix: " + h)
		}
		os.Exit(1)
	}
	fmt.Printf("✓ app %s installed and launched (%s)\n", pos[0], commit)
}
