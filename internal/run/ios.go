package run

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"vetlore/internal/check"
)

// ErrNoDeviceBlock means the platform cannot route the whole device through
// the forward proxy. The app's own traffic must then be routed by the QA
// build (and the precheck confirms it).
var ErrNoDeviceBlock = errors.New("this platform cannot block other hosts at device level")

// iosSim drives one iOS Simulator through xcrun simctl. The simulator shares
// the host's network, so localhost on the simulator is this host.
type iosSim struct {
	udid     string
	bundle   string
	artifact string // last installed .app, reinstalled by Reset
}

func newIOSSim(ctx context.Context, device, bundle string) (*iosSim, error) {
	if bundle == "" {
		return nil, fmt.Errorf("config: app.ios.bundle_id is not set")
	}
	udid, err := findSimulator(ctx, device)
	if err != nil {
		return nil, err
	}
	// "Unable to boot device in current state: Booted" is fine.
	sh(ctx, "", nil, "xcrun simctl boot "+udid+" 2>/dev/null || true")
	if _, err := sh(ctx, "", nil, "xcrun simctl bootstatus "+udid+" -b"); err != nil {
		return nil, err
	}
	return &iosSim{udid: udid, bundle: bundle}, nil
}

// findSimulator returns the UDID for a name or UDID; empty means the booted one.
func findSimulator(ctx context.Context, want string) (string, error) {
	out, err := sh(ctx, "", nil, "xcrun simctl list devices available -j")
	if err != nil {
		return "", err
	}
	var list struct {
		Devices map[string][]struct {
			UDID  string `json:"udid"`
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"devices"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return "", err
	}
	for _, ds := range list.Devices {
		for _, d := range ds {
			if (want == "" && d.State == "Booted") || (want != "" && (d.UDID == want || d.Name == want)) {
				return d.UDID, nil
			}
		}
	}
	if want == "" {
		return "", fmt.Errorf("no booted simulator; set device.serial to a simulator name or UDID")
	}
	return "", fmt.Errorf("simulator %q not found", want)
}

func (s *iosSim) simctl(ctx context.Context, args string) (string, error) {
	return sh(ctx, "", nil, "xcrun simctl "+args)
}

func (s *iosSim) MaestroDevice() string { return s.udid }

func (s *iosSim) Install(ctx context.Context, app string) error {
	s.artifact = app
	_, err := s.simctl(ctx, fmt.Sprintf("install %s %q", s.udid, app))
	return err
}

// Connect is a no-op: the simulator already reaches the host's localhost.
func (s *iosSim) Connect(context.Context, int) (func(), error) { return func() {}, nil }

func (s *iosSim) BlockOthers(context.Context, int) (func(), error) { return nil, ErrNoDeviceBlock }

func (s *iosSim) Launch(ctx context.Context) error {
	_, err := s.simctl(ctx, fmt.Sprintf("launch %s %s", s.udid, s.bundle))
	return err
}

func (s *iosSim) Stop(ctx context.Context) error {
	s.simctl(ctx, fmt.Sprintf("terminate %s %s 2>/dev/null || true", s.udid, s.bundle))
	return nil
}

// Reset reinstalls the app, which clears its data and settings.
func (s *iosSim) Reset(ctx context.Context) error {
	s.simctl(ctx, fmt.Sprintf("uninstall %s %s", s.udid, s.bundle))
	if s.artifact == "" {
		return fmt.Errorf("reset before install")
	}
	return s.Install(ctx, s.artifact)
}

// Grant takes a simctl privacy service name, e.g. photos or location.
func (s *iosSim) Grant(ctx context.Context, service string) error {
	_, err := s.simctl(ctx, fmt.Sprintf("privacy %s grant %s %s", s.udid, service, s.bundle))
	return err
}

type simLogs struct {
	cmd     *exec.Cmd
	pattern string
	mu      sync.Mutex
	lines   []check.LogLine
	done    chan struct{}
}

// StartLogs streams unified-log messages that contain tag.
func (s *iosSim) StartLogs(ctx context.Context, tag, path string) (LogStream, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	predicate := fmt.Sprintf("eventMessage CONTAINS %q", tag)
	l := &simLogs{done: make(chan struct{}), pattern: "log stream --style ndjson --predicate " + predicate}
	l.cmd = exec.Command("xcrun", "simctl", "spawn", s.udid, "log", "stream", "--style", "ndjson",
		"--predicate", predicate)
	// simctl spawns `log stream` as a child; kill the whole group on Stop.
	l.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := l.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := l.cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		defer close(l.done)
		defer f.Close()
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			var ev struct {
				Timestamp    string `json:"timestamp"`
				EventMessage string `json:"eventMessage"`
			}
			if json.Unmarshal(sc.Bytes(), &ev) != nil || !strings.Contains(ev.EventMessage, tag) {
				continue
			}
			t, err := time.Parse("2006-01-02 15:04:05.000000-0700", ev.Timestamp)
			if err != nil {
				t = time.Now()
			}
			fmt.Fprintf(f, "%s %s\n", t.Format(time.RFC3339Nano), ev.EventMessage)
			l.mu.Lock()
			l.lines = append(l.lines, check.LogLine{Time: t, Text: ev.EventMessage})
			l.mu.Unlock()
		}
	}()
	time.Sleep(time.Second) // log stream needs a moment before it catches messages
	return l, nil
}

func (l *simLogs) Stop() []check.LogLine {
	time.Sleep(time.Second)
	_ = syscall.Kill(-l.cmd.Process.Pid, syscall.SIGKILL)
	// `log stream` runs inside the simulator runtime, outside our process
	// group, so stop it by its exact command line too.
	_ = exec.Command("pkill", "-f", l.pattern).Run()
	select {
	case <-l.done:
	case <-time.After(5 * time.Second):
	}
	_ = l.cmd.Wait()
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]check.LogLine(nil), l.lines...)
}

func (s *iosSim) Hints(tag string) Hints {
	return Hints{
		Name:       "iOS Simulator",
		LogSource:  "unified log, messages that contain " + tag,
		LogExample: `NSLog("` + tag + ` notice: %@", text)`,
	}
}

func (s *iosSim) Screenshot(ctx context.Context, path string) error {
	_, err := s.simctl(ctx, fmt.Sprintf("io %s screenshot %q", s.udid, path))
	return err
}

// toBackground opens the Settings app, which moves the app under test to
// the background.
func (s *iosSim) toBackground(ctx context.Context) error {
	_, err := s.simctl(ctx, fmt.Sprintf("launch %s com.apple.Preferences", s.udid))
	return err
}

func (s *iosSim) Background(ctx context.Context, d time.Duration) error {
	if err := s.toBackground(ctx); err != nil {
		return err
	}
	if err := sleep(ctx, d); err != nil {
		return err
	}
	return s.Launch(ctx)
}

func (s *iosSim) KillRestore(ctx context.Context) error {
	if err := s.toBackground(ctx); err != nil {
		return err
	}
	if err := sleep(ctx, time.Second); err != nil {
		return err
	}
	if _, err := s.simctl(ctx, fmt.Sprintf("terminate %s %s", s.udid, s.bundle)); err != nil {
		return err
	}
	return s.Launch(ctx)
}

// Revoke takes a simctl privacy service name, e.g. photos or location.
func (s *iosSim) Revoke(ctx context.Context, service string) error {
	_, err := s.simctl(ctx, fmt.Sprintf("privacy %s revoke %s %s", s.udid, service, s.bundle))
	return err
}

// Rotate is not available: simctl has no orientation command.
func (s *iosSim) Rotate(context.Context, string) error { return ErrUnsupported }
