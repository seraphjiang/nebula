package store_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/store/storetest"
	"nebula.dev/nebula/core/server/tenant"
)

func openTemp(t *testing.T) (*store.SQLite, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "n.db")
	s, err := store.OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func TestSQLiteStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store { s, _ := openTemp(t); return s })
}

func TestSQLiteSurvivesReopen(t *testing.T) {
	s, path := openTemp(t)
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "u"})
	_ = s.PutExt(ctx, store.TenantExt{ID: "x.y", Version: "1", Policy: "opt-in", Granted: []string{"kv"}})
	_ = s.SetUserPref(ctx, "x.y", true)
	s.Close()

	s2, err := store.OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	e, ok, _ := s2.GetExt(ctx, "x.y")
	if !ok || e.Policy != "opt-in" || len(e.Granted) != 1 {
		t.Errorf("record lost on reopen: %+v %v", e, ok)
	}
	if set, en, _ := s2.UserPref(ctx, "x.y"); !set || !en {
		t.Error("pref lost on reopen")
	}
}

func TestSQLiteRefusesNewerSchema(t *testing.T) {
	s, path := openTemp(t)
	if _, err := store.SchemaBump(s); err != nil { // simulate a database written by a newer Nebula
		t.Fatal(err)
	}
	s.Close()
	if _, err := store.OpenSQLite(path); err == nil {
		t.Error("opened a database from a newer schema")
	}
}

func TestSQLiteConcurrentWrites(t *testing.T) {
	s, _ := openTemp(t)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "u"})
			id := string(rune('a'+i)) + ".x"
			if err := s.PutExt(ctx, store.TenantExt{ID: id, Version: "1", Policy: "blocked"}); err != nil {
				t.Error(err)
			}
			_ = s.SetUserPref(ctx, id, true)
		}(i)
	}
	wg.Wait()
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "u"})
	if l, _ := s.ListExt(ctx); len(l) != 20 {
		t.Errorf("lost writes: %d of 20", len(l))
	}
}

func TestSQLiteInjectionIsHarmless(t *testing.T) {
	s, _ := openTemp(t)
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A' OR '1'='1", UserID: "u"})
	evil := "x'; DROP TABLE ext; --"
	if err := s.PutExt(ctx, store.TenantExt{ID: evil, Version: "1", Policy: "blocked"}); err != nil {
		t.Fatal(err)
	}
	other := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "B", UserID: "u"})
	if l, _ := s.ListExt(other); len(l) != 0 {
		t.Error("tenant id was interpreted as SQL")
	}
	if _, ok, _ := s.GetExt(ctx, evil); !ok {
		t.Error("table was dropped or id mangled")
	}
}

// R143-02: the extension preferences of a removed person go, other people's stay.
func TestEraseUserPrefs(t *testing.T) {
	for name, st := range map[string]interface {
		store.Store
		EraseUser(context.Context, string, string) error
	}{"memory": store.NewMemory(), "sqlite": func() *store.SQLite { s, _ := openTemp(t); return s }()} {
		a := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "T", UserID: "pat"})
		b := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "T", UserID: "quinn"})
		_ = st.SetUserPref(a, "x.y", true)
		_ = st.SetUserPref(b, "x.y", true)
		if err := st.EraseUser(context.Background(), "T", "pat"); err != nil {
			t.Fatal(err)
		}
		if set, _, _ := st.UserPref(a, "x.y"); set {
			t.Errorf("%s: the removed person's preference remains", name)
		}
		if set, _, _ := st.UserPref(b, "x.y"); !set {
			t.Errorf("%s: another person's preference was erased", name)
		}
	}
}
