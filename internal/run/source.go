package run

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"vetlore/internal/config"
)

// prepareSource makes a private copy of a repository at ref.
//
// src is a local directory or a git URL. A local directory is cloned with
// --local so the original working tree is never touched. The copy has no
// remote, so nothing in it can be pushed. Files listed in extra (paths
// relative to src, usually untracked config such as local.properties) are
// copied in from the local original.
func prepareSource(ctx context.Context, src, ref, dst string, extra []string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	// Resolve ref in the original: in a clone of a local directory, origin/main
	// is the original's local main, not the remote's main it last fetched.
	if ref != "" && !config.IsURL(src) {
		commit, err := sh(ctx, src, nil, fmt.Sprintf("git rev-parse --verify --quiet %q || git rev-parse --verify --quiet %q", ref+"^{commit}", "origin/"+ref+"^{commit}"))
		if err != nil {
			return "", fmt.Errorf("find %s in %s: %w", ref, src, err)
		}
		ref = strings.TrimSpace(commit)
	}
	clone := "git clone -q --local"
	if config.IsURL(src) {
		clone = "git clone -q"
	}
	if _, err := sh(ctx, "", nil, fmt.Sprintf("%s %q %q", clone, src, dst)); err != nil {
		return "", err
	}
	if ref != "" {
		if _, err := sh(ctx, dst, nil, fmt.Sprintf("git checkout -q %q 2>/dev/null || git checkout -q %q", ref, "origin/"+ref)); err != nil {
			return "", fmt.Errorf("checkout %s in %s: %w", ref, src, err)
		}
	}
	if _, err := sh(ctx, dst, nil, "git remote remove origin"); err != nil {
		return "", err
	}
	for _, f := range extra {
		if config.IsURL(src) {
			return "", fmt.Errorf("copy %s: extra files need a local source", f)
		}
		if err := copyFile(filepath.Join(src, f), filepath.Join(dst, f)); err != nil {
			return "", fmt.Errorf("copy %s: %w", f, err)
		}
	}
	return sh(ctx, dst, nil, "git log -1 --format='%h %s'")
}
