// Package prep asks an AI engine to write the state-preparation scripts of
// checklist items, runs them against a local copy of the server, and sends
// failures back to the AI until they pass or the rounds run out.
package prep

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"vetlore/internal/ai"
	"vetlore/internal/check"
	"vetlore/internal/config"
	"vetlore/internal/run"
)

//go:embed prompt.md
var promptTemplate string

//go:embed fix.md
var fixTemplate string

//go:embed schema.json
var answerSchema []byte

type Options struct {
	PlanDir    string // output of `vetlore plan`
	Config     *config.Config
	ServerRef  string
	Engine     ai.Engine
	FixRounds  int
	KeepSource bool
}

type Step struct {
	Kind    string   `json:"kind"` // prep | app | watch | wait
	Name    string   `json:"name"`
	Content string   `json:"content"`
	Needs   []string `json:"needs"`
	Gives   []string `json:"gives"`
	Note    string   `json:"note"`
	Seconds int      `json:"seconds"`
}

type answer struct {
	Items []struct {
		ID      string `json:"id"`
		Steps   []Step `json:"steps"`
		Blocked string `json:"blocked"`
	} `json:"items"`
	Questions []string `json:"questions"`
}

// Item is the outcome for one checklist item.
type Item struct {
	ID      string
	Steps   []Step
	Blocked string // what the AI could not prepare and needs from the user
	OK      bool
	Rounds  int               // AI calls that touched this item
	Vars    map[string]string // variables after the prep steps ran
	Fail    *failure
}

type failure struct {
	Step   int // 1-based index in Steps, 0 if not tied to a step
	Name   string
	Output string
}

type Result struct {
	Dir       string // this prep run's folder (logs, AI record)
	Server    string
	Items     []*Item
	Questions []string
}

