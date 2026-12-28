package auth

import (
	"context"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/httpapi"
)

// R75-02: one shared username check for local users and both just in time paths (OIDC, trusted proxy): not svc:..., not the name of a
// service identity; the JIT paths fall back to a hashed name.
func TestReservedNamesApplyToEveryWayOfCreatingAPerson(t *testing.T) {
	ctx := context.Background()
	taken := map[string]bool{"ci-caller": true}
	reserved := func(_ context.Context, tn, name string) bool { return tn == "acme" && taken[name] }

	t.Run("local", func(t *testing.T) {
		e := newEnv(t, opts{})
		e.s.SetReservedUsername(reserved)
		for _, n := range []string{"ci-caller", "CI-Caller", "svc:x"} {
			if _, err := e.s.CreateUser(ctx, "acme", n, "correct horse battery 1", []string{"viewer"}); err == nil {
				t.Errorf("%q created", n)
			}
		}
		if _, err := e.s.CreateUser(ctx, "globex", "ci-caller", "correct horse battery 1", []string{"viewer"}); err != nil {
			t.Errorf("another tenant's identity name blocked a person: %v", err)
		}
	})
	t.Run("oidc", func(t *testing.T) {
		o := newOIDC(t, nil)
		o.s.SetReservedUsername(reserved)
		for _, n := range []string{"svc:bot", "ci-caller", "ok-person"} {
			c := &idClaims{Issuer: o.idp.URL, Sub: "sub-" + n, Raw: map[string]any{"preferred_username": n}}
			u, err := o.s.oidcUser(ctx, c, "")
			if err != nil {
				t.Fatal(err)
			}
			bad := n != "ok-person"
			if bad && !strings.HasPrefix(u.Username, "oidc:") {
				t.Errorf("%q kept as %q", n, u.Username)
			}
			if !bad && u.Username != n {
				t.Errorf("%q became %q", n, u.Username)
			}
		}
	})
	t.Run("proxy", func(t *testing.T) {
		e := newEnv(t, opts{})
		e.s.SetReservedUsername(reserved)
		for _, c := range []struct{ display, subject string }{{"svc:bot", "u1"}, {"ci-caller", "u2"}, {"ok", "svc:evil"}, {"svc:a", "ci-caller"}} {
			u, err := e.s.proxyUser(ctx, "acme", httpapi.ProxyIdentity{Subject: c.subject, Display: c.display})
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(u.Username, "svc:") || u.Username == "ci-caller" {
				t.Errorf("%+v became %q", c, u.Username)
			}
		}
	})
}
