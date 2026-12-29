package scheduler

import (
	"context"
	"sync"
	"testing"

	"nebula.dev/nebula/core/server/svcid"
	"nebula.dev/nebula/core/server/tenant"
)

// fakeJobIdentities stands for the identity module.
type fakeJobIdentities struct {
	mu    sync.Mutex
	bound map[string]BoundJob // by job id
	mints []JobMint
	deny  error
}

func (f *fakeJobIdentities) Bound(_ context.Context, _, jobID string) (BoundJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.bound[jobID]
	if !ok {
		return BoundJob{}, ErrNotFound
	}
	return b, nil
}

func (f *fakeJobIdentities) Principal(_ context.Context, r JobMint) (tenant.Principal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mints = append(f.mints, r)
	if f.deny != nil {
		return tenant.Principal{}, f.deny
	}
	return tenant.Principal{AuthMethod: tenant.AuthService, TenantID: r.Tenant, UserID: "svc:" + r.Identity, Scopes: r.Scopes, Datasources: []string{}, Roles: []string{}, Groups: []string{}, TokenID: r.RunID}, nil
}

// X35.3d: a job of an identity kind is approved only when its binding is active for this identity and this version of the job, and every run
// is admitted only after the run principal was minted from the binding.
func TestIdentityKindJobNeedsItsBindingAndMintsPerRun(t *testing.T) {
	e := newEnv(t)
	fi := &fakeJobIdentities{bound: map[string]BoundJob{}}
	e.s.o.Identities = fi
	ed := e.person("A", "ed", "editor")
	j, err := e.s.CreateJob(ed, JobSpec{Name: "Weekly", Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "si_x"}, Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *"}}}, false)
	if err != nil || j.State != StatePendingReview {
		t.Fatalf("%v %+v", err, j)
	}
	h, err := e.s.BindingHash(context.Background(), "A", j.ID)
	if err != nil || h != HashJob(j, "") {
		t.Fatalf("%q %v", h, err)
	}
	if _, err := e.s.ApproveJob(ed, j.ID, j.Hash); status(err) != 409 {
		t.Fatalf("no binding: %v", err)
	}
	fi.bound[j.ID] = BoundJob{Identity: "si_x", Hash: "stale", Scopes: []string{"read"}, Datasources: []string{"p"}}
	if _, err := e.s.ApproveJob(ed, j.ID, j.Hash); status(err) != 409 {
		t.Fatalf("binding for another version: %v", err)
	}
	fi.bound[j.ID] = BoundJob{Identity: "si_other", Hash: h, Scopes: []string{"read"}}
	if _, err := e.s.ApproveJob(ed, j.ID, j.Hash); status(err) != 409 {
		t.Fatalf("binding to another identity: %v", err)
	}
	fi.bound[j.ID] = BoundJob{Identity: "si_x", Hash: h, Scopes: []string{"read"}, Datasources: []string{"p"}}
	a, err := e.s.ApproveJob(ed, j.ID, j.Hash)
	if err != nil || a.State != StateActive || a.Binding == nil || len(a.Binding.Ceiling.Scopes) != 1 || a.Binding.Ceiling.Datasources[0] != "p" {
		t.Fatalf("%v %+v", err, a)
	}
	r, _, err := e.s.RunNow(ed, j.ID, "idem-1")
	if err != nil || r.State == RunDenied || len(fi.mints) != 1 {
		t.Fatalf("%v %+v mints %d", err, r, len(fi.mints))
	}
	if m := fi.mints[0]; m.Tenant != "A" || m.Job != j.ID || m.Identity != "si_x" || m.RunID != r.ID || m.Hash != h || len(m.Scopes) != 2 {
		t.Fatalf("%+v", m)
	}
	// a refusal of the identity module denies the run and pauses the job for review
	fi.deny = &svcid.ErrDenied{Reason: "binder_demoted"}
	r, _, err = e.s.RunNow(ed, j.ID, "idem-2")
	if err != nil || r.State != RunDenied || r.Reason != "binder_demoted" {
		t.Fatalf("%v %+v", err, r)
	}
	if got, _ := e.s.GetJob(ed, j.ID); got.State != StatePendingReview {
		t.Fatalf("job %s", got.State)
	}
}

func TestIdentityKindWithoutTheModuleNeverRuns(t *testing.T) {
	e := newEnv(t)
	ed := e.person("A", "ed", "editor")
	j, _ := e.s.CreateJob(ed, JobSpec{Name: "Weekly", Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "si_x"}, Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *"}}}, false)
	if _, err := e.s.ApproveJob(ed, j.ID, j.Hash); status(err) != 501 {
		t.Fatalf("%v", err)
	}
	// a heartbeat has no identity of its own: it cannot be bound
	hb := e.heartbeat(ed, "* * * * *")
	if _, err := e.s.BindingHash(context.Background(), "A", hb.ID); status(err) != 422 && status(err) != 400 {
		t.Fatalf("%v", err)
	}
}
