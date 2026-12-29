package scheduler

import (
	"context"
	"sync"
	"testing"
)

type fakeReports struct {
	mu    sync.Mutex
	hash  map[string]string
	deny  map[string]string // user -> reason
	calls int
}

func (f *fakeReports) ScheduleTarget(_ context.Context, _, id string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h, ok := f.hash[id]
	if !ok {
		return "", ErrNotFound
	}
	return h, nil
}

func (f *fakeReports) MayRun(_ context.Context, _, user, _ string) (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if why, ok := f.deny[user]; ok {
		return false, why
	}
	return true, ""
}

func reportJob(t *testing.T, e *env, fr *fakeReports, fi *fakeJobIdentities) (*Job, context.Context) {
	t.Helper()
	e.s.o.Reports, e.s.o.Identities = fr, fi
	ed := e.person("A", "ed", "editor")
	j, err := e.s.CreateJob(ed, JobSpec{Name: "Weekly errors", Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "si_x"},
		Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *"}}}, false)
	if err != nil {
		t.Fatal(err)
	}
	h, err := e.s.BindingHash(context.Background(), "A", j.ID)
	if err != nil || h != HashJob(j, fr.hash["rp_1"]) {
		t.Fatalf("%q %v", h, err)
	}
	fi.bound[j.ID] = BoundJob{Identity: "si_x", Hash: h, Scopes: []string{"read", "query"}, Datasources: []string{"p"}}
	a, err := e.s.ApproveJob(ed, j.ID, j.Hash)
	if err != nil || a.State != StateActive || a.WorkflowHash != "sha256:src1" {
		t.Fatalf("%v %+v", err, a)
	}
	return a, ed
}

// RPT-1 (first half): the content of the source is inside the job hash. Edit it after approval and the next trigger is denied and the job is
// in review; the live hash is what a new binding and approval are made for.
func TestReportSourceChangeSendsTheJobBackToReview(t *testing.T) {
	var ran int
	e := newEnv(t, func(o *Options, _ *env) {
		o.Handlers = map[string]Handler{KindReportRun: HandlerFunc(func(context.Context, *Job, *Run) (any, error) { ran++; return nil, nil })}
	})
	fr := &fakeReports{hash: map[string]string{"rp_1": "sha256:src1"}, deny: map[string]string{}}
	fi := &fakeJobIdentities{bound: map[string]BoundJob{}}
	j, ed := reportJob(t, e, fr, fi)
	r := e.run(ed, j.ID, "k1")
	e.drain()
	if g := e.state("A", r.ID); g.State != RunSucceeded || ran != 1 {
		t.Fatalf("%+v ran %d", g, ran)
	}
	if len(fi.mints) == 0 {
		t.Fatal("no mint")
	}
	for _, m := range fi.mints { // at admission and at the start of the attempt
		if m.Hash != HashJob(j, "sha256:src1") {
			t.Fatalf("the identity was minted for another hash: %+v", m)
		}
	}
	fr.mu.Lock()
	fr.hash["rp_1"] = "sha256:src2" // someone edited the saved query
	fr.mu.Unlock()
	r2 := e.run(ed, j.ID, "k2")
	e.drain()
	if g := e.state("A", r2.ID); g.State != RunDenied || g.Reason != "binding_changed" || ran != 1 {
		t.Fatalf("%+v ran %d", g, ran)
	}
	if cur, _ := e.s.db.getJob(context.Background(), "A", j.ID); cur.State != StatePendingReview {
		t.Fatalf("%s", cur.State)
	}
}

func TestReportAuthorLosingReadDeniesTheRun(t *testing.T) {
	e := newEnv(t, func(o *Options, _ *env) {
		o.Handlers = map[string]Handler{KindReportRun: HandlerFunc(func(context.Context, *Job, *Run) (any, error) { return nil, nil })}
	})
	fr := &fakeReports{hash: map[string]string{"rp_1": "sha256:src1"}, deny: map[string]string{}}
	fi := &fakeJobIdentities{bound: map[string]BoundJob{}}
	j, ed := reportJob(t, e, fr, fi)
	fr.mu.Lock()
	fr.deny["ed"] = "read_lost"
	fr.mu.Unlock()
	r := e.run(ed, j.ID, "k1")
	e.drain()
	if g := e.state("A", r.ID); g.State != RunDenied || g.Reason != "read_lost" {
		t.Fatalf("%+v", g)
	}
	if cur, _ := e.s.db.getJob(context.Background(), "A", j.ID); cur.State != StatePendingReview {
		t.Fatalf("%s", cur.State)
	}
}

func TestReportJobNeedsAnExistingReadableReport(t *testing.T) {
	e := newEnv(t)
	fr := &fakeReports{hash: map[string]string{}, deny: map[string]string{}}
	e.s.o.Reports = fr
	ed := e.person("A", "ed", "editor")
	spec := JobSpec{Name: "Weekly errors", Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "si_x"}, Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *"}}}
	if _, err := e.s.CreateJob(ed, spec, false); status(err) != 404 {
		t.Fatalf("a missing report: %v", err)
	}
	fr.hash["rp_1"] = "sha256:src1"
	fr.deny["ed"] = "read_lost"
	if _, err := e.s.CreateJob(ed, spec, false); status(err) != 404 { // no oracle: the same answer as for a report that does not exist
		t.Fatalf("an unreadable report: %v", err)
	}
	delete(fr.deny, "ed")
	bad := spec
	bad.Params = []byte(`{"reportId":"rp_1","extra":1}`)
	if _, err := e.s.CreateJob(ed, bad, false); status(err) != 422 && status(err) != 400 {
		t.Fatalf("unknown params: %v", err)
	}
	e.s.o.Reports = nil
	if _, err := e.s.CreateJob(ed, spec, false); status(err) != 503 {
		t.Fatalf("no reports module: %v", err)
	}
}
