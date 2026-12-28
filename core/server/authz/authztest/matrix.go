package authztest

import (
	"context"
	"testing"

	"nebula.dev/nebula/core/server/authz"
)

// Want is the expected outcome of one case.
type Want string

const (
	Allow     Want = "allow"
	Hidden    Want = "hidden"    // denied and answered as not found
	Forbidden Want = "forbidden" // denied, the caller may know the object exists
)

// Case is one row of a matrix: principal x action x object -> outcome.
type Case struct {
	Name      string
	Principal authz.Principal
	Action    string
	Ref       authz.Ref
	Want      Want
}

// C builds a Case (positional, so tables stay one line per row).
func C(name string, p authz.Principal, action string, ref authz.Ref, want Want) Case {
	return Case{Name: name, Principal: p, Action: action, Ref: ref, Want: want}
}

func outcome(d authz.Decision) Want {
	switch {
	case d.Allow:
		return Allow
	case d.Hidden:
		return Hidden
	}
	return Forbidden
}

// RunMatrix runs every case as a subtest against Can and also checks that Filter agrees with the case for object actions
// (listed exactly when the case allows it), and that no denial carries an error unless the case expects none.
func RunMatrix(t *testing.T, eng *authz.Engine, cases []Case) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			d := eng.Can(context.Background(), c.Principal, c.Action, c.Ref)
			if d.Err != nil {
				t.Fatalf("decision error: %v", d.Err)
			}
			if got := outcome(d); got != c.Want {
				t.Fatalf("%s %s on %s as %s: got %s (%s), want %s", c.Principal.ID, c.Action, c.Ref, c.Principal.Tenant, got, Describe(d), c.Want)
			}
			if authz.IsTypeAction(c.Action) {
				return
			}
			items, err := eng.Filter(context.Background(), c.Principal, c.Action, c.Ref.Type)
			if err != nil {
				t.Fatalf("filter: %v", err)
			}
			listed := false
			for _, it := range items {
				if it.ID == c.Ref.ID {
					listed = true
				}
			}
			if listed != (c.Want == Allow) {
				t.Fatalf("Filter(%s) lists %s = %v but Can says %s", c.Action, c.Ref.ID, listed, c.Want)
			}
		})
	}
}
