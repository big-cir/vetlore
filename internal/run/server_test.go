package run

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vetlore/internal/config"
)

func devConfig(t *testing.T, extra string) *config.Config {
	t.Helper()
	p := filepath.Join(t.TempDir(), "v.properties")
	os.WriteFile(p, []byte("server.mode = dev\nserver.dev.url = https://dev.example.com/\n"+extra), 0o644)
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestDevServerRefusesRef(t *testing.T) {
	_, err := StartServer(context.Background(), devConfig(t, ""), "feature/x", t.TempDir(), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "server.mode=local") {
		t.Fatalf("want a refusal, got %v", err)
	}
}

func TestDevServerStartsNothing(t *testing.T) {
	code := t.TempDir()
	s, err := StartServer(context.Background(), devConfig(t, "server.path = "+code+"\n"), "", t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if s.URL != "https://dev.example.com" || s.Dir != code {
		t.Fatalf("got URL %q Dir %q", s.URL, s.Dir)
	}
	s.Close()
}

func TestUnknownMode(t *testing.T) {
	cfg := devConfig(t, "")
	cfg.Set("server.mode", "prod")
	if _, err := StartServer(context.Background(), cfg, "", t.TempDir(), t.TempDir()); err == nil {
		t.Fatal("want an error for an unknown mode")
	}
}
