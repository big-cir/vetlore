package run

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vetlore/internal/config"
)

// Server is the server the app talks to during a run.
type Server struct {
	URL    string // where the proxy forwards the app's requests
	Commit string // "<hash> <subject>" of the copy, or a note for a dev server
	Dir    string // server code the AI may read; empty if there is none
	stops  []func()
}

// StartServer prepares the server for server.mode.
//
// local (default): copies the server code at ref into srcDir, starts the
// database (server.db.start) and the server (server.run), and waits for
// server.health. Logs go to logDir/server.log.
//
// dev: uses the already deployed server at server.dev.url. Nothing is
// started. A ref is refused, because the dev server runs whatever was
// deployed there, not that branch.
//
// Close stops whatever was started, in reverse order.
func StartServer(ctx context.Context, cfg *config.Config, ref, srcDir, logDir string) (*Server, error) {
	switch mode := orDefault(cfg.Get("server.mode"), "local"); mode {
	case "local":
	case "dev":
		return devServer(cfg, ref)
	default:
		return nil, fmt.Errorf("server.mode %q is not supported (local, dev)", mode)
	}
	src, err := cfg.Require("server.path")
	if err != nil {
		return nil, err
	}
	s := &Server{URL: cfg.Get("server.url"), Dir: srcDir}
	if s.Commit, err = prepareSource(ctx, cfg.Resolve(src), ref, srcDir, cfg.List("server.copy")); err != nil {
		return nil, err
	}
	fmt.Printf("✓ server copy: %s", s.Commit)
	if c := cfg.Get("server.db.start"); c != "" {
		if _, err := sh(ctx, cfg.Dir, nil, c); err != nil {
			return s, fmt.Errorf("db start: %w", err)
		}
		if stop := cfg.Get("server.db.stop"); stop != "" {
			s.stops = append(s.stops, func() { sh(context.Background(), cfg.Dir, nil, stop) })
		}
		fmt.Println("✓ database started")
	}
	env, err := readEnvFile(cfg.Path("server.env"))
	if err != nil {
		return s, err
	}
	start, err := cfg.Require("server.run")
	if err != nil {
		return s, err
	}
	logPath := filepath.Join(logDir, "server.log")
	srv, err := startBackground(srcDir, env, start, logPath)
	if err != nil {
		return s, err
	}
	s.stops = append(s.stops, srv.Stop)
	fmt.Println("… starting server")
	if err := waitHTTP(ctx, cfg.Get("server.health"), time.Duration(cfg.Int("server.start_timeout", 300))*time.Second); err != nil {
		return s, fmt.Errorf("server did not start: %w (see %s)", err, logPath)
	}
	fmt.Println("✓ server started")
	return s, nil
}

func devServer(cfg *config.Config, ref string) (*Server, error) {
	if ref != "" {
		return nil, fmt.Errorf("a server ref (%s) needs server.mode=local: the dev server runs what was deployed to it, not that branch", ref)
	}
	u, err := cfg.Require("server.dev.url")
	if err != nil {
		return nil, err
	}
	s := &Server{URL: strings.TrimRight(u, "/"), Commit: "dev server " + u}
	// The AI may still read the server code if it is on this computer.
	if p := cfg.Path("server.path"); p != "" && !config.IsURL(p) {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			s.Dir = p
		}
	}
	if h := cfg.Get("server.dev.health"); h != "" {
		if err := waitHTTP(context.Background(), h, 30*time.Second); err != nil {
			return s, fmt.Errorf("dev server: %w", err)
		}
	}
	fmt.Printf("✓ server: %s (dev, nothing started)\n", s.URL)
	return s, nil
}

func (s *Server) Close() {
	if s == nil {
		return
	}
	for i := len(s.stops) - 1; i >= 0; i-- {
		s.stops[i]()
	}
	s.stops = nil
}
