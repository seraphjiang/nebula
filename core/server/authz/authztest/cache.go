package authztest

import (
	"context"
	"fmt"
	"testing"

	"nebula.dev/nebula/core/server/authz"
)

// Decider is what both the plain and the cached engine offer. The cache (X37.5a) will implement it and must be equal to the plain
// engine on every sequence below (docs/TESTING-SECURITY.md T5a).
type Engine interface {
	Can(ctx context.Context, p authz.Principal, action string, ref authz.Ref) authz.Decision
	Filter(ctx context.Context, p authz.Principal, action, typ string) ([]authz.Item, error)
}

// Op is one step of a sequence: a policy write (run by Apply, through the plain engine's world) or a check.
type Op struct {
	Name  string
	Apply func() error // a policy change: create, grant, revoke, policy switch. nil for a pure check
	Check *Check
}

// Check is a decision to compare.
type Check struct {
	Principal authz.Principal
	Action    string
	Ref       authz.Ref
}

// CacheEquivalence runs the ops in order and after each one compares the two engines on every check of the sequence so far (so a
// stale answer after any write shows at once). Until the cache exists the caller passes the plain engine twice: that proves the
// harness itself (the helper is exercised by the first adopter's tests today so the cache lands against a working oracle).
func CacheEquivalence(t *testing.T, plain, cached Engine, ops []Op) {
	t.Helper()
	ctx := context.Background()
	var checks []Check
	for i, op := range ops {
		if op.Apply != nil {
			if err := op.Apply(); err != nil {
				t.Fatalf("op %d %s: %v", i, op.Name, err)
			}
		}
		if op.Check != nil {
			checks = append(checks, *op.Check)
		}
		for _, c := range checks {
			a, b := plain.Can(ctx, c.Principal, c.Action, c.Ref), cached.Can(ctx, c.Principal, c.Action, c.Ref)
			if a.Allow != b.Allow || a.Hidden != b.Hidden {
				t.Fatalf("after op %d (%s): %s %s on %s: plain %s, cached %s", i, op.Name, c.Principal.ID, c.Action, c.Ref, Describe(a), Describe(b))
			}
			fa, _ := plain.Filter(ctx, c.Principal, c.Action, c.Ref.Type)
			fb, _ := cached.Filter(ctx, c.Principal, c.Action, c.Ref.Type)
			if fmt.Sprint(ids(fa)) != fmt.Sprint(ids(fb)) {
				t.Fatalf("after op %d (%s): Filter(%s,%s) plain %v, cached %v", i, op.Name, c.Principal.ID, c.Action, ids(fa), ids(fb))
			}
		}
	}
}

func ids(items []authz.Item) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}
