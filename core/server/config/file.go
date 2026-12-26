package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type fileStamp struct {
	mod  time.Time
	size int64
}

func stampOf(path string) (fileStamp, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}, err
	}
	return fileStamp{fi.ModTime(), fi.Size()}, nil
}

// readFile loads a YAML or JSON config file and flattens it to dotted key names. Nested maps are walked until a
// registered key is found, so both "server: {addr: x}" and "server.addr: x" work. Unknown keys are errors.
func (c *Config) readFile(path string) (map[string]any, fileStamp, []Issue) {
	src := "config file " + path
	b, err := c.opts.ReadFile(path)
	if err != nil {
		return nil, fileStamp{}, []Issue{{Key: "config.file", Source: src, Message: err.Error()}}
	}
	stamp, _ := stampOf(path)
	var doc any
	if t := bytes.TrimSpace(b); len(t) == 0 {
		return map[string]any{}, stamp, nil
	} else if strings.EqualFold(filepath.Ext(path), ".json") || t[0] == '{' {
		dec := json.NewDecoder(bytes.NewReader(t))
		if err := dec.Decode(&doc); err != nil {
			return nil, stamp, []Issue{{Key: "config.file", Source: src, Message: "invalid JSON: " + err.Error()}}
		}
	} else if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, stamp, []Issue{{Key: "config.file", Source: src, Message: "invalid YAML: " + err.Error()}}
	}
	if doc == nil {
		return map[string]any{}, stamp, nil // only comments (a fresh starter file): no settings
	}
	root, ok := doc.(map[string]any)
	if !ok {
		return nil, stamp, []Issue{{Key: "config.file", Source: src, Message: "the top level must be a mapping of settings"}}
	}
	out := map[string]any{}
	var issues []Issue
	c.flatten("", root, out, &issues, src)
	return out, stamp, issues
}

func (c *Config) flatten(prefix string, m map[string]any, out map[string]any, issues *[]Issue, src string) {
	for name, v := range m {
		full := name
		if prefix != "" {
			full = prefix + "." + name
		}
		if k, ok := c.reg.Lookup(full); ok {
			if k.Bootstrap {
				*issues = append(*issues, Issue{Key: full, Source: src, Message: "cannot be set in the config file; use the flag or environment variable"})
				continue
			}
			out[full] = v
			continue
		}
		if sub, ok := v.(map[string]any); ok && c.hasPrefix(full+".") {
			c.flatten(full, sub, out, issues, src)
			continue
		}
		msg := "unknown setting"
		if s := c.reg.suggest(full); s != "" {
			msg += fmt.Sprintf(" (did you mean %s?)", s)
		}
		*issues = append(*issues, Issue{Key: full, Source: src, Message: msg})
	}
}

func (c *Config) hasPrefix(p string) bool {
	for _, k := range c.reg.Keys() {
		if strings.HasPrefix(k.Name, p) {
			return true
		}
	}
	return false
}
