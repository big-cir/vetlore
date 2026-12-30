// Package report turns the findings of one QA session (report.json, written
// by the AI) into one HTML file that can be read and passed on by itself.
package report

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed report.html
var page string

// Report is the content of report.json.
type Report struct {
	Title      string       `json:"title"`
	Lang       string       `json:"lang"` // language of the text, e.g. "en"
	Date       string       `json:"date"`
	App        string       `json:"app"`    // name and commit
	Base       string       `json:"base"`   // what it was compared with
	Device     string       `json:"device"` // model and OS version
	Summary    string       `json:"summary"`
	Problems   []Problem    `json:"problems"`
	Checks     []Check      `json:"checks"`
	NotChecked []NotChecked `json:"not_checked"`
}

// Problem is one thing to fix.
type Problem struct {
	ID             string       `json:"id"`
	Title          string       `json:"title"`
	Risk           string       `json:"risk"`        // high, medium, low
	RiskReason     string       `json:"risk_reason"` // harm, likelihood, recovery
	Origin         string       `json:"origin"`      // change, existing, unknown
	Symptom        string       `json:"symptom"`
	Steps          []string     `json:"steps"`
	Expected       string       `json:"expected"`
	Actual         string       `json:"actual"`
	Reproduced     string       `json:"reproduced"` // e.g. "3 of 3"
	Code           []string     `json:"code"`       // where to look
	Cause          string       `json:"cause"`
	CauseConfirmed bool         `json:"cause_confirmed"`
	Fix            string       `json:"fix"`
	Requests       []string     `json:"requests"`
	Screenshots    []Screenshot `json:"screenshots"`
}

// Screenshot is an image file next to report.json.
type Screenshot struct {
	File    string `json:"file"`
	Caption string `json:"caption"`
}

// Check is one item that was checked.
type Check struct {
	ID       string   `json:"id"`
	Item     string   `json:"item"`
	Scope    string   `json:"scope"` // new, affected
	Did      string   `json:"did"`
	Expected string   `json:"expected"`
	Result   string   `json:"result"`
	Base     string   `json:"base"`     // result on the base build, or why it was not compared
	Verdict  string   `json:"verdict"`  // PASS, FAIL
	Problems []string `json:"problems"` // problem ids
}

// NotChecked is something the session could not check.
type NotChecked struct {
	Item string `json:"item"`
	Why  string `json:"why"`
	How  string `json:"how"` // what would make it checkable
}

var risks = []string{"high", "medium", "low"}

// labels are the fixed words on the page. labels.json in the reports folder
// replaces any of them, for reports in another language.
var labels = map[string]string{
	"to_fix": "To fix", "checks": "Checks", "not_checked": "Not checked",
	"app": "App", "base": "Compared with", "device": "Device",
	"high": "High risk", "medium": "Medium risk", "low": "Low risk",
	"change": "New in this change", "existing": "Was there before", "unknown": "Origin unknown",
	"steps": "How to reproduce", "expected": "Expected", "actual": "Actual",
	"reproduced": "Reproduced", "code": "Where", "cause": "Cause",
	"confirmed": "confirmed", "likely": "likely, not confirmed", "fix": "How to fix",
	"requests": "Requests", "screenshots": "Screenshots",
	"new": "New", "affected": "Affected", "item": "Item", "scope": "Scope",
	"did": "What was done", "result": "Result", "verdict": "Verdict",
	"PASS": "PASS", "FAIL": "FAIL", "why": "Why", "how": "What would make it checkable",
	"copy": "Copy as issue", "copied": "Copied", "no_problems": "Nothing to fix was found.",
}

// Write reads dir/report.json and writes dir/report.html. Every problem
// with the content is returned at once.
func Write(dir string) (string, error) {
	r := &Report{}
	if err := readJSON(filepath.Join(dir, "report.json"), r); err != nil {
		return "", err
	}
	words := map[string]string{}
	for k, v := range labels {
		words[k] = v
	}
	custom := map[string]string{}
	labelFile := filepath.Join(filepath.Dir(filepath.Clean(dir)), "labels.json")
	if err := readJSON(labelFile, &custom); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	for k, v := range custom {
		if _, ok := labels[k]; !ok {
			return "", fmt.Errorf("%s: unknown label %q", labelFile, k)
		}
		words[k] = v
	}
	images, errs := r.validate(dir)
	if len(errs) > 0 {
		return "", errors.Join(errs...)
	}
	slices.SortStableFunc(r.Problems, func(a, b Problem) int {
		return slices.Index(risks, a.Risk) - slices.Index(risks, b.Risk)
	})
	t, err := template.New("report").Funcs(template.FuncMap{
		"t":     func(k string) string { return words[k] },
		"image": func(f string) template.URL { return images[f] },
		"issue": func(p Problem) string { return issue(r, p, words) },
		"count": func(v string) int {
			n := 0
			for _, c := range r.Checks {
				if c.Verdict == v {
					n++
				}
			}
			return n
		},
	}).Parse(page)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, r); err != nil {
		return "", err
	}
	out := filepath.Join(dir, "report.html")
	return out, os.WriteFile(out, b.Bytes(), 0o644)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("%s: extra content after the JSON value", path)
	}
	return nil
}

