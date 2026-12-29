package alerting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"nebula.dev/nebula/core/server/scheduler"
)

// Handler runs the job kind alert.evaluate (ALERTING 3.1). Register it as scheduler.Options.Handlers[scheduler.KindAlertEvaluate].
func (s *Service) Handler() scheduler.Handler { return alertHandler{s} }

type alertHandler struct{ s *Service }

func (h alertHandler) Run(ctx context.Context, j *scheduler.Job, r *scheduler.Run) (any, error) {
	var p struct {
		GroupID string `json:"groupId"`
	}
	dec := json.NewDecoder(bytes.NewReader(j.Params))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil || p.GroupID == "" {
		return nil, scheduler.Permanent("params_invalid", "the job does not name a rule group")
	}
	if h.s.o.Enabled != nil && !h.s.o.Enabled(ctx, j.Tenant) {
		return GroupResult{Skipped: "disabled"}, nil
	}
	if j.Identity.Type != "service" || j.Identity.ID == "" {
		return nil, scheduler.Permanent("identity_required", "an alert job runs as a service identity")
	}
	runID := ""
	if r != nil {
		runID = r.ID
	}
	res, err := h.s.EvaluateGroup(ctx, j.Tenant, p.GroupID, j.ID, j.Identity.ID, runID)
	switch {
	case errors.Is(err, ErrEvalUnavailable):
		return nil, scheduler.Permanent("unavailable", "alert evaluation is not available on this server")
	case errors.Is(err, ErrGroupGone):
		return nil, scheduler.Permanent("target_missing", "the rule group no longer exists")
	case errors.Is(err, ErrSuperseded):
		return nil, scheduler.Permanent("superseded", "the group has a newer evaluation job; this one no longer evaluates it")
	case errors.Is(err, ErrNoRunPrincipal), errors.Is(err, ErrIdentityMismatch):
		return nil, scheduler.Permanent("denied", "the job is not bound to what the group was approved with")
	case err != nil:
		return nil, scheduler.Transient("eval_failed", "the evaluation could not start")
	}
	return res, nil
}
