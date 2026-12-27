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
	"nebula.dev/nebula/core/server/semver"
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
	// CoreExtension marks a required core extension (installed default-on by provisioning, the dev server and the test harness).
	CoreExtension bool `json:"coreExtension"`
	Web           *struct {
		Entry  string   `json:"entry"`
		Styles []string `json:"styles"`
	} `json:"web"`
	Server *Server `json:"server"`
	// Dependencies are the extensions this one needs (ADR 0001); core/server/extdeps resolves them.
	Dependencies []Dependency `json:"dependencies"`
	// Provides is what this extension offers other extensions: an interface version and extension points.
	Provides Provides `json:"provides"`
	// Contributes holds the contribution kinds core itself acts on; the rest stay in Raw for the shell.
	Contributes struct {
		DatasourceTypes []DatasourceType `json:"datasourceTypes"`
		QueryLanguages  []QueryLanguage  `json:"queryLanguages"`
		// Visualizations are the visualization types the extension provides (ADR 0002); core/server/viz serves them.
		Visualizations []Visualization `json:"visualizations"`
		// Points are contributions to extension points: point id -> contribution objects, validated against
		// the owner's Point.Schema by core/server/extdeps.
		Points map[string][]json.RawMessage `json:"points"`
	} `json:"contributes"`
	Raw json.RawMessage `json:"-"`
}

// Dependency is one entry of dependencies[]. Range matches the dependency's version, API its provides.apiVersion
// and Points the versions of the points it offers; empty means any. Optional dependencies never block anything.
type Dependency struct {
	ID       string            `json:"id"`
	Range    string            `json:"range"`
	API      string            `json:"api"`
	Points   map[string]string `json:"points"`
	Optional bool              `json:"optional"`
}

// Provides is the provides block of the manifest.
type Provides struct {
	APIVersion string  `json:"apiVersion"`
	Points     []Point `json:"points"`
}

// Point is an extension point the extension owns: other extensions contribute objects matching Schema.
type Point struct {
	ID               string          `json:"id"`
	Version          string          `json:"version"`
	Title            string          `json:"title"`
	Description      string          `json:"description"`
	Schema           json.RawMessage `json:"schema"`
	MaxContributions int             `json:"maxContributions"`
}

// MaxVizSchemaBytes caps optionsSchema and editorSchema of a visualization type (ADR 0002).
const MaxVizSchemaBytes = 64 * 1024

// Visualization is one entry of contributes.visualizations (ADR 0002). Schemas stay raw JSON: core validates size and
// that optionsSchema compiles, the shell and the panel editor interpret them.
type Visualization struct {
	ID            string            `json:"id"`
	Version       string            `json:"version"`
	Title         string            `json:"title"`
	Description   string            `json:"description,omitempty"`
	Icon          string            `json:"icon,omitempty"`
	Category      string            `json:"category,omitempty"`
	Aliases       []string          `json:"aliases,omitempty"`
	Engines       *VizEngines       `json:"engines,omitempty"`
	Accepts       []json.RawMessage `json:"accepts,omitempty"`
	OptionsSchema json.RawMessage   `json:"optionsSchema,omitempty"`
	EditorSchema  json.RawMessage   `json:"editorSchema,omitempty"`
	Capabilities  []string          `json:"capabilities,omitempty"`
	Interactions  []string          `json:"interactions,omitempty"`
	Preview       string            `json:"preview,omitempty"`
	SizeHint      json.RawMessage   `json:"sizeHint,omitempty"`
}

// VizEngines is the engines block of a visualization contribution.
type VizEngines struct {
	Viz string `json:"viz,omitempty"`
}

// QueryLanguage is one entry of contributes.queryLanguages (a language declared in data, see core/server/query.Spec).
type QueryLanguage struct {
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	Keywords     []string `json:"keywords"`
	Functions    []string `json:"functions"`
	StartsWith   []string `json:"startsWith"`
	Forbidden    []string `json:"forbidden"`
	LineComments []string `json:"lineComments"`
}

