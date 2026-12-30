package run

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The original has fetched a newer main and a remote-only branch, but its
// local main is still at the first commit.
func TestPrepareSourceResolvesRefInOriginal(t *testing.T) {
	dir := t.TempDir()
	git := func(repo string, args ...string) {
		t.Helper()
		args = append([]string{"-C", repo, "-c", "user.name=test", "-c", "user.email=test@example.com"}, args...)
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	remote, src := filepath.Join(dir, "remote"), filepath.Join(dir, "src")
	git(dir, "init", "-q", "-b", "main", remote)
	git(remote, "commit", "-q", "--allow-empty", "-m", "old")
	git(dir, "clone", "-q", remote, src)
	git(remote, "commit", "-q", "--allow-empty", "-m", "new")
	git(remote, "checkout", "-q", "-b", "feature")
	git(remote, "commit", "-q", "--allow-empty", "-m", "feature")
	git(src, "fetch", "-q")

	for ref, want := range map[string]string{
		"main":        "old",
		"origin/main": "new",
		"feature":     "feature",
	} {
		t.Run(ref, func(t *testing.T) {
			head, err := prepareSource(context.Background(), src, ref, filepath.Join(t.TempDir(), "copy"), nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, subject, _ := strings.Cut(strings.TrimSpace(head), " "); subject != want {
				t.Errorf("checked out %q, want %q", subject, want)
			}
		})
	}
	if _, err := prepareSource(context.Background(), src, "missing", filepath.Join(dir, "copy"), nil); err == nil {
		t.Error("a missing ref must be an error")
	}
}
