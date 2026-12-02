package run

import (
	"context"
	_ "embed"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"vetlore/internal/ai"
	"vetlore/internal/check"
	"vetlore/internal/config"
	"vetlore/internal/proxy"
)

//go:embed explore_prompt.md
var explorePrompt string

//go:embed explore_screen_prompt.md
var exploreScreenPrompt string

//go:embed explore_schema.json
var exploreSchema []byte

//go:embed explore_screen_schema.json
var exploreScreenSchema []byte

//go:embed explore_batch_schema.json
var exploreBatchSchema []byte

//go:embed explore_review_prompt.md
var exploreReviewPrompt string

//go:embed explore_review_schema.json
var exploreReviewSchema []byte

type part struct {
	Kind    string `json:"kind"` // flow | shell
	Content string `json:"content"`
}

type ExploreOptions struct {
	ConfigPath string
	PlanDir    string
	Only       []string // check ids; empty means all
	ServerRef  string
	ServerMode string // overrides server.mode
	AppRef     string
	Engine     ai.Engine
	Attempts   int // AI attempts per step
	KeepSource bool
}

// ExploreItem is the outcome for one check.
type ExploreItem struct {
	ID      string
	Written []string // flows written
	Blocked string   // what the AI needs from the user
	Error   string   // why exploring stopped
	// Warnings are request rules that matched no request while exploring,
	// usually a wrong path. A reviewer should look at them before running.
	Warnings []string
}

type stepAnswer struct {
	Parts   []part `json:"parts"`
	Blocked string `json:"blocked"`
	Notes   string `json:"notes"`
}

type flowAnswer struct {
	Flow    string `json:"flow"`
	Blocked string `json:"blocked"`
	Notes   string `json:"notes"`
}

// Explore runs each check of a plan on the device. When it reaches a todo
// step, the AI looks at the current screen and writes a Maestro flow for
// it; the tool runs the flow and keeps it if it works. A failed attempt
// restarts the check from the beginning so the flow is always tried from
// the same state. Screen rules get an assertion flow at the end.
func Explore(o ExploreOptions) ([]*ExploreItem, string, error) {
	cfg, err := config.Load(o.ConfigPath)
	if err != nil {
		return nil, "", err
	}
	if o.ServerMode != "" {
		cfg.Set("server.mode", o.ServerMode)
	}
	if o.Attempts < 1 {
		o.Attempts = 3
	}
	files, _ := filepath.Glob(filepath.Join(o.PlanDir, "checks", "*.yaml"))
	sort.Strings(files)
	var checks []*check.Check
	var paths []string
	for _, f := range files {
		c, err := check.Load(f)
		if err != nil {
			return nil, "", err
		}
		if len(o.Only) > 0 && indexOf(o.Only, c.ID) < 0 {
			continue
		}
		checks, paths = append(checks, c), append(paths, f)
	}
	if len(checks) == 0 {
		return nil, "", fmt.Errorf("no checklist items to explore in %s", o.PlanDir)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	id := time.Now().Format("20060102-150405")
	dir := filepath.Join(o.PlanDir, "explore-runs", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", err
	}
	fmt.Printf("▶ explore %s\n  output: %s\n", id, dir)
	srcDir := filepath.Join(dir, "src")
	defer func() {
		if !o.KeepSource {
			os.RemoveAll(srcDir)
		}
	}()
	var cleanups []func()
	defer func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}()
	r, err := setup(ctx, cfg, o.AppRef, o.ServerRef, id, dir, srcDir, &cleanups)
	if err != nil {
		return nil, dir, err
	}

	e := &explorer{r: r, client: &ai.Client{Engine: o.Engine, RecordDir: filepath.Join(dir, "ai-record")},
		attempts: o.Attempts, notes: aiNotes(cfg)}
	var items []*ExploreItem
	for i, c := range checks {
		fmt.Printf("\n[%s] %s\n", c.ID, c.Title)
		it := e.check(ctx, c, paths[i], filepath.Join(dir, c.ID), id)
		items = append(items, it)
		if ctx.Err() != nil {
			break
		}
	}
	writeExploreReport(filepath.Join(o.PlanDir, "explore-report.md"), dir, items)
	return items, dir, nil
}

type explorer struct {
	r        *runner
	client   *ai.Client
	attempts int
	notes    string
	// pending holds steps the AI wrote ahead, keyed by the todo text, so
	// one call covers every todo of a check. A step that fails is asked
	// for again on its own.
	pending map[string][]part
}

