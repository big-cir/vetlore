package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// ControlHandler serves the control API. Bind it to 127.0.0.1 only.
//
//	GET    /faults           list faults
//	POST   /faults           add a fault (JSON Fault), returns it with its id
//	DELETE /faults           remove every fault
//	DELETE /faults/{id}      remove one fault
//	GET    /requests?since=  entries recorded at or after since (Unix ms)
//	GET    /requests?new=1   entries not returned by an earlier /requests call
//	POST   /shutdown         stop the proxy (calls OnShutdown)
//
// Every /requests call marks all entries so far as seen. The response header
// X-Last-Look has the time of the previous call (Unix ms, 0 if none).
func (p *Proxy) ControlHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /faults", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, p.Faults())
	})
	mux.HandleFunc("POST /faults", func(w http.ResponseWriter, r *http.Request) {
		var f Fault
		if err := json.NewDecoder(r.Body).Decode(&f); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f, err := p.AddFault(f)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, f)
	})
	mux.HandleFunc("DELETE /faults", func(w http.ResponseWriter, r *http.Request) {
		p.RemoveFault(0)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /faults/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(r.PathValue("id"))
		if err != nil || id <= 0 || !p.RemoveFault(id) {
			http.Error(w, "no such fault", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /requests", func(w http.ResponseWriter, r *http.Request) {
		var since time.Time
		if s := r.URL.Query().Get("since"); s != "" {
			ms, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				http.Error(w, "since must be Unix milliseconds", http.StatusBadRequest)
				return
			}
			since = time.UnixMilli(ms)
		}
		p.mu.Lock()
		all := append([]Entry(nil), p.entries...)
		from, prev := 0, p.lastLook
		if r.URL.Query().Get("new") == "1" {
			from = p.readMark
		}
		p.readMark, p.lastLook = len(p.entries), time.Now()
		p.mu.Unlock()
		out := []Entry{}
		for _, e := range all[from:] {
			if !e.Time.Before(since) {
				out = append(out, e)
			}
		}
		var prevMs int64
		if !prev.IsZero() {
			prevMs = prev.UnixMilli()
		}
		w.Header().Set("X-Last-Look", strconv.FormatInt(prevMs, 10))
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST /shutdown", func(w http.ResponseWriter, r *http.Request) {
		if p.OnShutdown == nil {
			http.Error(w, "this proxy cannot be stopped from the control API", http.StatusNotImplemented)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		go p.OnShutdown()
	})
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Client talks to a running proxy's control API.
type Client struct {
	Addr string // host:port of the control listener
}

func (c Client) AddFault(f Fault) (Fault, error) {
	b, _ := json.Marshal(f)
	err := c.do(http.MethodPost, "/faults", b, &f)
	return f, err
}

func (c Client) Faults() ([]Fault, error) {
	var fs []Fault
	err := c.do(http.MethodGet, "/faults", nil, &fs)
	return fs, err
}

// RemoveFault removes one fault, or all of them when id is 0.
func (c Client) RemoveFault(id int) error {
	path := "/faults"
	if id != 0 {
		path += "/" + strconv.Itoa(id)
	}
	return c.do(http.MethodDelete, path, nil, nil)
}

// Requests returns entries recorded at or after since. With onlyNew, only
// entries no earlier call has returned. lastLook is the time of the previous
// call (zero if none).
func (c Client) Requests(since time.Time, onlyNew bool) (es []Entry, lastLook time.Time, err error) {
	q := url.Values{}
	if !since.IsZero() {
		q.Set("since", strconv.FormatInt(since.UnixMilli(), 10))
	}
	if onlyNew {
		q.Set("new", "1")
	}
	h, err := c.doHeader(http.MethodGet, "/requests?"+q.Encode(), nil, &es)
	if ms, _ := strconv.ParseInt(h.Get("X-Last-Look"), 10, 64); ms > 0 {
		lastLook = time.UnixMilli(ms)
	}
	return es, lastLook, err
}

// Shutdown asks the proxy to stop.
func (c Client) Shutdown() error {
	return c.do(http.MethodPost, "/shutdown", nil, nil)
}

// Running reports whether a proxy answers on Addr.
func (c Client) Running() bool {
	_, err := c.Faults()
	return err == nil
}

func (c Client) do(method, path string, body []byte, out any) error {
	_, err := c.doHeader(method, path, body, out)
	return err
}

func (c Client) doHeader(method, path string, body []byte, out any) (http.Header, error) {
	req, err := http.NewRequest(method, "http://"+c.Addr+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("no proxy running at %s (start one with `vetlore proxy`): %w", c.Addr, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(resp.Body)
		return resp.Header, fmt.Errorf("proxy: %s", bytes.TrimSpace(msg))
	}
	if out == nil {
		return resp.Header, nil
	}
	return resp.Header, json.NewDecoder(resp.Body).Decode(out)
}
