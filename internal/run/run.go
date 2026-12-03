// Package run executes checklist items against a real server and device.
package run

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"vetlore/internal/ai"
	"vetlore/internal/check"
	"vetlore/internal/config"
	"vetlore/internal/proxy"
)

type Options struct {
	ConfigPath string
	CheckPaths []string // checks to run with one build
	ServerRef  string
	AppRef     string
	Repeat     int
	Label      string
	KeepSource bool   // keep the server/app copies and build output after the run
	Explain    bool   // ask the AI why a failed repetition failed
	ServerMode string // overrides server.mode
	Engine     ai.Engine
}

type runner struct {
	cfg          *config.Config
	appRepo      string // app repository copy
	appDir       string // app folder inside the copy, with QA changes
	appID        string // package or bundle id
	appCommit    string
	serverCommit string
	serverDir    string // server code the AI may read; empty for a dev server without local code
	dev          Platform
	serverURL    string
	perms        []string
	maestro      string
	px           *proxy.Proxy
}

// Result of one repetition.
type Result struct {
	Repeat  int                `json:"repeat"`
	Status  string             `json:"status"` // pass | fail | error
	Error   string             `json:"error,omitempty"`
	Rules   []check.RuleResult `json:"rules,omitempty"`
	Vars    map[string]string  `json:"vars"`
	Window  [2]time.Time       `json:"window"`
	Blocked []string           `json:"blocked,omitempty"`
}

type Summary struct {
	Check     string    `json:"check"`
	Title     string    `json:"title"`
	ServerRef string    `json:"serverRef"`
	AppRef    string    `json:"appRef"`
	Server    string    `json:"serverCommit"`
	App       string    `json:"appCommit"`
	Started   time.Time `json:"started"`
	Results   []Result  `json:"results"`
}

