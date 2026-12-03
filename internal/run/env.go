package run

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"vetlore/internal/config"
	"vetlore/internal/proxy"
)

// Problem is one thing that stops `vetlore start` before it begins.
type Problem struct {
	What   string // e.g. "device"
	Reason string // why it cannot go on
	Fix    string // what to do about it
}

// Item is one line of the preflight report.
type Item struct {
	What    string
	OK      bool
	Detail  string // shown after ✓
	Problem *Problem
}

// Preflight checks, in a few seconds, everything `vetlore start` needs
// before it starts anything slow, and reports every problem at once.
func Preflight(ctx context.Context, cfg *config.Config, appRef, serverRef string) []Item {
	var items []Item
	ok := func(what, detail string) { items = append(items, Item{What: what, OK: true, Detail: detail}) }
	bad := func(what, reason, fix string) {
		items = append(items, Item{What: what, Problem: &Problem{What: what, Reason: reason, Fix: fix}})
	}

	platform := orDefault(cfg.Get("app.platform"), "android")
	key := func(k string) string { return "app." + platform + "." + k }
	mode := orDefault(cfg.Get("server.mode"), "local")

	// settings
	var missing []string
	need := []string{key("path"), key("build"), key("artifact")}
	if platform == "ios" {
		need = append(need, key("bundle_id"))
	} else {
		need = append(need, key("package"))
	}
	switch mode {
	case "local":
		need = append(need, "server.path", "server.run", "server.url", "server.health")
	case "dev":
		need = append(need, "server.dev.url")
	default:
		bad("config", fmt.Sprintf("server.mode is %q.", mode), "set server.mode to local or dev.")
	}
	if platform != "android" && platform != "ios" {
		bad("config", fmt.Sprintf("app.platform is %q.", platform), "set app.platform to android or ios.")
	}
	for _, k := range need {
		if cfg.Get(k) == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		bad("config", "not set: "+strings.Join(missing, ", ")+".", "set them in "+cfg.File+" (see vetlore.properties.example).")
	} else {
		ok("config", cfg.File)
	}

	// tools
	tools := []string{"git"}
	if platform == "ios" {
		tools = append(tools, "xcrun")
	} else {
		tools = append(tools, "adb")
	}
	var noTool []string
	for _, t := range tools {
		if _, err := exec.LookPath(t); err != nil {
			noTool = append(noTool, t)
		}
	}
	if db := cfg.Get("server.db.start"); mode == "local" && db != "" && usesDocker(cfg, db) {
		if _, err := exec.LookPath("docker"); err != nil {
			noTool = append(noTool, "docker")
		} else if !dockerRunning(ctx) {
			bad("tools", "Docker is installed but not running (server.db.start needs it).", "start Docker Desktop.")
		}
	}
	if len(noTool) > 0 {
		bad("tools", "not found: "+strings.Join(noTool, ", ")+".", "install them and make sure they are on PATH.")
	} else {
		ok("tools", strings.Join(tools, ", "))
	}

	// code and branches
	checkRepo := func(what, pathKey, ref string) {
		p := cfg.Path(pathKey)
		if p == "" {
			return
		}
		if config.IsURL(p) {
			ok(what, p)
			return
		}
		if st, err := os.Stat(p); err != nil || !st.IsDir() {
			bad(what, pathKey+" is "+p+", which is not a folder.", "fix "+pathKey+" in "+cfg.File+".")
			return
		}
		if ref == "" {
			ok(what, p)
			return
		}
		if _, err := sh(ctx, p, nil, fmt.Sprintf("git rev-parse --verify --quiet %q || git rev-parse --verify --quiet %q", ref+"^{commit}", "origin/"+ref+"^{commit}")); err != nil {
			bad(what, "branch or commit "+ref+" is not in "+p+".", "check the name, or run `git fetch` in "+p+".")
			return
		}
		ok(what, p+" @ "+ref)
	}
	checkRepo("app code", key("path"), appRef)
	if mode == "local" {
		checkRepo("server code", "server.path", serverRef)
		if f := cfg.Get("server.env"); f != "" {
			if _, err := os.Stat(cfg.Path("server.env")); err != nil {
				bad("server code", "server.env is "+cfg.Path("server.env")+", which does not exist.", "create it or clear server.env.")
			}
		}
	} else if serverRef != "" {
		bad("server code", "--server-ref needs server.mode=local: the dev server runs what was deployed to it.", "drop --server-ref, or set server.mode=local.")
	}

	// QA build
	if p := cfg.Get(key("qa_patch")); p != "" {
		if _, err := os.Stat(cfg.Resolve(p)); err != nil {
			bad("QA build", "the QA patch "+cfg.Resolve(p)+" does not exist, so the app would not talk to the proxy.",
				"run `vetlore appqa` once (the AI prepares it, a few minutes).")
		} else {
			ok("QA build", "patch "+p)
		}
	} else if cfg.Get(key("prepare")) != "" {
		ok("QA build", "prepare script "+cfg.Get(key("prepare")))
	} else {
		bad("QA build", "no QA changes are set ("+key("qa_patch")+" or "+key("prepare")+"), so the app would not talk to the proxy.",
			"run `vetlore appqa` once and set "+key("qa_patch")+" = app-qa/"+platform+"/qa.patch.")
	}

	// device
	if platform == "ios" {
		if udid, err := findSimulator(ctx, cfg.Get("device.serial")); err != nil {
			bad("device", err.Error()+".", "boot a simulator (open -a Simulator) or set device.serial.")
		} else {
			ok("device", "iOS Simulator "+udid)
		}
	} else if detail, reason, fix := androidPreflight(ctx, cfg.Get("device.serial")); reason != "" {
		bad("device", reason, fix)
	} else {
		ok("device", detail)
	}

	// ports
	var busy []string
	ports := []string{"proxy.app_port:18080", "proxy.fwd_port:18888", "proxy.control_port:18889"}
	for _, kp := range ports {
		k, def, _ := strings.Cut(kp, ":")
		d, _ := strconv.Atoi(def)
		port := cfg.Int(k, d)
		if ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port)); err != nil {
			busy = append(busy, fmt.Sprintf("%d (%s)", port, k))
		} else {
			ln.Close()
		}
	}
	if mode == "local" {
		if u, err := url.Parse(cfg.Get("server.url")); err == nil && u.Host != "" {
			if c, err := net.DialTimeout("tcp", u.Host, time.Second); err == nil {
				c.Close()
				busy = append(busy, u.Host+" (server.url: a server is already running there)")
			}
		}
	}
	if len(busy) > 0 {
		bad("ports", "in use: "+strings.Join(busy, ", ")+".", "stop what uses them (`lsof -i :<port>`), or `vetlore stop` if it is an earlier vetlore start.")
	} else {
		ok("ports", "free")
	}
	return items
}

