package report

import (
	"context"
	"errors"
	"time"

	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/tenant"
)

// Source types of a report. `query` is one query kept inside the report; savedQuery and dashboard are read through Options.Sources.
const (
	SourceQuery      = "query"
	SourceSavedQuery = "savedQuery"
	SourceDashboard  = "dashboard"
)

// Formats of an artifact. png and pdf are X35.6d and are not offered.
const (
	FormatCSV  = "csv"
	FormatJSON = "json"
)

// States of a report.
const (
	StateActive        = "active"
	StatePendingReview = "pending_review"
)

// Source says what a report reads.
type Source struct {
	Type string `json:"type"`
	// ID names the saved query or dashboard (types savedQuery and dashboard).
	ID string `json:"id,omitempty"`
	// Datasource, Language and Text are the query of type `query`.
	Datasource string `json:"datasource,omitempty"`
	Language   string `json:"language,omitempty"`
	Text       string `json:"text,omitempty"`
	// Parameters are typed values for the query (strings from a plain class, numbers, booleans); never free text that reaches a query unchecked.
	Parameters map[string]any `json:"parameters,omitempty"`
}

// Options of a report.
type Options struct {
	// Columns is an allow list of column names; empty keeps every column the query returns.
	Columns []string `json:"columns,omitempty"`
	// RowCap is at most the ceiling of the security level; 0 means the ceiling.
	RowCap int `json:"rowCap,omitempty"`
	// TimeRange is relative only: 15m, 1h, 6h, 24h, 7d, 30d. Empty: the query decides.
	TimeRange string `json:"timeRange,omitempty"`
	// BOM writes a UTF-8 byte order mark in a CSV file.
	BOM bool `json:"bom,omitempty"`
	// RetentionDays is at most the ceiling of the level; 0 means the ceiling.
	RetentionDays int `json:"retentionDays,omitempty"`
}

// Report is the definition. The job is the schedule and the binding (a job of kind report.run with params {reportId}).
type Report struct {
	ID          string    `json:"id"`
	Tenant      string    `json:"-"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Owner       string    `json:"owner"`
	Source      Source    `json:"source"`
	Format      string    `json:"format"`
	Options     Options   `json:"options"`
	Delivery    *Delivery `json:"delivery,omitempty"`
	State       string    `json:"state"`
	StateReason string    `json:"stateReason,omitempty"`
	Version     int64     `json:"version"`
	// ContentHash is the hash of what a run would read and write now: the source at its current version, the format and the options. It is part
	// of the hash of the job that runs the report (R72-06).
	ContentHash string    `json:"contentHash,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Spec is what a person sends to create or replace a report.
type Spec struct {
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Source      Source    `json:"source"`
	Format      string    `json:"format"`
	Options     Options   `json:"options"`
	Delivery    *Delivery `json:"delivery,omitempty"`
}

// Artifact is the metadata of one stored file. The bytes are sealed in the store and are read only through Service.Artifact.
type Artifact struct {
	ID        string    `json:"id"`
	Tenant    string    `json:"-"`
	ReportID  string    `json:"reportId"`
	RunID     string    `json:"runId"`
	RunKey    string    `json:"-"`
	Format    string    `json:"format"`
	Bytes     int64     `json:"bytes"`
	SHA256    string    `json:"sha256"`
	Rows      int       `json:"rows"`
	Truncated bool      `json:"truncated,omitempty"`
	Reason    string    `json:"truncatedReason,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// Query is one query a source expands to.
type Query struct {
	Name       string         `json:"name,omitempty"`
	Datasource string         `json:"datasource,omitempty"`
	Language   string         `json:"language"`
	Text       string         `json:"text"`
	Params     map[string]any `json:"params,omitempty"`
}

// Resolved is a saved query or a dashboard as it is now.
type Resolved struct {
	Version int64
	Queries []Query
}

// SourceResolver reads saved queries and dashboards for a person (their own rights decide what they can see). ErrNotFound when the source does not
// exist or the person may not read it. Nil in Options: those source types are refused.
type SourceResolver interface {
	Resolve(ctx context.Context, tenantID, userID, typ, id string) (Resolved, error)
}

// Cipher seals artifacts at rest. aad binds a sealed blob to its row.
type Cipher interface {
	Seal(ctx context.Context, tenantID, aad string, plain []byte) ([]byte, error)
	Open(ctx context.Context, tenantID, aad string, sealed []byte) ([]byte, error)
}

// QueryFunc runs a query as the principal in ctx through the query engine (the datasource service's runner, the same path as POST /v1/query).
type QueryFunc func(ctx context.Context, req query.Request) (*query.Result, error)

// PrincipalResolver gives the current rights of a person.
type PrincipalResolver interface {
	Resolve(ctx context.Context, tenantID, userID string) (p tenant.Principal, ok bool, err error)
}

// Errors.
var (
	ErrNotFound        = errors.New("report: not found")
	ErrVersionConflict = errors.New("report: version conflict")
)