// aiNotes is free text from the project for every AI call (for example how
// a test account gets into the app). It is the answer to `blocked`.
func aiNotes(cfg *config.Config) string {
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

func (e *explorer) check(ctx context.Context, c *check.Check, path, dir, runID string) *ExploreItem {
	it := &ExploreItem{ID: c.ID}
	os.MkdirAll(dir, 0o755)
	failures := map[int][]string{} // step index → earlier failed attempts
	reviews := 0
	for pass := 1; ; pass++ {
		pdir := filepath.Join(dir, fmt.Sprintf("pass%02d", pass))
		os.MkdirAll(pdir, 0o755)
		vars, restart, done := e.pass(ctx, c, path, pdir, fmt.Sprintf("%s-%s-%d", runID, c.ID, pass), failures, it)
		if done && it.Error == "" && it.Blocked == "" && reviews < 2 {
			if e.reviewScreen(ctx, c, path, pdir, vars, it) {
				reviews++
				continue // a step was added; run the check again
			}
		}
		if done || ctx.Err() != nil {
			if done && it.Error == "" && it.Blocked == "" {
				e.screenRules(ctx, c, path, pdir, vars, it)
			}
			return it
		}
		if !restart {
			return it
		}
	}
}

// pass runs the check from a clean app once. It returns restart=true after
// a failed attempt that should be tried again from the start, and done=true
// when every step ran.
func (e *explorer) pass(ctx context.Context, c *check.Check, path, dir, runID string, failures map[int][]string, it *ExploreItem) (map[string]string, bool, bool) {
	r := e.r
	vars := map[string]string{"run": runID, "VETLORE_SERVER_URL": r.serverURL, "VETLORE_DEVICE": r.dev.MaestroDevice()}
	r.dev.Stop(ctx)
	if err := r.dev.Reset(ctx); err != nil {
		it.Error = "reset: " + err.Error()
		return vars, false, false
	}
	for _, p := range r.perms {
		r.dev.Grant(ctx, p)
	}
	var watchAt time.Time
	for i := 0; i < len(c.Steps); i++ {
		s := c.Steps[i]
		name := s.Name
		switch {
		case name != "":
		case s.Watch:
			name = "watch"
		case s.Wait != "":
			name = "wait " + s.Wait
		default:
			name = fmt.Sprintf("step %d", i+1)
		}
		log := filepath.Join(dir, fmt.Sprintf("step%02d", i+1))
		var err error
		switch {
		case s.Shell != "":
			err = Shell(ctx, c.Dir, s.Shell, vars, log+"-shell.log")
		case s.UI != "":
			err = r.runFlow(ctx, c, s.UI, s.EnvPairs(), vars, log+"-maestro.log")
		case s.Wait != "":
			var d time.Duration
			if d, err = check.ParseWait(s.Wait); err == nil {
				time.Sleep(d)
			}
		case s.Watch:
			watchAt = time.Now()
		case s.Todo != "":
			if len(failures[i]) >= e.attempts {
				it.Error = fmt.Sprintf("step %d (%s): no working flow after %d attempts", i+1, name, e.attempts)
				return vars, false, false
			}
			steps, before, ferr := e.writeStep(ctx, c, i, vars, log, failures[i], it)
			var bad *badFlow
			if errors.As(ferr, &bad) {
				// Nothing ran yet, so the screen is unchanged: try again here.
				fmt.Printf("    %2d. %-40s attempt %d: flow has syntax errors\n", i+1, name, len(failures[i])+1)
				failures[i] = append(failures[i], "Your flow "+bad.flow+" was not run because it has syntax errors:\n```\n"+bad.out+"\n```")
				i--
				continue
			}
			if ferr != nil {
				it.Error = fmt.Sprintf("step %d (%s): %v", i+1, name, ferr)
				return vars, false, false
			}
			if steps == nil { // blocked
				return vars, false, false
			}
			var written []string
			for _, st := range steps {
				if st.Shell != "" {
					err = Shell(ctx, c.Dir, st.Shell, vars, log+"-shell.log")
					written = append(written, st.Shell)
				} else {
					err = r.runFlow(ctx, c, st.UI, nil, vars, log+"-maestro.log")
					written = append(written, st.UI)
				}
				if err != nil {
					break
				}
			}
			// An action inside the window is not checked for its outcome, so
			// make sure it did something: the screen must change.
			if err == nil && watchBefore(c.Steps, i) {
				time.Sleep(2 * time.Second)
				if after, _ := e.capture(ctx, log+"-after"); after == before {
					err = fmt.Errorf("the action ran but nothing on the screen changed; it probably hit an element that does not react")
				}
			}
			if err != nil {
				fmt.Printf("    %2d. %-40s attempt %d failed\n", i+1, name, len(failures[i])+1)
				failures[i] = append(failures[i], e.describeFailure(ctx, strings.Join(written, " then "), err, log))
				return vars, true, false
			}
			for k := range steps {
				steps[k].Name = s.Name
			}
			c.Steps = append(c.Steps[:i], append(steps, c.Steps[i+1:]...)...)
			// Earlier failures belong to this step; later indexes shift.
			shifted := map[int][]string{}
			for k, v := range failures {
				if k > i {
					shifted[k+len(steps)-1] = v
				} else if k < i {
					shifted[k] = v
				}
			}
			for k := range failures {
				delete(failures, k)
			}
			for k, v := range shifted {
				failures[k] = v
			}
			it.Written = append(it.Written, written...)
			saveCheck(path, c)
			fmt.Printf("    %2d. %-40s written (%s)\n", i+1, name, strings.Join(written, ", "))
			i += len(steps) - 1
			continue
		}
		if err != nil {
			it.Error = fmt.Sprintf("step %d (%s): %v", i+1, name, err)
			fmt.Printf("    %2d. %-40s FAILED\n", i+1, name)
			return vars, false, false
		}
		fmt.Printf("    %2d. %-40s ok\n", i+1, name)
	}
	e.checkRulePaths(c, vars, watchAt, it)
	return vars, false, true
}

// checkRulePaths looks at the requests of the pass that just completed. A
// request rule whose method and path matched nothing at all is reported
// with the paths that were seen, so a wrong path is caught before a run.
func (e *explorer) checkRulePaths(c *check.Check, vars map[string]string, from time.Time, it *ExploreItem) {
	if from.IsZero() {
		return
	}
	var seen []proxy.Entry
	for _, en := range e.r.px.Entries() {
		if en.Listener == "app" && !en.Time.Before(from) {
			seen = append(seen, en)
		}
	}
	for _, rule := range c.Rules {
		if rule.Request == nil {
			continue
		}
		want := check.Expand(rule.Request.Path, vars)
		hit := false
		var paths []string
		for _, en := range seen {
			p, _, _ := strings.Cut(en.Path, "?")
			if check.MatchPath(want, p) && (rule.Request.Method == "" || strings.EqualFold(rule.Request.Method, en.Method)) {
				hit = true
				break
			}
			paths = append(paths, en.Method+" "+p)
		}
		if !hit && !check.CountOK(rule.Count, 0) {
			w := fmt.Sprintf("rule %q (%s %s) matched no request; seen: %s", rule.Name, rule.Request.Method, rule.Request.Path, strings.Join(unique(paths), ", "))
			it.Warnings = append(it.Warnings, w)
			fmt.Printf("        warning: %s\n", w)
		}
	}
}

// writeStep asks the AI for step i and saves its script (optional) and flow.
// It returns the steps that replace the todo, or nil when the AI is blocked.
func (e *explorer) writeStep(ctx context.Context, c *check.Check, i int, vars map[string]string, log string, failed []string, it *ExploreItem) ([]check.Step, string, error) {
	r := e.r
	screen, shot := e.capture(ctx, log)
	key := c.Steps[i].Name + "\x00" + c.Steps[i].Todo
	if len(failed) == 0 {
		if _, ok := e.pending[key]; !ok && countTodos(c.Steps[i:]) > 1 {
			if err := e.writeAhead(ctx, c, i, vars, screen, shot, it); err != nil {
				return nil, screen, err
			}
			if it.Blocked != "" {
				return nil, screen, nil
			}
		}
		if parts, ok := e.pending[key]; ok {
			delete(e.pending, key)
			steps, err := e.saveParts(ctx, c, i, parts)
			return steps, screen, err
		}
	}
	goal := "End the flow with `assertVisible` (or `extendedWaitUntil`) on something that proves the step's goal is reached, so a wrong path fails here and not later."
	if watchBefore(c.Steps, i) {
		goal = "This step is the user action inside the judged window. Do only the action; do not wait for or check its outcome (rules judge that). Make sure you act on the element that really reacts (read the code: a title text inside a card may not be clickable while the card is). The tool checks that the screen changes after the action."
	}
	prompt := strings.NewReplacer(
		"{{PLATFORM}}", r.dev.Hints("").Name, "{{APP_ID}}", r.appID, "{{CHECK}}", describeCheck(c),
		"{{STEPS}}", describeSteps(c.Steps, i), "{{STEP}}", c.Steps[i].Name+"\n\n"+c.Steps[i].Todo,
		"{{SCREEN}}", screenSection(screen, shot, failed), "{{VARS}}", describeVars(vars),
		"{{APP_DIR}}", r.appDir, "{{GOAL_RULE}}", goal,
	).Replace(explorePrompt) + "\n" + e.notes
	var ans stepAnswer
	call := ai.Call{Name: fmt.Sprintf("%s-step%02d", c.ID, i+1), Prompt: prompt, Schema: exploreSchema,
		Dirs: []string{r.appDir, filepath.Dir(shot)}}
	fmt.Printf("    %2d. %-40s … %s is writing the flow\n", i+1, orDefault(c.Steps[i].Name, "todo"), e.client.Engine)
	if err := e.client.Ask(ctx, call, &ans); err != nil {
		return nil, screen, err
	}
	if ans.Blocked != "" {
		it.Blocked = fmt.Sprintf("step %d (%s): %s", i+1, c.Steps[i].Name, ans.Blocked)
		fmt.Printf("        blocked: %s\n", ans.Blocked)
		return nil, screen, nil
	}
	steps, err := e.saveParts(ctx, c, i, ans.Parts)
	return steps, screen, err
}

// saveParts writes the parts of step i as scripts and flows.
func (e *explorer) saveParts(ctx context.Context, c *check.Check, i int, parts []part) ([]check.Step, error) {
	var steps []check.Step
	for k, p := range parts {
		if strings.TrimSpace(p.Content) == "" {
			continue
		}
		if p.Kind == "shell" {
			rel := fmt.Sprintf("prep/%s-step%02d-%d.sh", c.ID, i+1, k+1)
			os.MkdirAll(filepath.Join(c.Dir, "prep"), 0o755)
			if err := os.WriteFile(filepath.Join(c.Dir, rel), []byte(p.Content), 0o755); err != nil {
				return nil, err
			}
			steps = append(steps, check.Step{Shell: "./" + rel})
			continue
		}
		rel := fmt.Sprintf("flows/%s-%02d-%d.yaml", c.ID, i+1, k+1)
		if len(parts) == 1 {
			rel = fmt.Sprintf("flows/%s-%02d.yaml", c.ID, i+1)
		}
		if err := e.saveFlow(ctx, c, rel, p.Content); err != nil {
			return nil, err
		}
		steps = append(steps, check.Step{UI: rel})
	}
	if len(steps) == 0 {
		return nil, fmt.Errorf("the AI returned no parts")
	}
	return steps, nil
}

func countTodos(steps []check.Step) int {
	n := 0
	for _, s := range steps {
		if s.Todo != "" {
			n++
		}
	}
	return n
}

// writeAhead asks the AI for every remaining todo step of the check in one
// call, starting from the screen before step i.
func (e *explorer) writeAhead(ctx context.Context, c *check.Check, i int, vars map[string]string, screen, shot string, it *ExploreItem) error {
	r := e.r
	labels := map[string]string{}
	var b strings.Builder
	n := 0
	for j := i; j < len(c.Steps); j++ {
		s := c.Steps[j]
		if s.Todo == "" {
			continue
		}
		n++
		label := fmt.Sprintf("T%d", n)
		labels[label] = s.Name + "\x00" + s.Todo
		kind := "Reach the state, and end each flow with `assertVisible` (or `extendedWaitUntil`) on something that proves it."
		if watchBefore(c.Steps, j) {
			kind = "The user action inside the judged window: do only the action, on the element that really reacts; do not check its outcome."
		}
		fmt.Fprintf(&b, "### %s (step %d): %s\n\n%s\n\n%s\n\n", label, j+1, s.Name, s.Todo, kind)
	}
	prompt := strings.NewReplacer(
		"{{PLATFORM}}", r.dev.Hints("").Name, "{{APP_ID}}", r.appID, "{{CHECK}}", describeCheck(c),
		"{{STEPS}}", describeSteps(c.Steps, i), "{{STEP}}", "Write every todo step below in one answer, in `steps`, each with its label. The screen shown is the one before the first of them; read the code to know the later screens.\n\n"+b.String(),
		"{{SCREEN}}", screenSection(screen, shot, nil), "{{VARS}}", describeVars(vars),
		"{{APP_DIR}}", r.appDir, "{{GOAL_RULE}}", "Follow the instruction given with each step.",
	).Replace(explorePrompt) + "\n" + e.notes
	var ans struct {
		Steps []struct {
			Label string `json:"label"`
			Parts []part `json:"parts"`
		} `json:"steps"`
		Blocked string `json:"blocked"`
	}
	fmt.Printf("    %2d. %-40s … %s is writing %d steps at once\n", i+1, orDefault(c.Steps[i].Name, "todo"), e.client.Engine, n)
	call := ai.Call{Name: fmt.Sprintf("%s-steps", c.ID), Prompt: prompt, Schema: exploreBatchSchema, Dirs: []string{r.appDir, filepath.Dir(shot)}}
	if err := e.client.Ask(ctx, call, &ans); err != nil {
		return err
	}
	if ans.Blocked != "" {
		it.Blocked = fmt.Sprintf("step %d: %s", i+1, ans.Blocked)
		fmt.Printf("        blocked: %s\n", ans.Blocked)
		return nil
	}
	if e.pending == nil {
		e.pending = map[string][]part{}
	}
	for _, s := range ans.Steps {
		if key, ok := labels[s.Label]; ok && len(s.Parts) > 0 {
			e.pending[key] = s.Parts
		}
	}
	return nil
}

// reviewScreen judges the text screen rules on the screen the check ended
// on. When some fail on the build with the change, the AI looks at the
// screen: an unrelated overlay gets a closing step after the user action
// (and true is returned so the check runs again); a wrong rule text or a
// real difference is reported as a warning.
func (e *explorer) reviewScreen(ctx context.Context, c *check.Check, path, dir string, vars map[string]string, it *ExploreItem) bool {
	if !needsElements(c) {
		return false
	}
	raw := e.r.hierarchy(ctx)
	elements := screenTexts(raw)
	var failed []string
	for _, rr := range c.Judge(check.Observed{Elements: elements}, vars) {
		if !rr.Pass && rr.Expected != "" && (rr.Expected == "shown" || rr.Expected == "not shown") {
			failed = append(failed, fmt.Sprintf("- %s: expected %s", rr.Name, rr.Expected))
		}
	}
	for _, r := range c.Rules {
		for k, f := range failed {
			if strings.HasPrefix(f, "- "+r.Name+":") {
				failed[k] = fmt.Sprintf("- %s: text %q must be %s", r.Name, orDefault(r.Visible, r.Hidden), map[bool]string{true: "shown", false: "not shown"}[r.Visible != ""])
			}
		}
	}
	if len(failed) == 0 {
		return false
	}
	screen, shot := e.capture(ctx, filepath.Join(dir, "review"))
	r := e.r
	prompt := strings.NewReplacer(
		"{{PLATFORM}}", r.dev.Hints("").Name, "{{APP_ID}}", r.appID, "{{CHECK}}", describeCheck(c),
		"{{STEPS}}", describeSteps(c.Steps, len(c.Steps)), "{{FAILED}}", strings.Join(failed, "\n"),
		"{{SCREEN}}", screenSection(screen, shot, nil), "{{APP_DIR}}", r.appDir,
	).Replace(exploreReviewPrompt) + "\n" + e.notes
	var ans struct {
		Verdict string `json:"verdict"`
		Flow    string `json:"flow"`
		Note    string `json:"note"`
	}
	fmt.Printf("    screen rules failed on the changed build; %s is looking at the screen\n", e.client.Engine)
	if err := e.client.Ask(ctx, ai.Call{Name: c.ID + "-review", Prompt: prompt, Schema: exploreReviewSchema, Dirs: []string{r.appDir, filepath.Dir(shot)}}, &ans); err != nil {
		it.Warnings = append(it.Warnings, "screen review failed: "+err.Error())
		return false
	}
	fmt.Printf("        %s: %s\n", ans.Verdict, ans.Note)
	if ans.Verdict != "overlay" || strings.TrimSpace(ans.Flow) == "" {
		it.Warnings = append(it.Warnings, fmt.Sprintf("screen rules failed on the changed build (%s): %s", ans.Verdict, ans.Note))
		return false
	}
	// Close the overlay right after the user action, inside the window.
	at := len(c.Steps)
	for k := len(c.Steps) - 1; k >= 0; k-- {
		if c.Steps[k].Wait != "" {
			at = k
			break
		}
	}
	rel := fmt.Sprintf("flows/%s-close-%02d.yaml", c.ID, at+1)
	if err := e.saveFlow(ctx, c, rel, ans.Flow); err != nil {
		it.Warnings = append(it.Warnings, "closing flow rejected: "+err.Error())
		return false
	}
	step := check.Step{Name: "close overlay: " + ans.Note, UI: rel}
	c.Steps = append(c.Steps[:at], append([]check.Step{step}, c.Steps[at:]...)...)
	it.Written = append(it.Written, rel)
	saveCheck(path, c)
	return true
}

// screenRules writes an assertion flow for every screen rule whose flow
// does not exist yet. The flows are syntax-checked, not judged: whether
// they pass depends on the build under test.
func (e *explorer) screenRules(ctx context.Context, c *check.Check, path, dir string, vars map[string]string, it *ExploreItem) {
	r := e.r
	for i, rule := range c.Rules {
		if rule.Screen == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(c.Dir, rule.Screen)); err == nil {
			continue
		}
		log := filepath.Join(dir, fmt.Sprintf("rule%02d", i+1))
		screen, shot := e.capture(ctx, log)
		ry, _ := yaml.Marshal(rule)
		prompt := strings.NewReplacer(
			"{{PLATFORM}}", r.dev.Hints("").Name, "{{APP_ID}}", r.appID, "{{CHECK}}", describeCheck(c),
			"{{RULE}}", "```yaml\n"+string(ry)+"```", "{{SCREEN}}", screenSection(screen, shot, nil),
			"{{VARS}}", describeVars(vars), "{{APP_DIR}}", r.appDir,
		).Replace(exploreScreenPrompt) + "\n" + e.notes
		var ans flowAnswer
		call := ai.Call{Name: fmt.Sprintf("%s-rule%02d", c.ID, i+1), Prompt: prompt, Schema: exploreScreenSchema,
			Dirs: []string{r.appDir, filepath.Dir(shot)}}
		fmt.Printf("    rule %d (%s) … %s is writing the screen check\n", i+1, rule.Name, e.client.Engine)
		if err := e.client.Ask(ctx, call, &ans); err != nil {
			it.Error = fmt.Sprintf("rule %d: %v", i+1, err)
			return
		}
		if ans.Blocked != "" {
			it.Blocked = fmt.Sprintf("rule %d (%s): %s", i+1, rule.Name, ans.Blocked)
			continue
		}
		if err := e.saveFlow(ctx, c, rule.Screen, ans.Flow); err != nil {
			it.Error = fmt.Sprintf("rule %d: %v", i+1, err)
			return
		}
		it.Written = append(it.Written, rule.Screen)
	}
	saveCheck(path, c)
}

