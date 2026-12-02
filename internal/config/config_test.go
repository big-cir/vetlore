package config

import (
	"path/filepath"
	"runtime"
	"testing"
)

// The example file in the repository root must load and keep its defaults.
func TestExampleLoads(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	cfg, err := Load(filepath.Join(filepath.Dir(here), "..", "..", "vetlore.properties.example"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Get("server.mode") != "local" || cfg.Int("proxy.app_port", 0) != 18080 || cfg.Get("server.copy") != "" {
		t.Fatalf("unexpected values: mode=%q port=%d copy=%q", cfg.Get("server.mode"), cfg.Int("proxy.app_port", 0), cfg.Get("server.copy"))
	}
	if got := cfg.List("allow.hosts"); len(got) != 2 {
		t.Fatalf("allow.hosts = %v", got)
	}
}
