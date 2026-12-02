package check

import (
	"strings"
	"time"

	"vetlore/internal/proxy"
)

// LogLine is one app log line with its device time.
type LogLine struct {
	Time time.Time
	Text string
}

// Observed is everything the tool saw during the judged window.
type Observed struct {
	Requests []proxy.Entry
	Logs     []LogLine
	Screen   map[int]bool // rule index -> did the screen flow pass
	Elements []string     // texts on the screen at the end of the window
	From, To time.Time
}

type RuleResult struct {
	Name     string `json:"name"`
	Expected string `json:"expected"`
	Actual   int    `json:"actual"`
	Pass     bool   `json:"pass"`
}

// Judge applies every rule to what was observed between From and To.
func (c *Check) Judge(obs Observed, vars map[string]string) []RuleResult {
	in := func(t time.Time) bool { return !t.Before(obs.From) && !t.After(obs.To) }
	var out []RuleResult
	for i, r := range c.Rules {
		switch {
		case r.Visible != "":
			ok := ShowsText(obs.Elements, Expand(r.Visible, vars))
			out = append(out, RuleResult{Name: r.Name, Expected: "shown", Actual: map[bool]int{true: 1}[ok], Pass: ok})
			continue
		case r.Hidden != "":
			shown := ShowsText(obs.Elements, Expand(r.Hidden, vars))
			out = append(out, RuleResult{Name: r.Name, Expected: "not shown", Actual: map[bool]int{true: 1}[shown], Pass: !shown})
			continue
		case r.Screen != "":
			ok := obs.Screen[i]
			out = append(out, RuleResult{Name: r.Name, Expected: "screen flow passes", Actual: map[bool]int{true: 1}[ok], Pass: ok})
			continue
		}
		n := 0
		switch {
		case r.Request != nil:
			path := Expand(r.Request.Path, vars)
			for _, e := range obs.Requests {
				p, _, _ := strings.Cut(e.Path, "?")
				if e.Listener == "app" && in(e.Time) && MatchPath(path, p) &&
					(r.Request.Method == "" || strings.EqualFold(e.Method, r.Request.Method)) &&
					(r.Request.Body == "" || strings.Contains(e.Body, Expand(r.Request.Body, vars))) {
					n++
				}
			}
		case r.Log != "":
			for _, l := range obs.Logs {
				if in(l.Time) && strings.Contains(l.Text, r.Log) {
					n++
				}
			}
		}
		out = append(out, RuleResult{Name: r.Name, Expected: r.Count, Actual: n, Pass: countOK(r.Count, n)})
	}
	return out
}
