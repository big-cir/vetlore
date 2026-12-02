package run

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"vetlore/internal/ai"
	"vetlore/internal/check"
	"vetlore/internal/proxy"
)

//go:embed explain_prompt.md
var explainPrompt string

//go:embed explain_schema.json
var explainSchema []byte

// Explanation is the AI's guess about a failure. It never changes a verdict.
type Explanation struct {
	Summary    string     `json:"summary"`
	Cause      string     `json:"cause"` // app | server | check | tool | unknown
	Confidence string     `json:"confidence"`
	Evidence   []fileWhat `json:"evidence"`
	Code       []fileWhat `json:"code"`
	Next       string     `json:"next"`
}

// explain asks the AI why the failed repetitions failed. It runs before the
// code copies are removed so the AI can read them.
func (r *runner) explain(ctx context.Context, engine ai.Engine, c *check.Check, sum *Summary, dir, serverDir string) (*Explanation, error) {
	var b strings.Builder
	for _, res := range sum.Results {
		if res.Status == "pass" {
			continue
		}
		fmt.Fprintf(&b, "### Repeat %d: %s\n\n", res.Repeat, res.Status)
		if res.Error != "" {
			fmt.Fprintf(&b, "Tool error (the check could not finish):\n```\n%s\n```\n", tail(res.Error, 20))
		}
		for _, rr := range res.Rules {
			mark := "pass"
			if !rr.Pass {
				mark = "FAIL"
			}
			fmt.Fprintf(&b, "- rule %q: expected %s, actual %d → %s\n", rr.Name, rr.Expected, rr.Actual, mark)
		}
		if len(res.Blocked) > 0 {
			fmt.Fprintf(&b, "- blocked hosts: %s\n", strings.Join(unique(res.Blocked), ", "))
		}
		fmt.Fprintf(&b, "- judged window: %s to %s\n", res.Window[0].Format("15:04:05.000"), res.Window[1].Format("15:04:05.000"))
		fmt.Fprintf(&b, "- requests during the run (method path → status: count):\n%s\n", requestSummary(filepath.Join(dir, fmt.Sprintf("repeat-%d", res.Repeat), "requests.jsonl")))
	}
	if b.Len() == 0 {
		return nil, nil
	}
	cy, _ := json.MarshalIndent(struct {
		ID, Title, Given, Do, Expect, Basis string
		Steps                               []check.Step
		Rules                               []check.Rule
	}{c.ID, c.Title, c.Given, c.Do, c.Expect, c.Basis, c.Steps, c.Rules}, "", "  ")
	prompt := strings.NewReplacer(
		"{{CHECK}}", "```json\n"+string(cy)+"\n```", "{{RESULTS}}", b.String(),
		"{{RUN_DIR}}", dir, "{{APP_DIR}}", r.appDir, "{{SERVER_DIR}}", orDefault(serverDir, "(not available: a deployed dev server)"),
	).Replace(explainPrompt)
	client := &ai.Client{Engine: engine, RecordDir: filepath.Join(dir, "ai-record")}
	dirs := []string{dir, r.appDir}
	if serverDir != "" {
		dirs = append(dirs, serverDir)
	}
	var ex Explanation
	if err := client.Ask(ctx, ai.Call{Name: "explain", Prompt: prompt, Schema: explainSchema, Dirs: dirs}, &ex); err != nil {
		return nil, err
	}
	// Code paths are meant to be relative to the repository root; drop the
	// run's copy folders if the AI used them.
	for i := range ex.Code {
		f := ex.Code[i].File
		for _, pre := range []string{r.appRepo + "/", serverDir + "/", dir + "/", "src/app/", "src/server/"} {
			if pre != "/" {
				f = strings.TrimPrefix(f, pre)
			}
		}
		ex.Code[i].File = f
	}
	writeJSON(filepath.Join(dir, "explanation.json"), ex)
	return &ex, nil
}

func requestSummary(path string) string {
	es, err := proxy.ReadLog(path)
	if err != nil || len(es) == 0 {
		return "  (none)"
	}
	count := map[string]int{}
	for _, e := range es {
		// A request to the server can show up twice (device proxy, then the
		// app listener). Count the app listener and blocked hosts only.
		switch {
		case e.Listener == "app":
			count[fmt.Sprintf("%s %s → %d", e.Method, e.Path, e.Status)]++
		case e.Blocked:
			count["blocked "+e.Host]++
		}
	}
	var keys []string
	for k := range count {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "  - %s: %d\n", k, count[k])
	}
	return b.String()
}
