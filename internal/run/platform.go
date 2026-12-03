package run

import (
	"context"
	"errors"
	"fmt"
	"time"

	"vetlore/internal/check"
	"vetlore/internal/config"
)

// Platform is everything the runner needs from a device. The runner never
// talks to adb (or any other device tool) directly.
type Platform interface {
	// Install puts the built app on the device.
	Install(ctx context.Context, artifact string) error
	// Connect makes localhost:port on the device reach the same port on this host.
	Connect(ctx context.Context, port int) (undo func(), err error)
	// BlockOthers sends the rest of the device's traffic to the forward proxy.
	BlockOthers(ctx context.Context, fwdPort int) (undo func(), err error)
	Launch(ctx context.Context) error
	Stop(ctx context.Context) error
	// Reset clears the app's data so every repetition starts the same way.
	Reset(ctx context.Context) error
	Grant(ctx context.Context, permission string) error
	// StartLogs collects app log lines with the given tag into path.
	StartLogs(ctx context.Context, tag, path string) (LogStream, error)
	// MaestroDevice is the id passed to `maestro --device`.
	MaestroDevice() string
	// Screenshot saves the current screen as a PNG.
	Screenshot(ctx context.Context, path string) error
	// Hints describe the platform to the AI that prepares the QA build.
	Hints(tag string) Hints

	// Background sends the app to the background for d, then brings it back.
	Background(ctx context.Context, d time.Duration) error
	// KillRestore sends the app to the background, ends its process the way
	// the system does when memory runs low, and brings it back, so the app
	// has to restore its saved state.
	KillRestore(ctx context.Context) error
	Revoke(ctx context.Context, permission string) error
	// Rotate sets the screen to portrait, landscape or auto.
	Rotate(ctx context.Context, orientation string) error
}

// ErrUnsupported means the platform cannot do this action.
var ErrUnsupported = errors.New("not supported on this platform")

// NewPlatform opens the device named by app.platform (default android) and
// returns it with the platform name.
func NewPlatform(ctx context.Context, cfg *config.Config) (Platform, string, error) {
	name := orDefault(cfg.Get("app.platform"), "android")
	p, err := newPlatform(ctx, cfg, name)
	return p, name, err
}

// sleep waits for d or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type Hints struct {
	Name       string // e.g. "Android", "iOS Simulator"
	LogSource  string // where StartLogs reads
	LogExample string // one line of code that logs a notice
}

type LogStream interface {
	Stop() []check.LogLine
}

// newPlatform picks the platform named by app.platform.
func newPlatform(ctx context.Context, cfg *config.Config, name string) (Platform, error) {
	switch name {
	case "android":
		return newAndroid(ctx, cfg.Get("device.serial"), cfg.Get("app.android.package"))
	case "ios":
		return newIOSSim(ctx, cfg.Get("device.serial"), cfg.Get("app.ios.bundle_id"))
	}
	return nil, fmt.Errorf("app.platform %q is not supported (supported: android, ios)", name)
}
