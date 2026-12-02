package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"vetlore/internal/ai"
	"vetlore/internal/config"
	"vetlore/internal/run"
)

func exploreCmd(args []string) {
	fs := flag.NewFlagSet("explore", flag.ExitOnError)
	var o run.ExploreOptions
	fs.StringVar(&o.PlanDir, "plan", "", "plan folder made by `vetlore plan` (after `vetlore prep`)")
	fs.StringVar(&o.ConfigPath, "config", "workspace/vetlore.properties", "properties file")
	only := fs.String("check", "", "comma-separated item ids to explore (default: all)")
	fs.StringVar(&o.ServerRef, "server-ref", "", "server branch or commit (local server only)")
	fs.StringVar(&o.ServerMode, "server-mode", "", "local or dev (default: server.mode in the config, else local)")
	fs.StringVar(&o.AppRef, "app-ref", "", "app branch or commit")
	engine := fs.String("engine", "", "claude-code or codex (default: ai.engine in the config)")
	fs.IntVar(&o.Attempts, "attempts", 3, "AI attempts per step")
	fs.BoolVar(&o.KeepSource, "keep-source", false, "keep the code copies and build output")
	fs.Parse(args)
	if o.PlanDir == "" {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if *only != "" {
		o.Only = strings.Split(*only, ",")
	}
	o.Engine = ai.Engine(*engine)
	if o.Engine == "" {
		if cfg, err := config.Load(o.ConfigPath); err == nil {
			o.Engine = ai.Engine(cfg.Get("ai.engine"))
		}
	}
	if o.Engine == "" {
		o.Engine = ai.ClaudeCode
	}
	items, dir, err := run.Explore(o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "\n✗", err)
		if dir != "" {
			fmt.Fprintln(os.Stderr, "  logs:", dir)
		}
		os.Exit(1)
	}
	done := 0
	for _, it := range items {
		if it.Error == "" && it.Blocked == "" {
			done++
		}
	}
	fmt.Printf("\n✓ %d of %d items have all their screen steps\n  report: %s/explore-report.md\n", done, len(items), o.PlanDir)
	if done < len(items) {
		os.Exit(1)
	}
}