func dockerRunning(ctx context.Context) bool {
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := sh(c, "", nil, "docker info")
	return err == nil
}

func usesDocker(cfg *config.Config, cmd string) bool {
	if strings.Contains(cmd, "docker") {
		return true
	}
	f := strings.Fields(cmd)
	if len(f) == 0 {
		return false
	}
	b, err := os.ReadFile(filepath.Join(cfg.Dir, f[0]))
	return err == nil && strings.Contains(string(b), "docker")
}

// androidPreflight finds the device and says why it cannot be used.
func androidPreflight(ctx context.Context, serial string) (detail, reason, fix string) {
	out, err := sh(ctx, "", nil, "adb devices")
	if err != nil {
		return "", "adb does not answer: " + firstLine(err.Error()), "run `adb kill-server && adb start-server`."
	}
	states := map[string]string{}
	var ready []string
	for _, l := range strings.Split(out, "\n")[1:] {
		f := strings.Fields(l)
		if len(f) == 2 {
			states[f[0]] = f[1]
			if f[1] == "device" {
				ready = append(ready, f[0])
			}
		}
	}
	if serial == "" {
		switch {
		case len(ready) == 1:
			serial = ready[0]
		case len(ready) > 1:
			return "", fmt.Sprintf("several devices are connected (%s).", strings.Join(ready, ", ")), "set device.serial to one of them."
		case len(states) > 0:
			for s, st := range states {
				serial = s
				_ = st
			}
		default:
			return "", "adb sees no device.", "connect the phone by USB, turn on USB debugging, and allow this computer on the phone."
		}
	}
	switch st := states[serial]; st {
	case "device":
	case "unauthorized":
		return "", "device " + serial + " has not allowed USB debugging from this computer.", "unlock the phone and tap Allow on the USB debugging prompt (reconnect the cable if it is not shown)."
	case "":
		return "", "device " + serial + " (device.serial) is not connected.", "connect it, or fix device.serial."
	default:
		return "", "device " + serial + " is " + st + ".", "reconnect the cable; if it stays " + st + ", run `adb kill-server`."
	}
	d := &android{serial: serial}
	if w, _ := d.adb(ctx, "shell dumpsys window"); strings.Contains(w, "isKeyguardShowing=true") || strings.Contains(w, "mDreamingLockscreen=true") {
		return "", "device " + serial + " is locked.", "unlock it and keep it unlocked (Developer options > Stay awake keeps the screen on while charging)."
	}
	return "Android " + serial, "", ""
}

