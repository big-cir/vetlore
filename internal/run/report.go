package run

import (
	"fmt"
	"os"
	"strings"

	"vetlore/internal/check"
)

var statusText = map[string]string{"pass": "✅ PASS", "fail": "❌ FAIL", "error": "⚠️ TOOL ERROR"}

func printResult(r Result) {
	fmt.Printf("  → %s\n", statusText[r.Status])
	for _, rr := range r.Rules {
		mark := "✓"
		if !rr.Pass {
			mark = "✗"
		}
		fmt.Printf("     %s %-30s expected %-6s actual %d\n", mark, rr.Name, rr.Expected, rr.Actual)
	}
	if r.Error != "" {
		fmt.Printf("     %s\n", firstLine(r.Error))
	}
	if len(r.Blocked) > 0 {
		fmt.Printf("     blocked requests: %d\n", len(r.Blocked))
	}
}

func writeReport(path string, c *check.Check, s *Summary, ex *Explanation) {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s %s\n\n", c.ID, c.Title)
	fmt.Fprintf(&b, "- Basis: %s\n- Given: %s\n- Do: %s\n- Expect: %s\n\n", c.Basis, oneLine(c.Given), oneLine(c.Do), oneLine(c.Expect))
	fmt.Fprintf(&b, "- Server: %s (`%s`)\n- App: %s (`%s`)\n\n", s.ServerRef, strings.TrimSpace(s.Server), s.AppRef, strings.TrimSpace(s.App))
	fmt.Fprintf(&b, "| Repeat | Result |")
	for _, r := range c.Rules {
		fmt.Fprintf(&b, " %s (expected %s) |", r.Name, r.Count)
	}
	fmt.Fprintf(&b, " Blocked |\n|---|---|%s---|\n", strings.Repeat("---|", len(c.Rules)))
	for _, r := range s.Results {
		fmt.Fprintf(&b, "| %d | %s |", r.Repeat, statusText[r.Status])
		for i := range c.Rules {
			if i < len(r.Rules) {
				fmt.Fprintf(&b, " %d |", r.Rules[i].Actual)
			} else {
				b.WriteString(" - |")
			}
		}
		fmt.Fprintf(&b, " %d |\n", len(r.Blocked))
	}
	for _, r := range s.Results {
		if r.Error != "" {
			fmt.Fprintf(&b, "\nRepeat %d error: %s\n", r.Repeat, firstLine(r.Error))
		}
	}
	if ex != nil {
		fmt.Fprintf(&b, "\n## Why it may have failed (AI guess, not part of the verdict)\n\n%s\n\n- Likely cause: **%s** (%s confidence)\n- Look first: %s\n", ex.Summary, ex.Cause, ex.Confidence, ex.Next)
		for _, e := range ex.Evidence {
			fmt.Fprintf(&b, "- Evidence `%s`: %s\n", e.File, e.What)
		}
		for _, e := range ex.Code {
			fmt.Fprintf(&b, "- Code `%s`: %s\n", e.File, e.What)
		}
	}
	b.WriteString("\nEvidence: each `repeat-N/` holds the request log (requests.jsonl), the app log (app.log), the Maestro logs and the screen at the end (screen-end.png). App QA changes are in `app-qa.diff`.\n")
	os.WriteFile(path, []byte(b.String()), 0o644)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}
