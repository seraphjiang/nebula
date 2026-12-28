package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// The executor interface and the RPC contract between the control plane and a worker (WORKFLOWS 7.2 and 7.3). One contract for every
// executor class: inproc (here), process (X41.2b), remote and container (X41.6) speak the same messages, so the control plane code
// is tested once. A worker holds no database, vault or token: it gets an envelope and a run credential, and every read, write and
// action is a call back to the control plane, which authorizes it as the run's identity and counts it.

// Error classes of a step or run (WORKFLOWS 6.4). The message is plain text without hosts, paths or ids.
const (
	ClassDenied       = "denied"
	ClassInvalid      = "invalid"
	ClassTimeout      = "timeout"
	ClassUnavailable  = "unavailable"
	ClassRateLimited  = "rate_limited"
	ClassLimit        = "limit_exceeded"
	ClassExecutorLost = "executor_lost"
	ClassCancelled    = "cancelled"
	ClassInternal     = "internal"
	ClassConflict     = "conflict"
	ClassStepError    = "error"
)

// retryable are the classes a definition may list in retry.on; denied, invalid, conflict and limit_exceeded never retry.
func retryable(class string) bool {
	switch class {
	case ClassTimeout, ClassUnavailable, ClassRateLimited, ClassExecutorLost, ClassStepError:
		return true
	}
	return false
}

// Message kinds, worker to control plane.
const (
	MsgHello        = "hello"
	MsgHeartbeat    = "heartbeat"
	MsgStepStarted  = "step.started"
	MsgStepFinished = "step.finished"
	MsgQuery        = "data.query"
	MsgWrite        = "data.write"
	MsgAction       = "action.call"
	MsgDone         = "done"
)

// Message is one RPC frame. Every message names the run, the attempt and a strictly increasing sequence number and carries the run
// credential; the control plane rejects a message for a run that is not starting or running, a stale attempt, a repeated sequence
// number (replay), a wrong credential, an unknown kind and any payload that does not decode strictly.
type Message struct {
	Kind    string          `json:"kind"`
	RunID   string          `json:"runId"`
	Attempt int             `json:"attempt"`
	Seq     int64           `json:"seq"`
	Cred    string          `json:"cred"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Reply is the control plane's answer to one message.
type Reply struct {
	OK      bool            `json:"ok"`
	Class   string          `json:"class,omitempty"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// RPCError is the error a worker sees for a refused call; Class says whether a retry can help.
type RPCError struct {
	Class, Code, Message string
}

func (e *RPCError) Error() string { return e.Class + ": " + e.Message }

// Errors for the worker side.
var (
	ErrFenced = errors.New("workflow: the control plane closed this worker's session")
)

// Conn is what a worker may call. Call returns the reply; a transport failure is an error. In process it is a function call, for a
// process executor it is a unix socket.
type Conn interface {
	Call(ctx context.Context, m Message) (Reply, error)
}

// RunEnvelope is the only thing a worker gets (WORKFLOWS 7.2): no vault secret, no datasource credential, no long lived token.
type RunEnvelope struct {
	RunID       string
	Attempt     int
	Tenant      string // informational: the control plane never takes the tenant from a worker message
	Definition  json.RawMessage
	DefHash     string
	Params      map[string]any
	Limits      EnvLimits
	Cred        string // the run credential, bound to run, attempt and executor instance
	Deadline    time.Time
	Heartbeat   time.Duration
	Traceparent string
	Correlation string
	Faults      json.RawMessage // chaos suite only (build tag workflowfault); always empty in a release build
}

// EnvLimits are the effective limits the worker self accounts; the control plane enforces them again from outside.
type EnvLimits struct {
	MemoryBytes   int64
	MaxOutput     int // bytes per step output
	MaxRows       int // rows held in one frame set
	StepTimeoutMs int
	// MaxMessageBytes is the largest message payload the control plane accepts from the worker; the process executor bounds a frame by it.
	MaxMessageBytes int
}

// Handle is the control plane's grip on one started worker.
type Handle interface {
	// Cancel asks the worker to stop at the next step boundary; idempotent. After grace the executor kills it.
	Cancel(grace time.Duration)
	// Kill is the hard stop; always available, never blocks longer than a second, idempotent.
	Kill() error
	// Done closes when the worker has ended (normally, killed or crashed).
	Done() <-chan struct{}
}

// Executor runs steps for a run. Start never blocks on the run.
type Executor interface {
	Class() string
	Start(ctx context.Context, env RunEnvelope, conn Conn) (Handle, error)
	// Isolation reports what separates the worker from the server, element by element (the status API shows it, WORKFLOWS 7.1a).
	Isolation() map[string]bool
}

// ---- payloads (decoded strictly by the control plane) ----

type helloPayload struct {
	Version int `json:"version"`
}
type heartbeatPayload struct {
	StepsInFlight int   `json:"stepsInFlight"`
	HeldBytes     int64 `json:"heldBytes"`
}
type stepStartedPayload struct {
	StepID  string `json:"stepId"`
	Key     string `json:"key"`
	Attempt int    `json:"attempt"`
}
type stepFinishedPayload struct {
	StepID      string          `json:"stepId"`
	Key         string          `json:"key"`
	Status      string          `json:"status"` // succeeded, failed, skipped, timed_out, cancelled
	Class       string          `json:"class,omitempty"`
	Message     string          `json:"message,omitempty"`
	RowsWritten int64           `json:"rowsWritten,omitempty"`
	Attempts    int             `json:"attempts"`
	Output      json.RawMessage `json:"output,omitempty"`
}
type queryPayload struct {
	StepID string         `json:"stepId"`
	Key    string         `json:"key"`
	Vars   map[string]any `json:"vars,omitempty"` // loop variables: values only, the control plane renders the text from the definition
}
type writePayload struct {
	StepID         string          `json:"stepId"`
	Key            string          `json:"key"`
	Target         Target          `json:"target"`
	IdempotencyKey string          `json:"idempotencyKey"`
	Frames         json.RawMessage `json:"frames"`
}
type actionPayload struct {
	StepID string         `json:"stepId"`
	Key    string         `json:"key"`
	Args   map[string]any `json:"args,omitempty"`
}
type donePayload struct {
	Status  string          `json:"status"` // succeeded, failed, cancelled
	Class   string          `json:"class,omitempty"`
	Message string          `json:"message,omitempty"`
	StepID  string          `json:"stepId,omitempty"`
	Outputs json.RawMessage `json:"outputs,omitempty"`
}
