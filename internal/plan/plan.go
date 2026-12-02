// Package plan turns a PRD into checklist items with the help of an AI engine.
package plan

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"vetlore/internal/ai"
	"vetlore/internal/check"
)

//go:embed prompt.md
var promptTemplate string

//go:embed schema.json
var answerSchema []byte

type Options struct {
	PRDPath string
	OutDir  string // parent folder; each plan gets <time>-<prd name> inside
	Engine  ai.Engine
	Dirs    []string // code the AI may read (server, app)
	// Change is the code change under test (a diff), shown to the AI so it
	// can find what is new and what else the change touches.
	Change string
}

type Requirement struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Quote string `json:"prd_quote"`
}

type answerRule struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"` // request | log | screen
	Method  string `json:"method"`
	Path    string `json:"path"`
	Body    string `json:"body"`
	Text    string `json:"text"` // log text, or what must (not) be on screen
	Visible bool   `json:"visible"`
	Count   string `json:"count"`
	Origin  string `json:"origin"`
	Why     string `json:"why"`
}

type answerCheck struct {
	ID           string       `json:"id"`
	Scope        string       `json:"scope"` // new | affected
	Title        string       `json:"title"`
	Requirements []string     `json:"requirement_ids"`
	Given        string       `json:"given"`
	Do           string       `json:"do"`
	Expect       string       `json:"expect"`
	Basis        string       `json:"basis"`
	Rules        []answerRule `json:"rules"`
}

type Answer struct {
	Requirements []Requirement `json:"requirements"`
	Checks       []answerCheck `json:"checks"`
	Questions    []string      `json:"questions"`
}

var (
	requirementLine = regexp.MustCompile(`(?m)^\s*[-*]\s*R\d+\s*:`)
	codeFence       = regexp.MustCompile("(?ms)^```.*?^```")
)

// Validate checks the PRD against docs/PRD-FORMAT.md before any AI call.
func Validate(prd string) error {
	prd = codeFence.ReplaceAllString(prd, "") // examples inside ``` do not count
	var missing []string
	for _, h := range []string{"## Background", "## Requirements"} {
		if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(h) + `\s*$`).MatchString(prd) {
			missing = append(missing, h)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("PRD is missing %s (see docs/PRD-FORMAT.md)", strings.Join(missing, ", "))
	}
	if !requirementLine.MatchString(prd) {
		return fmt.Errorf("PRD has no requirement lines like '- R1: ...' (see docs/PRD-FORMAT.md)")
	}
	return nil
}

func Run(ctx context.Context, o Options) (string, *Answer, error) {
	b, err := os.ReadFile(o.PRDPath)
	if err != nil {
		return "", nil, err
	}
	prd := string(b)
	if err := Validate(prd); err != nil {
		return "", nil, err
	}
	name := strings.TrimSuffix(filepath.Base(o.PRDPath), filepath.Ext(o.PRDPath))
	out := filepath.Join(o.OutDir, time.Now().Format("20060102-150405")+"-"+name)
	if err := os.MkdirAll(filepath.Join(out, "checks"), 0o755); err != nil {
		return "", nil, err
	}
	os.WriteFile(filepath.Join(out, "prd.md"), b, 0o644)

	client := &ai.Client{Engine: o.Engine, RecordDir: filepath.Join(out, "ai-record")}
	change := ""
	if o.Change != "" {
		change = "## Code change\n\n```diff\n" + o.Change + "\n```\n"
		os.WriteFile(filepath.Join(out, "change.diff"), []byte(o.Change), 0o644)
	}
	prompt := strings.NewReplacer("{{PRD}}", prd, "{{CHANGE}}", change).Replace(promptTemplate)
	var ans Answer
	if err := client.Ask(ctx, ai.Call{Name: "checklist", Prompt: prompt, Schema: answerSchema, Dirs: o.Dirs}, &ans); err != nil {
		return out, nil, err
	}
	if err := write(out, &ans); err != nil {
		return out, nil, err
	}
	return out, &ans, nil
}

func write(out string, ans *Answer) error {
	var req strings.Builder
	req.WriteString("# Requirements\n\n")
	for _, r := range ans.Requirements {
		fmt.Fprintf(&req, "- **%s** %s\n  - PRD: %q\n", r.ID, r.Text, r.Quote)
	}
	if len(ans.Questions) > 0 {
		req.WriteString("\n# Questions for the reviewer\n\n")
		for _, q := range ans.Questions {
			fmt.Fprintf(&req, "- %s\n", q)
		}
	}
	if err := os.WriteFile(filepath.Join(out, "requirements.md"), []byte(req.String()), 0o644); err != nil {
		return err
	}
	for _, c := range ans.Checks {
		item := check.Check{ID: c.ID, Scope: c.Scope, Title: c.Title, Requirements: c.Requirements,
			Given: c.Given, Do: c.Do, Expect: c.Expect, Basis: c.Basis}
		for _, r := range c.Rules {
			rule := check.Rule{Name: r.Name, Count: r.Count, Origin: r.Origin, Why: r.Why}
			switch r.Kind {
			case "request":
				rule.Request = &check.RequestRule{Method: r.Method, Path: r.Path, Body: r.Body}
			case "log":
				rule.Log = r.Text
			case "screen":
				// Judged on the texts of the final screen; no flow needed.
				rule.Count = ""
				if r.Visible {
					rule.Visible = r.Text
				} else {
					rule.Hidden = r.Text
				}
			}
			item.Rules = append(item.Rules, rule)
		}
		y, err := yaml.Marshal(item)
		if err != nil {
			return err
		}
		header := "# Draft by AI. Review, edit or delete before running.\n# steps: added in a later step (state preparation and screen path).\n"
		if err := os.WriteFile(filepath.Join(out, "checks", c.ID+".yaml"), append([]byte(header), y...), 0o644); err != nil {
			return err
		}
	}
	raw, _ := json.MarshalIndent(ans, "", "  ")
	return os.WriteFile(filepath.Join(out, "answer.json"), raw, 0o644)
}

var nonWord = regexp.MustCompile(`[^\p{L}\p{N}]+`)

func slug(s string) string {
	return strings.Trim(nonWord.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

const maxDiff = 80 << 10

// Diff returns `git diff base...ref` of a local repository, read-only. A
// ref that is not a local branch is looked up as origin/<ref>. Very large
// diffs are cut, with the file list kept.
func Diff(repo, base, ref string) (string, error) {
	resolve := func(r string) string {
		if exec.Command("git", "-C", repo, "rev-parse", "--verify", "-q", r+"^{commit}").Run() == nil {
			return r
		}
		return "origin/" + r
	}
	rng := resolve(base) + "..." + resolve(ref)
	out, err := exec.Command("git", "-C", repo, "diff", rng).Output()
	if err != nil {
		return "", fmt.Errorf("git diff %s in %s: %w", rng, repo, err)
	}
	if len(out) <= maxDiff {
		return string(out), nil
	}
	stat, _ := exec.Command("git", "-C", repo, "diff", "--stat", rng).Output()
	return string(stat) + "\n(diff cut at 80 KB)\n" + string(out[:maxDiff]), nil
}
