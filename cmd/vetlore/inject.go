package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"

	"vetlore/internal/proxy"
)

const injectUsage = `usage:
  vetlore inject add [--method M] [--path P] (--status N | --body TEXT | --body-file F | --delay D | --reset) [--times N]
  vetlore inject list
  vetlore inject remove <id>
  vetlore inject clear
every subcommand takes [--config <properties>]; a proxy must be running (vetlore proxy)
`

// injectCmd adds and removes faults on a running proxy.
func injectCmd(args []string) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, injectUsage)
		os.Exit(2)
	}
	fs := flag.NewFlagSet("inject "+args[0], flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfig(), "properties file")
	var f proxy.Fault
	var body, bodyFile string
	var delay durationFlag
	if args[0] == "add" {
		fs.StringVar(&f.Method, "method", "", "only this HTTP method (default: any)")
		fs.StringVar(&f.Path, "path", "", "path pattern; * matches one segment (default: any path)")
		fs.IntVar(&f.Status, "status", 0, "answer with this status; the request does not reach the server")
		fs.StringVar(&body, "body", "", "response body (with --status: the whole answer; alone: replaces the server's body)")
		fs.StringVar(&bodyFile, "body-file", "", "read the response body from a file")
		fs.Var(&delay, "delay", "wait this long before answering, e.g. 3s")
		fs.BoolVar(&f.Reset, "reset", false, "close the connection without an answer")
		fs.IntVar(&f.Times, "times", 0, "apply to the first N matching requests only (default: all)")
	}
	pos := parseAnywhere(fs, args[1:])
	c := controlClient(*cfgPath)

	switch args[0] {
	case "add":
		if bodyFile != "" {
			b, err := os.ReadFile(bodyFile)
			if err != nil {
				fail(err)
			}
			body = string(b)
		}
		if body != "" || bodyFile != "" {
			f.Body = &body
		}
		f.DelayMs = delay.d.Milliseconds()
		added, err := c.AddFault(f)
		if err != nil {
			fail(err)
		}
		fmt.Printf("✓ fault #%d: %s -> %s%s\n", added.ID, added.Target(), added.Effect(), timesText(added))
	case "list":
		fs, err := c.Faults()
		if err != nil {
			fail(err)
		}
		if len(fs) == 0 {
			fmt.Println("no faults")
		}
		for _, f := range fs {
			fmt.Printf("#%d %s -> %s%s, used %d\n", f.ID, f.Target(), f.Effect(), timesText(f), f.Used)
		}
	case "remove":
		if len(pos) == 0 {
			pos = []string{""}
		}
		id, err := strconv.Atoi(pos[0])
		if err != nil || id <= 0 {
			fail(fmt.Errorf("usage: vetlore inject remove <id>"))
		}
		if err := c.RemoveFault(id); err != nil {
			fail(err)
		}
		fmt.Printf("✓ fault #%d removed\n", id)
	case "clear":
		if err := c.RemoveFault(0); err != nil {
			fail(err)
		}
		fmt.Println("✓ all faults removed")
	default:
		fmt.Fprint(os.Stderr, injectUsage)
		os.Exit(2)
	}
}

func timesText(f proxy.Fault) string {
	if f.Times == 0 {
		return ""
	}
	return fmt.Sprintf(" (first %d)", f.Times)
}
