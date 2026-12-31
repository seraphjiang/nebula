// Package connector defines the contract every data source type implements (OpenSearch, Prometheus,
// S3, CloudWatch, ClickHouse, Datadog, and any later one). A connector is stateless: the vault hands it
// a config and decrypted secrets per call, and it returns tabular or time-series Frames.
// The shapes here are the public contract; see docs/INTERFACES.md.
package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"
)

// FieldType is the type of a column in a Frame.
type FieldType string

const (
	TypeString FieldType = "string"
	TypeNumber FieldType = "number"
	TypeBool   FieldType = "boolean"
	TypeTime   FieldType = "time" // RFC 3339 string in JSON
	TypeJSON   FieldType = "json"
)

// Field is one column. Values are column-major in Frame.Values so large results stay compact.
type Field struct {
	Name   string            `json:"name"`
	Type   FieldType         `json:"type"`
	Labels map[string]string `json:"labels,omitempty"` // series labels, e.g. Prometheus {job="api"}
	Unit   string            `json:"unit,omitempty"`
}

// Frame is the one result shape for every data source: named, typed columns of equal length.
// Time series are Frames with a time field and one or more number fields.
type Frame struct {
	Name   string  `json:"name,omitempty"`
	Fields []Field `json:"fields"`
	Values [][]any `json:"values"` // Values[i] is column i, parallel to Fields
	Meta   Meta    `json:"meta,omitempty"`
}

// Meta carries query diagnostics an agent or UI can use (and show to the user).
type Meta struct {
	ExecutedQuery string   `json:"executedQuery,omitempty"`
	Truncated     bool     `json:"truncated,omitempty"`
	RowLimit      int      `json:"rowLimit,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
	DurationMs    int64    `json:"durationMs,omitempty"`
	// Shape is table, timeseries or trace (see shape.go). Empty from a connector means "infer"; the query router
	// always fills it before a frame reaches a client.
	Shape string `json:"shape,omitempty"`
	// Language and Datasource are set by the query router (POST /v1/query).
	Language string `json:"language,omitempty"`
}

// Request is one query. Query is connector-specific JSON validated against QuerySchema.
type Request struct {
	Query    json.RawMessage `json:"query"`
	From, To time.Time       // optional time range
	MaxRows  int             // 0 means connector default; connectors must enforce a hard cap
}

// Instance is what the vault passes on every call: non-secret config plus decrypted secrets.
// Connectors must never log or return Secrets.
type Instance struct {
	ID      string
	Config  json.RawMessage
	Secrets map[string]string
}

// Connector is implemented once per data source type.
type Connector interface {
	// Type is the stable id used in API paths, e.g. "prometheus".
	Type() string
	// Title is the human name, e.g. "Prometheus".
	Title() string
	// ConfigSchema, SecretsSchema and QuerySchema are JSON Schema documents (draft 2020-12).
	// They drive form generation, validation and the MCP tool input schemas, so keep them precise.
	ConfigSchema() json.RawMessage
	SecretsSchema() json.RawMessage
	QuerySchema() json.RawMessage
	// Test verifies connectivity and credentials without side effects.
	Test(ctx context.Context, in Instance) error
	// Query runs one read-only query. Connectors are read-only by design.
	Query(ctx context.Context, in Instance, req Request) ([]Frame, error)
}

// ConfigGuard is implemented by a connector with a rule on its configuration that a JSON schema cannot hold because it depends on the operator's
// platform settings or on the workspace. The datasource service calls it when a datasource is created or changed and refuses the write with the
// error's text; the connector applies the same rule again on every call.
type ConfigGuard interface {
	CheckConfig(ctx context.Context, cfg json.RawMessage) error
}

// SecretsGuard is ConfigGuard for a rule that needs the secrets as well (a mix that can never work). The datasource service calls it after ConfigGuard
// with the secrets the datasource would have after the write (the stored ones merged with the request's).
type SecretsGuard interface {
	CheckSecrets(ctx context.Context, cfg json.RawMessage, secrets map[string]string) error
}

// IdentityLender is implemented by a connector that can use an identity the server owns (not one the workspace stored). LentIdentity is the
// operator's name for it, "" when the config uses none; audit rows of the datasource carry it so they say which role was lent.
type IdentityLender interface {
	LentIdentity(cfg json.RawMessage) string
}

// Registry holds the known connector types.
type Registry struct {
	mu sync.RWMutex
	m  map[string]Connector
}

func NewRegistry() *Registry { return &Registry{m: map[string]Connector{}} }

// Default is populated by connector packages through Register in init() functions,
// and consumed by the datasource service. It lets each connector live in its own package/file.
var Default = NewRegistry()

func Register(c Connector) { Default.Register(c) }

func (r *Registry) Register(c Connector) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.m[c.Type()]; dup {
		panic(fmt.Sprintf("connector type %q registered twice", c.Type()))
	}
	r.m[c.Type()] = c
}

func (r *Registry) Get(t string) (Connector, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.m[t]
	return c, ok
}

// Types returns the registered type ids, sorted.
func (r *Registry) Types() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.m))
	for t := range r.m {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}
