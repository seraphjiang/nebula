package extstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/extdeps"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/store"
)

// R188-03: a local dependency install runs the install checks before anything, takes the surface claim (OnInstallHold) for the dependency's own surfaces,
// releases it, and writes nothing after a refused check or claim.
func TestLocalDependencyInstallChecksHoldsAndReleasesItsSurface(t *testing.T) {
	dir := t.TempDir()
	d := filepath.Join(dir, "dep")
	os.MkdirAll(filepath.Join(d, "web"), 0o755)
	os.WriteFile(filepath.Join(d, "nebula.json"), []byte(`{"id":"acme.dep","name":"Dep","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"contributes":{"nav":[{"id":"acme.dep.n","title":"N","route":"/dep"}]}}`), 0o644)
	cat, errs := manifest.Scan(dir)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	st := store.NewMemory()
	deps := extdeps.New(st, cat)
	al, _ := audit.Open(t.TempDir())
	defer al.Close()
	dbDir := t.TempDir()
	svc, err := OpenWithState(Config{DBDir: dbDir, Dir: filepath.Join(dbDir, "store"), Catalog: cat, Deps: deps}, st, al, func(registry.State) ([]*registry.Client, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	step := []extdeps.Step{{ID: "acme.dep", Source: "local", Digest: deps.LocalOffers(context.Background(), "acme.dep")[0].Digest}}
	var held []string
	released := 0
	svc.OnInstallHold(func(ctx context.Context, m *manifest.Manifest) (func(), error) {
		held = append(held, m.ID)
		return func() { released++ }, nil
	})
	ctx := adminCtx("A", "alice")
	svc.OnInstallCheck(func(context.Context, *manifest.Manifest) error { return errors.New("no") })
	if err := svc.installDependencies(ctx, step, InstallRequest{}); err == nil || len(held) != 0 {
		t.Fatalf("a refused check must stop the dependency before any claim: %v %v", err, held)
	}
	svc.checks = nil
	svc.OnInstallHold(func(context.Context, *manifest.Manifest) (func(), error) { return func() {}, errors.New("clash") })
	if err := svc.installDependencies(ctx, step, InstallRequest{}); err == nil {
		t.Fatal("a refused claim must stop the dependency")
	}
	if _, ex, _ := st.GetExt(ctx, "acme.dep"); ex {
		t.Fatal("nothing may be written after a refused claim")
	}
	svc.OnInstallHold(func(ctx context.Context, m *manifest.Manifest) (func(), error) {
		held = append(held, m.ID)
		return func() { released++ }, nil
	})
	if err := svc.installDependencies(ctx, step, InstallRequest{}); err != nil || len(held) != 1 || released != 1 {
		t.Fatalf("held %v released %d err %v", held, released, err)
	}
}