// EnvState is what `vetlore start` brought up. It is kept in
// <runs.dir>/current.json while the environment runs.
type EnvState struct {
	Dir          string    `json:"dir"`
	PID          int       `json:"pid"`
	Started      time.Time `json:"started"`
	Platform     string    `json:"platform"`
	Device       string    `json:"device"`
	AppID        string    `json:"appId"`
	AppRef       string    `json:"appRef"`
	AppCommit    string    `json:"appCommit"`
	ServerURL    string    `json:"serverUrl"`
	ServerRef    string    `json:"serverRef"`
	ServerCommit string    `json:"serverCommit"`
	ServerDir    string    `json:"serverDir,omitempty"`
	AppRepo      string    `json:"appRepo,omitempty"`
	Control      string    `json:"control"`
	Requests     string    `json:"requests"`
}

func statePath(cfg *config.Config) string {
	return filepath.Join(cfg.Resolve(orDefault(cfg.Get("runs.dir"), "../runs")), "current.json")
}

// ReadState returns the state of the running environment, if any.
func ReadState(cfg *config.Config) (*EnvState, error) {
	b, err := os.ReadFile(statePath(cfg))
	if err != nil {
		return nil, err
	}
	var s EnvState
	return &s, json.Unmarshal(b, &s)
}

// ClearState forgets the running environment's state.
func ClearState(cfg *config.Config) { os.Remove(statePath(cfg)) }

func (s *EnvState) save(cfg *config.Config) error {
	b, _ := json.MarshalIndent(s, "", "  ")
	return os.WriteFile(statePath(cfg), b, 0o644)
}

// Env is a running environment: app installed, server, proxy, device.
type Env struct {
	State    EnvState
	Proxy    *proxy.Proxy
	cfg      *config.Config
	cleanups []func()
	srcDir   string
	keep     bool
}

