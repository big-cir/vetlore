package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"vetlore/internal/proxy"
)

// requestsCmd prints the requests a running proxy recorded, one short line
// each, filtered so that an AI session reads only what it asked for.
//
// With --wait it returns as soon as enough matching requests have arrived
// since the last call, then keeps watching for --settle so that duplicates
// show up too. This replaces fixed sleeps after an action.
func requestsCmd(args []string) {
	fs := flag.NewFlagSet("requests", flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfig(), "properties file")
	method := fs.String("method", "", "only this HTTP method")
	path := fs.String("path", "", "only paths matching this pattern; * matches one segment")
	body := fs.String("body", "", "only requests whose body contains this text")
	since := fs.String("since", "", "only the last D (e.g. 30s, 5m), or all (default: what came since the last call)")
	wait := fs.Bool("wait", false, "wait until --count matching requests have arrived since the last call, then return")
	count := fs.Int("count", 1, "with --wait: how many matching requests to wait for")
	timeout := durationFlag{10 * time.Second}
	fs.Var(&timeout, "timeout", "with --wait: give up after D")
	settle := durationFlag{time.Second}
	fs.Var(&settle, "settle", "with --wait: after enough requests, keep watching this long for extra ones")
	all := fs.Bool("all", false, "also show traffic to other hosts (forward proxy, blocked hosts)")
	full := fs.Bool("full", false, "print whole request bodies")
	asJSON := fs.Bool("json", false, "print JSON lines")
	parseAnywhere(fs, args)

	start := time.Now()
	var from time.Time
	onlyNew := false
	switch {
	case *since == "all":
	case *since != "":
		var d durationFlag
		if err := d.Set(*since); err != nil {
			fail(fmt.Errorf("--since: want a duration like 30s, or all"))
		}
		from = start.Add(-d.d)
	case *wait:
		// Count from the last look, so that `vetlore requests`, then the
		// action, then `vetlore requests --wait` sees requests the action
		// sent before this command started. Without an earlier look, count
		// from now.
		c := controlClient(*cfgPath)
		_, prev, err := c.Requests(start.Add(time.Hour), false)
		if err != nil {
			fail(err)
		}
		from = start
		if !prev.IsZero() {
			from = prev
		}
	default:
		onlyNew = true
	}
	var lastLook time.Time
	c := controlClient(*cfgPath)
	match := func(e proxy.Entry) bool {
		if e.Listener != "app" && !*all {
			return false
		}
		p, _, _ := strings.Cut(e.Path, "?")
		return (*method == "" || strings.EqualFold(*method, e.Method)) &&
			(*path == "" || e.Listener == "app" && proxy.MatchPath(*path, p)) &&
			(*body == "" || strings.Contains(e.Body, *body))
	}
	fetch := func() []proxy.Entry {
		es, prev, err := c.Requests(from, onlyNew)
		if lastLook.IsZero() {
			lastLook = prev
		}
		if err != nil {
			fail(err)
		}
		var out []proxy.Entry
		for _, e := range es {
			if match(e) {
				out = append(out, e)
			}
		}
		return out
	}

	got := fetch()
	reached := false
	if *wait {
		var settleEnd time.Time
		for {
			if !reached && len(got) >= *count {
				reached, settleEnd = true, time.Now().Add(settle.d)
			}
			if reached && time.Now().After(settleEnd) || !reached && time.Since(start) > timeout.d {
				break
			}
			time.Sleep(200 * time.Millisecond)
			got = fetch()
		}
	}

	enc := json.NewEncoder(os.Stdout)
	for _, e := range got {
		if *asJSON {
			enc.Encode(e)
		} else {
			fmt.Println(requestLine(e, *full))
		}
	}
	switch {
	case *asJSON:
	case onlyNew && !lastLook.IsZero():
		fmt.Printf("%d request(s) since the last look at %s\n", len(got), lastLook.Format("15:04:05"))
	case !*wait:
		fmt.Printf("%d request(s)\n", len(got))
	case reached:
		fmt.Printf("%d request(s) within %.1fs (wanted %d)\n", len(got), time.Since(start).Seconds(), *count)
	default:
		fmt.Printf("✗ %d of %d request(s) within %s\n", len(got), *count, timeout.d)
	}
	if *wait && !reached {
		os.Exit(1)
	}
}

func requestLine(e proxy.Entry, full bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s ", e.Time.Format("15:04:05.000"), e.Method)
	if e.Listener != "app" {
		b.WriteString(e.Host)
	}
	b.WriteString(e.Path)
	status := fmt.Sprint(e.Status)
	if e.Status == 0 {
		status = "no answer"
	}
	fmt.Fprintf(&b, " %s %dms", status, e.Millis)
	if e.Blocked {
		b.WriteString(" BLOCKED")
	}
	if e.Injected != "" {
		fmt.Fprintf(&b, " [fault %s]", e.Injected)
	}
	if e.Body != "" {
		body := e.Body
		if r := []rune(body); !full && len(r) > 200 {
			body = string(r[:200]) + "..."
		}
		b.WriteString(" body=" + body)
	}
	return b.String()
}

// durationFlag is a flag like 30s or 5m; zero when not given.
type durationFlag struct{ d time.Duration }

func (f *durationFlag) String() string { return f.d.String() }

func (f *durationFlag) Set(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return fmt.Errorf("want a duration like 3s or 500ms")
	}
	f.d = d
	return nil
}

// parseAnywhere parses flags that may come before, between or after the
// positional arguments, and returns the positional arguments.
func parseAnywhere(fs *flag.FlagSet, args []string) []string {
	var pos []string
	for {
		fs.Parse(args)
		if fs.NArg() == 0 {
			return pos
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}
