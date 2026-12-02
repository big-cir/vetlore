// Package check loads checklist items and judges a run against their rules.
package check

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Check is one checklist item. Given/Do/Expect/Basis are the four
// human-readable fields; Steps and Rules are what the tool executes and judges.
type Check struct {
	ID           string   `yaml:"id"`
	Scope        string   `yaml:"scope,omitempty"` // new: what the change adds; affected: existing behaviour it touches
	Title        string   `yaml:"title"`
	Requirements []string `yaml:"requirements,omitempty"` // PRD requirement ids this item checks
	Given        string   `yaml:"given"`
	Do           string   `yaml:"do"`
	Expect       string   `yaml:"expect"`
	Basis        string   `yaml:"basis"`
	Steps        []Step   `yaml:"steps"`
	Rules        []Rule   `yaml:"rules"`

	Dir string `yaml:"-"` // directory of the check file; flow paths are relative to it
}

// Step is exactly one of: Shell, UI, Wait, Watch, Todo.
//
// Shell runs a command or script (relative to the check file). Every variable
// so far is passed in the environment, and the script can hand new variables
// to later steps by writing KEY=VALUE lines to the file named by $VETLORE_OUT.
// The tool knows nothing about the service under test: preparing state
// (accounts, data) is done by these scripts.
//
// Todo is a step a draft describes but nobody has written yet (for example a
// screen path the AI has not found). Running it fails with its description.
type Step struct {
	Name  string     `yaml:"name,omitempty"`
	Shell string     `yaml:"shell,omitempty"`
	UI    string     `yaml:"ui,omitempty"`    // Maestro flow file
	Env   *yaml.Node `yaml:"env,omitempty"`   // extra -e KEY=VALUE for the flow
	Wait  string     `yaml:"wait,omitempty"`  // e.g. "15s"
	Watch bool       `yaml:"watch,omitempty"` // marks the start of the judged window
	Todo  string     `yaml:"todo,omitempty"`
}

// Rule is judged over the window that starts at the watch step.
type Rule struct {
	Name    string       `yaml:"name"`
	Request *RequestRule `yaml:"request,omitempty"`
	Log     string       `yaml:"log,omitempty"`     // count app log lines containing this text
	Screen  string       `yaml:"screen,omitempty"`  // Maestro flow run at the end of the window; passes if the flow passes
	Visible string       `yaml:"visible,omitempty"` // text that must be on the screen at the end of the window
	Hidden  string       `yaml:"hidden,omitempty"`  // text that must not be on the screen at the end of the window
	Count   string       `yaml:"count,omitempty"`   // for request and log rules
	Origin  string       `yaml:"origin,omitempty"`  // "prd" or "assumption": where the expected value came from
	Why     string       `yaml:"why,omitempty"`
}

type RequestRule struct {
	Method string `yaml:"method"`
	// Path without query. ${vars} are replaced; a "*" segment matches any
	// one segment (for ids the tool cannot know before the run).
	Path string `yaml:"path"`
	// Body, if set: count only requests whose body contains this text.
	Body string `yaml:"body,omitempty"`
}

// MatchPath reports whether a request path (without query) matches pattern.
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

func Load(path string) (*Check, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Check
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	abs, _ := filepath.Abs(path)
	c.Dir = filepath.Dir(abs)
	for i, r := range c.Rules {
		if r.IsScreen() {
			continue
		}
		if _, _, err := parseCount(r.Count); err != nil {
			return nil, fmt.Errorf("%s: rule %d: %w", path, i+1, err)
		}
	}
	return &c, nil
}

// EnvMap returns the step's env block as an ordered list of KEY=VALUE pairs.
func (s Step) EnvPairs() [][2]string {
	var out [][2]string
	if s.Env == nil {
		return nil
	}
	for i := 0; i+1 < len(s.Env.Content); i += 2 {
		out = append(out, [2]string{s.Env.Content[i].Value, s.Env.Content[i+1].Value})
	}
	return out
}

var varRe = regexp.MustCompile(`\$\{([A-Za-z0-9_.]+)\}`)

// Expand replaces ${name} with vars[name]. Unknown names are left as is.
func Expand(s string, vars map[string]string) string {
	return varRe.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := vars[m[2:len(m)-1]]; ok {
			return v
		}
		return m
	})
}

// ParseWait parses "15s", "500ms" or a bare number of seconds.
func ParseWait(s string) (time.Duration, error) {
	if n, err := strconv.Atoi(s); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	return time.ParseDuration(s)
}

func parseCount(expr string) (op string, n int, err error) {
	expr = strings.ReplaceAll(expr, " ", "")
	for _, o := range []string{"<=", ">=", "==", "<", ">"} {
		if strings.HasPrefix(expr, o) {
			n, err = strconv.Atoi(expr[len(o):])
			return o, n, err
		}
	}
	return "", 0, fmt.Errorf("count %q: want <=N, >=N, ==N, <N or >N", expr)
}

// CountOK reports whether actual satisfies a count expression like "<=2".
func CountOK(expr string, actual int) bool { return countOK(expr, actual) }

func countOK(expr string, actual int) bool {
	op, n, _ := parseCount(expr)
	switch op {
	case "<=":
		return actual <= n
	case ">=":
		return actual >= n
	case "==":
		return actual == n
	case "<":
		return actual < n
	case ">":
		return actual > n
	}
	return false
}

// VarNames returns the ${name} variables used in s.
func VarNames(s string) []string {
	var out []string
	for _, m := range varRe.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

// IsScreen reports whether the rule is judged on the screen, not counted.
func (r Rule) IsScreen() bool { return r.Screen != "" || r.Visible != "" || r.Hidden != "" }

// ShowsText reports whether text appears among the screen's element texts:
// the whole element text, or a part of it bounded by non-letters, so "2"
// does not match "12".
func ShowsText(elements []string, text string) bool {
	for _, el := range elements {
		for start := 0; ; {
			i := strings.Index(el[start:], text)
			if i < 0 {
				break
			}
			i += start
			end := i + len(text)
			if !wordChar(el, i-1, true) && !wordChar(el, end, false) {
				return true
			}
			start = i + 1
		}
	}
	return false
}

func wordChar(s string, i int, before bool) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	var r rune
	if before {
		r, _ = utf8.DecodeLastRuneInString(s[:i+1])
	} else {
		r, _ = utf8.DecodeRuneInString(s[i:])
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}
