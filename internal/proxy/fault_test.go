package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// newTestProxy starts an app proxy in front of an upstream that answers
// "server" with status 200 and counts the requests it receives.
func newTestProxy(t *testing.T) (*Proxy, *httptest.Server, *int32) {
	t.Helper()
	var hits int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		io.WriteString(w, "server")
	}))
	t.Cleanup(up.Close)
	u, _ := url.Parse(up.URL)
	p := &Proxy{Upstream: u}
	p.enc = json.NewEncoder(io.Discard)
	srv := httptest.NewServer(p.appHandler())
	t.Cleanup(srv.Close)
	return p, srv, &hits
}

func send(t *testing.T, method, u string) (int, string, error) {
	t.Helper()
	req, _ := http.NewRequest(method, u, strings.NewReader(`{"enabled":false}`))
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), nil
}

func str(s string) *string { return &s }

func TestFaultStatusDoesNotReachServer(t *testing.T) {
	p, srv, hits := newTestProxy(t)
	if _, err := p.AddFault(Fault{Method: "PUT", Path: "/api/orders/*", Status: 500, Body: str(`{"error":"x"}`)}); err != nil {
		t.Fatal(err)
	}
	code, body, err := send(t, "PUT", srv.URL+"/api/orders/7")
	if err != nil || code != 500 || body != `{"error":"x"}` {
		t.Fatalf("got %d %q %v", code, body, err)
	}
	if *hits != 0 {
		t.Fatalf("server got %d requests, want 0", *hits)
	}
	// Other methods and paths pass unchanged.
	if code, body, _ := send(t, "GET", srv.URL+"/api/orders/7"); code != 200 || body != "server" {
		t.Fatalf("GET got %d %q", code, body)
	}
	if code, _, _ := send(t, "PUT", srv.URL+"/api/orders/7/items"); code != 200 {
		t.Fatalf("longer path got %d", code)
	}
	es := p.Entries()
	if es[0].Status != 500 || !strings.Contains(es[0].Injected, "status 500") || es[0].Body != `{"enabled":false}` {
		t.Fatalf("entry %+v", es[0])
	}
	if es[1].Injected != "" {
		t.Fatalf("untouched request marked injected: %+v", es[1])
	}
}

func TestFaultTimes(t *testing.T) {
	p, srv, hits := newTestProxy(t)
	p.AddFault(Fault{Path: "/api/x", Status: 503, Times: 1})
	first, _, _ := send(t, "GET", srv.URL+"/api/x")
	second, _, _ := send(t, "GET", srv.URL+"/api/x")
	if first != 503 || second != 200 || *hits != 1 {
		t.Fatalf("got %d then %d, server hits %d", first, second, *hits)
	}
	if fs := p.Faults(); fs[0].Used != 1 {
		t.Fatalf("used %d", fs[0].Used)
	}
}

func TestFaultBodyReplacesServerAnswer(t *testing.T) {
	p, srv, hits := newTestProxy(t)
	p.AddFault(Fault{Path: "/api/me", Body: str(`{"name":null}`)})
	code, body, _ := send(t, "GET", srv.URL+"/api/me")
	if code != 200 || body != `{"name":null}` || *hits != 1 {
		t.Fatalf("got %d %q, server hits %d", code, body, *hits)
	}
}

func TestFaultDelay(t *testing.T) {
	p, srv, _ := newTestProxy(t)
	p.AddFault(Fault{Path: "*", DelayMs: 300})
	start := time.Now()
	code, body, _ := send(t, "GET", srv.URL+"/api/anything/here")
	if d := time.Since(start); d < 300*time.Millisecond || code != 200 || body != "server" {
		t.Fatalf("got %d %q after %v", code, body, d)
	}
}

func TestFaultReset(t *testing.T) {
	p, srv, hits := newTestProxy(t)
	p.AddFault(Fault{Reset: true})
	if _, _, err := send(t, "POST", srv.URL+"/api/x"); err == nil {
		t.Fatal("want a connection error")
	}
	if *hits != 0 {
		t.Fatalf("server got %d requests", *hits)
	}
	if es := p.Entries(); len(es) == 0 || es[0].Injected == "" {
		t.Fatalf("entries %+v", es)
	}
}

func TestFaultValidate(t *testing.T) {
	bad := []Fault{
		{Path: "/x"},
		{Reset: true, Status: 500},
		{Status: 42},
		{DelayMs: -1},
	}
	for _, f := range bad {
		if f.Validate() == nil {
			t.Errorf("%+v: want an error", f)
		}
	}
}

func TestControlAPI(t *testing.T) {
	p, srv, _ := newTestProxy(t)
	ctl := httptest.NewServer(p.ControlHandler())
	defer ctl.Close()
	c := Client{Addr: strings.TrimPrefix(ctl.URL, "http://")}

	f, err := c.AddFault(Fault{Method: "GET", Path: "/api/x", Status: 404})
	if err != nil || f.ID != 1 {
		t.Fatalf("add: %+v %v", f, err)
	}
	if _, err := c.AddFault(Fault{Path: "/x"}); err == nil {
		t.Fatal("empty fault accepted")
	}
	before := time.Now()
	send(t, "GET", srv.URL+"/api/x")
	es, last, err := c.Requests(before, false)
	if err != nil || len(es) != 1 || es[0].Status != 404 || !last.IsZero() {
		t.Fatalf("requests: %+v %v %v", es, last, err)
	}
	if es, _, _ := c.Requests(time.Now().Add(time.Minute), false); len(es) != 0 {
		t.Fatalf("since filter: %+v", es)
	}
	// Only new: nothing came since the last call, then one more request.
	if es, last, _ := c.Requests(time.Time{}, true); len(es) != 0 || last.IsZero() {
		t.Fatalf("new before request: %+v %v", es, last)
	}
	send(t, "GET", srv.URL+"/api/y")
	if es, _, _ := c.Requests(time.Time{}, true); len(es) != 1 || es[0].Path != "/api/y" {
		t.Fatalf("new after request: %+v", es)
	}
	if err := c.Shutdown(); err == nil {
		t.Fatal("shutdown without OnShutdown should fail")
	}
	if err := c.RemoveFault(f.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveFault(f.ID); err == nil {
		t.Fatal("removing twice should fail")
	}
	if fs, _ := c.Faults(); len(fs) != 0 {
		t.Fatalf("faults left: %+v", fs)
	}
}
