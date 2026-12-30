package main

import (
	"errors"
	"testing"

	"nebula.dev/nebula/core/server/alerting"
	"nebula.dev/nebula/core/server/scheduler"
)

// R119-02: a group row that points at a job of another kind reads as gone; only the state and reason of an alert.evaluate job come through.
func TestStatusInfoReadsOnlyTheGroupsOwnKindOfJob(t *testing.T) {
	for _, kind := range []string{scheduler.KindHeartbeat, scheduler.KindWorkflowRun, scheduler.KindReportRun, ""} {
		if _, err := statusInfo(&scheduler.JobStatus{ID: "j_1", Kind: kind, State: "active"}); !errors.Is(err, alerting.ErrJobGone) {
			t.Errorf("a job of kind %q must read as gone, got %v", kind, err)
		}
	}
	in, err := statusInfo(&scheduler.JobStatus{ID: "j_1", Kind: scheduler.KindAlertEvaluate, State: "paused", Reason: "maintenance"})
	if err != nil || in.ID != "j_1" || in.State != "paused" || in.Reason != "maintenance" || in.Identity != "" || in.ReasonByPerson {
		t.Errorf("an evaluation job: %+v %v", in, err)
	}
}

// R120-02: whether the reason is a person's own words travels from the scheduler's status to the alerting job info.
func TestStatusInfoCarriesWhetherAPersonPaused(t *testing.T) {
	in, err := statusInfo(&scheduler.JobStatus{ID: "j_1", Kind: scheduler.KindAlertEvaluate, State: "paused", Reason: "maintenance", ByPerson: true})
	if err != nil || !in.ReasonByPerson {
		t.Errorf("a pause by a person: %+v %v", in, err)
	}
}
