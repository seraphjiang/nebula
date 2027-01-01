// Package manifest loads and validates nebula.json against the shared JSON Schema.
package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"nebula.dev/nebula/core/schemasafe"
	"nebula.dev/nebula/core/server/semver"
	"nebula.dev/nebula/core/server/when"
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
	// ActivationEvents says when the web code is needed (G5.1); empty means at boot. The shell reads it from the raw manifest; core only checks it.
	ActivationEvents []string `json:"activationEvents"`
	// CoreExtension marks a required core extension (installed default-on by provisioning, the dev server and the test harness).
	CoreExtension bool `json:"coreExtension"`
	Web           *struct {
		Entry     string   `json:"entry"`
		Styles    []string `json:"styles"`
		Isolation string   `json:"isolation"`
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
		// Notifications are channel types (X34.2a, ADR 0010): declarative adapters, core does the transport. Detectors are anomaly
		// detectors (pure compute). See notify.go.
		Notifications []Notification `json:"notifications"`
		Detectors     []Detector     `json:"detectors"`
		// Points are contributions to extension points: point id -> contribution objects, validated against
		// the owner's Point.Schema by core/server/extdeps.
		Points map[string][]json.RawMessage `json:"points"`
	} `json:"contributes"`
	Raw json.RawMessage `json:"-"`
	// readSize is the size of the manifest as it was read (Raw is smaller when the lenient reader clamped it) and navOver says which nav cap the lenient reader
	// clamped ("" when none). Only CheckInstallRules reads them (R198-03).
	readSize int
	navOver  string
	// Settings is contributes.settings parsed and validated (G9.1); nil when the extension declares none.
	Settings *SettingsSchema `json:"-"`
	// Objects is contributes.objects parsed and validated (G10.1); nil when the extension declares no kinds.
	Objects []*ObjectKind `json:"-"`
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
		c := schemasafe.NewCompiler()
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
func Parse(raw []byte) (*Manifest, error) { return parse(raw, true) }

// parse is Parse; checkName false skips the name-authority check, which is how a server restarting over an extension that was valid when installed
// loads it (R171-01).
func parse(raw []byte, checkName bool) (*Manifest, error) {
	// R197-01: every manifest has a size limit. An installed one over it (or over the nav caps) still loads: the nav is clamped and the event is logged once.
	if checkName && len(raw) > MaxManifestBytes {
		return nil, fmt.Errorf("manifest invalid: a manifest is at most %d KB (this one is %d KB)", MaxManifestBytes>>10, len(raw)>>10)
	}
	size, over := len(raw), ""
	if !checkName {
		raw, over = clampNav(raw)
	}
	m, err := parseJSON(raw, checkName)
	if err != nil {
		return nil, err
	}
	m.readSize, m.navOver = size, over // R198-03: what the install gate needs to judge a leniently read manifest (Raw is the clamped form)
	// R177-02b: an extension id is at most MaxExtensionIDLen characters, so no dialog, notice, key or list has to cope with a huge one. It is an install rule like
	// the name check: what is already installed under a longer id still loads (Scan and the store read it leniently) and the administrators get a notice.
	if checkName && len(m.ID) > MaxExtensionIDLen {
		return nil, fmt.Errorf("manifest invalid: id is %d characters, the limit is %d", len(m.ID), MaxExtensionIDLen)
	}
	return m, nil
}

// MaxExtensionIDLen is the longest extension id a new install may have (R177-02b).
const MaxExtensionIDLen = 80

