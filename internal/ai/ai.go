// Package ai calls a local AI coding CLI (Claude Code or Codex) and keeps a
// complete record of every call: the prompt sent, the event stream, and the
// structured answer. The record is part of the tool's output, not a debug log.
package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

type Engine string

const (
	ClaudeCode Engine = "claude-code"
	Codex      Engine = "codex"
)

// Call is one request to the AI engine.
type Call struct {
	Name   string          // short label, used for the record folder
	Prompt string          // full instruction text
	Schema json.RawMessage // JSON Schema the answer must follow
	Dirs   []string        // directories the engine may read
	Write  bool            // the engine may also edit files in Dirs (never run commands)
}

// Record is what gets written next to every call.
type Record struct {
	Name     string          `json:"name"`
	Engine   Engine          `json:"engine"`
	Started  time.Time       `json:"started"`
	Duration string          `json:"duration"`
	Command  []string        `json:"command"`
	Answer   json.RawMessage `json:"answer,omitempty"`
	Error    string          `json:"error,omitempty"`
}

type Client struct {
	Engine    Engine
	RecordDir string // each call writes <RecordDir>/<n>-<name>/
	n         int
}

// Ask runs the call and decodes the structured answer into out.
func (c *Client) Ask(ctx context.Context, call Call, out any) error {
	c.n++
	dir := filepath.Join(c.RecordDir, fmt.Sprintf("%02d-%s", c.n, call.Name))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	os.WriteFile(filepath.Join(dir, "prompt.md"), []byte(call.Prompt), 0o644)
	os.WriteFile(filepath.Join(dir, "schema.json"), call.Schema, 0o644)

	rec := Record{Name: call.Name, Engine: c.Engine, Started: time.Now()}
	var answer json.RawMessage
	var err error
	switch c.Engine {
	case ClaudeCode:
		answer, rec.Command, err = askClaude(ctx, call, dir)
	case Codex:
		answer, rec.Command, err = askCodex(ctx, call, dir)
	default:
		err = fmt.Errorf("ai.engine %q is not supported (claude-code, codex)", c.Engine)
	}
	rec.Duration = time.Since(rec.Started).Round(time.Second).String()
	rec.Answer = answer
	if err != nil {
		rec.Error = err.Error()
	}
	b, _ := json.MarshalIndent(rec, "", "  ")
	os.WriteFile(filepath.Join(dir, "record.json"), b, 0o644)
	if err != nil {
		return err
	}
	return json.Unmarshal(answer, out)
}

// askClaude uses `claude -p` with no tools except file access to the given
// directories (read-only unless call.Write). It can never run commands.
// The event stream is kept as events.jsonl.
func askClaude(ctx context.Context, call Call, dir string) (json.RawMessage, []string, error) {
	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--no-session-persistence",
		"--json-schema", string(call.Schema)}
	if len(call.Dirs) > 0 && call.Write {
		args = append(args, "--tools", "Read,Grep,Glob,Edit,Write", "--permission-mode", "acceptEdits")
		for _, d := range call.Dirs {
			args = append(args, "--add-dir", d)
		}
	} else if len(call.Dirs) > 0 {
		args = append(args, "--tools", "Read,Grep,Glob", "--permission-mode", "dontAsk")
		for _, d := range call.Dirs {
			args = append(args, "--add-dir", d)
		}
	} else {
		args = append(args, "--tools", "")
	}
	events, err := runEngine(ctx, "claude", args, call.Prompt, filepath.Join(dir, "events.jsonl"), dirOrEmpty(call.Dirs))
	cmd := append([]string{"claude"}, args...)
	if err != nil {
		return nil, cmd, err
	}
	sc := bufio.NewScanner(bytes.NewReader(events))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var ev struct {
			Type       string          `json:"type"`
			IsError    bool            `json:"is_error"`
			Result     string          `json:"result"`
			Structured json.RawMessage `json:"structured_output"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil || ev.Type != "result" {
			continue
		}
		if ev.IsError || len(ev.Structured) == 0 {
			return nil, cmd, fmt.Errorf("claude returned no structured answer: %s", ev.Result)
		}
		return ev.Structured, cmd, nil
	}
	return nil, cmd, fmt.Errorf("claude: no result event in %s", filepath.Join(dir, "events.jsonl"))
}

// askCodex uses `codex exec` in a read-only sandbox, or workspace-write when
// the call may edit files.
func askCodex(ctx context.Context, call Call, dir string) (json.RawMessage, []string, error) {
	schemaPath := filepath.Join(dir, "schema.json")
	last := filepath.Join(dir, "answer.json")
	sandbox := "read-only"
	if call.Write {
		sandbox = "workspace-write"
	}
	args := []string{"exec", "--sandbox", sandbox, "--skip-git-repo-check", "--json",
		"--output-schema", schemaPath, "-o", last}
	for _, d := range call.Dirs {
		args = append(args, "--add-dir", d)
	}
	args = append(args, "-")
	_, err := runEngine(ctx, "codex", args, call.Prompt, filepath.Join(dir, "events.jsonl"), dirOrEmpty(call.Dirs))
	cmd := append([]string{"codex"}, args...)
	if err != nil {
		return nil, cmd, err
	}
	b, err := os.ReadFile(last)
	if err != nil {
		return nil, cmd, err
	}
	return json.RawMessage(bytes.TrimSpace(b)), cmd, nil
}

func runEngine(ctx context.Context, bin string, args []string, prompt, eventsPath, workdir string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = workdir
	cmd.Stdin = bytes.NewBufferString(prompt)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	os.WriteFile(eventsPath, out.Bytes(), 0o644)
	if errb.Len() > 0 {
		os.WriteFile(eventsPath+".stderr", errb.Bytes(), 0o644)
	}
	if err != nil {
		return out.Bytes(), fmt.Errorf("%s: %w: %s", bin, err, tailBytes(errb.Bytes(), 400))
	}
	return out.Bytes(), nil
}

func dirOrEmpty(dirs []string) string {
	if len(dirs) > 0 {
		return dirs[0]
	}
	return os.TempDir()
}

func tailBytes(b []byte, n int) string {
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return string(b)
}
