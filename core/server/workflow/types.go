// Package workflow is the control plane of the workflow engine (X41.2a, ADR 0006, docs/WORKFLOWS.md): definitions as the owned
// resource type core.workflow, the semantic validator (rule codes WF001 to WF026), the expression evaluator, runs, steps and effect
// records, quotas, audit before commit, and the in process executor. A workflow is data; steps run in an executor behind the
// RPC contract of WORKFLOWS 7.3 and reach data only through the control plane, which authorizes every call as the run's identity.
// The process executor (X41.2b), the editor (X41.3) and remote executors (X41.6) are not here.
package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// Format is the only definition format version.
const Format = 1

// Hard limits that no configuration can raise.
const (
	MaxStepOutputBytes = 1 << 20   // one step's stored output (WORKFLOWS 15, decision 8)
	MaxDefinitionBytes = 256 << 10 // a definition document
	MaxSteps           = 300
	MaxDepth           = 6
	MaxLoopIterations  = 1000
	MaxCallDepth       = 3
	SyncCapMs          = 60000
	MaxWaitSeconds     = 60
)

// Problem is one validation finding: a stable rule code, a JSON path and a plain message.
type Problem struct {
	Code    string `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (p Problem) String() string { return p.Code + " " + p.Path + ": " + p.Message }

// Definition is a validated workflow document. Decode it only after Validate returned no problems.
type Definition struct {
	Schema      string            `json:"$schema,omitempty"`
	Format      int               `json:"format"`
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Description string            `json:"description,omitempty"`
	Params      map[string]Param  `json:"params,omitempty"`
	Run         RunSpec           `json:"run"`
	Triggers    []Trigger         `json:"triggers,omitempty"`
	Steps       []Step            `json:"steps"`
	Outputs     map[string]string `json:"outputs,omitempty"`
}

// Param is a typed run parameter (WORKFLOWS 3.2). There is no secret type.
type Param struct {
	Type        string   `json:"type"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Default     any      `json:"default,omitempty"`
	Enum        []any    `json:"enum,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	MaxItems    int      `json:"maxItems,omitempty"`
	MaxLength   int      `json:"maxLength,omitempty"`
}

// RunAs is the run identity (WORKFLOWS 4).
type RunAs struct {
	Kind       string   `json:"kind"` // user, creator, service
	Delegation string   `json:"delegation,omitempty"`
	Identity   string   `json:"identity,omitempty"`
	Scopes     []string `json:"scopes,omitempty"`
}

// RunSpec holds limits and identity.
type RunSpec struct {
	As            RunAs  `json:"as"`
	Mode          string `json:"mode,omitempty"`
	MaxRuntimeMs  int    `json:"maxRuntimeMs"`
	StepTimeoutMs int    `json:"stepTimeoutMs,omitempty"`
	MemoryMb      int    `json:"memoryMb,omitempty"`
	MaxOutputKb   int    `json:"maxOutputKb,omitempty"`
	MaxRows       int    `json:"maxRows,omitempty"`
	MaxQueries    int    `json:"maxQueries,omitempty"`
	MaxRetries    *int   `json:"maxRetries,omitempty"`
	Concurrency   int    `json:"concurrency,omitempty"`
	ExecutorClass string `json:"executorClass,omitempty"`
}

// Trigger enables a start path; it never grants one.
type Trigger struct {
	Type       string `json:"type"`
	Approval   string `json:"approval,omitempty"`
	Cron       string `json:"cron,omitempty"`
	EveryMs    int    `json:"everyMs,omitempty"`
	Timezone   string `json:"timezone,omitempty"`
	Missed     string `json:"missed,omitempty"`
	MaxCatchUp int    `json:"maxCatchUp,omitempty"`
}

// Backoff and Retry follow WORKFLOWS 3.4.
type Backoff struct {
	Kind      string  `json:"kind"`
	InitialMs int     `json:"initialMs"`
	MaxMs     int     `json:"maxMs,omitempty"`
	Factor    float64 `json:"factor,omitempty"`
	Jitter    *bool   `json:"jitter,omitempty"`
}

type Retry struct {
	Attempts int      `json:"attempts"`
	Backoff  *Backoff `json:"backoff,omitempty"`
	On       []string `json:"on,omitempty"`
}

// Target names where a write step writes. The control plane checks (step id, target) against this on every Data.Write (R54-05).
type Target struct {
	Kind       string `json:"kind"`
	Datasource string `json:"datasource,omitempty"`
	Name       string `json:"name"`
}

// Branch is one branch of a parallel step.
type Branch struct {
	ID    string `json:"id"`
	Steps []Step `json:"steps"`
}

// Case is one case of a decision.
type Case struct {
	When  string `json:"when"`
	Steps []Step `json:"steps"`
}

// Step is the union of the 15 built in step kinds; which members are used depends on Type.
type Step struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Title     string `json:"title,omitempty"`
	TimeoutMs int    `json:"timeoutMs,omitempty"`
	Retry     *Retry `json:"retry,omitempty"`
	OnError   string `json:"onError,omitempty"`

	Datasource string `json:"datasource,omitempty"`
	Language   string `json:"language,omitempty"`
	Query      string `json:"query,omitempty"`
	From       string `json:"from,omitempty"`
	To         string `json:"to,omitempty"`
	MaxRows    int    `json:"maxRows,omitempty"`
	Cache      string `json:"cache,omitempty"`

	Input          json.RawMessage `json:"input,omitempty"` // string or list of strings
	Op             string          `json:"op,omitempty"`
	Args           map[string]any  `json:"args,omitempty"`
	Target         *Target         `json:"target,omitempty"`
	Mode           string          `json:"mode,omitempty"`
	Key            []string        `json:"key,omitempty"`
	IdempotencyKey string          `json:"idempotencyKey,omitempty"`

	Resource  string `json:"resource,omitempty"`
	Workflow  string `json:"workflow,omitempty"`
	Wait      *bool  `json:"wait,omitempty"`
	Extension string `json:"extension,omitempty"`
	Action    string `json:"action,omitempty"`

	Steps          []Step   `json:"steps,omitempty"`
	Branches       []Branch `json:"branches,omitempty"`
	MaxConcurrency int      `json:"maxConcurrency,omitempty"`
	Join           string   `json:"join,omitempty"`
	OnBranchError  string   `json:"onBranchError,omitempty"`
	ForEach        string   `json:"forEach,omitempty"`
	As             string   `json:"as,omitempty"`
	MaxIterations  int      `json:"maxIterations,omitempty"`
	Cases          []Case   `json:"cases,omitempty"`
	Otherwise      []Step   `json:"otherwise,omitempty"`
	DurationMs     int      `json:"durationMs,omitempty"`
	Message        string   `json:"message,omitempty"`
}

// InputRefs returns the input expressions of a transform or write step.
func (s Step) InputRefs() []string {
	if len(s.Input) == 0 {
		return nil
	}
	var one string
	if json.Unmarshal(s.Input, &one) == nil {
		return []string{one}
	}
	var many []string
	_ = json.Unmarshal(s.Input, &many)
	return many
}

// Walk visits every step in document order, parents before children, with its depth (1 for the root list).
func Walk(steps []Step, depth int, f func(s Step, depth int)) {
	for _, s := range steps {
		f(s, depth)
		Walk(s.Steps, depth+1, f)
		for _, b := range s.Branches {
			Walk(b.Steps, depth+1, f)
		}
		for _, c := range s.Cases {
			Walk(c.Steps, depth+1, f)
		}
		Walk(s.Otherwise, depth+1, f)
	}
}

// HasWriteEffects reports a step that changes data or state outside the run (write, refresh, render, action, child workflow).
func (d *Definition) HasWriteEffects() bool {
	w := false
	Walk(d.Steps, 1, func(s Step, _ int) {
		switch s.Type {
		case "write", "visualization.refresh", "metric.refresh", "dashboard.refresh", "report.render", "action.call", "workflow.call":
			w = true
		}
	})
	return w
}

// FindStep returns the step with the id.
func (d *Definition) FindStep(id string) (Step, bool) {
	var out Step
	found := false
	Walk(d.Steps, 1, func(s Step, _ int) {
		if s.ID == id && !found {
			out, found = s, true
		}
	})
	return out, found
}

// Hash is the sha256 of the canonical definition (hex): the version pin of a run and the audit reference.
func Hash(raw []byte) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		sum := sha256.Sum256(raw)
		return hex.EncodeToString(sum[:])
	}
	b, _ := json.Marshal(v) // encoding/json sorts map keys: a canonical form
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// BindingHash covers what a stored authority is bound to: all steps, run, triggers and the parameter definitions with their defaults
// (WORKFLOWS 4.2a). Title and description do not count; any other edit invalidates a delegation or service binding. Children pins
// are added by the caller (workflow.call children are pinned by their own binding hash).
func BindingHash(raw []byte, children map[string]string) (string, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", err
	}
	part := map[string]any{"steps": m["steps"], "run": m["run"], "triggers": m["triggers"], "params": m["params"], "id": m["id"]}
	if len(children) > 0 {
		part["children"] = children
	}
	b, err := json.Marshal(part)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// ChildWorkflows lists the workflow ids called by workflow.call steps.
func (d *Definition) ChildWorkflows() []string {
	seen := map[string]bool{}
	var out []string
	Walk(d.Steps, 1, func(s Step, _ int) {
		if s.Type == "workflow.call" && !seen[s.Workflow] {
			seen[s.Workflow] = true
			out = append(out, s.Workflow)
		}
	})
	return out
}

// ParseDefinition decodes a document that already passed Validate.
func ParseDefinition(raw []byte) (*Definition, error) {
	var d Definition
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("workflow: bad definition: %w", err)
	}
	return &d, nil
}