func parseJSON(raw []byte, checkName bool) (*Manifest, error) {
	sch, err := compiledSchema()
	if err != nil {
		return nil, fmt.Errorf("manifest schema: %w", err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("manifest is not valid JSON: %w", err)
	}
	// R108-01: the core. prefix belongs to the shell's own topics and types; an extension id never starts with it (the schema says so too, this gives the clear message)
	if mm, ok := inst.(map[string]any); ok {
		if id, ok := mm["id"].(string); ok && strings.HasPrefix(strings.ToLower(id), "core.") {
			return nil, fmt.Errorf("manifest invalid: id %q starts with core., which is reserved for the shell; choose another id such as acme.%s", id, strings.TrimPrefix(strings.ToLower(id), "core."))
		}
	}
	if err := sch.Validate(inst); err != nil {
		return nil, fmt.Errorf("manifest invalid: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	m.Raw = append(json.RawMessage(nil), raw...)
	var sc struct {
		Contributes struct {
			Settings json.RawMessage `json:"settings"`
			Objects  json.RawMessage `json:"objects"`
		} `json:"contributes"`
	}
	if json.Unmarshal(raw, &sc) == nil {
		st, err := ParseSettings(sc.Contributes.Settings)
		if err != nil {
			return nil, fmt.Errorf("manifest invalid: %w", err)
		}
		m.Settings = st
		kinds, err := ParseObjects(sc.Contributes.Objects, m.ID)
		if err != nil {
			return nil, fmt.Errorf("manifest invalid: %w", err)
		}
		if len(kinds) > 0 && !slices.Contains(m.Permissions, "kv") {
			return nil, fmt.Errorf("manifest invalid: contributes.objects needs the \"kv\" permission (the objects are stored in the extension's own storage)")
		}
		m.Objects = kinds
	}
	if err := m.validateGraphFields(checkName); err != nil {
		return nil, fmt.Errorf("manifest invalid: %w", err)
	}
	if err := m.validateWhen(); err != nil {
		return nil, fmt.Errorf("manifest invalid: %w", err)
	}
	if checkName { // an install rule: what is already installed under an odd icon name still loads, and the shell shows its default icon (R195-01)
		if err := m.validateIcons(); err != nil {
			return nil, fmt.Errorf("manifest invalid: %w", err)
		}
	}
	return &m, nil
}

// validateGraphFields checks what the JSON Schema cannot: semver syntax, duplicates, self references and that
// point schemas compile. Resolving against other extensions is the job of core/server/extdeps.
func (m *Manifest) validateGraphFields(checkName bool) error {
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
	cmds, _ := m.Surfaces()
	for i, ev := range m.ActivationEvents { // G5.1: the schema checks the shape; the rest is what the shell could not decide alone
		if v, ok := strings.CutPrefix(ev, "onRoute:"); ok {
			for _, seg := range strings.Split(v, "/") { // a dot segment is a path the router would never give out
				if seg == "." || seg == ".." {
					return fmt.Errorf("activationEvents[%d]: the route %q has a dot segment", i, v)
				}
			}
		}
		if id, ok := strings.CutPrefix(ev, "onCommand:"); ok {
			// R184-01: a deferred extension is listed in the palette under this id before its code runs, so the id must be one it declares itself
			// (with a title) and one that is in its own namespace, or a manifest string could take another extension's command id.
			if !slices.Contains(cmds, id) {
				return fmt.Errorf("activationEvents[%d]: onCommand:%s must name a command the extension declares in contributes.commands", i, id)
			}
			// The namespace (and the onRoute tie) is decided at install by CheckSurfaceRules, not here: an extension that is already installed keeps loading (R185-02).
		}
	}
	if err := m.validateNotifications(); err != nil {
		return err
	}
	if err := m.validateDetectors(); err != nil {
		return err
	}
	if checkName && !IsReservedID(m.ID) && m.Name != "" { // R170-03: the name is the extension's own claim; only the first-party set may say it is the product
		if err := NameClaimsAuthority(m.Name); err != nil {
			return fmt.Errorf("name: %v", err)
		}
	}
	if err := m.validateFramePage(); err != nil {
		return err
	}
	if err := m.validateReservedPagesRoutes(); err != nil {
		return err
	}
	return m.validateVisualizations()
}

// Visualization limits enforced by validateVisualizations (the JSON Schema repeats them; the Go check is the one that
// cannot be skipped by a caller that parses without the schema).
const (
	MaxVizIDLen    = 100
	MaxVizTitleLen = 80
	MaxVizDescLen  = 400
	MaxVizAliases  = 32
	MaxVizAccepts  = 8
	// VizRenderPermission is what a pack that contributes visualization types must request: its code receives the
	// frames of every panel that renders with one of its types (ADR 0002 section 10, R41-02).
	VizRenderPermission = "viz:render"
)

var (
	vizIDRe    = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9-]+)+$`)
	vizAliasRe = regexp.MustCompile(`^[a-z0-9][a-z0-9:._-]*$`)
	vizCaps    = map[string]bool{"export-png": true, "export-svg": true, "export-csv": true, "brush": true, "click": true, "legend": true, "thresholds": true}
	vizInter   = map[string]bool{"filter": true, "timeRange": true, "hover": true, "select": true, "action": true, "options": true}
	vizCats    = map[string]bool{"": true, "basic": true, "time": true, "geo": true, "text": true, "builder": true, "experimental": true}
)

// SafeRelPath reports why p is not a plain relative path inside the extension (empty means fine): no scheme, no
// leading slash or backslash, no dot-dot segment, no NUL.
func SafeRelPath(p string) string {
	switch {
	case p == "":
		return "is empty"
	case strings.ContainsAny(p, "\\\x00"):
		return "contains a backslash or NUL"
	case strings.HasPrefix(p, "/"):
		return "must be relative"
	case strings.Contains(p, ":"):
		return "must not contain a scheme or colon"
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "must not contain .."
		}
	}
	return ""
}

// validateVisualizations checks what the JSON Schema cannot or must not be the only line of defence for: id format,
// uniqueness, semver syntax, lengths, alias rules, enums, path safety, schema sizes, that optionsSchema compiles
// (with file and network loaders denied) and that a pack requests viz:render. Clashes between extensions (ids, aliases)
// are checked at every install, update and rollback (core/server/viz CheckInstall).
func (m *Manifest) validateVisualizations() error {
	if len(m.Contributes.Visualizations) == 0 {
		return nil
	}
	if !slices.Contains(m.Permissions, VizRenderPermission) {
		return fmt.Errorf("contributes.visualizations needs the %q permission (the pack's code receives the data shown in panels of its types)", VizRenderPermission)
	}
	if m.Web != nil && m.Web.Entry != "" {
		if why := SafeRelPath(m.Web.Entry); why != "" {
			return fmt.Errorf("web.entry %s", why)
		}
	}
	ids := map[string]bool{}
	for _, v := range m.Contributes.Visualizations {
		ids[v.ID] = true
	}
	seen := map[string]bool{}
	aliasSeen := map[string]string{}
	for i, v := range m.Contributes.Visualizations {
		at := fmt.Sprintf("contributes.visualizations[%d]", i)
		if len(v.ID) > MaxVizIDLen || !vizIDRe.MatchString(v.ID) {
			return fmt.Errorf("%s.id %q must be dotted lower case (a.b.c) and at most %d characters", at, v.ID, MaxVizIDLen)
		}
		if seen[v.ID] {
			return fmt.Errorf("%s: id %s is declared twice", at, v.ID)
		}
		seen[v.ID] = true
		if n := len([]rune(v.Title)); n == 0 || n > MaxVizTitleLen {
			return fmt.Errorf("%s.title must be 1 to %d characters", at, MaxVizTitleLen)
		}
		if len([]rune(v.Description)) > MaxVizDescLen {
			return fmt.Errorf("%s.description is longer than %d characters", at, MaxVizDescLen)
		}
		if !vizCats[v.Category] {
			return fmt.Errorf("%s.category %q is not a known category", at, v.Category)
		}
		if _, err := semver.Parse(v.Version); err != nil {
			return fmt.Errorf("%s.version: %w", at, err)
		}
		if v.Engines != nil {
			if err := semver.ValidRange(v.Engines.Viz); err != nil {
				return fmt.Errorf("%s.engines.viz: %w", at, err)
			}
		}
		if len(v.Aliases) > MaxVizAliases {
			return fmt.Errorf("%s.aliases has %d entries, the limit is %d", at, len(v.Aliases), MaxVizAliases)
		}
		for _, al := range v.Aliases {
			switch {
			case len(al) > MaxVizIDLen || !vizAliasRe.MatchString(al):
				return fmt.Errorf("%s.aliases: %q is not a valid alias (lower case letters, digits and : . _ -, at most %d characters)", at, al, MaxVizIDLen)
			case ids[al]:
				return fmt.Errorf("%s.aliases: %q is the id of a type in this extension; an alias never equals a type id", at, al)
			case aliasSeen[al] != "":
				return fmt.Errorf("%s.aliases: %q is already an alias of %s", at, al, aliasSeen[al])
			}
			aliasSeen[al] = v.ID
		}
		if len(v.Accepts) > MaxVizAccepts {
			return fmt.Errorf("%s.accepts has %d entries, the limit is %d", at, len(v.Accepts), MaxVizAccepts)
		}
		for _, c := range v.Capabilities {
			if !vizCaps[c] {
				return fmt.Errorf("%s.capabilities: %q is not a known capability", at, c)
			}
		}
		for _, c := range v.Interactions {
			if !vizInter[c] {
				return fmt.Errorf("%s.interactions: %q is not a known interaction", at, c)
			}
		}
		if v.Preview != "" {
			if len(v.Preview) > 200 {
				return fmt.Errorf("%s.preview is longer than 200 characters", at)
			}
			if why := SafeRelPath(v.Preview); why != "" {
				return fmt.Errorf("%s.preview %s", at, why)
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

// CompilePointSchema compiles the JSON Schema of an extension point or a visualization type with every external
// loader denied.
func CompilePointSchema(raw json.RawMessage) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	c := schemasafe.NewCompiler()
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

// ParseLenient is Parse for what is already installed (see LoadLenient).
func ParseLenient(raw []byte) (*Manifest, error) { return parse(raw, false) }

// LoadLenient is Load for what is already installed: the name-authority check is skipped, because the name was valid when it was installed (R171-01).
func LoadLenient(dir string) (*Manifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		return nil, err
	}
	return parse(raw, false)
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
	dropped []Dropped                    // entries Scan or a later Put refused to keep (R171-01)
	onDrop  func(Dropped)
}

// Dropped records an extension the catalog would not keep, so an administrator is told instead of it silently missing. Reason is for logs only; it can
// quote manifest text and is not put into a notice.
//
// R172-03: ID is the extension's own id (read from its manifest; empty when the manifest could not be read, so the notice says "an extension directory" and
// never repeats a directory name). Tenants are the workspaces that ran it; Local says it came from the server's own extension directory, which every
// workspace sees; with neither, only the log hears of it (a staged version nobody runs). Duplicate says another copy with the same id did load, so there
// is nothing missing to tell anyone. Version distinguishes two different drops of one id.
type Dropped struct {
	ID, Dir, Reason, Version string
	Category                 string // a fixed word for the kind of problem (DropCategory): the stable part of a notice key, which the reason text is not
	Tenants                  []string
	Local, Duplicate         bool
	// Loaded says the extension IS loaded and runs; the entry is a warning, not a drop (R177-02b: an installed id longer than MaxExtensionIDLen).
	Loaded bool
}

// DropCategory names the kind of problem in err with a fixed word: schema (the JSON or the schema), name, title, route, package or manifest. Error texts
// are not stable (the schema validator lists its findings in map order), so a notice key is built from the category, never the text (R173-02).
func DropCategory(err error) string {
	if err == nil {
		return "manifest"
	}
	m := err.Error()
	switch {
	case strings.Contains(m, "jsonschema validation failed") || strings.Contains(m, "not valid JSON") || strings.Contains(m, "manifest schema"):
		return "schema"
	case strings.Contains(m, "name:"):
		return "name"
	case strings.Contains(m, ".title"):
		return "title"
	case strings.Contains(m, ".route") || strings.Contains(m, "/pages"):
		return "route"
	case strings.Contains(m, "package") || strings.Contains(m, "digest") || strings.Contains(m, "hash list") || strings.Contains(m, "archive"):
		return "package"
	}
	return "manifest"
}

// RecordDrop adds a drop found outside Scan (the extension store failing to restore a version) and calls the drop handler, if one is set.
func (c *Catalog) RecordDrop(d Dropped) {
	c.mu.Lock()
	c.dropped = append(c.dropped, d)
	h := c.onDrop
	c.mu.Unlock()
	if h != nil {
		h(d)
	}
}

// rawID reads the id of a manifest that failed to load, only when it is a plain extension id.
func rawID(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		return ""
	}
	var v struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(b, &v) != nil || len(v.ID) > 80 {
		return ""
	}
	for _, r := range v.ID {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
			return ""
		}
	}
	return v.ID
}

// Dropped returns what Scan and later Puts refused to keep.
func (c *Catalog) Dropped() []Dropped {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]Dropped(nil), c.dropped...)
}

// OnDrop sets the function called for an entry dropped after Scan (a first-party Put that reserves a title an installed extension already uses).
func (c *Catalog) OnDrop(f func(Dropped)) {
	c.mu.Lock()
	c.onDrop = f
	c.mu.Unlock()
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
		m, err := LoadLenient(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
			c.dropped = append(c.dropped, Dropped{ID: rawID(p), Dir: p, Reason: err.Error(), Category: DropCategory(err), Local: true})
			continue
		}
		if prev, dup := c.entries[m.ID]; dup {
			errs = append(errs, fmt.Errorf("%s: duplicate extension id %s (already at %s)", p, m.ID, prev.Dir))
			c.dropped = append(c.dropped, Dropped{ID: m.ID, Dir: p, Reason: "duplicate extension id", Category: "duplicate", Duplicate: true, Local: true})
			continue
		}
		c.entries[m.ID] = &Entry{Manifest: m, Dir: p, Rev: m.Version}
		if len(m.ID) > MaxExtensionIDLen { // loads, and the administrators are told (R177-02b)
			c.dropped = append(c.dropped, Dropped{ID: m.ID, Dir: p, Reason: "extension id is longer than the install limit", Category: "id-length", Version: m.Version, Local: true, Loaded: true})
		}
	}
	// R169-02, R170-02: the first-party names are the ones this server really has. They are reserved in a first pass over everything that loaded, and
	// only then is each other extension held to them, so the result never depends on the order the directory is read in.
	ids := make([]string, 0, len(c.entries))
	for id, e := range c.entries {
		ids = append(ids, id)
		if IsReservedID(id) {
			reserveFirstPartyTitles(e.Manifest.Raw)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		e := c.entries[id]
		if IsReservedID(id) {
			continue
		}
		if err := e.Manifest.validateFramePage(); err != nil {
			errs = append(errs, fmt.Errorf("%s: manifest invalid: %w", e.Dir, err))
			c.dropped = append(c.dropped, Dropped{ID: id, Dir: e.Dir, Reason: err.Error(), Category: DropCategory(err), Version: e.Rev, Local: true})
			delete(c.entries, id)
		}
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
	if IsReservedID(e.Manifest.ID) { // a first-party extension installed from the store reserves its names too
		reserveFirstPartyTitles(e.Manifest.Raw)
	}
	c.mu.Lock()
	c.content[e.Manifest.ID+"/"+e.Rev] = e
	var gone []Dropped
	if IsReservedID(e.Manifest.ID) { // R171-04: the titles just reserved may be ones an installed third-party extension already shows
		gone = c.revalidateLocked()
	}
	h := c.onDrop
	c.mu.Unlock()
	if h != nil {
		for _, d := range gone {
			h(d)
		}
	}
	return nil
}

// revalidateLocked holds every installed third-party entry to the framed-page rules again and removes (and records) the ones that fail. c.mu is held.
func (c *Catalog) revalidateLocked() []Dropped {
	var gone []Dropped
	for id, e := range c.entries {
		if !IsReservedID(id) {
			if err := e.Manifest.validateFramePage(); err != nil {
				gone = append(gone, Dropped{ID: id, Dir: e.Dir, Reason: err.Error(), Category: DropCategory(err), Version: e.Rev, Local: true})
				delete(c.entries, id)
			}
		}
	}
	for key, e := range c.content {
		if id := e.Manifest.ID; !IsReservedID(id) {
			if err := e.Manifest.validateFramePage(); err != nil {
				d := Dropped{ID: id, Dir: e.Dir, Reason: err.Error(), Category: DropCategory(err), Version: e.Rev}
				delete(c.content, key)
				for tn, m := range c.tenants {
					if m[id] == e.Rev {
						delete(m, id)
						d.Tenants = append(d.Tenants, tn)
					}
				}
				sort.Strings(d.Tenants)
				gone = append(gone, d)
			}
		}
	}
	sort.Slice(gone, func(i, j int) bool { return gone[i].ID < gone[j].ID })
	c.dropped = append(c.dropped, gone...)
	return gone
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

// ContentFor returns the content addressed by (id, rev) only when the tenant runs it: it is the rev assigned to the
// tenant, or (no assignment for that id) the local-registry entry with that rev. Everything else, including content
// that only another tenant has installed, is absent. This is what authenticated asset serving uses (S-001).
func (c *Catalog) ContentFor(tenantID, id, rev string) (*Entry, bool) {
	if tenantID == "" {
		return nil, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if assigned, ok := c.tenants[tenantID][id]; ok {
		if assigned != rev {
			return nil, false
		}
		e, ok := c.content[id+"/"+rev]
		return e, ok
	}
	if e, ok := c.entries[id]; ok && e.Rev == rev {
		return e, true
	}
	return nil, false
}

// ForTenant resolves what tenant runs for id at the installed version: its assigned store content when that
// matches the version, otherwise the local-registry entry with that version.
// IsLocal reports whether e is an entry of the local registry (the operator's own extension directory), as opposed to
// content installed through the extension store.
func (c *Catalog) IsLocal(e *Entry) bool {
	if e == nil || e.Manifest == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.entries[e.Manifest.ID] == e
}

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

// VizOnlyJSON reports whether a raw manifest contributes visualization types and nothing else (R49-01): no other contribution kind
// (nav items, commands, points, datasource types, ...) and no extension points it owns. Only such a pack may run in the sandbox frame;
// an extension with any other contribution is activated in the shell realm with the person's full session, so its viz types must not be
// reported as sandboxed. The server decides here; the browser follows the verdict. Unparseable input is not viz only (fail closed).
func VizOnlyJSON(raw []byte) bool {
	var m struct {
		Contributes map[string]json.RawMessage `json:"contributes"`
		Provides    struct {
			Points []json.RawMessage `json:"points"`
		} `json:"provides"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	if len(m.Provides.Points) > 0 {
		return false
	}
	_, has := m.Contributes["visualizations"]
	for k := range m.Contributes {
		if k != "visualizations" {
			return false
		}
	}
	return has
}

// ValidPermission reports whether p is a permission string the manifest schema accepts in `permissions`. The permission to operation map of the
// API spec (x-nebula-ext-permission, X32.2c) is checked against it, so the map cannot name a grant no extension can hold.
func ValidPermission(p string) bool {
	var probe struct {
		Items struct {
			Pattern string `json:"pattern"`
		} `json:"items"`
	}
	var doc struct {
		Properties struct {
			Permissions json.RawMessage `json:"permissions"`
		} `json:"properties"`
	}
	if json.Unmarshal(schema.Manifest, &doc) != nil || json.Unmarshal(doc.Properties.Permissions, &probe) != nil || probe.Items.Pattern == "" {
		return false
	}
	re, err := regexp.Compile(probe.Items.Pattern)
	return err == nil && re.MatchString(p)
}

// PageFrameJSON is the server's verdict (G3.1, X32.2b) that an extension's web part runs in a sandboxed frame as a page: `web.isolation` is
// "iframe", it has a web entry, and it contributes navigation entries, panels, commands and nothing else (no points, topbar items, agent parts,
// data source types or visualizations, and it owns no extension point); it has at least one navigation entry or one panel (G3.1 slice 3: a
// panel of the agent side panel drawn in the same frame). Unparseable input is not a frame page (fail closed). The browser never infers this
// from the manifest; it follows the verdict (Extension.pageFrame).
func PageFrameJSON(raw []byte) bool {
	var m struct {
		Web struct {
			Entry     string `json:"entry"`
			Isolation string `json:"isolation"`
		} `json:"web"`
		Contributes map[string]json.RawMessage `json:"contributes"`
		Provides    struct {
			Points []json.RawMessage `json:"points"`
		} `json:"provides"`
	}
	if json.Unmarshal(raw, &m) != nil || m.Web.Isolation != "iframe" || m.Web.Entry == "" || len(m.Provides.Points) > 0 {
		return false
	}
	_, nav := m.Contributes["nav"]
	_, panels := m.Contributes["panels"]
	for k := range m.Contributes {
		if k != "nav" && k != "commands" && k != "panels" { // G3.1 slice 2: commands run the page's own code through the frame; slice 3: so do panels
			return false
		}
	}
	return nav || panels
}

// vizOnlyJSON is the X32.2 kind that already runs in a frame: a visualization pack (contributes.visualizations and nothing else).
func vizOnlyJSON(raw []byte) bool {
	var m struct {
		Contributes map[string]json.RawMessage `json:"contributes"`
		Provides    struct {
			Points []json.RawMessage `json:"points"`
		} `json:"provides"`
	}
	if json.Unmarshal(raw, &m) != nil || len(m.Provides.Points) > 0 {
		return false
	}
	_, has := m.Contributes["visualizations"]
	for k := range m.Contributes {
		if k != "visualizations" {
			return false
		}
	}
	return has
}

// validateFramePage refuses, at install, an extension that asks for web.isolation "iframe" but is more than a page: the frame host runs pages
// only so far, and running the rest in the shell realm anyway would make the declared isolation a lie. Split the extension: its pages in one
// package with isolation iframe, the rest in another.
func (m *Manifest) validateFramePage() error {
	if m.Web == nil || m.Web.Isolation != "iframe" {
		return nil
	}
	if raw := m.Raw; len(raw) > 0 && PageFrameJSON(raw) {
		if err := framePageNavProblems(m.ID, raw); err != nil {
			return err
		}
	}
	if raw := m.Raw; len(raw) > 0 && !PageFrameJSON(raw) && !vizOnlyJSON(raw) {
		return errors.New(`web.isolation "iframe" runs pages and panels (contributes.nav, contributes.panels and contributes.commands only) or visualization packs (contributes.visualizations only) in a sandboxed frame, with no other contribution (no topbar items, points, agent parts or data source types, and no provided extension points); split the extension`)
	}
	return nil
}

// Framed pages (R167-01, R167-02): the navigation data of an untrusted page crosses into the shell realm, so it is held to one narrow rule.
// Every route lives under the prefix the extension owns, /pages/<its id> (an id is unique, so two extensions can never collide and no framed
// page can take the place of a shell route such as /, /settings or /admin/extensions; a pattern segment, a scheme, // and dot segments cannot
// match). Titles are short and never copy a first-party name, there are few entries, and the manifest is small.
const (
	MaxFramePageManifestBytes = 64 << 10
	MaxFramePageNav           = 8
	MaxFramePageTitle         = 40
)

// FramePagePrefix is the route prefix a framed page owns.
func FramePagePrefix(id string) string { return "/pages/" + id }

// FrameRouteOK reports whether route is the prefix of extension id or a path under it of at most three lowercase segments.
func FrameRouteOK(id, route string) bool {
	if id == "" {
		return false
	}
	pre := FramePagePrefix(id)
	if !strings.HasPrefix(route, pre) {
		return false
	}
	rest := route[len(pre):]
	if rest == "" {
		return true
	}
	segs := strings.Split(rest[1:], "/")
	if rest[0] != '/' || len(segs) > 3 {
		return false
	}
	for _, g := range segs {
		if !frameSegment.MatchString(g) {
			return false
		}
	}
	return true
}

var (
	frameSegment = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	frameNavID   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	// first-party titles a framed page may not copy (case folded, trimmed): the shell's own navigation and the names of its first-party pages
	reservedNavTitles = map[string]bool{"home": true, "settings": true, "extensions": true, "my extensions": true, "publish extensions": true, "access": true, "help": true,
		"feedback": true, "notices": true, "workflows": true, "jobs": true, "data sources": true, "dashboards": true, "explorer": true, "metrics": true, "traces": true,
		"alerting": true, "audit log": true, "audit": true, "security": true, "admin": true, "administration": true, "account": true, "sign in": true, "sign out": true,
		"log in": true, "log out": true, "login": true, "logout": true, "store": true, "integrations": true, "webhooks": true, "tokens": true, "agent": true, "workspace": true, "search": true, "migration": true, "sample data": true, "send feedback": true}
)

var (
	reservedMu        sync.RWMutex
	reservedSkeletons = func() map[string]bool {
		m := map[string]bool{}
		for t := range reservedNavTitles {
			m[titleSkeleton(t)] = true
		}
		return m
	}()
)

// maxReservedTitles bounds what first-party manifests can add (a first-party manifest is trusted, a bug is not).
const maxReservedTitles = 2000

// ReserveTitles adds first-party navigation names to the set a framed page may not copy (R169-02).
func ReserveTitles(titles ...string) {
	reservedMu.Lock()
	defer reservedMu.Unlock()
	for _, t := range titles {
		if k := titleSkeleton(t); k != "" && len(reservedSkeletons) < maxReservedTitles {
			reservedSkeletons[k] = true
		}
	}
}

// reserveFirstPartyTitles reads the navigation and topbar titles of a first-party manifest.
func reserveFirstPartyTitles(raw []byte) {
	var v struct {
		Contributes struct {
			Nav []struct {
				Title string `json:"title"`
			} `json:"nav"`
			Topbar []struct{ Title, Label string } `json:"topbar"`
		} `json:"contributes"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return
	}
	var ts []string
	for _, n := range v.Contributes.Nav {
		ts = append(ts, n.Title)
	}
	for _, n := range v.Contributes.Topbar {
		ts = append(ts, n.Title, n.Label)
	}
	ReserveTitles(ts...)
}

// ReservedNavTitle reports whether title reads as a first-party navigation name: its confusable skeleton (no case, spacing, punctuation, accents or
// look-alike letters, R168-04) is one of the names'.
func ReservedNavTitle(title string) bool {
	reservedMu.RLock()
	defer reservedMu.RUnlock()
	if reservedSkeletons[titleSkeleton(title)] {
		return true
	}
	// R171-03: a mark inside a word ("Sett.ngs", "Aud.t") is one edit from a first-party title of five or more letters
	if sk := skeletonOf(title, true); strings.Contains(sk, ".") {
		plain := titleSkeleton(title) // R172-05: with every mark dropped too, so two marks ("Se.tt.ngs") are one edit as well
		for rs := range reservedSkeletons {
			if len([]rune(rs)) >= 5 && (editDistanceAtMostOne(sk, rs) || editDistanceAtMostOne(plain, rs)) {
				return true
			}
		}
	}
	return false
}

func framePageNavProblems(id string, raw []byte) error {
	var nm struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &nm) == nil && nm.Name != "" {
		if err := ValidFrameName(nm.Name); err != nil { // R169-03: the shell shows it in the third-party bar
			return fmt.Errorf("name: %v", err)
		}
	}
	if len(raw) > MaxFramePageManifestBytes {
		return fmt.Errorf("a framed page manifest is at most %d KB (this one is %d KB)", MaxFramePageManifestBytes>>10, len(raw)>>10)
	}
	var m struct {
		Contributes struct {
			Nav []struct {
				ID      string `json:"id"`
				Title   string `json:"title"`
				Route   string `json:"route"`
				Section string `json:"section"`
			} `json:"nav"`
			Commands []struct {
				ID    string `json:"id"`
				Title string `json:"title"`
				When  string `json:"when"`
			} `json:"commands"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	if err := frameCommandProblems(m.Contributes.Commands, raw); err != nil {
		return err
	}
	panels, err := framePanelProblems(raw)
	if err != nil {
		return err
	}
	if n := len(m.Contributes.Nav); (n == 0 && panels == 0) || n > MaxFramePageNav {
		return fmt.Errorf("a framed extension declares up to %d navigation entries and at least one navigation entry or panel (this one has %d entries and %d panels)", MaxFramePageNav, n, panels)
	}
	routes, ids := map[string]bool{}, map[string]bool{}
	for i, n := range m.Contributes.Nav {
		if !FrameRouteOK(id, n.Route) {
			return fmt.Errorf("contributes.nav[%d].route %q: a framed page owns %s and paths of up to three lowercase segments under it, nothing else", i, truncate(n.Route, 60), FramePagePrefix(id))
		}
		if routes[n.Route] {
			return fmt.Errorf("contributes.nav[%d].route %q is declared twice", i, n.Route)
		}
		routes[n.Route] = true
		if !frameNavID.MatchString(n.ID) || ids[n.ID] {
			return fmt.Errorf("contributes.nav[%d].id %q: use a unique lowercase id of up to 64 characters", i, truncate(n.ID, 60))
		}
		ids[n.ID] = true
		if err := ValidFrameTitle(n.Title); err != nil {
			return fmt.Errorf("contributes.nav[%d].title: %v", i, err)
		}
		if err := TitleClaimsAuthority(n.Title); err != nil {
			return fmt.Errorf("contributes.nav[%d].title: %v", i, err)
		}
		if ReservedNavTitle(n.Title) || titleSkeleton(n.Title) == "" {
			return fmt.Errorf("contributes.nav[%d].title: it must not read as the name of a first-party page, or be blank", i)
		}
		if sec := strings.ToLower(strings.TrimSpace(n.Section)); sec != "" && sec != "apps" {
			return fmt.Errorf("contributes.nav[%d].section: a framed page is listed under Apps", i)
		}
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// validateWhen checks the syntax of every `when` condition (G6.1): contributes.nav, contributes.topbar and contributes.commands. The grammar is
// core/server/when, the twin of packages/sdk/src/when.ts. Only syntax is checked here; the shell evaluates the condition against what the page knows.
func (m *Manifest) validateWhen() error {
	var c struct {
		Contributes struct {
			Nav      []map[string]any `json:"nav"`
			Topbar   []map[string]any `json:"topbar"`
			Commands []map[string]any `json:"commands"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(m.Raw, &c); err != nil {
		return nil // the shape is the JSON Schema's job
	}
	for kind, list := range map[string][]map[string]any{"nav": c.Contributes.Nav, "topbar": c.Contributes.Topbar, "commands": c.Contributes.Commands} {
		for i, e := range list {
			src, ok := e["when"].(string)
			if !ok {
				if _, has := e["when"]; has {
					return fmt.Errorf("contributes.%s[%d].when must be text", kind, i)
				}
				continue
			}
			if err := when.Check(src); err != nil {
				return fmt.Errorf("contributes.%s[%d].when: %w", kind, i, err)
			}
		}
	}
	return nil
}

// validateReservedPagesRoutes reserves the /pages/ route space for framed pages (R168-05): a framed page owns /pages/<its id> (FrameRouteOK), so an
// extension that is not a framed page may not declare a navigation route there, whatever the case. That would make the two extensions fight over one
// route, and the loser would be the page that did nothing wrong.
func (m *Manifest) validateReservedPagesRoutes() error {
	raw := m.Raw
	if len(raw) == 0 || PageFrameJSON(raw) {
		return nil
	}
	var v struct {
		Contributes struct {
			Nav []struct {
				Route string `json:"route"`
			} `json:"nav"`
		} `json:"contributes"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	for i, n := range v.Contributes.Nav {
		if first := routeFirstSegment(n.Route); strings.HasPrefix(first, ":") || strings.HasPrefix(first, "*") { // R170-04: the router reads `:a` as any one segment, so `/:a/x.y` answers /pages/x.y
			return fmt.Errorf("contributes.nav[%d].route %q: the first segment of a route is a name, not a parameter or a wildcard", i, truncate(n.Route, 60))
		} else if first == "pages" {
			return fmt.Errorf("contributes.nav[%d].route %q: /pages is reserved for pages that run in a sandboxed frame (web.isolation \"iframe\")", i, truncate(n.Route, 60))
		}
	}
	return nil
}

// routeFirstSegment is the first path segment of a route the way the shell's router reads it: lower case, the query and fragment dropped, a backslash
// is a slash, empty and `.` segments vanish and `..` removes the segment before it (R169-04: `//pages/x` and `/a/../pages/x` are /pages/x).
func routeFirstSegment(route string) string {
	r := strings.ToLower(strings.TrimSpace(route))
	if i := strings.IndexAny(r, "?#"); i >= 0 {
		r = r[:i]
	}
	var out []string
	for _, seg := range strings.Split(strings.ReplaceAll(r, "\\", "/"), "/") {
		switch seg {
		case "", ".":
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, seg)
		}
	}
	if len(out) == 0 {
		return ""
	}
	return out[0]
}

// MaxFrameCommands bounds the commands a framed page declares.
const MaxFrameCommands = 8

// frameCommandProblems checks contributes.commands of a framed page (G3.1 slice 2): only id, title and when are allowed (a command takes no
// input and no keybinding, and carries no run function, the page's own code runs it in the frame), ids are unique lowercase, titles follow the
// same wording rules as navigation titles, and `when` must parse.
func frameCommandProblems(cmds []struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	When  string `json:"when"`
}, raw []byte) error {
	if len(cmds) == 0 {
		return nil
	}
	if len(cmds) > MaxFrameCommands {
		return fmt.Errorf("a framed page declares at most %d commands (this one has %d)", MaxFrameCommands, len(cmds))
	}
	var loose struct {
		Contributes struct {
			Commands []map[string]json.RawMessage `json:"commands"`
		} `json:"contributes"`
	}
	_ = json.Unmarshal(raw, &loose)
	seen := map[string]bool{}
	for i, c := range cmds {
		for k := range loose.Contributes.Commands[i] {
			if k != "id" && k != "title" && k != "when" {
				return fmt.Errorf("contributes.commands[%d].%s: a framed page command has only an id, a title and an optional when", i, truncate(k, 40))
			}
		}
		if !frameNavID.MatchString(c.ID) || seen[c.ID] {
			return fmt.Errorf("contributes.commands[%d].id %q: use a unique lowercase id of up to 64 characters", i, truncate(c.ID, 60))
		}
		// R173-01: the shell registers a framed command as <extension>/<command>, and a slash is outside this charset; the first-party prefixes are
		// refused so a framed command can never read as, or be mistaken for, one of the shell's or a first-party extension's own
		if low := strings.ToLower(c.ID); strings.HasPrefix(low, "nebula.") || strings.HasPrefix(low, "core.") || low == "nebula" || low == "core" {
			return fmt.Errorf("contributes.commands[%d].id %q: ids starting with nebula. or core. belong to first-party commands", i, truncate(c.ID, 60))
		}
		seen[c.ID] = true
		if err := ValidFrameTitle(c.Title); err != nil {
			return fmt.Errorf("contributes.commands[%d].title: %v", i, err)
		}
		if err := TitleClaimsAuthority(c.Title); err != nil {
			return fmt.Errorf("contributes.commands[%d].title: %v", i, err)
		}
		if DestructiveCommandTitle(c.Title) {
			return fmt.Errorf("contributes.commands[%d].title: a framed page may not word a command as a deletion (delete, erase, wipe, purge, destroy, truncate, revoke, uninstall, overwrite, shutdown, or remove, clear, drop, reset, disable, format followed by all, data, tables, workspace and the like); this is advice, not protection: the shell asks the person the first time a command runs", i)
		}
		if ReservedNavTitle(c.Title) || titleSkeleton(c.Title) == "" {
			return fmt.Errorf("contributes.commands[%d].title: it must not read as the name of a first-party page, or be blank", i)
		}
	}
	return nil
}

// MaxFramePanels bounds the panels a framed extension declares.
const MaxFramePanels = 4

// framePanelProblems checks contributes.panels of a framed extension (G3.1 slice 3) and returns how many it declares. A panel is data the shell reads
// before any of the extension's code runs: an id, a title and the slot. Only the one slot the shell hosts is accepted ("sidebar", the agent side
// panel); the shell keys it "<extension>/<panel>" (the slash is outside the id charset, as for framed commands, R173-01), so a panel id can never be or
// shadow another extension's or a first-party panel. The id may not sit in a reserved namespace (R188-01) and the title follows the navigation title
// rules (it is shown in the dock header and the palette, always with the third-party marker the shell adds).
func framePanelProblems(raw []byte) (int, error) {
	var loose struct {
		Contributes struct {
			Panels json.RawMessage `json:"panels"`
		} `json:"contributes"`
	}
	if json.Unmarshal(raw, &loose) != nil || len(loose.Contributes.Panels) == 0 || string(loose.Contributes.Panels) == "null" {
		return 0, nil
	}
	var panels []map[string]json.RawMessage
	if err := json.Unmarshal(loose.Contributes.Panels, &panels); err != nil {
		return 0, errors.New("contributes.panels: a list of {id, title, slot}")
	}
	if len(panels) > MaxFramePanels {
		return 0, fmt.Errorf("a framed extension declares at most %d panels (this one has %d)", MaxFramePanels, len(panels))
	}
	seen := map[string]bool{}
	for i, p := range panels {
		for k := range p {
			if k != "id" && k != "title" && k != "slot" {
				return 0, fmt.Errorf("contributes.panels[%d].%s: a framed panel has only an id, a title and a slot", i, truncate(k, 40))
			}
		}
		var id, title, slot string
		if json.Unmarshal(p["id"], &id) != nil || json.Unmarshal(p["title"], &title) != nil || json.Unmarshal(p["slot"], &slot) != nil {
			return 0, fmt.Errorf("contributes.panels[%d]: id, title and slot are text", i)
		}
		if slot != "sidebar" {
			return 0, fmt.Errorf("contributes.panels[%d].slot %q: a framed panel is shown in the agent side panel (slot \"sidebar\"); the shell hosts no other slot yet", i, truncate(slot, 40))
		}
		if !frameNavID.MatchString(id) || seen[id] {
			return 0, fmt.Errorf("contributes.panels[%d].id %q: use a unique lowercase id of up to 64 characters", i, truncate(id, 60))
		}
		if ReservedNamespace(id) {
			return 0, fmt.Errorf("contributes.panels[%d].id %q: ids starting with nebula. or core. belong to the platform", i, truncate(id, 60))
		}
		seen[id] = true
		if err := ValidFrameTitle(title); err != nil {
			return 0, fmt.Errorf("contributes.panels[%d].title: %v", i, err)
		}
		if err := TitleClaimsAuthority(title); err != nil {
			return 0, fmt.Errorf("contributes.panels[%d].title: %v", i, err)
		}
		if ReservedNavTitle(title) || titleSkeleton(title) == "" {
			return 0, fmt.Errorf("contributes.panels[%d].title: it must not read as the name of a first-party page, or be blank", i)
		}
	}
	return len(panels), nil
}

// Surfaces returns the command ids (contributes.commands) and the canonical page routes (contributes.nav, CanonRoute) this manifest declares. The shell lists
// and opens these before the extension's code runs, so two extensions must not declare the same one (R184-01, extensions.Service.CheckSurfaceClash).
func (m *Manifest) Surfaces() (commands, routes []string) {
	commands, raw := m.rawSurfaces()
	if PageFrameJSON(m.Raw) {
		commands = nil // a framed page's commands are keyed "<extension>/<command>" by the shell, so their ids cannot meet another extension's
	}
	for _, r := range raw {
		routes = append(routes, CanonRoute(r))
	}
	return commands, routes
}

func (m *Manifest) rawSurfaces() (commands, routes []string) {
	var c struct {
		Contributes struct {
			Commands []struct {
				ID string `json:"id"`
			} `json:"commands"`
			Nav []struct {
				Route string `json:"route"`
			} `json:"nav"`
			Routes []string `json:"routes"`
		} `json:"contributes"`
	}
	if json.Unmarshal(m.Raw, &c) != nil {
		return nil, nil
	}
	for _, x := range c.Contributes.Commands {
		if x.ID != "" {
			commands = append(commands, x.ID)
		}
	}
	for _, x := range c.Contributes.Nav {
		if x.Route != "" {
			routes = append(routes, x.Route)
		}
	}
	for _, r := range c.Contributes.Routes { // pages that are not navigation entries (R188-02)
		if r != "" {
			routes = append(routes, r)
		}
	}
	return commands, routes
}

// iconName is what a kit icon name looks like: lowercase words joined by hyphens, at most 32 characters. Anything else is not an icon the shell has.
var iconName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// ValidIconName reports whether name can be an icon name. The shell looks a name up in its icon table and shows a default icon for one it does not have, but a
// name that is also a property of every object ("constructor", and the mixed case or underscore ones the pattern already refuses) must never reach the lookup
// as if it were an icon (R195-01).
func ValidIconName(name string) bool { return iconName.MatchString(name) && name != "constructor" }

// CheckInstallRules holds a manifest to the rules a NEW install must meet but an installed extension is not held to at load time (R195-01: icon names). Parse applies
// them to a manifest read for install; the extension service applies them again to one the local registry scan read leniently, at the install gate.
//
// R198-03: the size limit and the nav caps are install rules too. Parse refuses them when it reads a manifest; a manifest read leniently (an operator directory, an extension
// already installed) is clamped so it still loads, and is refused here when someone tries to install it.
func (m *Manifest) CheckInstallRules() error {
	if m.readSize > MaxManifestBytes {
		return fmt.Errorf("a manifest is at most %d KB (this one is %d KB)", MaxManifestBytes>>10, m.readSize>>10)
	}
	if m.navOver != "" {
		return errors.New(m.navOver)
	}
	return m.validateIcons()
}

// validateIcons checks the icon names of contributes.nav, contributes.topbar and contributes.visualizations (framed pages included: their nav reaches the shell).
func (m *Manifest) validateIcons() error {
	var c struct {
		Contributes struct {
			Nav            []map[string]any `json:"nav"`
			Topbar         []map[string]any `json:"topbar"`
			Visualizations []map[string]any `json:"visualizations"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(m.Raw, &c); err != nil {
		return nil // the shape is the JSON Schema's job
	}
	for kind, list := range map[string][]map[string]any{"nav": c.Contributes.Nav, "topbar": c.Contributes.Topbar, "visualizations": c.Contributes.Visualizations} {
		for i, e := range list {
			v, has := e["icon"]
			if !has {
				continue
			}
			name, ok := v.(string)
			if !ok || !ValidIconName(name) {
				return fmt.Errorf("contributes.%s[%d].icon %q: use a kit icon name (lowercase words joined by hyphens, up to 32 characters)", kind, i, truncate(fmt.Sprint(v), 40))
			}
		}
	}
	return nil
}
