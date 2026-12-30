package report

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sample() Report {
	return Report{
		Title: "Cart QA", Lang: "en", Date: "2026-01-02", App: "shop 1a2b3c", Base: "main 0f0f0f", Device: "Phone, Android 15",
		Summary: "One thing to fix.",
		Problems: []Problem{
			{ID: "P1", Title: "Small one", Risk: "low", RiskReason: "Cosmetic.", Origin: "existing", Symptom: "s", Steps: []string{"a"},
				Expected: "e", Actual: "a", Reproduced: "1 of 1", Cause: "c", Fix: "f", Requests: []string{"GET /api/items 200"}},
			{ID: "P2", Title: "Total <b>wrong</b>", Risk: "high", RiskReason: "Wrong price.", Origin: "change", Symptom: "s", Steps: []string{"open", "tap"},
				Expected: "e", Actual: "a", Reproduced: "3 of 3", Code: []string{"cart.go:10"}, Cause: "c", CauseConfirmed: true, Fix: "f",
				Screenshots: []Screenshot{{File: "shots/a.png", Caption: "The cart"}}},
		},
		Checks:     []Check{{ID: "C1", Item: "Total", Scope: "new", Did: "d", Expected: "e", Result: "r", Base: "no cart", Verdict: "FAIL", Problems: []string{"P2"}}},
		NotChecked: []NotChecked{{Item: "iOS", Why: "no device", How: "a device"}},
	}
}

func write(t *testing.T, r Report) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "cart")
	if err := os.MkdirAll(filepath.Join(dir, "shots"), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "shots", "a.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	f.Close()
	b, _ := json.Marshal(r)
	if err := os.WriteFile(filepath.Join(dir, "report.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWrite(t *testing.T) {
	dir := write(t, sample())
	if err := os.WriteFile(filepath.Join(dir, "..", "labels.json"), []byte(`{"to_fix":"Zu beheben"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := Write(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	html := string(b)
	for _, want := range []string{"Zu beheben", "Not checked", "data:image/png;base64,", "Total &lt;b&gt;wrong&lt;/b&gt;", `href="#problem-P2"`, "- `cart.go:10`"} {
		if !strings.Contains(html, want) {
			t.Errorf("the page does not contain %q", want)
		}
	}
	if strings.Contains(html, "ZgotmplZ") {
		t.Error("the template engine rejected a value")
	}
	if strings.Index(html, "problem-P2") > strings.Index(html, "problem-P1") {
		t.Error("the high risk problem must come first")
	}
}

func TestWriteRejects(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Report)
		want   string
	}{
		"empty field":        {func(r *Report) { r.Problems[0].Fix = " " }, "fix is empty"},
		"no steps":           {func(r *Report) { r.Problems[0].Steps = nil }, "steps is empty"},
		"no evidence":        {func(r *Report) { r.Problems[0].Requests = nil }, "no evidence"},
		"wrong risk":         {func(r *Report) { r.Problems[0].Risk = "huge" }, `risk is "huge"`},
		"id twice":           {func(r *Report) { r.Problems[0].ID = "P2" }, "id is used twice"},
		"missing image":      {func(r *Report) { r.Problems[1].Screenshots[0].File = "shots/b.png" }, "no such file"},
		"image outside":      {func(r *Report) { r.Problems[1].Screenshots[0].File = "../a.png" }, "inside the report folder"},
		"not an image":       {func(r *Report) { r.Problems[1].Screenshots[0].File = "report.json" }, "is not an image"},
		"fail, no problem":   {func(r *Report) { r.Checks[0].Problems = nil }, "FAIL without a problem"},
		"unknown problem id": {func(r *Report) { r.Checks[0].Problems = []string{"P9"} }, `no problem "P9"`},
		"no checks":          {func(r *Report) { r.Checks = nil }, "checks is empty"},
	} {
		t.Run(name, func(t *testing.T) {
			r := sample()
			c.change(&r)
			dir := write(t, r)
			_, err := Write(dir)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			if _, err := os.Stat(filepath.Join(dir, "report.html")); err == nil {
				t.Error("a page was written for a bad report")
			}
		})
	}
}

func TestWriteRejectsUnknownNames(t *testing.T) {
	dir := write(t, sample())
	labelFile := filepath.Join(dir, "..", "labels.json")
	os.WriteFile(labelFile, []byte(`{"tofix":"x"}`), 0o644)
	if _, err := Write(dir); err == nil || !strings.Contains(err.Error(), `unknown label "tofix"`) {
		t.Errorf("label: got %v", err)
	}
	os.Remove(labelFile)
	os.WriteFile(filepath.Join(dir, "report.json"), []byte(`{"titel":"x"}`), 0o644)
	if _, err := Write(dir); err == nil || !strings.Contains(err.Error(), `unknown field "titel"`) {
		t.Errorf("field: got %v", err)
	}
}