func (e *explorer) saveFlow(ctx context.Context, c *check.Check, rel, flow string) error {
	full := filepath.Join(c.Dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(full, []byte(flow), 0o644); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, e.r.maestro, "check-syntax", full)
	cmd.Env = append(os.Environ(), "MAESTRO_CLI_NO_ANALYTICS=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		return &badFlow{flow: rel, out: tail(string(out), 20)}
	}
	return nil
}

// badFlow is a flow Maestro rejects before running it.
type badFlow struct{ flow, out string }

func (b *badFlow) Error() string { return "flow " + b.flow + " has syntax errors: " + b.out }

// capture saves the screen (PNG) and a compact list of visible elements.
func (e *explorer) capture(ctx context.Context, prefix string) (string, string) {
	shot := prefix + "-screen.png"
	e.r.dev.Screenshot(ctx, shot)
	elems := compactHierarchy(e.r.hierarchy(ctx))
	os.WriteFile(prefix+"-screen.txt", []byte(elems), 0o644)
	return elems, shot
}

func (e *explorer) describeFailure(ctx context.Context, flow string, err error, log string) string {
	screen, shot := e.capture(ctx, log+"-failed")
	return fmt.Sprintf("Your flow %s failed:\n```\n%s\n```\nScreen when it failed (%s):\n```\n%s\n```", flow, tail(err.Error(), 15), shot, screen)
}

