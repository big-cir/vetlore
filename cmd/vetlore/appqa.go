package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"vetlore/internal/ai"
	"vetlore/internal/config"
	"vetlore/internal/run"
)

func appQACmd(args []string) {
	fs := flag.NewFlagSet("appqa", flag.ExitOnError)
	cfgPath := fs.String("config", "workspace/vetlore.properties", "properties file")
	engine := fs.String("engine", "", "claude-code or codex (default: ai.engine in the config)")
	ref := fs.String("app-ref", "", "app branch or commit")
	sref := fs.String("server-ref", "", "server branch or commit")
	rounds := fs.Int("fix-rounds", 2, "how many times a failing build goes back to the AI")
	keep := fs.Bool("keep-source", false, "keep the app copy")
	mode := fs.String("server-mode", "", "local or dev (default: server.mode in the config, else local)")
	fs.Parse(args)
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		os.Exit(1)
	}
	if *mode != "" {
		cfg.Set("server.mode", *mode)
	}
	o := run.AppQAOptions{Config: cfg, AppRef: *ref, ServerRef: *sref, Engine: ai.Engine(*engine), FixRounds: *rounds, KeepSource: *keep}
	if o.Engine == "" {
		o.Engine = ai.Engine(cfg.Get("ai.engine"))
	}
	if o.Engine == "" {
		o.Engine = ai.ClaudeCode
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	res, err := run.MakeAppQA(ctx, o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		if res != nil {
			fmt.Fprintln(os.Stderr, "  logs:", res.Dir)
		}
		os.Exit(1)
	}
	if !res.OK {
		fmt.Fprintf(os.Stderr, "✗ the QA build did not work after %d rounds\n%s\n  logs: %s\n", res.Rounds, res.Fail, res.Dir)
		os.Exit(1)
	}
	platform := cfg.Get("app.platform")
	fmt.Printf("✓ QA build works (%d AI rounds)\n  patch: %s\n  use it: app.%s.qa_patch = app-qa/%s/qa.patch\n", res.Rounds, res.Out, platform, platform)
}
