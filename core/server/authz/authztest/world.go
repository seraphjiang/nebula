// Package authztest is the day one test harness for authorization (X37.2a, docs/TESTING-SECURITY.md): a small world DSL over a real
// engine, table driven matrix helpers, a cross tenant helper, the "no decision becomes more permissive" helper used by the migration
// oracle, a naive reference evaluator and the cache equivalence harness (a stub until the cache exists). Every authz change and every
// first party adopter uses it, so a new type gets its matrix, its cross tenant check and its oracle the same way.
package authztest

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
)

// DocType is the type the harness registers by default: it behaves like the first adopter (dashboards): workspace admins govern
// workspace objects, a writer may create, the owner may share, everyone may be given view or edit.
var DocType = authz.TypeDef{
	Name: "test.doc", Title: "Document",
	RolePerms: []authz.RolePerm{
		{Scope: "write", Applies: authz.AppliesAll, Actions: []string{authz.Create}},
		{Scope: "admin", Applies: authz.AppliesUnowned, Actions: []string{"*"}},
		{Scope: "admin", Applies: authz.AppliesAll, Actions: []string{authz.Create, authz.CreateShared}},
	},
	Sharing: authz.Sharing{Everyone: "write", Groups: true, Users: true},
}

// RecAudit records audit entries; Fail makes every Record fail (to test fail closed).
type RecAudit struct {
	mu      sync.Mutex
	Entries []audit.Entry
	Fail    bool
}

func (r *RecAudit) Record(_ context.Context, e audit.Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Fail {
		return fmt.Errorf("audit unavailable")
	}
	r.Entries = append(r.Entries, e)
	return nil
}

func (r *RecAudit) Actions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.Entries {
		out = append(out, e.Action+":"+e.Outcome)
	}
	return out
}

// Dir is a fake directory: users and groups per tenant.
type Dir struct {
	mu     sync.Mutex
	users  map[string]string // tenant|name -> id
	groups map[string]bool   // tenant|name
}

func newDir() *Dir { return &Dir{users: map[string]string{}, groups: map[string]bool{}} }

func (d *Dir) ResolvePrincipal(_ context.Context, tenantID string, kind authz.Kind, name string) (string, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch kind {
	case authz.KindUser:
		id, ok := d.users[tenantID+"|"+name]
		return id, ok, nil
	case authz.KindGroup:
		return name, d.groups[tenantID+"|"+name], nil
	}
	return "", false, nil
}

// World is an engine plus a model of what the test did to it (for the reference evaluator and the property tests).
type World struct {
	T             *testing.T
	Eng           *authz.Engine
	Audit         *RecAudit
	Dir           *Dir
	EveryoneWrite bool // the tenant policy, changeable during a test
	Model         *Model
}

// NewWorld opens an in memory engine with DocType (and extra types) and everyone-can-edit allowed.
func NewWorld(t *testing.T, extra ...authz.TypeDef) *World {
	t.Helper()
	reg := authz.NewRegistry()
	for _, d := range append([]authz.TypeDef{DocType}, extra...) {
		if err := reg.Register(d); err != nil {
			t.Fatal(err)
		}
	}
	w := &World{T: t, Audit: &RecAudit{}, Dir: newDir(), EveryoneWrite: true, Model: &Model{Types: reg}}
	eng, err := authz.New(authz.Config{Dir: t.TempDir(), Types: reg, Audit: w.Audit, Directory: w.Dir,
		Policy: authz.PolicyFunc(func(context.Context, string, string) bool { return w.EveryoneWrite })})
	if err != nil {
		t.Fatal(err)
	}
	w.Eng = eng
	t.Cleanup(func() { eng.Close() })
	return w
}

// Person adds a user to the directory and returns its principal. Scopes default to read and write.
func (w *World) Person(tenantID, id string, groups []string, scopes ...string) authz.Principal {
	w.Dir.mu.Lock()
	w.Dir.users[tenantID+"|"+id] = id
	for _, g := range groups {
		w.Dir.groups[tenantID+"|"+g] = true
	}
	w.Dir.mu.Unlock()
	if len(scopes) == 0 {
		scopes = []string{"read", "write"}
	}
	return authz.Principal{Tenant: tenantID, ID: id, Kind: authz.KindUser, Groups: groups, Scopes: scopes}
}

// Group makes a group exist in a tenant (a group nobody belongs to still resolves).
func (w *World) Group(tenantID, name string) {
	w.Dir.mu.Lock()
	w.Dir.groups[tenantID+"|"+name] = true
	w.Dir.mu.Unlock()
}

func Ref(tenantID, id string) authz.Ref {
	return authz.Ref{Tenant: tenantID, Type: DocType.Name, ID: id}
}

func (w *World) ctx() context.Context { return context.Background() }

// Create registers an object owned by p (or a workspace object when p creates it with workspace true) and records it in the model.
func (w *World) Create(p authz.Principal, id string, workspace bool, grants ...authz.GrantSpec) authz.Ref {
	w.T.Helper()
	ref := Ref(p.Tenant, id)
	if err := w.Eng.Create(w.ctx(), p, ref, authz.CreateOpts{Workspace: workspace, Grants: grants}); err != nil {
		w.T.Fatalf("create %s as %s: %v", id, p.ID, err)
	}
	owner := p.ID
	if workspace {
		owner = ""
	}
	w.Model.addResource(ref, owner)
	for _, g := range grants {
		pid := g.ID
		if g.Kind == authz.KindEveryone {
			pid = authz.EveryoneID
		}
		w.Model.setGrant(ref, g.Kind, pid, g.Level)
	}
	return ref
}

// Share grants as actor and records it; the error is returned so tests can assert refusals.
func (w *World) Share(actor authz.Principal, ref authz.Ref, kind authz.Kind, id, level string) error {
	g, err := w.Eng.Grant(w.ctx(), actor, ref, authz.GrantSpec{Kind: kind, ID: id, Level: level})
	if err == nil {
		w.Model.setGrant(ref, g.Kind, g.ID, g.Level)
	}
	return err
}

// Unshare revokes and records.
func (w *World) Unshare(actor authz.Principal, ref authz.Ref, kind authz.Kind, id string) error {
	err := w.Eng.Revoke(w.ctx(), actor, ref, kind, id)
	if err == nil {
		if kind == authz.KindEveryone {
			id = authz.EveryoneID
		}
		w.Model.dropGrant(ref, kind, id)
	}
	return err
}

// Describe is a one line summary of a decision for failure messages.
func Describe(d authz.Decision) string {
	switch {
	case d.Err != nil:
		return "error(" + d.Err.Error() + ")"
	case d.Allow:
		return "allow(" + strings.Join(d.Via, ",") + ")"
	case d.Hidden:
		return "hidden(" + d.Reason + ")"
	}
	return "forbidden(" + d.Reason + ")"
}