// DatasourceType is one entry of contributes.datasourceTypes. It maps one to one to connector.Descriptor.
type DatasourceType struct {
	ID               string          `json:"id"`
	Label            string          `json:"label"`
	ConfigSchema     json.RawMessage `json:"configSchema"`
	CredentialSchema json.RawMessage `json:"credentialSchema"`
	QuerySchema      json.RawMessage `json:"querySchema"`
	Capabilities     []string        `json:"capabilities"`
	QueryLanguages   []string        `json:"queryLanguages"`
	TestConnection   *bool           `json:"testConnection"`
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
	if err := m.validateGraphFields(); err != nil {
		return nil, fmt.Errorf("manifest invalid: %w", err)
	}
	return &m, nil
}

// validateGraphFields checks what the JSON Schema cannot: semver syntax, duplicates, self references and that
// point schemas compile. Resolving against other extensions is the job of core/server/extdeps.
func (m *Manifest) validateGraphFields() error {
	seen := map[string]bool{}
	for i, d := range m.Dependencies {
		if d.ID == m.ID {
			return fmt.Errorf("dependencies[%d]: an extension cannot depend on itself", i)
		}
		if seen[d.ID] {
			return fmt.Errorf("dependencies[%d]: %s is listed twice", i, d.ID)
		}
		seen[d.ID] = true
		for what, r := range map[string]string{"range": d.Range, "api": d.API} {
			if err := semver.ValidRange(r); err != nil {
				return fmt.Errorf("dependencies[%d].%s: %w", i, what, err)
			}
		}
		for pid, r := range d.Points {
			if err := semver.ValidRange(r); err != nil {
				return fmt.Errorf("dependencies[%d].points[%s]: %w", i, pid, err)
			}
		}
	}
	if m.Provides.APIVersion != "" {
		if _, err := semver.Parse(m.Provides.APIVersion); err != nil {
			return fmt.Errorf("provides.apiVersion: %w", err)
		}
	}
	pts := map[string]bool{}
	for i, p := range m.Provides.Points {
		if pts[p.ID] {
			return fmt.Errorf("provides.points[%d]: %s is declared twice", i, p.ID)
		}
		pts[p.ID] = true
		if _, err := semver.Parse(p.Version); err != nil {
			return fmt.Errorf("provides.points[%d].version: %w", i, err)
		}
		if _, err := CompilePointSchema(p.Schema); err != nil {
			return fmt.Errorf("provides.points[%d].schema: %w", i, err)
		}
	}
	return m.validateVisualizations()
}

// validateVisualizations checks what the JSON Schema cannot: unique ids, semver syntax, schema sizes and that
// optionsSchema compiles. Id clashes between extensions are checked at install (core/server/viz).
func (m *Manifest) validateVisualizations() error {
	seen := map[string]bool{}
	for i, v := range m.Contributes.Visualizations {
		at := fmt.Sprintf("contributes.visualizations[%d]", i)
		if seen[v.ID] {
			return fmt.Errorf("%s: id %s is declared twice", at, v.ID)
		}
		seen[v.ID] = true
		if _, err := semver.Parse(v.Version); err != nil {
			return fmt.Errorf("%s.version: %w", at, err)
		}
		if v.Engines != nil {
			if err := semver.ValidRange(v.Engines.Viz); err != nil {
				return fmt.Errorf("%s.engines.viz: %w", at, err)
			}
		}
		for name, raw := range map[string]json.RawMessage{"optionsSchema": v.OptionsSchema, "editorSchema": v.EditorSchema} {
			if len(raw) > MaxVizSchemaBytes {
				return fmt.Errorf("%s.%s is %d bytes, the limit is %d", at, name, len(raw), MaxVizSchemaBytes)
			}
		}
		if len(v.OptionsSchema) > 0 {
			if _, err := CompilePointSchema(v.OptionsSchema); err != nil {
				return fmt.Errorf("%s.optionsSchema: %w", at, err)
			}
		}
	}
	return nil
}

// CompilePointSchema compiles the JSON Schema of an extension point.
func CompilePointSchema(raw json.RawMessage) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("nebula://point.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("nebula://point.json")
}

