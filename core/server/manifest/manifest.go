// Package manifest loads and validates nebula.json against the shared JSON Schema.
package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"nebula.dev/nebula/schema"
)

const FileName = "nebula.json"

type Manifest struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Publisher   string   `json:"publisher"`
	Categories  []string `json:"categories"`
	Keywords    []string `json:"keywords"`
	Permissions []string `json:"permissions"`
	Web         *struct {
		Entry  string   `json:"entry"`
		Styles []string `json:"styles"`
	} `json:"web"`
	Server *Server         `json:"server"`
	Raw    json.RawMessage `json:"-"`
}

// Server is the optional sandboxed server-side part (WASM). Zero limits mean host defaults.
type Server struct {
	Wasm   string `json:"wasm"`
	Limits struct {
		MemoryMb      int `json:"memoryMb"`
		TimeoutMs     int `json:"timeoutMs"`
		MaxResponseKb int `json:"maxResponseKb"`
		MaxConcurrent int `json:"maxConcurrent"`
	} `json:"limits"`
}

var (
	once     sync.Once
	compiled *jsonschema.Schema
	compErr  error
)

func compiledSchema() (*jsonschema.Schema, error) {
	once.Do(func() {
		c := jsonschema.NewCompiler()
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema.Manifest))
		if err != nil {
			compErr = err
			return
		}
		if err := c.AddResource("nebula://manifest.json", doc); err != nil {
			compErr = err
			return
		}
		compiled, compErr = c.Compile("nebula://manifest.json")
	})
	return compiled, compErr
}

// Parse validates raw manifest bytes and returns the manifest.
func Parse(raw []byte) (*Manifest, error) {
	sch, err := compiledSchema()
	if err != nil {
		return nil, fmt.Errorf("manifest schema: %w", err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("manifest is not valid JSON: %w", err)
	}
	if err := sch.Validate(inst); err != nil {
		return nil, fmt.Errorf("manifest invalid: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	m.Raw = append(json.RawMessage(nil), raw...)
	return &m, nil
}

func Load(dir string) (*Manifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

// Entry is an extension available in the local registry.
type Entry struct {
	Manifest *Manifest
	Dir      string
}

type Catalog struct{ entries map[string]*Entry }

// Scan reads every <dir>/*/nebula.json. Broken extensions are reported but do not stop the others.
func Scan(dir string) (*Catalog, []error) {
	c := &Catalog{entries: map[string]*Entry{}}
	var errs []error
	ds, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return c, nil
		}
		return c, []error{err}
	}
	for _, d := range ds {
		if !d.IsDir() {
			continue
		}
		p := filepath.Join(dir, d.Name())
		m, err := Load(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
			continue
		}
		if prev, dup := c.entries[m.ID]; dup {
			errs = append(errs, fmt.Errorf("%s: duplicate extension id %s (already at %s)", p, m.ID, prev.Dir))
			continue
		}
		c.entries[m.ID] = &Entry{Manifest: m, Dir: p}
	}
	return c, errs
}

func (c *Catalog) Get(id string) (*Entry, bool) { e, ok := c.entries[id]; return e, ok }

// All returns entries sorted by id.
func (c *Catalog) All() []*Entry {
	out := make([]*Entry, 0, len(c.entries))
	for _, e := range c.entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Manifest.ID < out[j].Manifest.ID })
	return out
}

func (m *Manifest) Matches(q string) bool {
	if q == "" {
		return true
	}
	q = strings.ToLower(q)
	hay := strings.ToLower(m.ID + " " + m.Name + " " + m.Description + " " + strings.Join(m.Keywords, " "))
	return strings.Contains(hay, q)
}
