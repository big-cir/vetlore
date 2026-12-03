package run

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"vetlore/internal/check"
)

// android drives one Android device through adb.
type android struct {
	serial string
	pkg    string
}

func newAndroid(ctx context.Context, serial, pkg string) (*android, error) {
	if pkg == "" {
		return nil, fmt.Errorf("config: app.android.package is not set")
	}
	if serial == "" {
		var err error
		if serial, err = pickDevice(ctx); err != nil {
			return nil, err
		}
	}
	return &android{serial: serial, pkg: pkg}, nil
}

func (d *android) MaestroDevice() string { return d.serial }

func (d *android) Install(ctx context.Context, apk string) error {
	// -d: the device may hold a newer build of the same QA package.
	_, err := d.adb(ctx, fmt.Sprintf("install -r -d %q", apk))
	return err
}

func (d *android) Connect(ctx context.Context, port int) (func(), error) {
	// A locked screen stops every flow; say so now instead of failing later.
	d.adb(ctx, "shell input keyevent KEYCODE_WAKEUP")
	if out, _ := d.adb(ctx, "shell dumpsys window"); strings.Contains(out, "isKeyguardShowing=true") || strings.Contains(out, "mDreamingLockscreen=true") {
		return nil, fmt.Errorf("device %s is locked: unlock it and keep it unlocked during the run (Developer options > Stay awake keeps the screen on while charging)", d.serial)
	}
	if _, err := d.adb(ctx, fmt.Sprintf("reverse tcp:%d tcp:%d", port, port)); err != nil {
		return nil, err
	}
	return func() { d.adb(context.Background(), fmt.Sprintf("reverse --remove tcp:%d", port)) }, nil
}

func (d *android) Reset(ctx context.Context) error {
	_, err := d.adb(ctx, "shell pm clear "+d.pkg)
	return err
}

func (d *android) Grant(ctx context.Context, permission string) error {
	_, err := d.adb(ctx, fmt.Sprintf("shell pm grant %s %s", d.pkg, permission))
	return err
}

func (d *android) adb(ctx context.Context, args string) (string, error) {
	return sh(ctx, "", nil, fmt.Sprintf("adb -s %s %s", d.serial, args))
}

func pickDevice(ctx context.Context) (string, error) {
	out, err := sh(ctx, "", nil, "adb devices")
	if err != nil {
		return "", err
	}
	var serials []string
	for _, l := range strings.Split(out, "\n")[1:] {
		f := strings.Fields(l)
		if len(f) == 2 && f[1] == "device" {
			serials = append(serials, f[0])
		}
	}
	switch len(serials) {
	case 0:
		return "", fmt.Errorf("no device connected (adb devices is empty)")
	case 1:
		return serials[0], nil
	}
	return "", fmt.Errorf("several devices connected (%v); set device.serial", serials)
}

// Launch starts the app (or brings it back) and waits up to 5s until it is
// on screen, so that the next tap does not land on another app.
func (d *android) Launch(ctx context.Context) error {
	if _, err := d.adb(ctx, fmt.Sprintf("shell monkey -p %s -c android.intent.category.LAUNCHER 1", d.pkg)); err != nil {
		return err
	}
	for i := 0; i < 25; i++ {
		out, _ := d.adb(ctx, "shell dumpsys activity activities | grep -m1 topResumedActivity")
		if strings.Contains(out, d.pkg+"/") {
			return nil
		}
		if err := sleep(ctx, 200*time.Millisecond); err != nil {
			return err
		}
	}
	return nil // some screens (e.g. a permission dialog) cover the app; not an error
}

func (d *android) Stop(ctx context.Context) error {
	_, err := d.adb(ctx, "shell am force-stop "+d.pkg)
	return err
}

// clockOffset returns device time minus host time.
func (d *android) clockOffset(ctx context.Context) time.Duration {
	before := time.Now()
	out, err := d.adb(ctx, "shell date +%s%N")
	if err != nil {
		return 0
	}
	ns, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return 0
	}
	mid := before.Add(time.Since(before) / 2)
	return time.Unix(0, ns).Sub(mid)
}

// logcat collects lines of one tag. Times are converted to host time.
type logcat struct {
	cmd    *exec.Cmd
	mu     sync.Mutex
	lines  []check.LogLine
	file   *os.File
	offset time.Duration
	done   chan struct{}
}

func (d *android) StartLogs(ctx context.Context, tag, path string) (LogStream, error) {
	if _, err := d.adb(ctx, "logcat -c"); err != nil {
		return nil, err
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	lc := &logcat{file: f, offset: d.clockOffset(ctx), done: make(chan struct{})}
	lc.cmd = exec.Command("adb", "-s", d.serial, "logcat", "-v", "epoch", "-s", tag+":*")
	out, err := lc.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := lc.cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		defer close(lc.done)
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			line := sc.Text()
			fmt.Fprintln(f, line)
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			sec, err := strconv.ParseFloat(fields[0], 64)
			if err != nil {
				continue // "--------- beginning of main"
			}
			t := time.Unix(0, int64(sec*1e9)).Add(-lc.offset)
			_, text, _ := strings.Cut(line, ": ")
			lc.mu.Lock()
			lc.lines = append(lc.lines, check.LogLine{Time: t, Text: text})
			lc.mu.Unlock()
		}
	}()
	return lc, nil
}

