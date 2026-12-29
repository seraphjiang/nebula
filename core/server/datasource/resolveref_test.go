package datasource_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/tenant"
)

func tctx(tn string, ds []string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: "u", Scopes: []string{"query"}, Datasources: ds})
}

// R116-02, R116-03: one lookup on the unique indexes resolves an id or a name; a reference that is the id of one data source and the name of another is
// refused, in whichever order they were made and however many data sources lie between.
func TestResolveRefByIDByNameAndNotFound(t *testing.T) {
	e := newEnv(t, nil)
	a := e.create("admin-a", "prom")
	e.create("admin-b", "prom") // another workspace, same name
	for ref, want := range map[string]string{"prom": a, a: a, "nothing": ""} {
		got, err := e.svc.ResolveRef(tctx("A", nil), ref)
		if err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", ref, got, err, want)
		}
	}
	if got, _ := e.svc.ResolveRef(tctx("B", nil), a); got != "" {
		t.Errorf("another workspace cannot resolve this one's id: %q", got)
	}
	if _, err := e.svc.ResolveRef(context.Background(), "prom"); err == nil {
		t.Error("no tenant is a failure, not a not-found")
	}
	// a restricted caller still gets the id (access is decided on it by the caller), never a different one
	if got, err := e.svc.ResolveRef(tctx("A", []string{"other"}), "prom"); err != nil || got != a {
		t.Errorf("restricted caller: %q %v", got, err)
	}
}

func TestResolveRefAmbiguityInBothOrdersAcrossPages(t *testing.T) {
	for _, nameFirst := range []bool{true, false} {
		t.Run(fmt.Sprint("nameFirst=", nameFirst), func(t *testing.T) {
			e := newEnv(t, nil)
			var holder, namer string
			mkNamer := func(idOfHolder string) string {
				return e.create("admin-a", idOfHolder) // a data source whose NAME is the other's id
			}
			if nameFirst {
				namer = e.create("admin-a", "placeholder") // older row, renamed below
			}
			for i := 0; i < 205; i++ { // pages of 200 lie between the two rows
				e.create("admin-a", fmt.Sprintf("filler-%03d", i))
			}
			holder = e.create("admin-a", "holder")
			if nameFirst {
				e.want(e.do("PATCH", "/v1/datasources/"+namer, "admin-a", map[string]any{"name": holder}), 200, "")
			} else {
				namer = mkNamer(holder)
			}
			if _, err := e.svc.ResolveRef(tctx("A", nil), holder); !errors.Is(err, datasource.ErrAmbiguousRef) {
				t.Fatalf("the id of one that is the name of another is ambiguous: %v", err)
			}
			if got, err := e.svc.ResolveRef(tctx("A", nil), "holder"); err != nil || got != holder {
				t.Fatalf("the plain name still resolves: %q %v", got, err)
			}
			_ = namer
		})
	}
}