// compactHierarchy keeps the elements that carry text or an id.
func compactHierarchy(csvText string) string {
	rd := csv.NewReader(strings.NewReader(csvText))
	rd.FieldsPerRecord = -1
	rows, _ := rd.ReadAll()
	var out []string
	for _, row := range rows {
		if len(row) < 3 {
			continue
		}
		var keep, bounds []string
		for _, kv := range strings.Split(row[2], "; ") {
			k, v, _ := strings.Cut(kv, "=")
			v = strings.TrimSpace(v)
			switch k {
			case "text", "accessibilityText", "resource-id", "hintText", "value":
				if v != "" {
					keep = append(keep, k+"="+v)
				}
			case "bounds":
				bounds = []string{v}
			case "checked", "selected", "focused":
				if v == "true" {
					keep = append(keep, k)
				}
			}
		}
		if len(keep) > 0 {
			out = append(out, strings.Join(append(keep, bounds...), " "))
		}
	}
	return strings.Join(out, "\n")
}

func watchBefore(steps []check.Step, i int) bool {
	for j := i - 1; j >= 0; j-- {
		if steps[j].Watch {
			return true
		}
	}
	return false
}

func describeCheck(c *check.Check) string {
	return fmt.Sprintf("- id: %s\n- title: %s\n- given: %s\n- do: %s\n- expect: %s", c.ID, c.Title, oneLine(c.Given), oneLine(c.Do), oneLine(c.Expect))
}

