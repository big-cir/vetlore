// Package config reads vetlore.properties files.
//
// Format: one "key = value" per line. Lines starting with '#' are comments,
// and " #" after a value starts a trailing comment. Relative paths are resolved
// against the directory of the properties file by Path.
package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	Dir    string // directory of the properties file
	File   string // the properties file (absolute path)
	values map[string]string
}

func Load(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	c := &Config{Dir: filepath.Dir(abs), File: abs, values: map[string]string{}}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("%s:%d: want 'key = value'", path, n)
		}
		if i := strings.Index(v, " #"); i >= 0 {
			v = v[:i]
		}
		c.values[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return c, sc.Err()
}

// Get returns the value for key, or "" when it is not set.
func (c *Config) Get(key string) string { return c.values[key] }

// Set overrides a value, for command-line flags.
func (c *Config) Set(key, value string) { c.values[key] = value }

// Require returns the value for key or an error naming the missing key.
func (c *Config) Require(key string) (string, error) {
	v := c.values[key]
	if v == "" {
		return "", fmt.Errorf("config: %s is not set", key)
	}
	return v, nil
}

// List splits a comma-separated value. Empty items are dropped.
func (c *Config) List(key string) []string {
	var out []string
	for _, s := range strings.Split(c.values[key], ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (c *Config) Int(key string, def int) int {
	if v, err := strconv.Atoi(c.values[key]); err == nil {
		return v
	}
	return def
}

func (c *Config) Bool(key string) bool {
	b, _ := strconv.ParseBool(c.values[key])
	return b
}

// Path resolves a path value relative to the properties file. URLs are returned as is.
func (c *Config) Path(key string) string { return c.Resolve(c.values[key]) }

func (c *Config) Resolve(p string) string {
	if p == "" || IsURL(p) || filepath.IsAbs(p) {
		return p
	}
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return filepath.Join(c.Dir, p)
}

func IsURL(s string) bool {
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "git@")
}
