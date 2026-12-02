package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// A deployed server routes by host name, so the proxy must send the
// upstream's host, not the app's localhost.
func TestAppProxySetsUpstreamHost(t *testing.T) {
	var gotHost string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHost = r.Host
		io.WriteString(w, "ok")
	}))
	defer up.Close()
	u, _ := url.Parse(up.URL)
	p := &Proxy{Upstream: u}
	p.enc = json.NewEncoder(io.Discard)
	srv := httptest.NewServer(p.appHandler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/x?a=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if gotHost != u.Host {
		t.Fatalf("upstream saw Host %q, want %q", gotHost, u.Host)
	}
	if es := p.Entries(); len(es) != 1 || es[0].Path != "/api/x?a=1" || es[0].Status != 200 {
		t.Fatalf("entries %+v", es)
	}
}
