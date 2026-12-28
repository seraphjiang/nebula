package workflow

import (
	"context"
	"errors"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

// ScheduleTarget is what the scheduler (X35.2, SCHEDULER 12) needs to know about a workflow it is asked to run unattended: the
// stored definition hash (the exact version a job approval covers, so an edit after approval changes the job hash) and whether the
// parameters validate against the definition's schema, with the same rules as a manual start. Run as `user` workflows cannot be
// scheduled (WF015): nobody is present to be that user. The caller has already decided that the person may execute the workflow; this
// reads no rights. A missing workflow is ErrNotFound.
func (s *Service) ScheduleTarget(ctx context.Context, tenantID, workflowID string, params map[string]any) (hash string, err error) {
	w, err := s.db.getDef(ctx, tenantID, workflowID, 0)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", ErrNotFound
		}
		return "", err
	}
	def, err := ParseDefinition(w.Definition)
	if err != nil {
		return "", err
	}
	if def.Run.As.Kind == "user" {
		return "", apierr.Validation("a workflow that runs as the person who starts it cannot be scheduled", "Set run.as to a service identity or a creator delegation first.")
	}
	if _, perr := ResolveParams(def, params); perr != nil {
		return "", perr
	}
	return w.Hash, nil
}

// ScheduleRuntime is the longest a run of the workflow may take now: its own run.maxRuntimeMs capped by the operator ceiling, the same
// number a run is given (R84-01). The scheduler derives the time limit of the job from it.
func (s *Service) ScheduleRuntime(ctx context.Context, tenantID, workflowID string) (time.Duration, error) {
	w, err := s.db.getDef(ctx, tenantID, workflowID, 0)
	if err != nil {
		return 0, err
	}
	def, err := ParseDefinition(w.Definition)
	if err != nil {
		return 0, err
	}
	rt, _, _, _, _, _ := effective(def, s.o.Limits(ctx))
	return rt, nil
}
