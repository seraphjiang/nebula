package journey

import (
	"encoding/json"
	"time"
)

// The wire types mirror docs/REPLAY.md 2.3 and components/schemas/JourneyBatch in api/openapi.yaml. None of them has a field
// for source, tenant or person: the server sets those from the credential.

type Header struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	StartedAt string `json:"startedAt"`
	EndedAt   string `json:"endedAt,omitempty"`
	Session   string `json:"session"`
	App       string `json:"app,omitempty"`
	Actor     string `json:"actor,omitempty"`
	Viewport  string `json:"viewport,omitempty"`
	Locale    string `json:"locale,omitempty"`
	Theme     string `json:"theme,omitempty"`
	TraceID   string `json:"traceId,omitempty"`
}

type Expect struct {
	Kind     string `json:"kind"`
	Target   string `json:"target,omitempty"`
	Value    any    `json:"value,omitempty"`
	WithinMs *int   `json:"withinMs,omitempty"`
}

type Action struct {
	Kind        string `json:"kind"`
	Target      string `json:"target"`
	ValueClass  string `json:"valueClass,omitempty"`
	Value       any    `json:"value,omitempty"`
	InputLength *int   `json:"inputLength,omitempty"`
	ClassHint   string `json:"classHint,omitempty"`
}

type ExtRef struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

type Step struct {
	Index         int            `json:"index"`
	SpanID        string         `json:"spanId"`
	At            string         `json:"at"`
	DurationMs    *int           `json:"durationMs,omitempty"`
	Cause         *int           `json:"cause,omitempty"`
	Route         string         `json:"route"`
	Params        map[string]any `json:"params,omitempty"`
	ParamsDropped []string       `json:"paramsDropped,omitempty"`
	QueryKeys     []string       `json:"queryKeys,omitempty"`
	Ext           *ExtRef        `json:"ext,omitempty"`
	Action        Action         `json:"action"`
	Expected      *Expect        `json:"expected,omitempty"`
	Observed      *Expect        `json:"observed,omitempty"`
	Outcome       string         `json:"outcome"`
	ErrorCode     string         `json:"errorCode,omitempty"`
}

// StoredStep is a step as stored and returned: the wire step plus the server's source stamp.
type StoredStep struct {
	Step
	Source string `json:"source"`
}

type Log struct {
	At       string `json:"at"`
	Step     *int   `json:"step,omitempty"`
	Severity string `json:"severity,omitempty"`
	Code     string `json:"code"`
}

// Batch is the body of POST /v1/journeys.
type Batch struct {
	Schema  string `json:"schema"`
	Journey Header `json:"journey"`
	Steps   []Step `json:"steps,omitempty"`
	Logs    []Log  `json:"logs,omitempty"`
}

// Result is the answer to an ingest.
type Result struct {
	Accepted      bool `json:"accepted"`
	Steps         int  `json:"steps,omitempty"`
	DroppedFields int  `json:"droppedFields"`
	SampledOut    bool `json:"sampledOut,omitempty"`
	Paused        bool `json:"paused,omitempty"`
}

// Journey is what the read API returns.
type Journey struct {
	ID         string          `json:"id"`
	User       string          `json:"user"`
	UserName   string          `json:"userName,omitempty"`
	Tenant     string          `json:"tenant,omitempty"`
	Actor      string          `json:"actor,omitempty"`
	Name       string          `json:"name,omitempty"`
	StartedAt  string          `json:"startedAt"`
	EndedAt    string          `json:"endedAt,omitempty"`
	IngestedAt string          `json:"ingestedAt,omitempty"`
	Session    string          `json:"session,omitempty"`
	App        string          `json:"app,omitempty"`
	Viewport   string          `json:"viewport,omitempty"`
	Locale     string          `json:"locale,omitempty"`
	Theme      string          `json:"theme,omitempty"`
	TraceID    string          `json:"traceId,omitempty"`
	Mode       string          `json:"mode,omitempty"`
	StepCount  int             `json:"stepCount"`
	Outcome    string          `json:"outcome"`
	Steps      json.RawMessage `json:"steps,omitempty"`
	Logs       json.RawMessage `json:"logs,omitempty"`
}

// Page is the list answer. Lists omit steps and logs.
type Page struct {
	Items      []Journey `json:"items"`
	NextCursor string    `json:"nextCursor,omitempty"`
}

func parseTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}

var outcomeRank = map[string]int{"ok": 0, "skipped": 1, "cancelled": 2, "mismatch": 3, "timeout": 4, "error": 5}
