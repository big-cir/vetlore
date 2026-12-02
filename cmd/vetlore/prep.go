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
	"vetlore/internal/prep"
)

func prepCmd(args []string) {
	fs := flag.NewFlagSet("prep", flag.ExitOnError)
	planDir := fs.String("plan", "", "plan folder made by `vetlore plan`")
	cfgPath := fs.String("config", "workspace/vetlore.properties", "properties file")
	engine := fs.String("engine", "", "claude-code or codex (default: ai.engine in the config)")
	ref := fs.String("server-ref", "", "server branch or commit")
	rounds := fs.Int("fix-rounds", 2, "how many times failing scripts go back to the AI")
	keep := fs.Bool("keep-source", false, "keep the server copy")
	mode := fs.String("server-mode", "", "local or dev (default: server.mode in the config, else local)")
	fs.Parse(args)
	if *planDir == "" {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		os.Exit(1)
	}
	if *mode != "" {
		cfg.Set("server.mode", *mode)
	}
	o := prep.Options{PlanDir: *planDir, Config: cfg, ServerRef: *ref, Engine: ai.Engine(*engine), FixRounds: *rounds, KeepSource: *keep}
	if o.Engine == "" {
		o.Engine = ai.Engine(cfg.Get("ai.engine"))
	}
	if o.Engine == "" {
		o.Engine = ai.ClaudeCode
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	res, err := prep.Run(ctx, o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		if res != nil {
			fmt.Fprintln(os.Stderr, "  logs:", res.Dir)
		}
		os.Exit(1)
	}
	ok := 0
	for _, it := range res.Items {
		if it.OK {
			ok++
		}
	}
	fmt.Printf("✓ %d of %d items prepared, %d questions\n  report: %s/prep-report.md\n", ok, len(res.Items), len(res.Questions), *planDir)
	if ok < len(res.Items) {
		os.Exit(1)
	}
}
