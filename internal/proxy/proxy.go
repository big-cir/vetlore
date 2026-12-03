// Package proxy records, rewrites and blocks the traffic of the app under test.
//
// It listens on two ports:
//   - App: a reverse proxy. The QA build of the app sends plain HTTP here and
//     every request is forwarded to Upstream and recorded.
//   - Fwd: a forward proxy for the rest of the device. CONNECT and absolute-URL
//     requests pass only for hosts in Allow; everything else is refused and
//     recorded as blocked. TLS is never decrypted.
//
// Faults (see Fault) make the app proxy fail, delay or change answers on
// purpose. An optional control listener lets other commands add faults and
// read the request log while the proxy runs.
package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Entry struct {
	Time     time.Time `json:"time"`
	Listener string    `json:"listener"` // "app" or "fwd"
	Method   string    `json:"method"`
	Host     string    `json:"host,omitempty"`
	Path     string    `json:"path,omitempty"` // request URI, including the query
	Status   int       `json:"status"`
	Blocked  bool      `json:"blocked,omitempty"`
	Millis   int64     `json:"ms"`
	Body     string    `json:"body,omitempty"`     // request body to the app's server (first 8 KB)
	Injected string    `json:"injected,omitempty"` // what a fault did to this request
}

const maxBody = 8 << 10

type Proxy struct {
	AppAddr  string
	FwdAddr  string
	Upstream *url.URL
	Allow    []string
	LogPath  string
	// ControlAddr, when set, serves the control API (see ControlHandler).
	ControlAddr string
	// OnShutdown, when set, is called by POST /shutdown on the control API.
	OnShutdown func()

	mu        sync.Mutex
	entries   []Entry
	faults    []Fault
	nextFault int
	readMark  int       // entries before this index were already returned by /requests
	lastLook  time.Time // when /requests was last called
	logFile   *os.File
	enc       *json.Encoder
	servers   []*http.Server
}

func (p *Proxy) Start() error {
	f, err := os.OpenFile(p.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	p.logFile, p.enc = f, json.NewEncoder(f)

	allow := map[string]bool{}
	for _, h := range p.Allow {
		allow[h] = true
	}
	handlers := map[string]http.Handler{p.AppAddr: p.appHandler(), p.FwdAddr: p.fwdHandler(allow)}
	if p.ControlAddr != "" {
		handlers[p.ControlAddr] = p.ControlHandler()
	}
	for addr, h := range handlers {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			p.Close()
			return err
		}
		srv := &http.Server{Handler: h}
		p.servers = append(p.servers, srv)
		go srv.Serve(ln)
	}
	return nil
}

func (p *Proxy) Close() {
	for _, s := range p.servers {
		s.Close()
	}
	if p.logFile != nil {
		p.logFile.Close()
	}
}

// Entries returns a copy of everything recorded so far.
func (p *Proxy) Entries() []Entry {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Entry(nil), p.entries...)
}

func (p *Proxy) record(e Entry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.entries = append(p.entries, e)
	_ = p.enc.Encode(e)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(c int) { w.status = c; w.ResponseWriter.WriteHeader(c) }

type faultKey struct{}

func (p *Proxy) appHandler() http.Handler {
	rp := httputil.NewSingleHostReverseProxy(p.Upstream)
	direct := rp.Director
	rp.Director = func(r *http.Request) {
		direct(r)
		r.Host = p.Upstream.Host // a deployed server routes by its own host name
	}
	rp.ModifyResponse = func(resp *http.Response) error {
		f, _ := resp.Request.Context().Value(faultKey{}).(*Fault)
		if f == nil || f.Body == nil {
			return nil
		}
		resp.Body.Close()
		resp.Body = io.NopCloser(strings.NewReader(*f.Body))
		resp.ContentLength = int64(len(*f.Body))
		resp.Header.Set("Content-Length", strconv.Itoa(len(*f.Body)))
		resp.Header.Del("Content-Encoding")
		return nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var body []byte
		if r.Body != nil {
			// Keep the body for rules, and hand the full body on unchanged.
			full, _ := io.ReadAll(r.Body)
			r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(full))
			body = full
			if len(body) > maxBody {
				body = body[:maxBody]
			}
		}
		e := Entry{Time: start, Listener: "app", Method: r.Method, Path: r.URL.RequestURI(), Body: string(body)}
		defer func() { e.Millis = time.Since(start).Milliseconds(); p.record(e) }()

		f := p.takeFault(r.Method, r.URL.Path)
		if f != nil {
			e.Injected = fmt.Sprintf("#%d %s", f.ID, f.Effect())
			if f.DelayMs > 0 {
				select {
				case <-time.After(time.Duration(f.DelayMs) * time.Millisecond):
				case <-r.Context().Done():
					e.Status = 0
					return
				}
			}
			switch {
			case f.Reset:
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						conn.Close()
					}
				}
				e.Status = 0
				return
			case f.Status != 0:
				out := ""
				if f.Body != nil {
					out = *f.Body
				}
				if t := strings.TrimSpace(out); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
					w.Header().Set("Content-Type", "application/json")
				}
				w.WriteHeader(f.Status)
				io.WriteString(w, out)
				e.Status = f.Status
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), faultKey{}, f))
		}
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		rp.ServeHTTP(sw, r)
		e.Status = sw.status
	})
}

func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return hostport
}

func (p *Proxy) fwdHandler(allow map[string]bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		e := Entry{Time: start, Listener: "fwd", Method: r.Method, Host: hostOnly(r.Host)}
		defer func() { e.Millis = time.Since(start).Milliseconds(); p.record(e) }()

		if !allow[e.Host] {
			e.Status, e.Blocked = http.StatusForbidden, true
			http.Error(w, "blocked by vetlore: "+e.Host, http.StatusForbidden)
			return
		}
		if r.Method == http.MethodConnect {
			e.Status = tunnel(w, r.Host)
			return
		}
		e.Path = r.URL.RequestURI()
		r.RequestURI = ""
		resp, err := http.DefaultTransport.RoundTrip(r)
		if err != nil {
			e.Status = http.StatusBadGateway
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vs := range resp.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		e.Status = resp.StatusCode
	})
}

func tunnel(w http.ResponseWriter, target string) int {
	dst, err := net.DialTimeout("tcp", target, 10*time.Second)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return http.StatusBadGateway
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		dst.Close()
		return http.StatusInternalServerError
	}
	src, _, err := hj.Hijack()
	if err != nil {
		dst.Close()
		return http.StatusInternalServerError
	}
	_, _ = src.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	go func() { io.Copy(dst, src); dst.Close() }()
	go func() { io.Copy(src, dst); src.Close() }()
	return http.StatusOK
}

// ReadLog reads a request log written by a previous run.
func ReadLog(path string) ([]Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Entry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, errors.Join(errors.New("proxy log"), err)
		}
		out = append(out, e)
	}
	return out, sc.Err()
}
