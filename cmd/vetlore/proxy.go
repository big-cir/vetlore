package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"vetlore/internal/config"
	"vetlore/internal/proxy"
	"vetlore/internal/run"
)

// proxyCmd runs the recording proxy on its own, so that an AI session (or a
// person) can drive the app and use inject, requests and device meanwhile.
// It starts in the background unless --foreground is given; `vetlore proxy
// stop` stops it and restores the device.
func proxyCmd(args []string) {
	if len(args) > 0 && args[0] == "stop" {
		proxyStop(args[1:])
		return
	}
	fs := flag.NewFlagSet("proxy", flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfig(), "properties file")
	upstream := fs.String("upstream", "", "the app's server (default: server.dev.url when server.mode is dev, else server.url)")
	out := fs.String("out", "", "folder for requests.jsonl (default: <runs.dir>/proxy-<time>)")
	noDevice := fs.Bool("no-device", false, "do not connect the device (ports only)")
	foreground := fs.Bool("foreground", false, "stay in the foreground (Ctrl-C stops it)")
	fs.Parse(args)
	cfg := mustConfig(*cfgPath)
	if c := (proxy.Client{Addr: controlAddr(cfg)}); c.Running() {
		fmt.Printf("✓ a proxy is already running (control %s); stop it with `vetlore proxy stop`\n", c.Addr)
		return
	}

	if *upstream == "" {
		*upstream = cfg.Get("server.url")
		if cfg.Get("server.mode") == "dev" {
			*upstream = cfg.Get("server.dev.url")
		}
	}
	up, err := url.Parse(*upstream)
	if err != nil || up.Host == "" {
		fail(fmt.Errorf("the server address must be a URL like http://localhost:8080 (got %q)", *upstream))
	}
	if *out == "" {
		runs := cfg.Resolve(cfg.Get("runs.dir"))
		if cfg.Get("runs.dir") == "" {
			runs = cfg.Resolve("../runs")
		}
		*out = filepath.Join(runs, "proxy-"+time.Now().Format("20060102-150405"))
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		fail(err)
	}
	if !*foreground {
		startProxyInBackground(*cfgPath, up.String(), *out, *noDevice)
		return
	}

	appPort, fwdPort := cfg.Int("proxy.app_port", 18080), cfg.Int("proxy.fwd_port", 18888)
	px := &proxy.Proxy{
		AppAddr:     "127.0.0.1:" + strconv.Itoa(appPort),
		FwdAddr:     "127.0.0.1:" + strconv.Itoa(fwdPort),
		ControlAddr: controlAddr(cfg),
		Upstream:    up,
		Allow:       cfg.List("allow.hosts"),
		LogPath:     filepath.Join(*out, "requests.jsonl"),
	}
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, shutdown := context.WithCancel(sigCtx)
	defer shutdown()
	px.OnShutdown = shutdown
	if err := px.Start(); err != nil {
		fail(fmt.Errorf("proxy: %w", err))
	}
	var undos []func()
	cleanup := func() {
		for i := len(undos) - 1; i >= 0; i-- {
			undos[i]()
		}
		px.Close()
	}

	device := "not connected (--no-device)"
	if !*noDevice {
		dev, name, err := run.NewPlatform(ctx, cfg)
		if err == nil {
			var undo func()
			if undo, err = dev.Connect(ctx, appPort); err == nil {
				undos = append(undos, undo)
				device = name + " " + dev.MaestroDevice()
			}
		}
		if err == nil && cfg.Bool("device.block_others") {
			restore, berr := dev.BlockOthers(ctx, fwdPort)
			switch {
			case errors.Is(berr, run.ErrNoDeviceBlock):
				device += ", other hosts: the app build must use proxy.fwd_port"
			case berr != nil:
				err = berr
			default:
				undos = append(undos, restore)
				device += ", other hosts blocked"
			}
		}
		if err != nil {
			cleanup()
			fail(err)
		}
	}

	fmt.Printf("✓ proxy running\n  app server: http://localhost:%d -> %s\n  device:     %s\n  control:    %s\n  log:        %s\n",
		appPort, up, device, px.ControlAddr, px.LogPath)
	fmt.Println("  use `vetlore inject`, `vetlore requests` and `vetlore device` meanwhile; `vetlore proxy stop` (or Ctrl-C in the foreground) stops it")
	<-ctx.Done()
	cleanup()
	fmt.Println("\n✓ proxy stopped, device settings restored")
}

// startProxyInBackground starts `vetlore proxy --foreground` as a separate
// process with its output in <out>/proxy.log, and returns once it is ready.
func startProxyInBackground(cfgPath, upstream, out string, noDevice bool) {
	self, err := os.Executable()
	if err != nil {
		fail(err)
	}
	if abs, err := filepath.Abs(cfgPath); err == nil {
		cfgPath = abs
	}
	args := []string{"proxy", "--foreground", "--config", cfgPath, "--upstream", upstream, "--out", out}
	if noDevice {
		args = append(args, "--no-device")
	}
	logPath := filepath.Join(out, "proxy.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		fail(err)
	}
	cmd := exec.Command(self, args...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // outlive this command and the terminal
	if err := cmd.Start(); err != nil {
		fail(err)
	}
	logFile.Close()
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()

	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(logPath)
		if strings.Contains(string(b), "✓ proxy running") {
			fmt.Print(string(b))
			fmt.Printf("  running in the background (pid %d, output %s)\n", cmd.Process.Pid, logPath)
			return
		}
		select {
		case <-exited:
			fmt.Fprint(os.Stderr, string(b))
			fail(fmt.Errorf("the proxy did not start (output above)"))
		case <-time.After(200 * time.Millisecond):
		}
	}
	cmd.Process.Signal(os.Interrupt)
	fail(fmt.Errorf("the proxy did not get ready within 60s; see %s", logPath))
}

// proxyStop stops a background proxy and waits until it has restored the
// device settings.
func proxyStop(args []string) {
	fs := flag.NewFlagSet("proxy stop", flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfig(), "properties file")
	fs.Parse(args)
	c := proxy.Client{Addr: controlAddr(mustConfig(*cfgPath))}
	if !c.Running() {
		fmt.Println("no proxy running")
		return
	}
	if err := c.Shutdown(); err != nil {
		fail(err)
	}
	for i := 0; i < 150 && c.Running(); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if c.Running() {
		fail(fmt.Errorf("the proxy is still running after 15s"))
	}
	fmt.Println("✓ proxy stopped, device settings restored")
}

func controlAddr(cfg *config.Config) string {
	return "127.0.0.1:" + strconv.Itoa(cfg.Int("proxy.control_port", 18889))
}

func controlClient(cfgPath string) proxy.Client {
	return proxy.Client{Addr: controlAddr(mustConfig(cfgPath))}
}

func mustConfig(path string) *config.Config {
	cfg, err := config.Load(path)
	if err != nil {
		fail(err)
	}
	return cfg
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "✗", err)
	os.Exit(1)
}
