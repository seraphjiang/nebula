package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/alerting"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/scheduler"
	"nebula.dev/nebula/core/server/svcid"
)

// groupJobs gives approving an alert group its evaluation job (X25.p13-1, docs/ALERTING.md 3.1): one `alert.evaluate` job per group, bound to the
// group's service identity and approved, as the person who approves the group. Nothing is done as the system and no right is widened: creating the job
// needs `create` on jobs, the binding needs `use` on the identity and the level's step-up, approving the job needs `write` and the same step-up. A refusal
// at any step is returned to the approver, and the group then says it is not scheduled. The scheduler and the identity service are built later than
// alerting, so they are looked up when used.
type groupJobs struct{}

var alertBindScopes = []string{"query"} // the least an alert evaluation needs (ALERTING 3.2); the binding ceiling can only cut it further

func (groupJobs) Ensure(ctx context.Context, g alerting.GroupJobSpec) (alerting.JobInfo, error) {
	sc, sv := currentScheduler, currentSvcid
	if sc == nil || sv == nil {
		return alerting.JobInfo{}, apierr.New(503, "unavailable", "scheduled jobs or service identities are not available on this server", "Ask an operator.")
	}
	var j *scheduler.Job
	note := ""
	if g.JobID != "" {
		old, err := sc.GetJob(ctx, g.JobID)
		switch {
		case err == nil && jobFits(old, g):
			j = old
		case err == nil:
			note = retire(ctx, sc, old) // the group was edited (identity or interval): the old job must not keep checking on the old terms
		case apierr.From(err).Status == 404 || apierr.From(err).Status == 403:
			// the approver cannot read the old job, so cannot pause it; a new job is made and the link moves to it, which is what stops the old one
			note = "The earlier evaluation job " + g.JobID + " could not be read by you, so it was not paused; it is refused at its next run because the group has a newer job."
		default:
			return alerting.JobInfo{}, err
		}
	}
	if j == nil {
		name := "Alert checks: " + g.GroupName
		if len([]rune(name)) > 120 {
			name = string([]rune(name)[:120])
		}
		made, err := sc.CreateJob(ctx, scheduler.JobSpec{
			Name: name, Description: "Checks the rules of one alert group on its interval (made when the group was approved).", Kind: scheduler.KindAlertEvaluate,
			Params:    []byte(`{"groupId":"` + g.GroupID + `"}`),
			Schedules: []scheduler.Schedule{{Type: scheduler.TypeInterval, EverySec: int64(g.Interval / time.Second)}},
			Identity:  scheduler.IdentityRef{Type: scheduler.IdentityService, ID: g.Identity},
		}, false)
		if err != nil {
			return alerting.JobInfo{}, err
		}
		j = made
	}
	info := infoOf(j)
	info.Note = note
	hash, err := sc.BindingHash(ctx, g.Tenant, j.ID)
	if err != nil {
		return info, err
	}
	if _, err := sv.Bind(ctx, svcid.BindRequest{SubjectKind: svcid.SubjectJob, SubjectID: j.ID, Identity: g.Identity, Scopes: alertBindScopes, Hash: hash}); err != nil {
		return info, err
	}
	if j.State == scheduler.StatePendingReview {
		fresh, err := sc.GetJob(ctx, j.ID)
		if err != nil {
			return info, err
		}
		if j, err = sc.ApproveJob(ctx, j.ID, fresh.Hash); err != nil {
			return info, err
		}
	}
	if j.State == scheduler.StatePaused {
		if res, err := sc.ResumeJob(ctx, j.ID); err == nil {
			j = res
		} else {
			return withNote(infoOf(j), note), err
		}
	}
	return withNote(infoOf(j), note), nil
}

func withNote(in alerting.JobInfo, note string) alerting.JobInfo {
	in.Note = note
	return in
}

func (groupJobs) Info(ctx context.Context, id string) (alerting.JobInfo, error) {
	sc := currentScheduler
	if sc == nil {
		return alerting.JobInfo{}, errors.New("no scheduler")
	}
	j, err := sc.GetJob(ctx, id)
	if err != nil {
		if apierr.From(err).Status == 404 || apierr.From(err).Status == 403 {
			return alerting.JobInfo{}, alerting.ErrJobGone
		}
		return alerting.JobInfo{}, err
	}
	return infoOf(j), nil
}

func infoOf(j *scheduler.Job) alerting.JobInfo {
	in := alerting.JobInfo{ID: j.ID, State: j.State, Reason: strings.TrimSpace(j.StateReason), Identity: j.Identity.ID}
	if len(j.Schedules) == 1 && j.Schedules[0].Type == scheduler.TypeInterval {
		in.Every = time.Duration(j.Schedules[0].EverySec) * time.Second
	}
	return in
}

// jobFits says whether an existing job still does what the approved group asks: same kind, same group, same identity, same interval.
func jobFits(j *scheduler.Job, g alerting.GroupJobSpec) bool {
	in := infoOf(j)
	return j.Kind == scheduler.KindAlertEvaluate && in.Identity == g.Identity && in.Every == g.Interval && strings.Contains(string(j.Params), `"`+g.GroupID+`"`) &&
		(j.State == scheduler.StateActive || j.State == scheduler.StatePaused || j.State == scheduler.StatePendingReview)
}

// retire pauses a job the group no longer matches and returns what could not be done, in words for the approver ("" when the pause went through).
// The pause is hygiene only: the evaluator refuses every run of a job that is not the group's current job (R96-01), so a refused pause (the
// hardened level caps it at 24 h, a person may lack the right) or the sweep resuming it later leaves nothing running.
func retire(ctx context.Context, sc *scheduler.Service, j *scheduler.Job) string {
	if j.State != scheduler.StateActive {
		return ""
	}
	if _, err := sc.PauseJob(ctx, j.ID, time.Now().Add(23*time.Hour), "replaced by a new job after the group changed"); err != nil {
		return "The earlier evaluation job " + j.ID + " could not be paused (" + apierr.From(err).Message + "); it is refused at its next run because the group has a newer job."
	}
	return ""
}
