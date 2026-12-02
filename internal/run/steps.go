package run

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"vetlore/internal/check"
)

// stepError marks a failure of the tool or the preparation, not of the app.
type stepError struct {
	step int
	name string
	err  error
}

func (e *stepError) Error() string { return fmt.Sprintf("step %d (%s): %v", e.step, e.name, e.err) }

// runSteps executes the check's steps and returns the start of the judged window.
func (r *runner) runSteps(ctx context.Context, c *check.Check, vars map[string]string, dir string) (time.Time, error) {
	watch := time.Now()
	for i, s := range c.Steps {
		name := s.Name
		var err error
		switch {
		case s.Shell != "":
			if name == "" {
				name = "shell"
			}
			err = Shell(ctx, c.Dir, s.Shell, vars, filepath.Join(dir, fmt.Sprintf("step%02d-shell.log", i+1)))
		case s.UI != "":
			if name == "" {
				name = s.UI
			}
			err = r.runFlow(ctx, c, s.UI, s.EnvPairs(), vars, filepath.Join(dir, fmt.Sprintf("step%02d-maestro.log", i+1)))
		case s.Wait != "":
			name = "wait " + s.Wait
			var d time.Duration
			if d, err = check.ParseWait(s.Wait); err == nil {
				select {
				case <-time.After(d):
				case <-ctx.Done():
					err = ctx.Err()
				}
			}
		case s.Watch:
			name = "watch"
			watch = time.Now()
		case s.Todo != "":
			name = "todo"
			err = fmt.Errorf("step not written yet: %s", s.Todo)
		default:
			err = fmt.Errorf("empty step")
		}
		mark := "ok"
		if err != nil {
			mark = "FAILED"
		}
		fmt.Printf("    %2d. %-40s %s\n", i+1, name, mark)
		if err != nil {
			return watch, &stepError{i + 1, name, err}
		}
	}
	return watch, nil
}

// Shell runs a command in dir (the check's directory). Variables go in as
// environment variables; KEY=VALUE lines written to $VETLORE_OUT come back
// as new variables.
func Shell(ctx context.Context, dir, command string, vars map[string]string, logPath string) error {
	out, err := os.CreateTemp("", "vetlore-out-*")
	if err != nil {
		return err
	}
	out.Close()
	defer os.Remove(out.Name())
	env := []string{"VETLORE_OUT=" + out.Name()}
	for k, v := range vars {
		env = append(env, k+"="+v)
	}
	err = shToFile(ctx, dir, env, check.Expand(command, vars), logPath)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(out.Name())
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && k != "" {
			vars[k] = v
		}
	}
	return nil
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// runFlow runs a Maestro flow. Every variable is passed in, so a flow can
// use ${name}; the step's env adds more. When Maestro's own on-device
// driver dies (not the app), the flow is retried.
func (r *runner) runFlow(ctx context.Context, c *check.Check, flow string, env [][2]string, vars map[string]string, logPath string) error {
	args := []string{"--device", r.dev.MaestroDevice(), "test"}
	for k, v := range vars {
		if envName.MatchString(k) {
			args = append(args, "-e", k+"="+v)
		}
	}
	for _, kv := range env {
		args = append(args, "-e", kv[0]+"="+check.Expand(kv[1], vars))
	}
	args = append(args, filepath.Join(c.Dir, flow))
	var last error
	for attempt := 1; attempt <= 3; attempt++ {
		cmd := exec.CommandContext(ctx, r.maestro, args...)
		cmd.Env = append(os.Environ(), "MAESTRO_CLI_NO_ANALYTICS=1", "MAESTRO_CLI_ANALYSIS_NOTIFICATION_DISABLED=true")
		out, err := cmd.CombinedOutput()
		os.WriteFile(fmt.Sprintf("%s.%d", logPath, attempt), out, 0o644)
		if err == nil {
			return nil
		}
		last = fmt.Errorf("maestro: %w\n%s", err, tail(string(out), 8))
		if !bytes.Contains(out, []byte("DeviceServerDied")) && !bytes.Contains(out, []byte("UNAVAILABLE")) {
			return last
		}
		time.Sleep(2 * time.Second)
	}
	return last
}
