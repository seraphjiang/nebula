package extsrc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"nebula.dev/nebula/core/schemasafe"

	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

// Scope says who owns a configured source: the platform operator (configuration) or one tenant (admin API).
type Scope string

const (
	ScopePlatform Scope = "platform"
	ScopeTenant   Scope = "tenant"
)

// Env is what factories may use. Everything that touches the network or secrets comes in through it, so
// implementations stay testable and the server decides the SSRF policy in one place.
type Env struct {
	// HTTP builds the HTTP client for a source. Production passes a netguard client (operator allowlist, no redirects,
	// no proxies); tests pass an httptest client.
	HTTP func() *http.Client
	// Secret resolves a secretRef to credentials ("vault:<name>" for tenant sources, "env:<VAR>" or "file:<path>" for
	// platform sources). The value is JSON {"accessKeyId":...,"secretAccessKey":...,"sessionToken":...}.
	Secret func(ctx context.Context, scope Scope, ref string) (map[string]string, error)
	// RegistryState persists registry replay protection. Nil means in memory.
	RegistryState registry.State
	// IndexKeys, when non-empty, must have signed every registry index (operator config registry.index_key_file).
	IndexKeys *sign.Keyring
	Catalog   *manifest.Catalog
	// Home is the server data directory, for relative store paths.
	Home string
	// AllowedDirs are the directories a "localdir" source may point at (operator config); empty refuses all.
	AllowedDirs []string
	Now         func() time.Time
	// Uploads is the package store behind the upload source.
	Uploads PackageStore
	// Tenant is the tenant a tenant-scoped instance belongs to ("" for platform ones).
	Tenant string
	// Scope is who owns the instance being built; it selects the secretRef schemes allowed.
	Scope Scope
	// AllowInsecureTenantCenter lets a tenant center subscription use http. It exists only so tests can run a stub center on a loopback
	// listener. No configuration key sets it and cmd/nebula never does (TestNoProductionCodeAllowsInsecureTenantCenter pins that);
	// the dial guard still applies on top, so a production client refuses loopback and private addresses anyway.
	AllowInsecureTenantCenter bool
}

// SourceType registers a kind of source.
type SourceType struct {
	ID          string
	Title       string
	Description string
	// Schema is the JSON Schema of the settings object. Credentials are never in settings: use a secretRef property.
	Schema json.RawMessage
	// Platform marks types only an operator may configure (they read the server's disk or catalog).
	Platform bool
	New      func(env Env, name string, settings json.RawMessage) (Source, error)
}

// StoreType registers a kind of package store.
type StoreType struct {
	ID          string
	Title       string
	Description string
	Schema      json.RawMessage
	New         func(env Env, settings json.RawMessage) (PackageStore, error)
}

var (
	typeMu      sync.RWMutex
	sourceTypes = map[string]SourceType{}
	storeTypes  = map[string]StoreType{}
)

func RegisterSourceType(t SourceType) {
	typeMu.Lock()
	defer typeMu.Unlock()
	if _, dup := sourceTypes[t.ID]; dup || t.ID == "" || t.New == nil {
		panic("extsrc: bad or duplicate source type " + t.ID)
	}
	sourceTypes[t.ID] = t
}

func RegisterStoreType(t StoreType) {
	typeMu.Lock()
	defer typeMu.Unlock()
	if _, dup := storeTypes[t.ID]; dup || t.ID == "" || t.New == nil {
		panic("extsrc: bad or duplicate store type " + t.ID)
	}
	storeTypes[t.ID] = t
}

func SourceTypes() []SourceType {
	typeMu.RLock()
	defer typeMu.RUnlock()
	out := make([]SourceType, 0, len(sourceTypes))
	for _, t := range sourceTypes {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func StoreTypes() []StoreType {
	typeMu.RLock()
	defer typeMu.RUnlock()
	out := make([]StoreType, 0, len(storeTypes))
	for _, t := range storeTypes {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func validateSettings(schema, settings json.RawMessage) error {
	if len(schema) == 0 {
		return nil
	}
	if len(settings) == 0 {
		settings = json.RawMessage(`{}`)
	}
	sch, err := jsonschema.UnmarshalJSON(strings.NewReader(string(schema)))
	if err != nil {
		return fmt.Errorf("internal: bad settings schema: %w", err)
	}
	c := schemasafe.NewCompiler()
	if err := c.AddResource("settings.json", sch); err != nil {
		return err
	}
	compiled, err := c.Compile("settings.json")
	if err != nil {
		return err
	}
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(string(settings)))
	if err != nil {
		return fmt.Errorf("%w: settings are not valid JSON", ErrInvalid)
	}
	if err := compiled.Validate(inst); err != nil {
		return fmt.Errorf("%w: settings: %s", ErrInvalid, firstLine(err.Error()))
	}
	return nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// NewSource builds a configured source after validating its settings against the type's schema.
func NewSource(env Env, typ, name string, settings json.RawMessage) (Source, error) {
	typeMu.RLock()
	t, ok := sourceTypes[typ]
	typeMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: unknown source type %q (known: %s)", ErrInvalid, typ, knownSource())
	}
	if err := ValidName(name); err != nil {
		return nil, err
	}
	if err := validateSettings(t.Schema, settings); err != nil {
		return nil, err
	}
	return t.New(env, name, settings)
}

// NewStore builds a package store by type id.
func NewStore(env Env, typ string, settings json.RawMessage) (PackageStore, error) {
	typeMu.RLock()
	t, ok := storeTypes[typ]
	typeMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: unknown package store type %q", ErrInvalid, typ)
	}
	if err := validateSettings(t.Schema, settings); err != nil {
		return nil, err
	}
	return t.New(env, settings)
}

// SourceTypeInfo returns a registered type, for the API that lists them.
func SourceTypeInfo(id string) (SourceType, bool) {
	typeMu.RLock()
	defer typeMu.RUnlock()
	t, ok := sourceTypes[id]
	return t, ok
}

func knownSource() string {
	var ids []string
	for _, t := range SourceTypes() {
		ids = append(ids, t.ID)
	}
	return strings.Join(ids, ", ")
}