// Run builds and starts everything once, then runs each check in turn.
// With one check its output is the run folder itself; with several, each
// check gets its own subfolder named by its id.
func Run(opts Options) ([]*Summary, error) {
	cfg, err := config.Load(opts.ConfigPath)
	if err != nil {
		return nil, err
	}
	if opts.ServerMode != "" {
		cfg.Set("server.mode", opts.ServerMode)
	}
	var checks []*check.Check
	for _, p := range opts.CheckPaths {
		c, err := check.Load(p)
		if err != nil {
			return nil, err
		}
		checks = append(checks, c)
	}
	if len(checks) == 0 {
		return nil, fmt.Errorf("no checks to run")
	}
	if opts.Repeat < 1 {
		opts.Repeat = 1
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	id := time.Now().Format("20060102-150405")
	if opts.Label != "" {
		id += "-" + opts.Label
	}
	runsDir := cfg.Resolve(orDefault(cfg.Get("runs.dir"), "../runs"))
	dir := filepath.Join(runsDir, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	fmt.Printf("▶ run %s (%d checks)\n  output: %s\n", id, len(checks), dir)

	var sums []*Summary
	for _, c := range checks {
		sums = append(sums, &Summary{Check: c.ID, Title: c.Title, ServerRef: opts.ServerRef, AppRef: opts.AppRef, Started: time.Now()})
	}
	checkDir := func(i int) string {
		if len(checks) == 1 {
			return dir
		}
		return filepath.Join(dir, checks[i].ID)
	}

	// Copies and build output are large (several GB for iOS). Remove them
	// last, after the server and device are released. The app diff, logs
	// and report stay.
	srcDir := filepath.Join(dir, "src")
	defer func() {
		if !opts.KeepSource {
			os.RemoveAll(srcDir)
		}
	}()
	var cleanups []func()
	defer func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}()

	r, err := setup(ctx, cfg, opts.AppRef, opts.ServerRef, id, dir, srcDir, &cleanups)
	if r != nil {
		for _, sum := range sums {
			sum.App, sum.Server = r.appCommit, r.serverCommit
		}
	}
	if err != nil {
		for i, sum := range sums {
			os.MkdirAll(checkDir(i), 0o755)
			writeJSON(filepath.Join(checkDir(i), "summary.json"), sum)
		}
		return sums, err
	}

	for ci, c := range checks {
		cdir, sum := checkDir(ci), sums[ci]
		os.MkdirAll(cdir, 0o755)
		for i := 1; i <= opts.Repeat; i++ {
			fmt.Printf("\n[%s] %s — %d/%d\n", c.ID, c.Title, i, opts.Repeat)
			res := r.once(ctx, c, filepath.Join(cdir, fmt.Sprintf("repeat-%d", i)), fmt.Sprintf("%s-%s-%d", id, c.ID, i))
			res.Repeat = i
			sum.Results = append(sum.Results, res)
			printResult(res)
			if ctx.Err() != nil {
				break
			}
		}
		var ex *Explanation
		failed := false
		for _, res := range sum.Results {
			failed = failed || res.Status != "pass"
		}
		if opts.Explain && failed && ctx.Err() == nil {
			fmt.Printf("\n… %s is looking at the failure\n", opts.Engine)
			var err error
			if ex, err = r.explain(ctx, opts.Engine, c, sum, cdir, r.serverDir); err != nil {
				fmt.Printf("  could not explain: %v\n", firstLine(err.Error()))
			} else if ex != nil {
				fmt.Printf("  [%s, %s confidence] %s\n", ex.Cause, ex.Confidence, ex.Summary)
			}
		}
		writeJSON(filepath.Join(cdir, "summary.json"), sum)
		writeReport(filepath.Join(cdir, "report.md"), c, sum, ex)
		fmt.Printf("\nreport: %s\n", filepath.Join(cdir, "report.md"))
		if ctx.Err() != nil {
			break
		}
	}
	return sums, nil
}

// setup prepares everything a check needs: the app copy with its QA changes,
// built and installed; the server copy with its database; the proxy; the
// device. Cleanups are appended in order; the caller runs them in reverse.
func setup(ctx context.Context, cfg *config.Config, appRef, serverRef, runID, dir, srcDir string, cleanups *[]func()) (*runner, error) {
	r := &runner{cfg: cfg}
	platform := orDefault(cfg.Get("app.platform"), "android")
	app, err := buildApp(ctx, cfg, appRef, dir, srcDir)
	if err != nil {
		return r, err
	}
	r.appID, r.appCommit, r.appRepo, r.appDir = app.ID, app.Commit, app.Repo, app.Dir
	artifact := app.Artifact

	// 3. server copy, database and server
	server, err := StartServer(ctx, cfg, serverRef, filepath.Join(srcDir, "server"), dir)
	*cleanups = append(*cleanups, server.Close)
	if err != nil {
		return r, err
	}
	r.serverCommit, r.serverDir = server.Commit, server.Dir

	// 4. proxy
	upstream, err := url.Parse(server.URL)
	if err != nil || upstream.Host == "" {
		return r, fmt.Errorf("config: the server address must be a URL like http://localhost:8080 (got %q)", server.URL)
	}
	appPort, fwdPort := cfg.Int("proxy.app_port", 18080), cfg.Int("proxy.fwd_port", 18888)
	r.serverURL = upstream.String()
	r.px = &proxy.Proxy{AppAddr: "127.0.0.1:" + strconv.Itoa(appPort), FwdAddr: "127.0.0.1:" + strconv.Itoa(fwdPort),
		Upstream: upstream, Allow: cfg.List("allow.hosts"), LogPath: filepath.Join(dir, "requests.jsonl")}
	if err := r.px.Start(); err != nil {
		return r, fmt.Errorf("proxy: %w", err)
	}
	*cleanups = append(*cleanups, r.px.Close)

	// 5. device
	if r.dev, err = newPlatform(ctx, cfg, platform); err != nil {
		return r, err
	}
	r.perms = cfg.List("app." + platform + ".permissions")
	r.maestro = orDefault(cfg.Get("tools.maestro"), "maestro")
	if strings.Contains(r.maestro, "/") {
		r.maestro = cfg.Resolve(r.maestro)
	}
	if err := r.dev.Install(ctx, artifact); err != nil {
		return r, fmt.Errorf("install: %w", err)
	}
	undo, err := r.dev.Connect(ctx, appPort)
	if err != nil {
		return r, err
	}
	*cleanups = append(*cleanups, undo)
	blocking := ""
	if cfg.Bool("device.block_others") {
		restore, err := r.dev.BlockOthers(ctx, fwdPort)
		switch {
		case errors.Is(err, ErrNoDeviceBlock):
			blocking = ", other hosts: app build must route through proxy.fwd_port"
		case err != nil:
			return r, err
		default:
			*cleanups = append(*cleanups, restore)
			blocking = ", other hosts blocked"
		}
	}
	fmt.Printf("✓ %s device %s ready (installed, connected%s)\n", platform, r.dev.MaestroDevice(), blocking)

	// 6. pre-check: does the app's traffic reach the proxy?
	if pc := cfg.Get("device.precheck"); pc != "" {
		if err := r.precheck(ctx, check.Expand(pc, map[string]string{"run": runID + "-pre"})); err != nil {
			return r, err
		}
		fmt.Println("✓ precheck: app traffic goes through the proxy")
	}

	return r, nil
}

func (r *runner) precheck(ctx context.Context, trigger string) error {
	d := r.dev
	d.Stop(ctx) // a still-running app may reuse an old connection
	before := countApp(r.px.Entries())
	if err := d.Launch(ctx); err != nil {
		return err
	}
	time.Sleep(3 * time.Second)
	if _, err := sh(ctx, r.cfg.Dir, nil, trigger); err != nil {
		return fmt.Errorf("precheck trigger: %w", err)
	}
	time.Sleep(5 * time.Second)
	if countApp(r.px.Entries()) == before {
		return fmt.Errorf("precheck failed: no app request reached the proxy. Check that the app's server address points to proxy.app_port")
	}
	return nil
}

func (r *runner) once(ctx context.Context, c *check.Check, dir, runID string) Result {
	os.MkdirAll(dir, 0o755)
	vars := map[string]string{"run": runID, "VETLORE_SERVER_URL": r.serverURL, "VETLORE_DEVICE": r.dev.MaestroDevice()}
	res := Result{Vars: vars}
	d := r.dev
	d.Stop(ctx)
	if err := d.Reset(ctx); err != nil {
		res.Status, res.Error = "error", err.Error()
		return res
	}
	for _, p := range r.perms {
		if err := d.Grant(ctx, p); err != nil {
			res.Status, res.Error = "error", err.Error()
			return res
		}
	}
	lc, err := d.StartLogs(ctx, orDefault(r.cfg.Get("app.log_tag"), "VETLORE"), filepath.Join(dir, "app.log"))
	if err != nil {
		res.Status, res.Error = "error", err.Error()
		return res
	}
	from := time.Now()
	watch, stepErr := r.runSteps(ctx, c, vars, dir)
	screen := map[int]bool{}
	var elements []string
	if stepErr == nil && needsElements(c) {
		raw := r.hierarchy(ctx)
		os.WriteFile(filepath.Join(dir, "screen-end.txt"), []byte(compactHierarchy(raw)), 0o644)
		elements = screenTexts(raw)
	}
	if stepErr == nil {
		for i, rule := range c.Rules {
			if rule.Screen != "" {
				err := r.runFlow(ctx, c, rule.Screen, nil, vars, filepath.Join(dir, fmt.Sprintf("rule%02d-maestro.log", i+1)))
				screen[i] = err == nil
			}
		}
	}
	to := time.Now()
	d.Screenshot(ctx, filepath.Join(dir, "screen-end.png"))
	logs := lc.Stop()
	res.Window = [2]time.Time{watch, to}

	var reqs []proxy.Entry
	for _, e := range r.px.Entries() {
		if !e.Time.Before(from) && !e.Time.After(to) {
			reqs = append(reqs, e)
			if e.Blocked {
				res.Blocked = append(res.Blocked, e.Host)
			}
		}
	}
	writeJSONL(filepath.Join(dir, "requests.jsonl"), reqs)
	if stepErr != nil {
		res.Status, res.Error = "error", stepErr.Error()
		return res
	}
	res.Rules = c.Judge(check.Observed{Requests: reqs, Logs: logs, Screen: screen, Elements: elements, From: watch, To: to}, vars)
	res.Status = "pass"
	for _, rr := range res.Rules {
		if !rr.Pass {
			res.Status = "fail"
		}
	}
	writeJSON(filepath.Join(dir, "result.json"), res)
	return res
}

func countApp(es []proxy.Entry) int {
	n := 0
	for _, e := range es {
		if e.Listener == "app" {
			n++
		}
	}
	return n
}

func waitHTTP(ctx context.Context, u string, timeout time.Duration) error {
	if u == "" {
		return fmt.Errorf("config: server.health is not set")
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := http.Get(u)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	return fmt.Errorf("no answer from %s within %s", u, timeout)
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func writeJSON(path string, v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	os.WriteFile(path, b, 0o644)
}

func writeJSONL(path string, es []proxy.Entry) {
	f, err := os.Create(path)
	if err != nil {
		return
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, e := range es {
		enc.Encode(e)
	}
}

func needsElements(c *check.Check) bool {
	for _, r := range c.Rules {
		if r.Visible != "" || r.Hidden != "" {
			return true
		}
	}
	return false
}

// hierarchy returns Maestro's compact view hierarchy (CSV) of the screen.
func (r *runner) hierarchy(ctx context.Context) string {
	cmd := exec.CommandContext(ctx, r.maestro, "--device", r.dev.MaestroDevice(), "hierarchy", "--compact")
	cmd.Env = append(os.Environ(), "MAESTRO_CLI_NO_ANALYTICS=1")
	out, _ := cmd.Output()
	return string(out)
}

// screenTexts lists the text-like attributes of every element.
func screenTexts(csvText string) []string {
	rd := csv.NewReader(strings.NewReader(csvText))
	rd.FieldsPerRecord = -1
	rows, _ := rd.ReadAll()
	var out []string
	for _, row := range rows {
		if len(row) < 3 {
			continue
		}
		for _, kv := range strings.Split(row[2], "; ") {
			k, v, _ := strings.Cut(kv, "=")
			if v = strings.TrimSpace(v); v != "" && (k == "text" || k == "accessibilityText" || k == "hintText" || k == "value") {
				out = append(out, v)
			}
		}
	}
	return out
}

// builtApp is a QA build of the app at one ref.
type builtApp struct {
	ID       string // package or bundle id
	Commit   string // "<hash> <subject>"
	Repo     string // the app repository copy
	Dir      string // the app folder inside the copy, with QA changes
	Artifact string // the build to install
}

// buildApp copies the app at ref into srcDir/app, applies the QA changes and
// builds it. The same commit with the same QA changes and build command gives
// the same app, so builds are kept in <runs.dir>/.build-cache and reused.
// Logs go to dir.
func buildApp(ctx context.Context, cfg *config.Config, ref, dir, srcDir string) (*builtApp, error) {
	platform := orDefault(cfg.Get("app.platform"), "android")
	key := func(k string) string { return "app." + platform + "." + k }
	app := &builtApp{ID: orDefault(cfg.Get(key("bundle_id")), cfg.Get(key("package")))}
	appSrc, err := cfg.Require(key("path"))
	if err != nil {
		return app, err
	}
	app.Repo = filepath.Join(srcDir, "app")
	if app.Commit, err = prepareSource(ctx, cfg.Resolve(appSrc), ref, app.Repo, cfg.List(key("copy"))); err != nil {
		return app, err
	}
	fmt.Printf("✓ app copy: %s", app.Commit)

	// Commands can refer to the workspace as $VETLORE_WORKSPACE.
	wsEnv := []string{"VETLORE_WORKSPACE=" + cfg.Dir}
	app.Dir = filepath.Join(app.Repo, cfg.Get(key("dir")))
	if p := cfg.Get(key("prepare")); p != "" {
		if _, err := sh(ctx, app.Dir, wsEnv, cfg.Resolve(p)); err != nil {
			return app, fmt.Errorf("app prepare: %w", err)
		}
	}
	if p := cfg.Get(key("qa_patch")); p != "" {
		if _, err := sh(ctx, app.Repo, nil, "git apply --whitespace=nowarn "+fmt.Sprintf("%q", cfg.Resolve(p))); err != nil {
			return app, fmt.Errorf("app qa_patch: %w", err)
		}
	}
	diff, _ := sh(ctx, app.Repo, nil, "git add -A && git diff --cached")
	os.WriteFile(filepath.Join(dir, "app-qa.diff"), []byte(diff), 0o644)
	fmt.Printf("✓ app QA changes: %d lines (app-qa.diff)\n", strings.Count(diff, "\n+")-strings.Count(diff, "\n+++"))
	build, err := cfg.Require(key("build"))
	if err != nil {
		return app, err
	}
	app.Artifact = filepath.Join(app.Dir, cfg.Get(key("artifact")))
	head, _ := sh(ctx, app.Repo, nil, "git rev-parse HEAD")
	sum := sha256.Sum256([]byte(head + "\x00" + diff + "\x00" + build))
	cached := filepath.Join(cfg.Resolve(orDefault(cfg.Get("runs.dir"), "../runs")), ".build-cache",
		platform+"-"+hex.EncodeToString(sum[:8]), filepath.Base(app.Artifact))
	if _, err := os.Stat(cached); err == nil {
		fmt.Println("✓ app build reused (same commit and QA changes)")
		app.Artifact = cached
		return app, nil
	}
	fmt.Println("… building app")
	logPath := filepath.Join(dir, "app-build.log")
	if err := shToFile(ctx, app.Dir, wsEnv, build, logPath); err != nil {
		return app, fmt.Errorf("app build: %w (see %s)", err, logPath)
	}
	os.MkdirAll(filepath.Dir(cached), 0o755)
	if _, err := sh(ctx, "", nil, fmt.Sprintf("rm -rf %q && cp -R %q %q", cached, app.Artifact, cached)); err == nil {
		app.Artifact = cached
	}
	fmt.Println("✓ app built")
	return app, nil
}
