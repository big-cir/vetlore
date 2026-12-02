package run

import (
	"context"
	"fmt"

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
