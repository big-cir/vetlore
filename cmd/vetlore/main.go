// Command vetlore runs checklist items against a real server and a real app.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"vetlore/internal/ai"
	"vetlore/internal/config"
	"vetlore/internal/run"
)

const usage = `usage:
  vetlore plan --prd <prd.md> [--config <properties>] [--engine claude-code|codex] [--out DIR] [--app-ref REF [--app-base main]] [--server-ref REF [--server-base main]] [--validate-only]
  vetlore prep --plan <plan dir> [--config <properties>] [--server-ref REF] [--server-mode local|dev] [--engine claude-code|codex] [--fix-rounds N] [--keep-source]
  vetlore appqa [--config <properties>] [--app-ref REF] [--server-ref REF] [--server-mode local|dev] [--engine claude-code|codex] [--fix-rounds N] [--keep-source]
  vetlore explore --plan <plan dir> [--check S1,S2] [--config <properties>] [--server-ref REF] [--server-mode local|dev] [--app-ref REF] [--engine claude-code|codex] [--attempts N] [--keep-source]
  vetlore serve [--config <properties>] [--port 8765]
  vetlore run --config <properties> (--check <a.yaml,b.yaml> | --plan <plan dir>) [--server-ref REF] [--server-mode local|dev] [--app-ref REF] [--repeat N] [--label NAME] [--keep-source] [--no-explain]
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "plan":
		planCmd(os.Args[2:])
		return
	case "appqa":
		appQACmd(os.Args[2:])
		return
	case "serve":
		serveCmd(os.Args[2:])
		return
	case "explore":
		exploreCmd(os.Args[2:])
		return
	case "prep":
		prepCmd(os.Args[2:])
		return
	case "run":
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	var o run.Options
	fs.StringVar(&o.ConfigPath, "config", "workspace/vetlore.properties", "properties file")
	checkList := fs.String("check", "", "checklist item(s) (YAML), comma-separated")
	planDir := fs.String("plan", "", "run every item in <plan>/checks/ with one build")
	fs.StringVar(&o.ServerRef, "server-ref", "", "server branch or commit (local server only)")
	fs.StringVar(&o.ServerMode, "server-mode", "", "local or dev (default: server.mode in the config, else local)")
	fs.StringVar(&o.AppRef, "app-ref", "", "app branch or commit")
	fs.IntVar(&o.Repeat, "repeat", 1, "how many times to run the check")
	fs.StringVar(&o.Label, "label", "", "name added to the run folder")
	fs.BoolVar(&o.KeepSource, "keep-source", false, "keep the code copies and build output in the run folder")
	noExplain := fs.Bool("no-explain", false, "do not ask the AI why a failure happened")
	engine := fs.String("engine", "", "claude-code or codex for the failure explanation (default: ai.engine in the config)")
	fs.Parse(os.Args[2:])
	o.Explain = !*noExplain
	o.Engine = ai.Engine(*engine)
	if o.Engine == "" {
		if cfg, err := config.Load(o.ConfigPath); err == nil {
			o.Engine = ai.Engine(cfg.Get("ai.engine"))
		}
	}
	if o.Engine == "" {
		o.Engine = ai.ClaudeCode
	}
	if *checkList != "" {
		o.CheckPaths = strings.Split(*checkList, ",")
	}
	if *planDir != "" {
		files, _ := filepath.Glob(filepath.Join(*planDir, "checks", "*.yaml"))
		o.CheckPaths = append(o.CheckPaths, files...)
	}
	if len(o.CheckPaths) == 0 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	sums, err := run.Run(o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "\n✗", err)
		os.Exit(1)
	}
	failed := 0
	for _, s := range sums {
		for _, r := range s.Results {
			if r.Status != "pass" {
				failed++
				break
			}
		}
	}
	if len(sums) > 1 {
		fmt.Printf("\n%d of %d checks passed\n", len(sums)-failed, len(sums))
	}
	if failed > 0 {
		os.Exit(1)
	}
}
