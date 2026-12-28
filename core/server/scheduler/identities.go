package scheduler

import (
	"context"
	"errors"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/svcid"
	"nebula.dev/nebula/core/server/tenant"
)

// JobIdentities is what jobs of the kinds that run as a service identity need from the identity module (X35.3d, SERVICE-IDENTITIES 6): the
// binding of a job to an identity, and the run principal minted from it. Nil means such jobs cannot be approved and never run.
type JobIdentities interface {
	// Bound returns the active binding of the job; ErrNotFound when there is none, it is paused or ended.
	Bound(ctx context.Context, tenantID, jobID string) (BoundJob, error)
	// Principal mints the run principal after every live check of the binding (binder, hash, level, identity). A refusal is *svcid.ErrDenied.
	Principal(ctx context.Context, r JobMint) (tenant.Principal, error)
}

// BoundJob is the binding as the scheduler needs it.
type BoundJob struct {
	Identity    string
	Hash        string
	Scopes      []string
	Datasources []string
}

// JobMint is one mint for one run.
type JobMint struct {
	Tenant, Job, Identity, RunID, Hash string
	Scopes                             []string
}

// identityScopes are the scopes a job of an identity kind asks for: it reads and queries (the kinds are reports, alerts and exports).
var identityScopes = []string{"read", "query"}

// BindingHash is the content hash a binding of this job is made for (the job hash without a workflow source). It is what the identity
// module compares: an edit of the job changes it and the binding stops (SERVICE-IDENTITIES 6). Only kinds that need an identity can be bound.
func (s *Service) BindingHash(ctx context.Context, tenantID, id string) (string, error) {
	j, err := s.db.getJob(ctx, tenantID, id)
	if err != nil {
		return "", mapErr(err)
	}
	if BuiltinKinds[j.Kind].Identity != "required" {
		return "", apierr.Validation("this kind of job has no identity of its own to bind", "")
	}
	return HashJob(j, ""), nil
}

// mintForRun is the last gate of a run of an identity kind: the principal is minted from the binding (which re-checks the binder, the hash,
// the level and the identity) before the executor sees the run. The principal itself is handed to the executor later (X35.2c); here it proves
// the authority exists now. The returned reason is "" when the run may go on.
func (s *Service) mintForRun(ctx context.Context, j *Job, runID string) (reason string) {
	if BuiltinKinds[j.Kind].Identity != "required" {
		return ""
	}
	if s.o.Identities == nil || j.Identity.ID == "" {
		return "binding_missing"
	}
	_, err := s.o.Identities.Principal(ctx, JobMint{Tenant: j.Tenant, Job: j.ID, Identity: j.Identity.ID, RunID: runID, Hash: HashJob(j, ""), Scopes: identityScopes})
	if err == nil {
		return ""
	}
	var d *svcid.ErrDenied
	if errors.As(err, &d) {
		return d.Reason
	}
	return "unavailable"
}
