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
	// CoreExtension marks a required core extension (installed default-on by provisioning, the dev server and the test harness).
	CoreExtension bool `json:"coreExtension"`
	Web           *struct {
		Entry  string   `json:"entry"`
		Styles []string `json:"styles"`
	} `json:"web"`
	Server *Server `json:"server"`
	// Contributes holds the contribution kinds core itself acts on; the rest stay in Raw for the shell.
	Contributes struct {
		DatasourceTypes []DatasourceType `json:"datasourceTypes"`
		QueryLanguages  []QueryLanguage  `json:"queryLanguages"`
	} `json:"contributes"`
	Raw json.RawMessage `json:"-"`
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
	return &m, nil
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
