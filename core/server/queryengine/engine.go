// Package queryengine is the public interface and the enforcement shell of the query engine (X42.2a, ADR 0007,
// docs/QUERY-ENGINE.md). This first slice is a facade over today's path: the language router (query.Router) and the datasource
// service behind it. It proxies one source; union, federation, recalculation, pushdown and the cache are the planner of X42.2b.
//
// The shell is core code and not replaceable: identity, authorization, limits, restriction checks, error redaction, audit and
// the span are done here, whatever planner runs behind it later. Tenant and principal come from the credential in the context,
// never from the request (a Principal set by a caller is overwritten).
package queryengine

import (
	"context"
	"encoding/json"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/tenant"
)

// Mode selects the server path of POST /v1/query (config key queryengine.mode).
type Mode string

const (
	ModeLegacy Mode = "legacy" // today's path, untouched
	ModeShadow Mode = "shadow" // legacy answers; the engine runs on a bounded sample and only hashes and shapes are compared
	ModeEngine Mode = "engine" // the enforcement shell answers
)

// ParseMode maps a config value to a Mode; anything unknown is legacy (the safe, known path).
func ParseMode(s string) Mode {
	switch Mode(s) {
	case ModeShadow, ModeEngine:
		return Mode(s)
	}
	return ModeLegacy
}

// Stable error codes of the engine (apierr.Error.Code), in addition to the codes the datasource service already uses.
const (
	CodeRestrictionUnsupported = "restriction_unsupported"
	CodeLimitExceeded          = "limit_exceeded"
	CodePlanInvalid            = "plan_invalid"
	CodeSourceTimeout          = "source_timeout"
	CodeSourceUnavailable      = "source_unavailable"
)

// Engine is the public interface. Stream and Capabilities of the design (QUERY-ENGINE 3) arrive with the planner (X42.2b).
type Engine interface {
	// Plan validates, checks restrictions and authorizes the named sources. It touches no data.
	Plan(ctx context.Context, r Request) (*PlanSummary, error)
	// Query plans and runs.
	Query(ctx context.Context, r Request) (*Result, error)
}

// Caller says what kind of caller asks. It is informational and used for quotas and audit; it is never an input to
// authorization.
type Caller struct {
	Kind string `json:"kind,omitempty"` // ui | api | workflow | agent | viz | system
	ID   string `json:"id,omitempty"`
}

// TimeRange is bound once for the request: RFC 3339 or relative ("now-15m").
type TimeRange struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Limits are asks only: the shell clamps them to its ceilings (and the datasource service to its own).
type Limits struct {
	MaxRows  int           `json:"maxRows,omitempty"`
	MaxBytes int64         `json:"maxBytes,omitempty"`
	Timeout  time.Duration `json:"timeout,omitempty"`
}

// SourceQuery is one source. Datasource is an id inside the caller's tenant, never a URL or host.
type SourceQuery struct {
	Alias        string            `json:"alias,omitempty"`
	Datasource   string            `json:"datasource,omitempty"` // empty: the tenant's default of a type that accepts Language
	Language     string            `json:"language,omitempty"`   // a language of query.Router (ppl, sql, promql, ...)
	Query        string            `json:"query,omitempty"`      // the language text, or
	Native       json.RawMessage   `json:"native,omitempty"`     // the type's own query document (no language)
	Params       map[string]any    `json:"params,omitempty"`     // typed bindings, never spliced into text
	Step         string            `json:"step,omitempty"`
	Mode         string            `json:"mode,omitempty"`
	TimeField    string            `json:"timeField,omitempty"`
	Shape        string            `json:"shape,omitempty"`
	TraceColumns map[string]string `json:"traceColumns,omitempty"`
}

// Combine says how several sources are put together. Only none (one source, a proxy) exists until X42.2b.
type Combine string

const (
	CombineNone     Combine = ""
	CombineUnion    Combine = "union"    // reserved
	CombineFederate Combine = "federate" // reserved
)

// Request is one engine request.
type Request struct {
	// Principal is filled by the shell from the credential in the context; a value set by the caller is overwritten.
	Principal tenant.Principal `json:"-"`
	Sources   []SourceQuery    `json:"sources"`
	Combine   Combine          `json:"combine,omitempty"`
	Time      *TimeRange       `json:"time,omitempty"`
	// Now pins "now" for relative times (zero: the server clock). Shadow mode uses it so both paths bind the same range.
	Now    time.Time `json:"-"`
	Limits Limits    `json:"limits,omitempty"`
	// Restrict is the restriction the policy engine computed for the principal. No source exists yet (X36.8); the field and the
	// checks against it are in place so no consumer changes later. A non empty restriction is enforced or refused, never ignored.
	Restrict *Restriction `json:"-"`
	Caller   Caller       `json:"caller,omitempty"`
	// Shadow marks the second execution of shadow mode: it takes no concurrency slot of the tenant and its audit row says so (R63-04).
	Shadow bool `json:"-"`
}

// SourcePlan describes one resolved source. Text is the user's query after normalization, never an injected predicate.
type SourcePlan struct {
	Alias          string `json:"alias,omitempty"`
	Datasource     string `json:"datasource,omitempty"`
	DatasourceType string `json:"datasourceType,omitempty"`
	Language       string `json:"language,omitempty"`
	Text           string `json:"text,omitempty"`
}

// PlanSummary is the plan: proxy only for now.
type PlanSummary struct {
	Mode    string       `json:"mode"` // proxy
	Sources []SourcePlan `json:"sources"`
}

// Result carries frames (connector.Frame, shape and language in Meta) and what the shell did.
type Result struct {
	Frames   []connector.Frame
	Warnings []string
	Plan     PlanSummary
	// Truncated names the limit that cut rows ("rows"), "" when none did.
	Truncated string
	// Restricted is true when a restriction was applied to the frames (a boolean only, never the rule).
	Restricted bool
}

// AuditEvent is one row per engine request. It never holds the query text, a credential, a connection string or a restriction.
type AuditEvent struct {
	Time           time.Time
	Tenant, User   string
	Correlation    string
	Caller         Caller
	Mode           string // the server mode the request ran under
	Shadow         bool   // a shadow run: the answer was not returned to anyone
	Datasource     string
	DatasourceType string
	Language       string
	QueryHash      string // first 12 hex digits of sha256(query text)
	QueryLen       int
	RestrictionFP  string // fingerprint of the effective restriction, "" when none
	Rows           int
	Bytes          int64
	Duration       time.Duration
	Outcome        string // ok | denied | limit | error
	Code           string // error code when not ok
}

// Auditor receives audit events. Record must not block for long and must not fail the request.
type Auditor interface {
	Record(ctx context.Context, e AuditEvent)
}