func (r *Report) validate(dir string) (map[string]template.URL, []error) {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	need := func(where string, fields ...string) {
		for i := 0; i < len(fields); i += 2 {
			if strings.TrimSpace(fields[i+1]) == "" {
				bad("%s: %s is empty", where, fields[i])
			}
		}
	}
	oneOf := func(where, name, v string, allowed ...string) {
		if !slices.Contains(allowed, v) {
			bad("%s: %s is %q, want one of %s", where, name, v, strings.Join(allowed, ", "))
		}
	}
	need("report", "title", r.Title, "lang", r.Lang, "date", r.Date, "app", r.App, "base", r.Base, "device", r.Device, "summary", r.Summary)
	if len(r.Checks) == 0 {
		bad("report: checks is empty")
	}
	images := map[string]template.URL{}
	ids := map[string]bool{}
	for i, p := range r.Problems {
		where := fmt.Sprintf("problem %d (%s)", i+1, p.ID)
		need(where, "id", p.ID, "title", p.Title, "risk_reason", p.RiskReason, "symptom", p.Symptom,
			"expected", p.Expected, "actual", p.Actual, "reproduced", p.Reproduced, "cause", p.Cause, "fix", p.Fix)
		oneOf(where, "risk", p.Risk, risks...)
		oneOf(where, "origin", p.Origin, "change", "existing", "unknown")
		if ids[p.ID] {
			bad("%s: id is used twice", where)
		}
		ids[p.ID] = true
		if len(p.Steps) == 0 {
			bad("%s: steps is empty", where)
		}
		if len(p.Requests)+len(p.Screenshots) == 0 {
			bad("%s: no evidence, add requests or screenshots", where)
		}
		for _, s := range p.Screenshots {
			u, err := dataURL(dir, s.File)
			if err != nil {
				bad("%s: screenshot %v", where, err)
			}
			need(where+" screenshot "+s.File, "caption", s.Caption)
			images[s.File] = u
		}
	}
	for i, c := range r.Checks {
		where := fmt.Sprintf("check %d (%s)", i+1, c.ID)
		need(where, "id", c.ID, "item", c.Item, "did", c.Did, "expected", c.Expected, "result", c.Result, "base", c.Base)
		oneOf(where, "scope", c.Scope, "new", "affected")
		oneOf(where, "verdict", c.Verdict, "PASS", "FAIL")
		if c.Verdict == "FAIL" && len(c.Problems) == 0 {
			bad("%s: FAIL without a problem id", where)
		}
		for _, id := range c.Problems {
			if !ids[id] {
				bad("%s: there is no problem %q", where, id)
			}
		}
	}
	for i, n := range r.NotChecked {
		need(fmt.Sprintf("not_checked %d", i+1), "item", n.Item, "why", n.Why, "how", n.How)
	}
	return images, errs
}

// dataURL reads an image inside dir so the page needs no other file.
func dataURL(dir, file string) (template.URL, error) {
	if !filepath.IsLocal(file) {
		return "", fmt.Errorf("%q must be a path inside the report folder", file)
	}
	b, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return "", err
	}
	kind := http.DetectContentType(b)
	if !strings.HasPrefix(kind, "image/") {
		return "", fmt.Errorf("%q is not an image", file)
	}
	return template.URL("data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(b)), nil
}

// issue is the Markdown the copy button puts on the clipboard.
func issue(r *Report, p Problem, w map[string]string) string {
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	certainty := w["likely"]
	if p.CauseConfirmed {
		certainty = w["confirmed"]
	}
	line("## %s\n\n%s\n", p.Title, p.Symptom)
	line("- %s: %s", w[p.Risk], p.RiskReason)
	line("- %s", w[p.Origin])
	line("- %s: %s", w["reproduced"], p.Reproduced)
	line("- %s: %s", w["app"], r.App)
	line("- %s: %s", w["device"], r.Device)
	line("\n### %s\n", w["steps"])
	for i, s := range p.Steps {
		line("%d. %s", i+1, s)
	}
	line("\n- %s: %s\n- %s: %s", w["expected"], p.Expected, w["actual"], p.Actual)
	line("\n### %s (%s)\n\n%s", w["cause"], certainty, p.Cause)
	for _, c := range p.Code {
		line("- `%s`", c)
	}
	line("\n### %s\n\n%s", w["fix"], p.Fix)
	if len(p.Requests) > 0 {
		line("\n### %s\n\n```\n%s\n```", w["requests"], strings.Join(p.Requests, "\n"))
	}
	return b.String()
}