func describeSteps(steps []check.Step, current int) string {
	var b strings.Builder
	for i, s := range steps {
		mark := "done"
		if i == current {
			mark = "THIS STEP"
		} else if i > current {
			mark = "later"
		}
		what := ""
		switch {
		case s.Shell != "":
			what = "shell " + s.Shell
		case s.UI != "":
			what = "flow " + s.UI
		case s.Wait != "":
			what = "wait " + s.Wait
		case s.Watch:
			what = "watch (judged window starts)"
		case s.Todo != "":
			what = "todo: " + oneLine(s.Todo)
		}
		fmt.Fprintf(&b, "%d. [%s] %s — %s\n", i+1, mark, s.Name, what)
	}
	return b.String()
}

func describeVars(vars map[string]string) string {
	var keys []string
	for k := range vars {
		if envName.MatchString(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "- `${%s}` (now %q)\n", k, vars[k])
	}
	return b.String()
}

func screenSection(elems, shot string, failed []string) string {
	s := "## The screen now\n\nScreenshot: " + shot + " (you can read it).\nElements with text or id (bounds are [left,top][right,bottom] in points/pixels):\n```\n" + elems + "\n```\n"
	if len(failed) > 0 {
		s += "\n## Earlier attempts that failed\n\nThe check was restarted from the beginning; the screen above is the state before this step again.\n\n" + strings.Join(failed, "\n\n") + "\n"
	}
	return s
}