// StartEnv builds and starts everything for hands-on QA, like the first
// part of a run, and leaves it running until Close.
func StartEnv(ctx context.Context, cfg *config.Config, appRef, serverRef, controlAddr string, keepSource bool) (*Env, error) {
	id := time.Now().Format("20060102-150405") + "-env"
	dir := filepath.Join(cfg.Resolve(orDefault(cfg.Get("runs.dir"), "../runs")), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	e := &Env{cfg: cfg, srcDir: filepath.Join(dir, "src"), keep: keepSource}
	fmt.Printf("  output: %s\n", dir)
	r, err := setup(ctx, cfg, appRef, serverRef, id, dir, e.srcDir, &e.cleanups)
	if err != nil {
		e.Close()
		return nil, withLogTail(err, dir)
	}
	e.Proxy = r.px
	e.State = EnvState{
		Dir: dir, PID: os.Getpid(), Started: time.Now(),
		Platform: orDefault(cfg.Get("app.platform"), "android"), Device: r.dev.MaestroDevice(),
		AppID: r.appID, AppRef: orDefault(appRef, "(current branch)"), AppCommit: strings.TrimSpace(r.appCommit),
		ServerURL: r.serverURL, ServerRef: orDefault(serverRef, "(current branch)"), ServerCommit: strings.TrimSpace(r.serverCommit),
		ServerDir: r.serverDir, AppRepo: r.appRepo, Control: controlAddr, Requests: r.px.LogPath,
	}

	// Without a configured precheck, at least see whether the app talks to
	// the proxy after launch. Many apps only call the server after login,
	// so silence is a warning, not a failure.
	if cfg.Get("device.precheck") == "" {
		for _, p := range r.perms {
			r.dev.Grant(ctx, p)
		}
		before := countApp(r.px.Entries())
		r.dev.Launch(ctx)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) && countApp(r.px.Entries()) == before {
			sleep(ctx, 300*time.Millisecond)
		}
		if countApp(r.px.Entries()) == before {
			fmt.Println("! the app sent no request to the proxy within 10s after launch.\n  If it only calls the server after login, this is fine. Otherwise the QA build may not point to proxy.app_port.")
		} else {
			fmt.Println("✓ app launched; its requests reach the proxy")
		}
	}
	if err := e.State.save(cfg); err != nil {
		e.Close()
		return nil, err
	}
	return e, nil
}

// Close stops everything StartEnv started, in reverse order.
func (e *Env) Close() {
	for i := len(e.cleanups) - 1; i >= 0; i-- {
		e.cleanups[i]()
	}
	e.cleanups = nil
	if cur, err := ReadState(e.cfg); err == nil && cur.PID == os.Getpid() {
		os.Remove(statePath(e.cfg))
	}
	if !e.keep {
		os.RemoveAll(e.srcDir)
	}
}

// withLogTail adds the end of the build or server log to errors about them.
func withLogTail(err error, dir string) error {
	msg := err.Error()
	for _, f := range []struct{ when, file string }{{"app build", "app-build.log"}, {"server did not start", "server.log"}} {
		if !strings.Contains(msg, f.when) {
			continue
		}
		if b, rerr := os.ReadFile(filepath.Join(dir, f.file)); rerr == nil && len(b) > 0 {
			return fmt.Errorf("%w\nlast lines of %s:\n%s", err, f.file, indent(tail(string(b), 15), "  | "))
		}
	}
	return err
}

func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := range lines {
		lines[i] = prefix + lines[i]
	}
	return strings.Join(lines, "\n")
}

// InstallApp builds the app at ref (or reuses the cached build) and installs
// it on the device of the running environment, replacing the app there. The
// app's data is kept.
func InstallApp(ctx context.Context, cfg *config.Config, ref string) (string, error) {
	st, err := ReadState(cfg)
	if err != nil {
		return "", fmt.Errorf("no environment is running (start one with `vetlore start`)")
	}
	dir := filepath.Join(st.Dir, "app-"+time.Now().Format("150405"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	src := filepath.Join(dir, "src")
	defer os.RemoveAll(src)
	app, err := buildApp(ctx, cfg, ref, dir, src)
	if err != nil {
		return "", withLogTail(err, dir)
	}
	dev, err := newPlatform(ctx, cfg, st.Platform)
	if err != nil {
		return "", err
	}
	dev.Stop(ctx)
	if err := dev.Install(ctx, app.Artifact); err != nil {
		return "", fmt.Errorf("install: %w", err)
	}
	for _, p := range cfg.List("app." + st.Platform + ".permissions") {
		dev.Grant(ctx, p)
	}
	if err := dev.Launch(ctx); err != nil {
		return "", err
	}
	st.AppRef, st.AppCommit = orDefault(ref, "(current branch)"), strings.TrimSpace(app.Commit)
	return st.AppCommit, st.save(cfg)
}