func (lc *logcat) Stop() []check.LogLine {
	time.Sleep(500 * time.Millisecond) // let the last lines arrive
	_ = lc.cmd.Process.Kill()
	<-lc.done
	_ = lc.cmd.Wait()
	lc.file.Close()
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return append([]check.LogLine(nil), lc.lines...)
}

// blockOthers points the whole device at the forward proxy and returns a
// function that puts the previous setting back.
func (d *android) BlockOthers(ctx context.Context, fwdPort int) (func(), error) {
	prev, err := d.adb(ctx, "shell settings get global http_proxy")
	if err != nil {
		return nil, err
	}
	prev = strings.TrimSpace(prev)
	if _, err := d.adb(ctx, fmt.Sprintf("reverse tcp:%d tcp:%d", fwdPort, fwdPort)); err != nil {
		return nil, err
	}
	if _, err := d.adb(ctx, fmt.Sprintf("shell settings put global http_proxy localhost:%d", fwdPort)); err != nil {
		return nil, err
	}
	return func() {
		bg := context.Background()
		if prev == "" || prev == "null" {
			d.adb(bg, "shell settings put global http_proxy :0")
			d.adb(bg, "shell settings delete global http_proxy")
		} else {
			d.adb(bg, "shell settings put global http_proxy "+prev)
		}
		d.adb(bg, fmt.Sprintf("reverse --remove tcp:%d", fwdPort))
	}, nil
}

func (d *android) Hints(tag string) Hints {
	return Hints{
		Name:       "Android",
		LogSource:  "logcat, filtered by the log tag " + tag,
		LogExample: `android.util.Log.i("` + tag + `", "notice: " + text)`,
	}
}

func (d *android) Screenshot(ctx context.Context, path string) error {
	_, err := sh(ctx, "", nil, fmt.Sprintf("adb -s %s exec-out screencap -p > %q", d.serial, path))
	return err
}

func (d *android) home(ctx context.Context) error {
	_, err := d.adb(ctx, "shell input keyevent KEYCODE_HOME")
	return err
}

func (d *android) Background(ctx context.Context, dur time.Duration) error {
	if err := d.home(ctx); err != nil {
		return err
	}
	if err := sleep(ctx, dur); err != nil {
		return err
	}
	return d.Launch(ctx) // the launcher intent brings the existing task back
}

func (d *android) KillRestore(ctx context.Context) error {
	if err := d.home(ctx); err != nil {
		return err
	}
	// am kill ends only a background process and keeps the task and its
	// saved state, unlike force-stop. Recent Android versions take a few
	// seconds to treat a just-hidden app as background, so keep trying.
	deadline := time.Now().Add(10 * time.Second)
	pid := ""
	for time.Now().Before(deadline) {
		if err := sleep(ctx, 500*time.Millisecond); err != nil {
			return err
		}
		d.adb(ctx, "shell am kill "+d.pkg)
		out, _ := d.adb(ctx, "shell pidof "+d.pkg)
		if pid = strings.TrimSpace(out); pid == "" {
			return d.Launch(ctx)
		}
	}
	// Bring the app back anyway, so that the next taps do not land on the
	// home screen.
	d.Launch(ctx)
	return fmt.Errorf("the system kept the app process running for 10s (pid %s); the app was brought back without a restart", pid)
}

func (d *android) Revoke(ctx context.Context, permission string) error {
	_, err := d.adb(ctx, fmt.Sprintf("shell pm revoke %s %s", d.pkg, permission))
	return err
}

func (d *android) Rotate(ctx context.Context, orientation string) error {
	rot := map[string]string{"portrait": "0", "landscape": "1"}[orientation]
	if rot == "" && orientation != "auto" {
		return fmt.Errorf("orientation must be portrait, landscape or auto (got %q)", orientation)
	}
	// The window manager command turns the screen on every device that has
	// it; some (e.g. Samsung) ignore the settings values below.
	wm := "shell cmd window user-rotation free"
	if rot != "" {
		wm = "shell cmd window user-rotation lock " + rot
	}
	if _, err := d.adb(ctx, wm); err == nil {
		return nil
	}
	cmds := []string{"shell settings put system accelerometer_rotation 1"}
	if rot != "" {
		cmds = []string{"shell settings put system accelerometer_rotation 0", "shell settings put system user_rotation " + rot}
	}
	for _, c := range cmds {
		if _, err := d.adb(ctx, c); err != nil {
			return err
		}
	}
	return nil
}