func saveCheck(path string, c *check.Check) {
	y, err := yaml.Marshal(c)
	if err != nil {
		return
	}
	header := "# Draft by AI. Review, edit or delete before running.\n"
	os.WriteFile(path, append([]byte(header), y...), 0o644)
}

func writeExploreReport(path, dir string, items []*ExploreItem) {
	var b strings.Builder
	fmt.Fprintf(&b, "# Screen paths\n\n- logs, screens and AI record: %s\n\n| item | result | flows written |\n|---|---|---|\n", dir)
	for _, it := range items {
		mark := "✅ done"
		switch {
		case it.Blocked != "":
			mark = "⛔ blocked"
		case it.Error != "":
			mark = "❌ " + it.Error
		}
		fmt.Fprintf(&b, "| %s | %s | %s |\n", it.ID, mark, strings.Join(it.Written, ", "))
	}
	for _, it := range items {
		if len(it.Warnings) > 0 {
			fmt.Fprintf(&b, "\n## %s: check these rules\n\nWhile exploring, these rules expected a request that never came. The path is probably wrong.\n\n- %s\n", it.ID, strings.Join(it.Warnings, "\n- "))
		}
		if it.Blocked != "" {
			fmt.Fprintf(&b, "\n## %s needs input\n\n%s\n\nAdd what is missing to the PRD or to the project notes (`ai.notes` in the config), then run again.\n", it.ID, it.Blocked)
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
