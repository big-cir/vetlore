// Package web serves a local page for the two human steps: reviewing a
// plan's checklist before it runs, and recording a decision on a run's
// result. It reads and writes plain files next to the plans and runs; there
// is no database.
package web

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"vetlore/internal/check"
)

//go:embed static
var static embed.FS

type Server struct {
	PlansDir string
	RunsDir  string
}

// ListenAndServe binds to 127.0.0.1 only.
func (s *Server) ListenAndServe(port int) error {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(static, "static")
	mux.Handle("GET /", http.FileServer(http.FS(sub)))
	mux.HandleFunc("GET /api/index", s.index)
	mux.HandleFunc("GET /api/plan/{name}", s.plan)
	mux.HandleFunc("POST /api/plan/{name}/review", s.review)
	mux.HandleFunc("GET /api/run/{name...}", s.run)
	mux.HandleFunc("POST /api/decision/{name...}", s.decide)
	mux.HandleFunc("GET /files/plans/{path...}", s.files(s.PlansDir))
	mux.HandleFunc("GET /files/runs/{path...}", s.files(s.RunsDir))
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	fmt.Printf("✓ open http://%s\n  plans: %s\n  runs:  %s\n", ln.Addr(), s.PlansDir, s.RunsDir)
	return http.Serve(ln, mux)
}

// inside returns base/rel if it stays inside base.
func inside(base, rel string) (string, error) {
	p := filepath.Join(base, filepath.FromSlash(rel))
	r, err := filepath.Rel(base, p)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", errors.New("path outside the folder")
	}
	return p, nil
}

func (s *Server) files(base string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := inside(base, r.PathValue("path"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.ServeFile(w, r, p)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) { http.Error(w, err.Error(), code) }

func readJSON(path string, v any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

func saveJSON(path string, v any) error {
	b, _ := json.MarshalIndent(v, "", "  ")
	return os.WriteFile(path, b, 0o644)
}

func dirs(base string) []string {
	ents, _ := os.ReadDir(base)
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out))) // newest first (names start with the time)
	return out
}

// ---- index

type planRow struct {
	Name     string `json:"name"`
	Checks   int    `json:"checks"`
	Reviewed int    `json:"reviewed"`
}

type runRow struct {
	Name     string   `json:"name"`
	Check    string   `json:"check"`
	Title    string   `json:"title"`
	Statuses []string `json:"statuses"`
	Decision string   `json:"decision"`
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	var plans []planRow
	for _, n := range dirs(s.PlansDir) {
		files, _ := filepath.Glob(filepath.Join(s.PlansDir, n, "checks", "*.yaml"))
		rev := map[string]Review{}
		readJSON(filepath.Join(s.PlansDir, n, "review.json"), &rev)
		plans = append(plans, planRow{Name: n, Checks: len(files), Reviewed: len(rev)})
	}
	var runs []runRow
	var names []string
	for _, n := range dirs(s.RunsDir) {
		if _, err := os.Stat(filepath.Join(s.RunsDir, n, "summary.json")); err == nil {
			names = append(names, n)
			continue
		}
		// A run of several checks keeps one folder per check.
		for _, sub := range dirs(filepath.Join(s.RunsDir, n)) {
			names = append(names, n+"/"+sub)
		}
	}
	for _, n := range names {
		var sum struct {
			Check, Title string
			Results      []struct{ Status string }
		}
		if !readJSON(filepath.Join(s.RunsDir, n, "summary.json"), &sum) {
			continue
		}
		row := runRow{Name: n, Check: sum.Check, Title: sum.Title}
		for _, res := range sum.Results {
			row.Statuses = append(row.Statuses, res.Status)
		}
		var d Decision
		if readJSON(filepath.Join(s.RunsDir, n, "decision.json"), &d) {
			row.Decision = d.Decision
		}
		runs = append(runs, row)
	}
	writeJSON(w, map[string]any{"plans": plans, "runs": runs})
}

// ---- plan review

// Review is a person's decision on one checklist item.
type Review struct {
	Decision string    `json:"decision"` // adopt | edit | drop
	Reason   string    `json:"reason"`
	Time     time.Time `json:"time"`
}

type planItem struct {
	ID      string       `json:"id"`
	File    string       `json:"file"`
	YAML    string       `json:"yaml"`
	Check   *check.Check `json:"check"`
	Dropped bool         `json:"dropped"`
	Review  *Review      `json:"review"`
}

func (s *Server) planDir(r *http.Request) (string, error) {
	return inside(s.PlansDir, r.PathValue("name"))
}