func Run(ctx context.Context, o Options) (*Result, error) {
	checksDir := filepath.Join(o.PlanDir, "checks")
	files, _ := filepath.Glob(filepath.Join(checksDir, "*.yaml"))
	sort.Strings(files)
	if len(files) == 0 {
		return nil, fmt.Errorf("no checklist items in %s", checksDir)
	}
	checks := map[string]*check.Check{}
	var order []string
	for _, f := range files {
		c, err := check.Load(f)
		if err != nil {
			return nil, err
		}
		checks[c.ID] = c
		order = append(order, c.ID)
	}
	if o.FixRounds < 0 {
		o.FixRounds = 0
	}

	id := time.Now().Format("20060102-150405")
	dir := filepath.Join(o.PlanDir, "prep-runs", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	res := &Result{Dir: dir}
	srcDir := filepath.Join(dir, "src")
	defer func() {
		if !o.KeepSource {
			os.RemoveAll(srcDir)
		}
	}()

	server, err := run.StartServer(ctx, o.Config, o.ServerRef, filepath.Join(srcDir, "server"), dir)
	defer server.Close()
	if err != nil {
		return res, err
	}
	res.Server = strings.TrimSpace(server.Commit)

	client := &ai.Client{Engine: o.Engine, RecordDir: filepath.Join(dir, "ai-record")}
	call := ai.Call{Name: "prep", Schema: answerSchema}
	serverCode := "(not available: a deployed dev server. Use the project notes and the item texts for endpoints.)"
	if server.Dir != "" {
		call.Dirs, serverCode = []string{server.Dir}, server.Dir
	}
	call.Prompt = strings.NewReplacer(
		"{{SERVER_DIR}}", serverCode,
		"{{GUIDE}}", guide(o.Config),
		"{{ITEMS}}", describe(checks, order),
	).Replace(promptTemplate)
	fmt.Printf("… %s is writing preparation scripts for %d items\n", o.Engine, len(order))
	var ans answer
	if err := client.Ask(ctx, call, &ans); err != nil {
		return res, err
	}
	res.Questions = ans.Questions
	items := map[string]*Item{}
	for _, a := range ans.Items {
		if _, ok := checks[a.ID]; ok {
			items[a.ID] = &Item{ID: a.ID, Steps: a.Steps, Blocked: a.Blocked, Rounds: 1}
		}
	}

	for round := 0; ; round++ {
		var failed []string
		for _, cid := range order {
			it := items[cid]
			if it == nil || it.OK {
				continue
			}
			if it.Blocked != "" {
				it.Fail = &failure{Name: "blocked", Output: it.Blocked}
				fmt.Printf("  [%s] blocked: %s\n", cid, it.Blocked)
				continue
			}
			if err := writeScripts(checksDir, it); err != nil {
				return res, err
			}
			runID := fmt.Sprintf("%s-%s-%d", id, cid, round)
			it.Vars, it.Fail = validate(ctx, checks[cid], it, server.URL, runID, filepath.Join(dir, fmt.Sprintf("round%d", round), cid))
			it.OK = it.Fail == nil
			mark := "ok"
			if !it.OK {
				mark = "FAILED: " + it.Fail.Name
				failed = append(failed, cid)
			}
			fmt.Printf("  [%s] preparation %s\n", cid, mark)
		}
		if len(failed) == 0 || round >= o.FixRounds || ctx.Err() != nil {
			break
		}
		fmt.Printf("… asking %s to fix %d items (round %d of %d)\n", o.Engine, len(failed), round+1, o.FixRounds)
		var fix answer
		fixCall := call
		fixCall.Name = fmt.Sprintf("fix-%d", round+1)
		fixCall.Prompt = call.Prompt + "\n\n" + strings.Replace(fixTemplate, "{{FAILURES}}", describeFailures(checks, items, failed, filepath.Join(dir, "server.log")), 1)
		if err := client.Ask(ctx, fixCall, &fix); err != nil {
			return res, err
		}
		for _, a := range fix.Items {
			if it := items[a.ID]; it != nil && !it.OK {
				it.Steps, it.Blocked = a.Steps, a.Blocked
				it.Rounds++
			}
		}
		res.Questions = append(res.Questions, fix.Questions...)
	}

	for _, cid := range order {
		it := items[cid]
		if it == nil {
			it = &Item{ID: cid, Fail: &failure{Name: "the AI returned no steps for this item"}}
		} else if err := writeCheck(files[indexOf(order, cid)], checks[cid], it); err != nil {
			return res, err
		}
		res.Items = append(res.Items, it)
	}
	writeReport(filepath.Join(o.PlanDir, "prep-report.md"), res)
	return res, nil
}

func guide(cfg *config.Config) string {
	p := cfg.Path("ai.notes")
	if p == "" {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return "## Notes from the project\n\n" + strings.TrimSpace(string(b)) + "\n"
}

// describe gives the AI the human fields and rules of every item.
func describe(checks map[string]*check.Check, order []string) string {
	var b strings.Builder
	for _, id := range order {
		c := checks[id]
		y, _ := yaml.Marshal(struct {
			ID     string       `yaml:"id"`
			Title  string       `yaml:"title"`
			Given  string       `yaml:"given"`
			Do     string       `yaml:"do"`
			Expect string       `yaml:"expect"`
			Rules  []check.Rule `yaml:"rules"`
		}{c.ID, c.Title, c.Given, c.Do, c.Expect, c.Rules})
		fmt.Fprintf(&b, "```yaml\n%s```\n\n", y)
	}
	return b.String()
}

func scriptPath(id string, n int) string { return fmt.Sprintf("prep/%s-%d.sh", id, n) }

// writeScripts replaces the item's scripts in checks/prep/.
func writeScripts(checksDir string, it *Item) error {
	old, _ := filepath.Glob(filepath.Join(checksDir, "prep", it.ID+"-*.sh"))
	for _, f := range old {
		os.Remove(f)
	}
	if err := os.MkdirAll(filepath.Join(checksDir, "prep"), 0o755); err != nil {
		return err
	}
	n := 0
	for _, s := range it.Steps {
		if s.Kind != "prep" {
			continue
		}
		n++
		if err := os.WriteFile(filepath.Join(checksDir, scriptPath(it.ID, n)), []byte(s.Content), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// validate runs the prep steps in order (app steps are skipped; they are not
// written yet) and checks that every variable the rules use was given.
func validate(ctx context.Context, c *check.Check, it *Item, serverURL, runID, logDir string) (map[string]string, *failure) {
	if msg := shape(it.Steps); msg != "" {
		return nil, &failure{Name: "step order", Output: msg}
	}
	os.MkdirAll(logDir, 0o755)
	vars := map[string]string{"run": runID, "VETLORE_SERVER_URL": serverURL}
	n := 0
	for i, s := range it.Steps {
		if s.Kind != "prep" {
			continue
		}
		n++
		logPath := filepath.Join(logDir, fmt.Sprintf("step%02d.log", i+1))
		if err := run.Shell(ctx, c.Dir, "./"+scriptPath(it.ID, n), vars, logPath); err != nil {
			out, _ := os.ReadFile(logPath)
			return vars, &failure{Step: i + 1, Name: s.Name, Output: tail(string(out), 60)}
		}
		for _, g := range s.Gives {
			if vars[g] == "" {
				return vars, &failure{Step: i + 1, Name: s.Name, Output: fmt.Sprintf("the step says it gives %q but did not write it to $VETLORE_OUT", g)}
			}
		}
	}
	var missing []string
	for _, r := range c.Rules {
		text := r.Log
		if r.Request != nil {
			text += " " + r.Request.Path
		}
		for _, v := range check.VarNames(text) {
			if _, ok := vars[v]; !ok {
				missing = append(missing, "${"+v+"}")
			}
		}
	}
	if len(missing) > 0 {
		return vars, &failure{Name: "rule variables", Output: "the rules use " + strings.Join(missing, ", ") + " but no prep step gives them"}
	}
	return vars, nil
}

// shape checks the end of the step list: one watch, then the action (app
// steps), then one wait.
func shape(steps []Step) string {
	watch := -1
	for i, s := range steps {
		if s.Kind == "watch" {
			if watch >= 0 {
				return "there is more than one watch step"
			}
			watch = i
		}
	}
	switch {
	case watch < 0:
		return "there is no watch step"
	case watch+1 >= len(steps) || steps[watch+1].Kind != "app":
		return "the step after watch must be the app step that performs the user action in `do`"
	case steps[len(steps)-1].Kind != "wait" || steps[len(steps)-1].Seconds <= 0:
		return "the last step must be a wait with seconds > 0"
	}
	for _, s := range steps[watch+1 : len(steps)-1] {
		if s.Kind != "app" {
			return "between watch and the final wait only app steps are allowed"
		}
	}
	return ""
}

func describeFailures(checks map[string]*check.Check, items map[string]*Item, ids []string, serverLog string) string {
	logTail := ""
	if b, err := os.ReadFile(serverLog); err == nil {
		logTail = tail(string(b), 40)
	}
	var b strings.Builder
	for _, id := range ids {
		it := items[id]
		steps, _ := json.MarshalIndent(it.Steps, "", "  ")
		fmt.Fprintf(&b, "### %s\n\n%s\nYour steps:\n```json\n%s\n```\n\nFailed step %d (%s):\n```\n%s\n```\n\n",
			id, describe(checks, []string{id}), steps, it.Fail.Step, it.Fail.Name, it.Fail.Output)
	}
	fmt.Fprintf(&b, "End of the server log:\n```\n%s\n```\n", logTail)
	return b.String()
}

// writeCheck puts the steps into the item's YAML file.
func writeCheck(path string, c *check.Check, it *Item) error {
	c.Steps = nil
	n := 0
	for _, s := range it.Steps {
		switch s.Kind {
		case "prep":
			n++
			c.Steps = append(c.Steps, check.Step{Name: s.Name, Shell: scriptPath(it.ID, n)})
		case "app":
			c.Steps = append(c.Steps, check.Step{Name: s.Name, Todo: s.Note})
		case "watch":
			c.Steps = append(c.Steps, check.Step{Watch: true})
		case "wait":
			c.Steps = append(c.Steps, check.Step{Wait: fmt.Sprintf("%ds", s.Seconds)})
		}
	}
	y, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	status := "ran against the server and passed"
	if !it.OK {
		status = "FAILED against the server, see prep-report.md"
	}
	header := "# Draft by AI. Review, edit or delete before running.\n" +
		"# shell steps: scripts in prep/, " + status + ".\n" +
		"# todo steps: device actions, written when the screen path is found.\n"
	return os.WriteFile(path, append([]byte(header), y...), 0o644)
}

func writeReport(path string, r *Result) {
	var b strings.Builder
	fmt.Fprintf(&b, "# State preparation\n\n- server: %s\n- logs and AI record: %s\n\n", r.Server, r.Dir)
	b.WriteString("| item | result | AI rounds | variables |\n|---|---|---|---|\n")
	for _, it := range r.Items {
		mark := "✅ ok"
		if !it.OK {
			mark = "❌ " + it.Fail.Name
		}
		var keys []string
		for k := range it.Vars {
			if k != "run" && k != "VETLORE_SERVER_URL" {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		fmt.Fprintf(&b, "| %s | %s | %d | %s |\n", it.ID, mark, it.Rounds, strings.Join(keys, ", "))
	}
	for _, it := range r.Items {
		if !it.OK && it.Fail.Output != "" {
			fmt.Fprintf(&b, "\n## %s: %s\n\n```\n%s\n```\n", it.ID, it.Fail.Name, it.Fail.Output)
		}
	}
	if len(r.Questions) > 0 {
		b.WriteString("\n## Questions for the reviewer\n\n")
		for _, q := range r.Questions {
			fmt.Fprintf(&b, "- %s\n", q)
		}
	}
	os.WriteFile(path, []byte(b.String()), 0o644)
}

func indexOf(xs []string, x string) int {
	for i, v := range xs {
		if v == x {
			return i
		}
	}
	return -1
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