func Load(dir string) (*Manifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

// Entry is an extension available to the server. Rev names the immutable content behind a URL: for scanned
// (local) entries it is the manifest version, for registry installs "<version>-<digest>", so two tenants that
// run the "same" version from different bytes can never be served each other's files.
type Entry struct {
	Manifest *Manifest
	Dir      string
	Rev      string
}

// Catalog holds the local registry (scanned from a directory, immutable after Scan) plus hot-loadable content
// from the extension store. All methods are safe for concurrent use.
type Catalog struct {
	mu      sync.RWMutex
	entries map[string]*Entry            // local registry by id
	content map[string]*Entry            // id + "/" + rev -> entry (store installs, content addressed)
	tenants map[string]map[string]string // tenant -> id -> rev of the store version that tenant runs
}

func newCatalog() *Catalog {
	return &Catalog{entries: map[string]*Entry{}, content: map[string]*Entry{}, tenants: map[string]map[string]string{}}
}

// NewCatalog returns an empty catalog.
func NewCatalog() *Catalog { return newCatalog() }

// Scan reads every <dir>/*/nebula.json. Broken extensions are reported but do not stop the others.
func Scan(dir string) (*Catalog, []error) {
	c := newCatalog()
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
		c.entries[m.ID] = &Entry{Manifest: m, Dir: p, Rev: m.Version}
	}
	return c, errs
}

// Get returns the local-registry entry for id (what the "local" store offers for install).
func (c *Catalog) Get(id string) (*Entry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e, ok := c.entries[id]
	return e, ok
}

// All returns local-registry entries sorted by id.
func (c *Catalog) All() []*Entry {
	c.mu.RLock()
	out := make([]*Entry, 0, len(c.entries))
	for _, e := range c.entries {
		out = append(out, e)
	}
	c.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Manifest.ID < out[j].Manifest.ID })
	return out
}

// Put makes store-installed content available by (id, rev) without restart. It never changes what any tenant
// runs: use Assign for that. Putting the same rev again replaces the entry.
func (c *Catalog) Put(e *Entry) error {
	if e == nil || e.Manifest == nil || e.Rev == "" || e.Dir == "" {
		return fmt.Errorf("catalog: entry needs manifest, rev and dir")
	}
	c.mu.Lock()
	c.content[e.Manifest.ID+"/"+e.Rev] = e
	c.mu.Unlock()
	return nil
}

// Remove forgets store content (and any tenant assignment pointing at it).
func (c *Catalog) Remove(id, rev string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.content, id+"/"+rev)
	for _, m := range c.tenants {
		if m[id] == rev {
			delete(m, id)
		}
	}
}

// Assign records that tenant runs store content (id, rev). It is per tenant: other tenants are unaffected.
func (c *Catalog) Assign(tenantID, id, rev string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tenants[tenantID] == nil {
		c.tenants[tenantID] = map[string]string{}
	}
	c.tenants[tenantID][id] = rev
}

// Unassign drops a tenant's store assignment (uninstall).
func (c *Catalog) Unassign(tenantID, id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.tenants[tenantID], id)
}

// Content returns store or local content by (id, rev); this is what asset URLs address.
func (c *Catalog) Content(id, rev string) (*Entry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if e, ok := c.content[id+"/"+rev]; ok {
		return e, true
	}
	if e, ok := c.entries[id]; ok && e.Rev == rev {
		return e, true
	}
	return nil, false
}

// ForTenant resolves what tenant runs for id at the installed version: its assigned store content when that
// matches the version, otherwise the local-registry entry with that version.
func (c *Catalog) ForTenant(tenantID, id, version string) (*Entry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if rev, ok := c.tenants[tenantID][id]; ok {
		if e, ok := c.content[id+"/"+rev]; ok && e.Manifest.Version == version {
			return e, true
		}
		return nil, false
	}
	if e, ok := c.entries[id]; ok && e.Manifest.Version == version {
		return e, true
	}
	return nil, false
}

func (m *Manifest) Matches(q string) bool {
	if q == "" {
		return true
	}
	q = strings.ToLower(q)
	hay := strings.ToLower(m.ID + " " + m.Name + " " + m.Description + " " + strings.Join(m.Keywords, " "))
	return strings.Contains(hay, q)
}
