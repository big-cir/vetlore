package proxy

import (
	"fmt"
	"strings"
	"time"
)

// Fault changes how the app proxy answers requests that match it.
//
//   - Status without Body: the request does not reach the server; the app
//     gets Status with an empty body.
//   - Status with Body: the same, with Body as the response body.
//   - Body without Status: the request reaches the server, and the app gets
//     the server's status with Body instead of the server's body.
//   - Reset: the connection is closed without an answer.
//   - DelayMs: the proxy waits this long first, then does the above (or
//     forwards the request unchanged when nothing else is set).
type Fault struct {
	ID      int     `json:"id"`
	Method  string  `json:"method,omitempty"` // empty: any method
	Path    string  `json:"path,omitempty"`   // empty or "*": any path; otherwise "*" matches one segment
	Status  int     `json:"status,omitempty"`
	Body    *string `json:"body,omitempty"`
	DelayMs int64   `json:"delay_ms,omitempty"`
	Reset   bool    `json:"reset,omitempty"`
	Times   int     `json:"times,omitempty"` // 0: every matching request
	Used    int     `json:"used"`
}

func (f Fault) Validate() error {
	if f.Status == 0 && f.Body == nil && f.DelayMs == 0 && !f.Reset {
		return fmt.Errorf("fault does nothing: set a status, body, delay or reset")
	}
	if f.Reset && (f.Status != 0 || f.Body != nil) {
		return fmt.Errorf("reset closes the connection: it cannot also set a status or body")
	}
	if f.Status != 0 && (f.Status < 100 || f.Status > 599) {
		return fmt.Errorf("status %d is not an HTTP status", f.Status)
	}
	if f.DelayMs < 0 || f.Times < 0 {
		return fmt.Errorf("delay and times cannot be negative")
	}
	return nil
}

// Effect describes what the fault does, e.g. "status 500, delay 3s".
func (f Fault) Effect() string {
	var parts []string
	if f.DelayMs > 0 {
		parts = append(parts, "delay "+(time.Duration(f.DelayMs)*time.Millisecond).String())
	}
	if f.Reset {
		parts = append(parts, "reset")
	}
	switch {
	case f.Status != 0 && f.Body != nil:
		parts = append(parts, fmt.Sprintf("status %d with the given body", f.Status))
	case f.Status != 0:
		parts = append(parts, fmt.Sprintf("status %d", f.Status))
	case f.Body != nil:
		parts = append(parts, "server's body replaced")
	}
	return strings.Join(parts, ", ")
}

// Target describes which requests the fault matches, e.g. "PUT /api/orders/*".
func (f Fault) Target() string {
	m, p := f.Method, f.Path
	if m == "" {
		m = "any method"
	}
	if p == "" || p == "*" {
		p = "any path"
	}
	return m + " " + p
}

func (f Fault) matches(method, path string) bool {
	if f.Method != "" && !strings.EqualFold(f.Method, method) {
		return false
	}
	if f.Path == "" || f.Path == "*" {
		return true
	}
	return MatchPath(f.Path, path)
}

// MatchPath reports whether path matches pattern, where a "*" segment in the
// pattern matches exactly one segment of the path.
func MatchPath(pattern, path string) bool {
	ps, xs := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(ps) != len(xs) {
		return false
	}
	for i := range ps {
		if ps[i] != "*" && ps[i] != xs[i] {
			return false
		}
	}
	return true
}

// AddFault adds a fault after the existing ones. The first fault that still
// has uses left wins.
func (p *Proxy) AddFault(f Fault) (Fault, error) {
	if err := f.Validate(); err != nil {
		return f, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextFault++
	f.ID, f.Used = p.nextFault, 0
	p.faults = append(p.faults, f)
	return f, nil
}

func (p *Proxy) Faults() []Fault {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Fault(nil), p.faults...)
}

// RemoveFault removes one fault, or all of them when id is 0. It reports
// whether anything was removed.
func (p *Proxy) RemoveFault(id int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id == 0 {
		n := len(p.faults)
		p.faults = nil
		return n > 0
	}
	for i, f := range p.faults {
		if f.ID == id {
			p.faults = append(p.faults[:i], p.faults[i+1:]...)
			return true
		}
	}
	return false
}

// takeFault returns the fault that applies to this request and counts the use.
func (p *Proxy) takeFault(method, path string) *Fault {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.faults {
		f := &p.faults[i]
		if (f.Times == 0 || f.Used < f.Times) && f.matches(method, path) {
			f.Used++
			c := *f
			return &c
		}
	}
	return nil
}
