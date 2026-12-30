package scheduler

import (
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// Job states (SCHEDULER 3).
const (
	StateActive        = "active"
	StatePaused        = "paused"
	StatePendingReview = "pending_review"
	StateExpired       = "expired"
	StateDisabled      = "disabled" // ended (EndJob): terminal, never runs, never counted against the job limit
)

// Run states (SCHEDULER 7).
const (
	RunQueued    = "queued"
	RunRunning   = "running"
	RunSucceeded = "succeeded"
	RunFailed    = "failed"
	RunDenied    = "denied"
	RunSkipped   = "skipped"
	RunTimedOut  = "timed_out"
	RunCancelled = "cancelled"
	RunMissed    = "missed"
)

// Trigger sources of a run.
const (
	SourceSchedule = "schedule"
	SourceManual   = "manual"
	SourceAPI      = "api"
	SourceCatchUp  = "catch_up"
	SourceRetry    = "retry"
)

// Run key classes. They are disjoint by construction: the class is part of the hashed input, so no scheduled occurrence can be
// produced by a manual key and the other way round (R72-10, S-100).
const (
	ClassSched = "sched"
	ClassMan   = "man"
)

// Identity modes of a job.
const (
	IdentityNone    = "none"
	IdentityService = "service"
	IdentityCreator = "creator"
)

// KindWorkflowRun and the other built in kinds. A kind's registry (per tenant, contributed by extensions) is X35.2c and X35.2d; these
// are the kinds the core knows today.
const (
	KindWorkflowRun   = "workflow.run"
	KindReportRun     = "report.run"
	KindAlertEvaluate = "alert.evaluate"
	KindExportRun     = "export.run"
	KindHeartbeat     = "heartbeat"
	maxParamsBytes    = 16 << 10
	maxNameLen        = 120
	maxDescriptionLen = 1000
	maxRecipients     = 25
	maxIdempotencyKey = 128
	runIDPrefix       = "r_"
	jobIDPrefix       = "j_"
	triggerKeyPrefix  = "tk_"
	idRandomBytes     = 16
)

// Kind is what the core knows about a kind of job. A kind declares what it needs; a kind that declares nothing gets nothing.
type Kind struct {
	ID string
	// Identity says how the job is bound: "required" (a service identity, X35.3), "workflow" (the workflow definition carries the
	// authority, so the job has no identity of its own) or "none" (the kind touches no tenant data).
	Identity string
	// ContentCap is who caps the data of a run: "author" (the author's live rights intersect the run principal, the only value for a
	// kind that touches tenant data) or "identityOnly" (a kind with no tenant data, reviewed).
	ContentCap string
	// Audit is "perRun" (a start and finish row per run) or "summary" (an hourly summary row plus state changes).
	Audit string
	// Idempotent says the effect can run twice without harm; false kinds write effect records (X35.2c).
	Idempotent bool
}

// BuiltinKinds are the kinds of this version.
var BuiltinKinds = map[string]Kind{
	KindWorkflowRun:   {ID: KindWorkflowRun, Identity: "workflow", ContentCap: "author", Audit: "perRun"},
	KindReportRun:     {ID: KindReportRun, Identity: "required", ContentCap: "author", Audit: "perRun"},
	KindAlertEvaluate: {ID: KindAlertEvaluate, Identity: "required", ContentCap: "author", Audit: "summary", Idempotent: true},
	KindExportRun:     {ID: KindExportRun, Identity: "required", ContentCap: "author", Audit: "perRun"},
	KindHeartbeat:     {ID: KindHeartbeat, Identity: "none", ContentCap: "identityOnly", Audit: "summary", Idempotent: true},
}

// IdentityRef says whom a job acts as.
type IdentityRef struct {
	Type string `json:"type"` // none, service, creator
	ID   string `json:"id,omitempty"`
}

// Ceiling is the most a job may do, fixed when the binding was approved.
type Ceiling struct {
	Scopes      []string `json:"scopes"`
	Datasources []string `json:"datasources"` // never nil
}

// Binding is the stored approval of a job (SCHEDULER 3, SERVICE-IDENTITIES 6): the hash of what was approved, who approved it and when
// it ends. A change to the job changes its hash and the job waits for approval again.
type Binding struct {
	Hash           string    `json:"hash"`
	Ceiling        Ceiling   `json:"ceiling"`
	ApprovedBy     string    `json:"approvedBy"`
	ApprovedAt     time.Time `json:"approvedAt"`
	ExpiresAt      time.Time `json:"expiresAt"`
	LastReviewedAt time.Time `json:"lastReviewedAt"`
	Level          string    `json:"level"`
}

// Policy is the run policy of one job. Retry, concurrency and missed run handling are applied by X35.2c; the values are stored and
// validated here.
type Policy struct {
	RetryMax        int      `json:"retryMax"`
	Concurrency     string   `json:"concurrency"` // forbid, queue, replace
	Missed          string   `json:"missed"`      // skip, run_latest, catch_up
	TimeoutMs       int64    `json:"timeoutMs"`
	NotifyOnFailure []string `json:"notifyOnFailure,omitempty"`
}

// DefaultPolicy is what a job gets when the request names nothing.
func DefaultPolicy() Policy {
	return Policy{RetryMax: 2, Concurrency: "forbid", Missed: "run_latest", TimeoutMs: 300000}
}

// Job is the stored definition of unattended work (resource type core.job).
type Job struct {
	ID          string          `json:"id"`
	Tenant      string          `json:"-"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Kind        string          `json:"kind"`
	Params      json.RawMessage `json:"params"`
	Schedules   []Schedule      `json:"schedules"`
	Identity    IdentityRef     `json:"identity"`
	Recipients  []string        `json:"recipients,omitempty"`
	Binding     *Binding        `json:"binding,omitempty"`
	Policy      Policy          `json:"policy"`
	State       string          `json:"state"`
	StateReason string          `json:"stateReason,omitempty"`
	StateUntil  time.Time       `json:"stateUntil,omitempty"`
	// StatePausedBy is the person who paused the job (their user id); it is set only by PauseJob, so a pause the scheduler made (kind_missing, a review move) has none
	// and its StateReason is a code, not text a person typed (R120-02). It is cleared whenever the state moves on.
	StatePausedBy string `json:"statePausedBy,omitempty"`
	// Hash is the hash of what runs: kind, parameters, identity, schedules, recipients and, for workflow.run, the definition hash of the
	// target workflow. WorkflowHash is the part that came from the workflow store when the job was last written or approved.
	Hash         string    `json:"hash"`
	WorkflowHash string    `json:"workflowHash,omitempty"`
	Owner        string    `json:"owner"`
	CreatedBy    string    `json:"createdBy"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
	ExpiresAt    time.Time `json:"expiresAt,omitempty"`
	Version      int64     `json:"version"`
	// ConsecutiveDenied counts denied runs in a row; two pause the job as pending_review (SCHEDULER 9).
	ConsecutiveDenied int `json:"consecutiveDenied,omitempty"`
	// LastScheduledFor is the newest occurrence the core has accepted (the base of the missed run computation, X35.2c).
	LastScheduledFor time.Time `json:"lastScheduledFor,omitempty"`
	// CheckedUntil is how far the missed run pass has looked: occurrences up to it were either delivered, run, or recorded as missed.
	CheckedUntil time.Time `json:"checkedUntil,omitempty"`
}

// Run is one execution attempt series for one occurrence.
type Run struct {
	ID            string    `json:"id"`
	Tenant        string    `json:"-"`
	JobID         string    `json:"jobId"`
	JobVersion    int64     `json:"jobVersion"`
	Class         string    `json:"class"`
	RunKey        string    `json:"runKey"`
	ScheduledFor  time.Time `json:"scheduledFor,omitempty"`
	TriggerSource string    `json:"triggerSource"`
	StartedBy     string    `json:"startedBy"`
	IdentityType  string    `json:"identityType,omitempty"`
	IdentityID    string    `json:"identityId,omitempty"`
	State         string    `json:"state"`
	Reason        string    `json:"reason,omitempty"`
	Attempt       int       `json:"attempt"`
	CreatedAt     time.Time `json:"createdAt"`
	StartedAt     time.Time `json:"startedAt,omitempty"`
	FinishedAt    time.Time `json:"finishedAt,omitempty"`
	// ResultSummary and Error pass the scheduler.run redaction sink before they are stored.
	ResultSummary string `json:"resultSummary,omitempty"`
	ErrorCode     string `json:"errorCode,omitempty"`
	ErrorMessage  string `json:"errorMessage,omitempty"`
	CorrelationID string `json:"correlationId,omitempty"`
	// NextAttemptAt is the persisted retry timer: a queued run is not started before it (zero: now). A restart resumes from it.
	NextAttemptAt time.Time `json:"nextAttemptAt,omitempty"`
}

// ---- hashes and keys ----

var b32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// keyHash hashes its parts with a length prefix each, so no choice of text in one part can be read as another part (the formula of the
// design, sha256(a | b | c), with an unambiguous `|`).
func keyHash(parts ...string) string {
	h := sha256.New()
	var n [8]byte
	for _, p := range parts {
		binary.BigEndian.PutUint64(n[:], uint64(len(p)))
		h.Write(n[:])
		h.Write([]byte(p))
	}
	return b32.EncodeToString(h.Sum(nil))
}

// SchedKey is the run key of a scheduled occurrence: sha256(tenant | jobId | sched | scheduledFor). The same key results for the
// first attempt, its retries, a catch up and a second provider that saw the same occurrence.
func SchedKey(tenantID, jobID string, at time.Time) string {
	return keyHash(tenantID, jobID, ClassSched, at.UTC().Format(time.RFC3339Nano))
}

// ManKey is the run key of a manual or API run: sha256(tenant | jobId | man | personId | key). The person id is part of it (R73-02),
// so two people who send the same Idempotency-Key value get one run each, and the class keeps it out of the space of SchedKey.
func ManKey(tenantID, jobID, personID, key string) string {
	return keyHash(tenantID, jobID, ClassMan, personID, key)
}

// canonical returns the JSON of v with object keys sorted at every level (decoded and re-encoded), the form that is hashed.
func canonical(raw json.RawMessage) []byte {
	if len(raw) == 0 {
		return []byte("null")
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	b, _ := json.Marshal(v) // maps marshal with sorted keys
	return b
}

// HashJob is the job hash (SCHEDULER 3, 12): kind, parameters, identity, schedules, recipients and the workflow definition hash.
// Name, description, policy and state are not in it: they change what the job is called, not what it does as whom.
func HashJob(j *Job, workflowHash string) string {
	sch := make([]Schedule, len(j.Schedules))
	for i, s := range j.Schedules {
		sch[i] = s.Normalize()
	}
	sort.Slice(sch, func(a, b int) bool {
		x, _ := json.Marshal(sch[a])
		y, _ := json.Marshal(sch[b])
		return string(x) < string(y)
	})
	rec := append([]string(nil), j.Recipients...)
	for i := range rec {
		rec[i] = strings.ToLower(strings.TrimSpace(rec[i]))
	}
	sort.Strings(rec)
	doc := map[string]any{"v": 1, "kind": j.Kind, "params": json.RawMessage(canonical(j.Params)), "identity": j.Identity, "schedules": sch, "recipients": rec, "workflowHash": workflowHash}
	if j.Kind == KindWorkflowRun {
		// the time limit of a scheduled workflow decides whether a run with effects is cut part way (R84-01), so the person approves it with the job
		doc["timeoutMs"] = j.Policy.TimeoutMs
	}
	b, _ := json.Marshal(doc)
	s := sha256.Sum256(b)
	return "sha256:" + b32.EncodeToString(s[:])
}
