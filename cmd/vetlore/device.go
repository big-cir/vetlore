package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"vetlore/internal/run"
)

const deviceUsage = `usage:
  vetlore device background [D]          send the app to the background for D (default 5s), then bring it back
  vetlore device restart                 stop the app and start it again (cold start)
  vetlore device kill-restore            end the app's process in the background, then bring it back (saved state restore)
  vetlore device revoke <permission>     take a permission away (Android: e.g. android.permission.POST_NOTIFICATIONS; iOS: photos, location, ...)
  vetlore device grant <permission>
  vetlore device rotate portrait|landscape|auto
every subcommand takes [--config <properties>]
`

// deviceCmd changes the app's lifecycle or environment on the device.
func deviceCmd(args []string) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, deviceUsage)
		os.Exit(2)
	}
	sub := args[0]
	fs := flag.NewFlagSet("device "+sub, flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfig(), "properties file")
	pos := parseAnywhere(fs, args[1:])
	arg := ""
	if len(pos) > 0 {
		arg = pos[0]
	}

	ctx := context.Background()
	dev, platform, err := run.NewPlatform(ctx, mustConfig(*cfgPath))
	if err != nil {
		fail(err)
	}
	need := func(what string) {
		if arg == "" {
			fail(fmt.Errorf("usage: vetlore device %s <%s>", sub, what))
		}
	}

	var done string
	switch sub {
	case "background":
		d := 5 * time.Second
		if arg != "" {
			if d, err = time.ParseDuration(arg); err != nil {
				fail(fmt.Errorf("want a duration like 10s (got %q)", arg))
			}
		}
		err, done = dev.Background(ctx, d), fmt.Sprintf("app was in the background for %s and is back", d)
	case "restart":
		if err = dev.Stop(ctx); err == nil {
			err = dev.Launch(ctx)
		}
		done = "app stopped and started again"
	case "kill-restore":
		err, done = dev.KillRestore(ctx), "app process ended in the background; app is back"
	case "revoke":
		need("permission")
		err, done = dev.Revoke(ctx, arg), arg+" revoked"
		if platform == "android" {
			done += " (Android ends the app's process when a permission is revoked)"
		}
	case "grant":
		need("permission")
		err, done = dev.Grant(ctx, arg), arg+" granted"
	case "rotate":
		need("portrait|landscape|auto")
		err, done = dev.Rotate(ctx, arg), "screen set to "+arg
	default:
		fmt.Fprint(os.Stderr, deviceUsage)
		os.Exit(2)
	}
	if errors.Is(err, run.ErrUnsupported) {
		fail(fmt.Errorf("device %s: %w", sub, err))
	}
	if err != nil {
		fail(err)
	}
	fmt.Println("✓", done)
}
