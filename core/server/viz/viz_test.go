package viz

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	d := filepath.Join(dir, name)
	_ = os.MkdirAll(filepath.Join(d, "web"), 0o755)
	if err := os.WriteFile(filepath.Join(d, "nebula.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const head = `"engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"}`

func pack(id string, extra string, types ...string) string {
	s := `{"id":"` + id + `","version":"1.0.0",` + head + extra + `,"contributes":{"visualizations":[`
	for i, ty := range types {
		if i > 0 {
			s += ","
		}
		s += ty
	}
	return s + `]}}`
}

func ty(id, extra string) string {
	return `{"id":"` + id + `","version":"1.0.0","title":"` + id + `","category":"basic","accepts":[{"shape":"timeseries"}]` + extra + `}`
}

type world struct {
	ext *extensions.Service
	svc *Service
	cfg *config.Config
}

func newWorld(t *testing.T) *world {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "a", pack("x.packa", "", ty("x.viz.line", ""), ty("x.viz.bar", ""), ty("x.viz.old", `,"engines":{"viz":"^9.0.0"}`)))
	write(t, dir, "b", pack("x.packb", "", ty("x.viz.pie", "")))
	write(t, dir, "clash", pack("x.clash", "", ty("x.viz.pie", "")))
	write(t, dir, "plain", `{"id":"x.plain","version":"1.0.0",`+head+`}`)
	cat, errs := manifest.Scan(dir)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	ext := extensions.New(store.NewMemory(), cat, extensions.Config{AllowUnsigned: true, BasePath: "/base"})
	reg := config.NewRegistry()
	reg.Register(
		config.Key{Name: KeyDisabledTypes, Type: config.List, Tenant: true, Hot: true, Description: "t"},
		config.Key{Name: KeyDisabledPacks, Type: config.List, Tenant: true, Hot: true, Description: "p"},
	)
	cfg, err := config.Load(config.Options{Registry: reg, Env: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	ts, err := config.OpenTenantStore("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ts.Close() })
	cfg.AttachTenantStore(ts)
	w := &world{ext: ext, cfg: cfg}
	w.svc = New(Options{Source: ext, Settings: cfgSettings{cfg}})
	ext.OnInstallCheck(w.svc.CheckInstall)
	return w
}

type cfgSettings struct{ c *config.Config }

func (s cfgSettings) Disabled(ctx context.Context, key string) []string {
	return s.c.For(ctx).List(key)
}
func (s cfgSettings) Set(ctx context.Context, key string, ids []string) error {
	if len(ids) == 0 {
		_, err := s.c.PatchTenant(ctx, config.Patch{Unset: []string{key}}, false)
		return err
	}
	_, err := s.c.PatchTenant(ctx, config.Patch{Set: map[string]any{key: ids}}, false)
	return err
}

func as(tn string, scopes ...string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: "u-" + tn, Roles: []string{"r"}, Scopes: scopes})
}

func code(err error) string {
	var e *apierr.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func (w *world) install(t *testing.T, tn, id string) {
	t.Helper()
	if _, err := w.ext.Install(as(tn, "admin"), extensions.InstallRequest{ID: id}, false); err != nil {
		t.Fatal(id, err)
	}
	p := "default-on"
	if _, err := w.ext.Patch(as(tn, "admin"), id, extensions.PolicyPatch{Policy: &p}, false); err != nil {
		t.Fatal(id, err)
	}
}

func states(l List) map[string]string {
	m := map[string]string{}
	for _, it := range l.Items {
		m[it.ID] = it.State + "/" + it.DisabledBy
	}
	return m
}

func TestListIsPerTenantAndOnlyForInstalledPacks(t *testing.T) {
	w := newWorld(t)
	w.install(t, "A", "x.packa")
	w.install(t, "A", "x.plain")
	w.install(t, "B", "x.packb")
	la, err := w.svc.List(as("A", "read"))
	if err != nil {
		t.Fatal(err)
	}
	if len(la.Items) != 3 || len(la.Packs) != 1 || la.APIVersion != APIVersion {
		t.Fatalf("A: %+v", la)
	}
	if la.Items[0].ID != "x.viz.bar" || la.Items[0].Extension != "x.packa" || la.Items[0].Bundle != "/base/ext/x.packa/1.0.0/web/index.js" {
		t.Errorf("first item: %+v", la.Items[0])
	}
	lb, _ := w.svc.List(as("B", "read"))
	if len(lb.Items) != 1 || lb.Items[0].ID != "x.viz.pie" {
		t.Errorf("B: %+v", lb)
	}
	var old TypeInfo
	for _, it := range la.Items {
		if it.ID == "x.viz.old" {
			old = it
		}
	}
	if old.Incompatible == "" || old.State != "enabled" {
		t.Errorf("a type built for another contract major is listed with a reason: %+v", old)
	}
	if _, err := w.svc.List(context.Background()); err == nil {
		t.Error("anonymous list must fail")
	}
}

func TestZeroPacksIsAnEmptyListNotAnError(t *testing.T) {
	w := newWorld(t)
	l, err := w.svc.List(as("A", "read"))
	if err != nil || len(l.Items) != 0 || len(l.Packs) != 0 {
		t.Fatalf("%+v %v", l, err)
	}
}

func TestDisableTypeAndPackPerTenant(t *testing.T) {
	w := newWorld(t)
	w.install(t, "A", "x.packa")
	w.install(t, "B", "x.packa")
	if _, err := w.svc.SetType(as("A", "read"), "x.viz.line", false, false); code(err) != "forbidden" {
		t.Fatalf("non-admin write: %v", err)
	}
	got, err := w.svc.SetType(as("A", "admin"), "x.viz.line", false, false)
	if err != nil || got.State != "disabled" || got.DisabledBy != "type" {
		t.Fatalf("%+v %v", got, err)
	}
	la, _ := w.svc.List(as("A", "read"))
	lb, _ := w.svc.List(as("B", "read"))
	if states(la)["x.viz.line"] != "disabled/type" || states(la)["x.viz.bar"] != "enabled/" || states(lb)["x.viz.line"] != "enabled/" {
		t.Errorf("A %v B %v", states(la), states(lb))
	}
	// dry run changes nothing
	if _, err := w.svc.SetType(as("A", "admin"), "x.viz.line", true, true); err != nil {
		t.Fatal(err)
	}
	if la, _ = w.svc.List(as("A", "read")); states(la)["x.viz.line"] != "disabled/type" {
		t.Error("dry run wrote")
	}
	if _, err := w.svc.SetType(as("A", "admin"), "x.viz.line", true, false); err != nil {
		t.Fatal(err)
	}
	if la, _ = w.svc.List(as("A", "read")); states(la)["x.viz.line"] != "enabled/" {
		t.Errorf("re-enable: %v", states(la))
	}
	if len(w.cfg.For(as("A", "read")).List(KeyDisabledTypes)) != 0 {
		t.Error("the override is removed when the list is empty")
	}
	pk, err := w.svc.SetPack(as("A", "admin"), "x.packa", false, false)
	if err != nil || pk.State != "disabled" {
		t.Fatalf("%+v %v", pk, err)
	}
	la, _ = w.svc.List(as("A", "read"))
	lb, _ = w.svc.List(as("B", "read"))
	if states(la)["x.viz.bar"] != "disabled/pack" || states(lb)["x.viz.bar"] != "enabled/" {
		t.Errorf("A %v B %v", states(la), states(lb))
	}
	if _, err := w.svc.SetPack(as("A", "admin"), "x.packa", true, false); err != nil {
		t.Fatal(err)
	}
	if la, _ = w.svc.List(as("A", "read")); states(la)["x.viz.bar"] != "enabled/" {
		t.Errorf("%v", states(la))
	}
}

func TestUnknownTargetsAndBadBodies(t *testing.T) {
	w := newWorld(t)
	w.install(t, "A", "x.packa")
	w.install(t, "A", "x.plain")
	if _, err := w.svc.Get(as("A", "read"), "x.viz.nope"); code(err) != "not_found" {
		t.Errorf("%v", err)
	}
	if _, err := w.svc.SetType(as("A", "admin"), "x.viz.nope", false, false); code(err) != "not_found" {
		t.Errorf("%v", err)
	}
	if _, err := w.svc.SetPack(as("A", "admin"), "x.plain", false, false); code(err) != "not_found" {
		t.Errorf("a pack that provides no types: %v", err)
	}
}

func TestBlockedPackCannotBeSwitchedOn(t *testing.T) {
	w := newWorld(t)
	w.install(t, "A", "x.packa")
	p := "blocked"
	if _, err := w.ext.Patch(as("A", "admin"), "x.packa", extensions.PolicyPatch{Policy: &p}, false); err != nil {
		t.Fatal(err)
	}
	l, _ := w.svc.List(as("A", "admin"))
	if states(l)["x.viz.line"] != "blocked/" {
		t.Fatalf("%v", states(l))
	}
	if _, err := w.svc.SetType(as("A", "admin"), "x.viz.line", true, false); code(err) != "viz_blocked" {
		t.Errorf("%v", err)
	}
	// a non-admin does not see blocked extensions at all
	if l, _ = w.svc.List(as("A", "read")); len(l.Items) != 0 {
		t.Errorf("%+v", l)
	}
}

func TestInstallRefusesATypeIdAnotherExtensionProvides(t *testing.T) {
	w := newWorld(t)
	w.install(t, "A", "x.packb")
	_, err := w.ext.Install(as("A", "admin"), extensions.InstallRequest{ID: "x.clash"}, false)
	if code(err) != "viz_id_clash" {
		t.Fatalf("%v", err)
	}
	// another tenant has no clash
	if _, err := w.ext.Install(as("B", "admin"), extensions.InstallRequest{ID: "x.clash"}, false); err != nil {
		t.Errorf("tenant B: %v", err)
	}
}

func TestUsageIsReportedWhenTheHookIsSet(t *testing.T) {
	w := newWorld(t)
	w.install(t, "A", "x.packa")
	w.svc.o.Usage = func(_ context.Context, id string) (int, int) {
		if id == "x.viz.line" {
			return 14, 6
		}
		return 0, 0
	}
	l, _ := w.svc.List(as("A", "read"))
	for _, it := range l.Items {
		if (it.ID == "x.viz.line") != (it.Usage != nil) || (it.Usage != nil && *it.Usage != TypeUsage{Panels: 14, Dashboards: 6}) {
			t.Errorf("%s: %+v", it.ID, it.Usage)
		}
	}
}
