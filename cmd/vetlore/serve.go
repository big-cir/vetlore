package main

import (
	"flag"
	"fmt"
	"os"

	"vetlore/internal/config"
	"vetlore/internal/web"
)

func serveCmd(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfgPath := fs.String("config", "workspace/vetlore.properties", "properties file (for plans.dir and runs.dir)")
	port := fs.Int("port", 8765, "port on 127.0.0.1")
	fs.Parse(args)
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		os.Exit(1)
	}
	s := &web.Server{
		PlansDir: cfg.Resolve(cfg.Get("plans.dir")),
		RunsDir:  cfg.Resolve(cfg.Get("runs.dir")),
	}
	if s.PlansDir == "" {
		s.PlansDir = cfg.Resolve("plans")
	}
	if s.RunsDir == "" {
		s.RunsDir = cfg.Resolve("../runs")
	}
	if err := s.ListenAndServe(*port); err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		os.Exit(1)
	}
}
