package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"vetlore/internal/ai"
	"vetlore/internal/config"
	"vetlore/internal/plan"
)

func planCmd(args []string) {
	fs := flag.NewFlagSet("plan", flag.ExitOnError)
	prd := fs.String("prd", "", "PRD file (see docs/PRD-FORMAT.md)")
	cfgPath := fs.String("config", "workspace/vetlore.properties", "properties file (for ai.engine and code paths)")
	engine := fs.String("engine", "", "claude-code or codex (default: ai.engine in the config)")
	out := fs.String("out", "", "parent folder for plans (default: plans.dir in the config, or workspace/plans)")
	validateOnly := fs.Bool("validate-only", false, "only check the PRD format (no AI call)")
	appRef := fs.String("app-ref", "", "app branch or commit of the change; its diff narrows the checklist")
	appBase := fs.String("app-base", "main", "app branch the change is compared with")
	serverRef := fs.String("server-ref", "", "server branch or commit of the change")
	serverBase := fs.String("server-base", "main", "server branch the change is compared with")
	fs.Parse(args)
	if *prd == "" {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if *validateOnly {
		b, err := os.ReadFile(*prd)
		if err == nil {
			err = plan.Validate(string(b))
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "✗", err)
			os.Exit(1)
		}
		fmt.Println("✓ PRD format is valid")
		return
	}
	o := plan.Options{PRDPath: *prd, OutDir: *out, Engine: ai.Engine(*engine)}
	if cfg, err := config.Load(*cfgPath); err == nil {
		if o.Engine == "" {
			o.Engine = ai.Engine(cfg.Get("ai.engine"))
		}
		if o.OutDir == "" {
			o.OutDir = cfg.Resolve(cfg.Get("plans.dir"))
			if o.OutDir == "" {
				o.OutDir = cfg.Resolve("plans")
			}
		}
		// The code change, read from the local repositories without touching them.
		platform := cfg.Get("app.platform")
		for _, c := range []struct{ key, base, ref, name string }{
			{"app." + platform + ".path", *appBase, *appRef, "app"},
			{"server.path", *serverBase, *serverRef, "server"},
		} {
			if c.ref == "" {
				continue
			}
			repo := cfg.Resolve(cfg.Get(c.key))
			d, err := plan.Diff(repo, c.base, c.ref)
			if err != nil {
				fmt.Fprintln(os.Stderr, "✗", err)
				os.Exit(1)
			}
			o.Change += fmt.Sprintf("# %s: %s...%s\n%s\n", c.name, c.base, c.ref, d)
		}
		for _, k := range []string{"server.path", "app.android.path", "app.ios.path"} {
			if p := cfg.Resolve(cfg.Get(k)); p != "" && !config.IsURL(p) {
				o.Dirs = append(o.Dirs, p)
			}
		}
	}
	if o.Engine == "" {
		o.Engine = ai.ClaudeCode
	}
	if o.OutDir == "" {
		o.OutDir = "plans"
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	fmt.Printf("… %s is reading the PRD\n", o.Engine)
	dir, ans, err := plan.Run(ctx, o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		if dir != "" {
			fmt.Fprintln(os.Stderr, "  AI record:", dir+"/ai-record")
		}
		os.Exit(1)
	}
	fmt.Printf("✓ %d requirements, %d checklist items, %d questions\n", len(ans.Requirements), len(ans.Checks), len(ans.Questions))
	fmt.Printf("  output: %s\n  review: %s/requirements.md and %s/checks/\n", dir, dir, dir)
}
