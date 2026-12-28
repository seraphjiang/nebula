package scheduler

import (
	"context"
	"errors"
	"strconv"
)

// The workflow.run kind (X41.5): the scheduler starts a run of the stored workflow and waits for it, so the state of the scheduler run
// follows the workflow run (concurrency `forbid` skips an occurrence that finds the last one still running) and the history of the job
// links to the workflow runs. The job carries no identity of its own: the workflow's `run.as` (a service identity binding or a creator
// delegation) is the one authority record, checked by the workflow module for the exact stored version.

// WorkflowRunner is what the kind needs from the workflow module.
type WorkflowRunner interface {
	// Start starts a run for a job. hash is the definition hash the job approval covers; key is the scheduler run key and attempt (the same
	// key returns the same run). A refusal is a *RunnerError.
	Start(ctx context.Context, r WorkflowStart) (WorkflowRef, error)
	// Wait blocks until the run ends or ctx ends.
	Wait(ctx context.Context, tenantID, runID string) (WorkflowOutcome, error)
	// Cancel stops a run (the attempt was cancelled or timed out).
	Cancel(tenantID, runID string)
}

// WorkflowRef names a run that was started and says whether its workflow only reads.
type WorkflowRef struct {
	ID       string
	ReadOnly bool
}

// WorkflowStart is one request to start a scheduled workflow run.
type WorkflowStart struct {
	Tenant, Workflow, Hash, Job, JobRun, Key string
	Params                                   map[string]any
}

// WorkflowOutcome is how a workflow run ended.
type WorkflowOutcome struct {
	RunID, Workflow string
	Version         int
	State           string // succeeded, failed, cancelled, timed_out, limit_exceeded
	ErrorClass      string
	ErrorCode       string
	// ReadOnly is true when the definition has no step with an effect, so a failed run may be started again.
	ReadOnly bool
}

// RunnerError is a refusal of the workflow module. Retry says it is temporary.
type RunnerError struct {
	Code, Message string
	Retry         bool
}

func (e *RunnerError) Error() string { return e.Code + ": " + e.Message }

type workflowHandler struct{ r WorkflowRunner }

// transientClasses are workflow error classes that say "the world was not ready", not "the workflow is wrong".
var transientClasses = map[string]bool{"unavailable": true, "timeout": true, "rate_limited": true, "executor_lost": true}

func (h workflowHandler) Run(ctx context.Context, j *Job, r *Run) (any, error) {
	wp, err := parseWorkflowParams(j.Params)
	if err != nil {
		return nil, Permanent("params_invalid", "the stored parameters are not valid")
	}
	// the workflow run's idempotency key is the scheduler run key and the attempt: a retry after a refusal never starts a second run for
	// the same attempt, and an attempt after a failed run is a new run only when the workflow has no effects (below)
	ref, err := h.r.Start(ctx, WorkflowStart{Tenant: j.Tenant, Workflow: wp.WorkflowID, Hash: j.WorkflowHash, Params: wp.Parameters, Job: j.ID, JobRun: r.ID, Key: r.RunKey + "/" + strconv.Itoa(r.Attempt)})
	if err != nil {
		var re *RunnerError
		if errors.As(err, &re) {
			if re.Retry {
				return nil, Transient(re.Code, re.Message)
			}
			return nil, Permanent(re.Code, re.Message)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, Transient("unavailable", "the workflow module is not available")
	}
	id := ref.ID
	out, err := h.r.Wait(ctx, j.Tenant, id)
	if err != nil {
		if ctx.Err() != nil { // timed out or cancelled: the workflow run is told to stop
			h.r.Cancel(j.Tenant, id)
			if !ref.ReadOnly {
				// a run that started and has effects is never started again: it may have done part of its work (R83-01). The handler's decision
				// beats the engine's own rule that a timeout is retried.
				return map[string]any{"workflowRun": id, "workflow": wp.WorkflowID, "state": "stopped"}, Permanent("timeout", "the workflow run was stopped and is not started again because it has effects")
			}
			return nil, ctx.Err()
		}
		return nil, Transient("unavailable", "the workflow run could not be read")
	}
	summary := map[string]any{"workflowRun": out.RunID, "workflow": out.Workflow, "version": out.Version, "state": out.State}
	if out.State == "succeeded" {
		return summary, nil
	}
	// a started run that failed is final unless it only reads and the failure was the world's: an effect must never happen twice
	msg := "the workflow run ended as " + out.State
	if out.ReadOnly && transientClasses[out.ErrorClass] && out.State != "cancelled" {
		return summary, Transient("workflow_"+out.State, msg)
	}
	return summary, Permanent("workflow_"+out.State, msg)
}
