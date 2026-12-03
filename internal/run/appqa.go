package run

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"vetlore/internal/ai"
	"vetlore/internal/config"
	"vetlore/internal/proxy"
)

//go:embed appqa_prompt.md
var appQAPrompt string

//go:embed appqa_fix.md
var appQAFix string

//go:embed appqa_schema.json
var appQASchema []byte

type AppQAOptions struct {
	Config     *config.Config
	AppRef     string
	ServerRef  string
	Engine     ai.Engine
	FixRounds  int
	KeepSource bool
}

type fileWhat struct {
	File string `json:"file"`
	What string `json:"what"`
}

// AppQA is the AI's answer, saved as qa.json next to qa.patch.
type AppQA struct {
	Changes   []fileWhat `json:"changes"`
	Notices   []fileWhat `json:"notices"`
	Blocked   []string   `json:"blocked"`
	Questions []string   `json:"questions"`
}

type AppQAResult struct {
	Dir    string // this attempt's folder (logs, AI record)
	Out    string // where qa.patch, qa.json and host/ are kept when it works
	OK     bool
	Rounds int
	Fail   string
	Answer *AppQA
}

// MakeAppQA asks the AI to put the QA changes into a copy of the app, then
// builds it, installs it, launches it and checks that the app's requests
// reach the proxy. Failures go back to the AI. On success the patch and the
// AI's answer are kept in <workspace>/app-qa/<platform>/.
func MakeAppQA(ctx context.Context, o AppQAOptions) (*AppQAResult, error) {
	cfg := o.Config
	platform := orDefault(cfg.Get("app.platform"), "android")
	key := func(k string) string { return "app." + platform + "." + k }
	appSrc, err := cfg.Require(key("path"))
	if err != nil {
		return nil, err
	}
	build, err := cfg.Require(key("build"))
	if err != nil {
		return nil, err
	}
	out := cfg.Resolve(filepath.Join("app-qa", platform))
	id := time.Now().Format("20060102-150405")
	dir := filepath.Join(out, "runs", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	res := &AppQAResult{Dir: dir, Out: out}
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

	appRepo := filepath.Join(srcDir, "app")
	commit, err := prepareSource(ctx, cfg.Resolve(appSrc), o.AppRef, appRepo, cfg.List(key("copy")))
	if err != nil {
		return res, err
	}
	fmt.Printf("✓ app copy: %s", commit)
	appDir := filepath.Join(appRepo, cfg.Get(key("dir")))
	artifact := filepath.Join(appDir, cfg.Get(key("artifact")))

	server, err := StartServer(ctx, cfg, o.ServerRef, filepath.Join(srcDir, "server"), dir)
	cleanups = append(cleanups, server.Close)
	if err != nil {
		return res, err
	}
	upstream, err := url.Parse(server.URL)
	if err != nil || upstream.Host == "" {
		return res, fmt.Errorf("config: the server address must be a URL like http://localhost:8080 (got %q)", server.URL)
	}
	appPort, fwdPort := cfg.Int("proxy.app_port", 18080), cfg.Int("proxy.fwd_port", 18888)
	px := &proxy.Proxy{AppAddr: "127.0.0.1:" + strconv.Itoa(appPort), FwdAddr: "127.0.0.1:" + strconv.Itoa(fwdPort),
		Upstream: upstream, Allow: cfg.List("allow.hosts"), LogPath: filepath.Join(dir, "requests.jsonl")}
	if err := px.Start(); err != nil {
		return res, fmt.Errorf("proxy: %w", err)
	}
	cleanups = append(cleanups, px.Close)
	dev, err := newPlatform(ctx, cfg, platform)
	if err != nil {
		return res, err
	}
	undo, err := dev.Connect(ctx, appPort)
	if err != nil {
		return res, err
	}
	cleanups = append(cleanups, undo)
	other := "The tool routes the rest of the device's traffic through its proxy itself. Nothing to do."
	restore, err := dev.BlockOthers(ctx, fwdPort)
	switch {
	case errors.Is(err, ErrNoDeviceBlock):
		other = fmt.Sprintf("This device shares the computer's network and the tool cannot route it. "+
			"Make every HTTP client the app creates (including image loaders and SDK clients you can configure) "+
			"use the HTTP and HTTPS proxy 127.0.0.1:%d. The proxy records and blocks hosts other than the server.", fwdPort)
	case err != nil:
		return res, err
	default:
		cleanups = append(cleanups, restore)
	}

	tag := orDefault(cfg.Get("app.log_tag"), "VETLORE")
	h := dev.Hints(tag)
	prompt := strings.NewReplacer(
		"{{PLATFORM}}", h.Name, "{{APP_DIR}}", appDir, "{{BUILD}}", build, "{{ARTIFACT}}", cfg.Get(key("artifact")),
		"{{APP_PORT}}", strconv.Itoa(appPort), "{{OTHER_TRAFFIC}}", other, "{{LOG_TAG}}", tag,
		"{{LOG_EXAMPLE}}", h.LogExample, "{{LOG_SOURCE}}", h.LogSource,
	).Replace(appQAPrompt)
	client := &ai.Client{Engine: o.Engine, RecordDir: filepath.Join(dir, "ai-record")}
	call := ai.Call{Name: "app-qa", Prompt: prompt, Schema: appQASchema, Dirs: []string{appDir}, Write: true}
	perms := cfg.List(key("permissions"))

	for round := 0; ; round++ {
		fmt.Printf("… %s is changing the app copy (round %d)\n", o.Engine, round+1)
		var ans AppQA
		if err := client.Ask(ctx, call, &ans); err != nil {
			return res, err
		}
		res.Answer, res.Rounds = &ans, round+1
		if len(ans.Blocked) > 0 {
			res.Fail = "The AI is blocked and needs input:\n- " + strings.Join(ans.Blocked, "\n- ")
			break
		}
		res.Fail = tryAppQA(ctx, cfg, dev, px, appRepo, appDir, artifact, build, tag, perms, dir, round)
		if res.Fail == "" {
			res.OK = true
			break
		}
		fmt.Printf("✗ %s\n", firstLine(res.Fail))
		if round >= o.FixRounds || ctx.Err() != nil {
			break
		}
		prev, _ := json.MarshalIndent(ans, "", "  ")
		call.Name = fmt.Sprintf("app-qa-fix-%d", round+1)
		call.Prompt = prompt + "\n\n" + strings.Replace(appQAFix, "{{FAILURE}}",
			"Your previous answer:\n```json\n"+string(prev)+"\n```\n\n"+res.Fail, 1)
	}

	raw, _ := json.MarshalIndent(res.Answer, "", "  ")
	os.WriteFile(filepath.Join(dir, "qa.json"), raw, 0o644)
	if !res.OK {
		return res, nil
	}
	// Keep the working result; earlier ones are replaced.
	for _, f := range []string{"qa.patch", "qa.json"} {
		if err := copyFile(filepath.Join(dir, f), filepath.Join(out, f)); err != nil {
			return res, err
		}
	}
	return res, nil
}

// tryAppQA builds and checks one answer. It returns "" when it works, or a
// description of the failure for the AI.
func tryAppQA(ctx context.Context, cfg *config.Config, dev Platform, px *proxy.Proxy,
	appRepo, appDir, artifact, build, tag string, perms []string, dir string, round int) string {
	rdir := filepath.Join(dir, fmt.Sprintf("round%d", round+1))
	os.MkdirAll(rdir, 0o755)

	// The patch: everything the AI changed or added in the copy.
	sh(ctx, appRepo, nil, "git add -A")
	patch, err := sh(ctx, appRepo, nil, "git diff --cached --binary")
	if err != nil {
		return "could not read the changes: " + err.Error()
	}
	os.WriteFile(filepath.Join(dir, "qa.patch"), []byte(patch), 0o644)
	if strings.TrimSpace(patch) == "" {
		return "the app copy has no changes"
	}
	if !strings.Contains(patch, tag) {
		return fmt.Sprintf("no notice log: the changes do not contain %q", tag)
	}

	fmt.Println("… building app")
	wsEnv := []string{"VETLORE_WORKSPACE=" + cfg.Dir}
	buildLog := filepath.Join(rdir, "app-build.log")
	if err := shToFile(ctx, appDir, wsEnv, build, buildLog); err != nil {
		b, _ := os.ReadFile(buildLog)
		return "The build failed. End of the build log:\n```\n" + tail(string(b), 60) + "\n```"
	}
	fmt.Println("✓ app built")
	if err := dev.Install(ctx, artifact); err != nil {
		return "install failed: " + err.Error()
	}
	dev.Stop(ctx)
	if err := dev.Reset(ctx); err != nil {
		return "reset failed: " + err.Error()
	}
	for _, p := range perms {
		dev.Grant(ctx, p)
	}
	from := time.Now()
	if err := dev.Launch(ctx); err != nil {
		return "launch failed: " + err.Error()
	}
	time.Sleep(10 * time.Second)

	var app []proxy.Entry
	var blocked []string
	for _, e := range px.Entries() {
		if e.Time.Before(from) {
			continue
		}
		switch {
		case e.Listener == "app":
			app = append(app, e)
		case e.Blocked:
			blocked = append(blocked, e.Host)
		}
	}
	writeJSONL(filepath.Join(rdir, "requests.jsonl"), app)
	if len(app) == 0 {
		msg := fmt.Sprintf("After launch, no request reached the server address http://localhost:%s.", strings.TrimPrefix(px.AppAddr, "127.0.0.1:"))
		if len(blocked) > 0 {
			msg += " Requests to these hosts went to the forward proxy and were blocked: " + strings.Join(unique(blocked), ", ")
		}
		return msg
	}
	fmt.Printf("✓ %d app requests reached the proxy\n", len(app))
	return ""
}

func unique(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
