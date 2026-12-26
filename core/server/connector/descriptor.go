package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
)

// Source values for Descriptor.Source besides an extension id.
const SourceBuiltin = "builtin"

// Well known capability names. A datasource type lists the ones it can serve; experiences (Explorer, Traces,
// Metrics) pick datasources by capability. "query" and "test" are implied for every type.
const (
	CapQuery   = "query"
	CapTest    = "test"
	CapLogs    = "logs"
	CapMetrics = "metrics"
	CapTraces  = "traces"
)

// Query language ids a type may accept (see core/server/query). A type with no language takes only its native
// query JSON through POST /v1/datasources/{id}/query.
const (
	LangPPL    = "ppl"
	LangPromQL = "promql"
	LangSQL    = "sql"
)

var typeIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// Descriptor is the public description of a datasource type, whoever provides it: a built-in connector or an
// extension that contributes it through `contributes.datasourceTypes` in its manifest. It is the shape returned by
// GET /v1/datasource-types and the shape an extension manifest declares, so UI forms are generated from it.
type Descriptor struct {
	ID               string          `json:"id"`
	Label            string          `json:"label"`
	Source           string          `json:"source"` // "builtin" or the id of the providing extension
	ConfigSchema     json.RawMessage `json:"configSchema"`
	CredentialSchema json.RawMessage `json:"credentialSchema"`
	QuerySchema      json.RawMessage `json:"querySchema,omitempty"`
	Capabilities     []string        `json:"capabilities"`
	QueryLanguages   []string        `json:"queryLanguages"`
	TestConnection   bool            `json:"testConnection"`
}

// Typed is optionally implemented by a Connector to say what it can do and which query languages it accepts.
type Typed interface {
	Capabilities() []string
	QueryLanguages() []string
}

// Sourced is optionally implemented by a Connector that is provided by an extension.
type Sourced interface{ Source() string }

// Describe builds the Descriptor of a registered connector. Missing optional parts get safe defaults.
func Describe(c Connector) Descriptor {
	d := Descriptor{ID: c.Type(), Label: c.Title(), Source: SourceBuiltin,
		ConfigSchema: orObj(c.ConfigSchema()), CredentialSchema: orObj(c.SecretsSchema()), QuerySchema: orObj(c.QuerySchema()),
		Capabilities: []string{CapQuery, CapTest}, QueryLanguages: []string{}, TestConnection: true}
	if t, ok := c.(Typed); ok {
		for _, cp := range t.Capabilities() {
			if cp != CapQuery && cp != CapTest {
				d.Capabilities = append(d.Capabilities, cp)
			}
		}
		if l := t.QueryLanguages(); l != nil {
			d.QueryLanguages = append([]string{}, l...)
		}
	}
	if s, ok := c.(Sourced); ok {
		d.Source = s.Source()
	}
	if nt, ok := c.(interface{ HasConnectionTest() bool }); ok {
		d.TestConnection = nt.HasConnectionTest()
	}
	return d
}

func orObj(raw json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(raw)) == 0 {
		return json.RawMessage(`{}`)
	}
	return raw
}

// Validate checks a descriptor an extension declared: a safe id, a label, schemas that are JSON objects.
func (d Descriptor) Validate() error {
	if !typeIDPattern.MatchString(d.ID) {
		return errors.New("datasource type id must be lowercase letters, digits and dashes, starting with a letter")
	}
	if d.Label == "" {
		return errors.New("datasource type needs a label")
	}
	for name, raw := range map[string]json.RawMessage{"configSchema": d.ConfigSchema, "credentialSchema": d.CredentialSchema, "querySchema": d.QuerySchema} {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return errors.New(name + " must be a JSON Schema object")
		}
	}
	return nil
}

// Backend is the implementation behind a type contributed by an extension. Core routes Test and Query to it with
// the stored config and decrypted credentials, after validating both against the type's schemas, with the same
// scope, allowlist, row cap, timeout, cost guard and audit as a built-in connector. A backend may be in process Go
// code, or (later) a call into the extension's sandboxed WASM component through the wasm host.
type Backend interface {
	Test(ctx context.Context, in Instance) error
	Query(ctx context.Context, in Instance, req Request) ([]Frame, error)
}

// ErrBackendUnavailable is returned by an extension type whose server component is not loaded.
var ErrBackendUnavailable = errors.New("the extension that provides this datasource type has no server component loaded")

type extConnector struct {
	d Descriptor
	b Backend
}

// FromDescriptor makes a Connector out of an extension declared type and its backend (nil means unavailable).
func FromDescriptor(d Descriptor, b Backend) (Connector, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	if d.Source == "" || d.Source == SourceBuiltin {
		return nil, errors.New("an extension type needs the id of its extension as source")
	}
	return &extConnector{d: d, b: b}, nil
}

func (e *extConnector) Type() string                   { return e.d.ID }
func (e *extConnector) Title() string                  { return e.d.Label }
func (e *extConnector) ConfigSchema() json.RawMessage  { return e.d.ConfigSchema }
func (e *extConnector) SecretsSchema() json.RawMessage { return e.d.CredentialSchema }
func (e *extConnector) QuerySchema() json.RawMessage   { return e.d.QuerySchema }
func (e *extConnector) Source() string                 { return e.d.Source }
func (e *extConnector) Capabilities() []string         { return e.d.Capabilities }
func (e *extConnector) QueryLanguages() []string       { return e.d.QueryLanguages }
func (e *extConnector) HasConnectionTest() bool        { return e.d.TestConnection }

func (e *extConnector) Test(ctx context.Context, in Instance) error {
	if e.b == nil {
		return ErrBackendUnavailable
	}
	return e.b.Test(ctx, in)
}

func (e *extConnector) Query(ctx context.Context, in Instance, req Request) ([]Frame, error) {
	if e.b == nil {
		return nil, ErrBackendUnavailable
	}
	return e.b.Query(ctx, in, req)
}

// Replace registers c, replacing a previous connector of the same type that came from the same source. It is for
// extension types, which can be reloaded; a built-in or another extension's type is never overwritten.
func (r *Registry) Replace(c Connector) error {
	if err := Describe(c).Validate(); err != nil {
		return fmt.Errorf("datasource type %q: %w", c.Type(), err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, ok := r.m[c.Type()]; ok {
		if sourceOf(old) == SourceBuiltin || sourceOf(old) != sourceOf(c) {
			return errors.New("datasource type " + c.Type() + " is already provided by " + sourceOf(old))
		}
	}
	r.m[c.Type()] = c
	return nil
}

// UnregisterSource removes every type provided by source (an extension id), for example when it is uninstalled.
func (r *Registry) UnregisterSource(source string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for t, c := range r.m {
		if source != SourceBuiltin && sourceOf(c) == source {
			delete(r.m, t)
		}
	}
}

func sourceOf(c Connector) string {
	if s, ok := c.(Sourced); ok {
		return s.Source()
	}
	return SourceBuiltin
}

// Descriptors returns the description of every registered type, sorted by id.
func (r *Registry) Descriptors() []Descriptor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Descriptor, 0, len(r.m))
	for _, c := range r.m {
		out = append(out, Describe(c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Metered is optionally implemented by a Connector whose backend bills or throttles per API call (CloudWatch, Datadog, S3). The
// background health probe (datasource.health_metered_types) never calls Test on such a type unless the operator opted the type in.
type Metered interface{ MeteredBackend() bool }

// IsMetered reports whether calling the connector's backend costs money or quota per call.
func IsMetered(c Connector) bool {
	m, ok := c.(Metered)
	return ok && m.MeteredBackend()
}