func (s *Server) plan(w http.ResponseWriter, r *http.Request) {
	dir, err := s.planDir(r)
	if err != nil {
		fail(w, 400, err)
		return
	}
	rev := map[string]*Review{}
	readJSON(filepath.Join(dir, "review.json"), &rev)
	var items []planItem
	for _, sub := range []string{"checks", "dropped"} {
		files, _ := filepath.Glob(filepath.Join(dir, sub, "*.yaml"))
		sort.Strings(files)
		for _, f := range files {
			b, _ := os.ReadFile(f)
			c, err := check.Load(f)
			if err != nil {
				c = &check.Check{ID: strings.TrimSuffix(filepath.Base(f), ".yaml"), Title: "(invalid: " + err.Error() + ")"}
			}
			items = append(items, planItem{ID: c.ID, File: sub + "/" + filepath.Base(f), YAML: string(b), Check: c,
				Dropped: sub == "dropped", Review: rev[c.ID]})
		}
	}
	req, _ := os.ReadFile(filepath.Join(dir, "requirements.md"))
	extra := map[string]string{}
	for _, f := range []string{"prep-report.md", "explore-report.md"} {
		if b, err := os.ReadFile(filepath.Join(dir, f)); err == nil {
			extra[f] = string(b)
		}
	}
	writeJSON(w, map[string]any{"name": r.PathValue("name"), "requirements": string(req), "items": items, "reports": extra})
}

func (s *Server) review(w http.ResponseWriter, r *http.Request) {
	dir, err := s.planDir(r)
	if err != nil {
		fail(w, 400, err)
		return
	}
	var in struct {
		ID, File, Decision, Reason, YAML string
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		fail(w, 400, err)
		return
	}
	cur, err := inside(dir, in.File)
	if err != nil || !(strings.HasPrefix(in.File, "checks/") || strings.HasPrefix(in.File, "dropped/")) {
		fail(w, 400, errors.New("bad file"))
		return
	}
	name := filepath.Base(cur)
	switch in.Decision {
	case "edit":
		tmp := cur + ".new"
		if err := os.WriteFile(tmp, []byte(in.YAML), 0o644); err != nil {
			fail(w, 500, err)
			return
		}
		if _, err := check.Load(tmp); err != nil {
			os.Remove(tmp)
			fail(w, 400, err)
			return
		}
		if err := os.Rename(tmp, cur); err != nil {
			fail(w, 500, err)
			return
		}
		cur, err = move(cur, filepath.Join(dir, "checks", name))
	case "adopt":
		cur, err = move(cur, filepath.Join(dir, "checks", name))
	case "drop":
		// Dropped items move out of checks/ so prep and explore skip them.
		cur, err = move(cur, filepath.Join(dir, "dropped", name))
	default:
		err = fmt.Errorf("decision must be adopt, edit or drop")
	}
	if err != nil {
		fail(w, 400, err)
		return
	}
	rev := map[string]*Review{}
	readJSON(filepath.Join(dir, "review.json"), &rev)
	rev[in.ID] = &Review{Decision: in.Decision, Reason: in.Reason, Time: time.Now()}
	if err := saveJSON(filepath.Join(dir, "review.json"), rev); err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, map[string]string{"file": filepath.Base(filepath.Dir(cur)) + "/" + name})
}

func move(from, to string) (string, error) {
	if from == to {
		return to, nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return from, err
	}
	return to, os.Rename(from, to)
}

// ---- run result

// Decision is a person's reading of a run's result.
type Decision struct {
	Decision string    `json:"decision"` // agree | app | server | check | tool
	Reason   string    `json:"reason"`
	Time     time.Time `json:"time"`
}

func (s *Server) runDir(r *http.Request) (string, error) {
	return inside(s.RunsDir, r.PathValue("name"))
}

func (s *Server) run(w http.ResponseWriter, r *http.Request) {
	dir, err := s.runDir(r)
	if err != nil {
		fail(w, 400, err)
		return
	}
	var sum, ex, d any
	if !readJSON(filepath.Join(dir, "summary.json"), &sum) {
		fail(w, 404, errors.New("no summary.json"))
		return
	}
	readJSON(filepath.Join(dir, "explanation.json"), &ex)
	readJSON(filepath.Join(dir, "decision.json"), &d)
	report, _ := os.ReadFile(filepath.Join(dir, "report.md"))
	repeats := map[string][]string{}
	for _, rep := range dirs(dir) {
		if !strings.HasPrefix(rep, "repeat-") {
			continue
		}
		ents, _ := os.ReadDir(filepath.Join(dir, rep))
		for _, e := range ents {
			repeats[rep] = append(repeats[rep], e.Name())
		}
	}
	writeJSON(w, map[string]any{"name": r.PathValue("name"), "summary": sum, "explanation": ex,
		"decision": d, "report": string(report), "repeats": repeats})
}

func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	dir, err := s.runDir(r)
	if err != nil {
		fail(w, 400, err)
		return
	}
	var d Decision
	if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
		fail(w, 400, err)
		return
	}
	switch d.Decision {
	case "agree", "app", "server", "check", "tool":
	default:
		fail(w, 400, errors.New("decision must be agree, app, server, check or tool"))
		return
	}
	d.Time = time.Now()
	if err := saveJSON(filepath.Join(dir, "decision.json"), d); err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, d)
}
