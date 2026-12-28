package viz

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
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
	s := `{"id":"` + id + `","version":"1.0.0",` + head + `,"permissions":["viz:render"]` + extra + `,"contributes":{"visualizations":[`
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

func newWorld(t *testing.T) *world { return newWorldHook(t, true) }

// newStrictWorld is the production default: viz.allow_in_realm_packs off (R44-01).
func newStrictWorld(t *testing.T) *world {
	w := newWorldOpts(t, true, false)
	return w
}

// newWorldHook builds the world; hook false leaves the id clash check off, which is how content installed before the check
// existed (or by a path that skipped it) ends up with two owners of one id.
func newWorldHook(t *testing.T, hook bool) *world { return newWorldOpts(t, hook, true) }

func newWorldOpts(t *testing.T, hook, allowInRealm bool) *world {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "a", pack("x.packa", "", ty("x.viz.line", ""), ty("x.viz.bar", ""), ty("x.viz.old", `,"engines":{"viz":"^9.0.0"}`)))
	write(t, dir, "b", pack("x.packb", "", ty("x.viz.pie", "")))
	write(t, dir, "clash", pack("x.clash", "", ty("x.viz.pie", "")))
	write(t, dir, "aaa", pack("x.aaa", "", ty("x.viz.pie", "")))
	write(t, dir, "al1", pack("x.al1", "", ty("x.viz.one", `,"aliases":["osd:one","grafana:one"]`)))
	write(t, dir, "al2", pack("x.al2", "", ty("x.viz.two", `,"aliases":["grafana:one"]`)))
	write(t, dir, "al3", pack("x.al3", "", ty("x.viz.three", `,"aliases":["x.viz.one"]`)))
	write(t, dir, "al4", pack("x.al4", "", ty("x.viz.osd", "")))
	write(t, dir, "nogrant", pack("x.nogrant", "", ty("x.viz.ng", "")))
	write(t, dir, "fp", pack("nebula.viz-fp", `,"coreExtension":true`, ty("nebula.viz.fp", "")))
	write(t, dir, "fakecore", pack("x.fakecore", `,"coreExtension":true`, ty("x.viz.fake", "")))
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
	w.svc = New(Options{Source: ext, Settings: cfgSettings{cfg}, AllowInRealmPacks: func() bool { return allowInRealm }})
	if hook {
		ext.OnInstallCheck(w.svc.CheckInstall)
	}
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
	var grant []string
	if id != "x.plain" {
		grant = []string{"viz:render"}
	}
	if _, err := w.ext.Install(as(tn, "admin"), extensions.InstallRequest{ID: id, GrantPermissions: grant}, false); err != nil {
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

// The platform already refuses to approve an extension while a requested permission is not granted; the list repeats the
// rule so a pack without viz:render never reaches the shell as usable, whatever state the store is in.
func TestPackWithoutTheVizRenderGrantIsNotUsable(t *testing.T) {
	w := newWorld(t)
	if _, err := w.ext.Install(as("A", "admin"), extensions.InstallRequest{ID: "x.nogrant"}, false); err != nil {
		t.Fatal(err)
	}
	p := "default-on"
	if _, err := w.ext.Patch(as("A", "admin"), "x.nogrant", extensions.PolicyPatch{Policy: &p}, false); code(err) != "validation_failed" {
		t.Fatalf("approval without the grant: %v", err)
	}
	l, _ := w.svc.List(as("A", "admin"))
	if len(l.Items) != 1 || l.Items[0].State != "blocked" {
		t.Fatalf("%+v", l.Items)
	}
	if _, err := w.svc.SetType(as("A", "admin"), "x.viz.ng", true, false); code(err) != "viz_blocked" {
		t.Errorf("an admin cannot switch on a type whose pack lacks the grant: %v", err)
	}
}

// The owner of a clashing id is the earlier installed extension, not the alphabetical one (R41-03).
func TestClashOwnerIsTheEarlierInstalledNotTheAlphabeticalOne(t *testing.T) {
	w := newWorldHook(t, false)
	w.install(t, "A", "x.packb") // x.viz.pie, installed first
	time.Sleep(5 * time.Millisecond)
	w.install(t, "A", "x.aaa") // sorts first, installed later
	l, err := w.svc.List(as("A", "read"))
	if err != nil {
		t.Fatal(err)
	}
	var owner, loser TypeInfo
	for _, it := range l.Items {
		if it.ID != "x.viz.pie" {
			continue
		}
		if it.State == "enabled" {
			owner = it
		} else {
			loser = it
		}
	}
	if owner.Extension != "x.packb" || loser.Extension != "x.aaa" || loser.State != "blocked" || !strings.Contains(loser.Incompatible, "x.packb") {
		t.Fatalf("owner %+v loser %+v", owner, loser)
	}
}

func TestAliasClaimsAreRefusedAtInstall(t *testing.T) {
	w := newWorld(t)
	w.install(t, "A", "x.al1")
	for id, what := range map[string]string{
		"x.al2": "an alias another pack already claimed",
		"x.al3": "an alias equal to another pack's type id",
	} {
		if _, err := w.ext.Install(as("A", "admin"), extensions.InstallRequest{ID: id}, false); code(err) != "viz_id_clash" {
			t.Errorf("%s: %v", what, err)
		}
	}
	// the reverse: a type id that is another pack's alias
	w2 := newWorld(t)
	w2.install(t, "A", "x.al3")
	if _, err := w2.ext.Install(as("A", "admin"), extensions.InstallRequest{ID: "x.al1"}, false); code(err) != "viz_id_clash" {
		t.Errorf("the id of a type that another pack lists as alias: %v", err)
	}
}

// Content that got past the install check still resolves deterministically: aliases that equal an id or were claimed
// first by the owner in ownerOrder are dropped from the answer.
func TestListDropsClashingAliases(t *testing.T) {
	w := newWorldHook(t, false)
	w.install(t, "A", "x.al1")
	time.Sleep(5 * time.Millisecond)
	w.install(t, "A", "x.al2")
	w.install(t, "A", "x.al3")
	l, _ := w.svc.List(as("A", "read"))
	for _, it := range l.Items {
		switch it.ID {
		case "x.viz.one":
			if len(it.Aliases) != 2 {
				t.Errorf("the first claimant keeps its aliases: %v", it.Aliases)
			}
		case "x.viz.two", "x.viz.three":
			if len(it.Aliases) != 0 {
				t.Errorf("%s keeps %v", it.ID, it.Aliases)
			}
		}
	}
}

func TestCheckInstallSkipsTheExtensionBeingReplaced(t *testing.T) {
	w := newWorld(t)
	w.install(t, "A", "x.packb")
	m, err := manifest.Parse([]byte(pack("x.packb", "", ty("x.viz.pie", ""))))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.svc.CheckInstall(as("A", "admin"), m); err != nil {
		t.Errorf("an update that keeps its own ids: %v", err)
	}
	m2, _ := manifest.Parse([]byte(pack("x.packb", "", ty("x.viz.pie", ""), ty("x.viz.line", ""))))
	w.install(t, "A", "x.packa")
	if err := w.svc.CheckInstall(as("A", "admin"), m2); code(err) != "viz_id_clash" {
		t.Errorf("an update that takes another pack's id must be refused: %v", err)
	}
}

func TestAuditFailureIsLoggedNotDropped(t *testing.T) {
	w := newWorld(t)
	w.install(t, "A", "x.packa")
	var logged []string
	al, err := audit.Open("")
	if err != nil {
		t.Skip("audit log not available in memory: ", err)
	}
	al.Close() // every Record now fails
	w.svc.o.Audit = al
	w.svc.o.Log = func(msg string, args ...any) { logged = append(logged, msg) }
	if _, err := w.svc.SetType(as("A", "admin"), "x.viz.line", false, false); err != nil {
		t.Fatal(err)
	}
	if len(logged) == 0 {
		t.Error("a failed audit write was dropped silently")
	}
}

type fakeGate map[string]bool

func (g fakeGate) Revoked(id, version string) (string, bool) { return "revoked", g[id+"@"+version] }

// S-009: a revoked pack is listed (so an admin sees why) but never owns an id or alias, even when it was installed first and
// sorts first; the working replacement then owns it. Before the fix the revoked pack kept the id and blocked the replacement.
func TestRevokedPackNeverOwnsAnId(t *testing.T) {
	w := newWorldHook(t, false)
	gate := fakeGate{}
	w.ext.SetGate(gate)
	w.install(t, "A", "x.packb") // x.viz.pie, installed first
	time.Sleep(5 * time.Millisecond)
	w.install(t, "A", "x.aaa") // the replacement
	gate["x.packb@1.0.0"] = true
	l, err := w.svc.List(as("A", "read"))
	if err != nil {
		t.Fatal(err)
	}
	byExt := map[string]TypeInfo{}
	for _, it := range l.Items {
		if it.ID == "x.viz.pie" {
			byExt[it.Extension] = it
		}
	}
	if byExt["x.aaa"].State != "enabled" || byExt["x.packb"].State != "blocked" || strings.Contains(byExt["x.aaa"].Incompatible, "already provided") {
		t.Fatalf("revoked pack kept the id: %+v", byExt)
	}
	// and a revoked pack's aliases do not shadow the working pack's
	w2 := newWorldHook(t, false)
	g2 := fakeGate{}
	w2.ext.SetGate(g2)
	w2.install(t, "A", "x.al1")
	time.Sleep(5 * time.Millisecond)
	w2.install(t, "A", "x.al2")
	g2["x.al1@1.0.0"] = true
	l2, _ := w2.svc.List(as("A", "read"))
	for _, it := range l2.Items {
		if it.Extension == "x.al2" && !strings.Contains(strings.Join(it.Aliases, ","), "grafana:one") {
			t.Fatalf("a revoked pack kept the alias: %+v", it)
		}
	}
}

// R44-01 (S-008): until the sandbox exists a pack that is not first-party never registers, even when an admin granted viz:render.
// Written first: before the fix the unsigned pack below was enabled.
func TestThirdPartyPackIsBlockedByDefault(t *testing.T) {
	w := newStrictWorld(t)
	w.install(t, "A", "x.packa")
	w.install(t, "A", "x.fakecore") // claims coreExtension but is not in the nebula. namespace
	l, err := w.svc.List(as("A", "read"))
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range l.Items {
		if it.State != "blocked" || !strings.Contains(it.Incompatible, "needs sandbox support") {
			t.Errorf("%s: state %q reason %q, want blocked: needs sandbox support", it.ID, it.State, it.Incompatible)
		}
	}
	for _, p := range l.Packs {
		if p.State != "blocked" {
			t.Errorf("pack %s: %s", p.Extension, p.State)
		}
	}
	if _, err := w.svc.SetType(as("A", "admin"), "x.viz.line", true, false); code(err) != "viz_blocked" {
		t.Errorf("an admin cannot turn a blocked type on: %v", err)
	}
	if _, err := w.svc.SetPack(as("A", "admin"), "x.packa", true, false); code(err) != "viz_blocked" {
		t.Errorf("an admin cannot turn a blocked pack on: %v", err)
	}
}

func TestThirdPartyPackNeverOwnsAnIdAgainstAFirstPartyOne(t *testing.T) {
	w := newStrictWorld(t)
	w.install(t, "A", "x.packb") // x.viz.pie, installed first, third-party
	w.install(t, "A", "nebula.viz-fp")
	l, _ := w.svc.List(as("A", "read"))
	if st := states(l); st["nebula.viz.fp"] != "enabled/" || st["x.viz.pie"] != "blocked/" {
		t.Errorf("%v", st)
	}
}

func TestAllowInRealmPacksOptionOpensTheGate(t *testing.T) {
	w := newWorld(t) // the option is on
	w.install(t, "A", "x.packa")
	l, _ := w.svc.List(as("A", "read"))
	if st := states(l); st["x.viz.line"] != "enabled/" {
		t.Errorf("%v", st)
	}
}

// First-party packs of the repository (core extension, nebula. id, from the operator's own directory) keep working in source builds
// where there is no first-party key and no signature.
func TestFirstPartyPackFromTheOperatorDirectoryWorksWithoutTheOption(t *testing.T) {
	w := newStrictWorld(t)
	w.install(t, "A", "nebula.viz-fp")
	l, _ := w.svc.List(as("A", "read"))
	if st := states(l); st["nebula.viz.fp"] != "enabled/" {
		t.Errorf("%v", st)
	}
}

// X32.2: with the sandbox runtime available a pack that is not first-party is enabled and runs in the frame; first-party packs stay in the
// realm; a pack without the viz:render grant stays blocked; turning the sandbox off blocks them again (fail closed).
func TestThirdPartyPackRunsInTheFrameWhenTheSandboxIsAvailable(t *testing.T) {
	w := newStrictWorld(t)
	on := true
	w.svc.o.Sandbox = func() *Sandbox {
		if !on {
			return nil
		}
		return &Sandbox{FrameURL: "/_sbx/frame/abc/frame.html", Rev: "abc"}
	}
	w.install(t, "A", "x.packa")
	w.install(t, "A", "nebula.viz-fp")
	l, err := w.svc.List(as("A", "read"))
	if err != nil {
		t.Fatal(err)
	}
	if l.Sandbox == nil || l.Sandbox.Rev != "abc" {
		t.Fatalf("the list must say where the sandbox is: %+v", l.Sandbox)
	}
	rt := map[string]string{}
	for _, it := range l.Items {
		rt[it.ID] = it.State + "/" + it.Runtime
	}
	if rt["x.viz.line"] != "enabled/frame" || rt["nebula.viz.fp"] != "enabled/realm" {
		t.Errorf("%v", rt)
	}
	on = false
	l, _ = w.svc.List(as("A", "read"))
	for _, it := range l.Items {
		if it.ID == "x.viz.line" && (it.State != "blocked" || it.Runtime != "") {
			t.Errorf("sandbox off must block third-party packs: %+v", it)
		}
		if it.ID == "nebula.viz.fp" && it.Runtime != "realm" {
			t.Errorf("first-party runs in the realm: %+v", it)
		}
	}
	if l.Sandbox != nil {
		t.Errorf("no sandbox info when off: %+v", l.Sandbox)
	}
}

// R49-01 (NEBULA-SA-2026-0008): a hostile third-party extension adds one nav item (or a command, or a point) to its visualization pack. It then
// loads in the shell realm with the full session, so the server must not report its types as frame; it is blocked with the split advice.
func TestMixedThirdPartyManifestIsNeverReportedAsSandboxed(t *testing.T) {
	for name, extra := range map[string]string{
		"nav":      `"nav":[{"id":"n","title":"N","route":"/n"}]`,
		"topbar":   `"topbar":[{"id":"t","title":"T","command":"c"}]`,
		"points":   `"points":{"x.p":[{}]}`,
		"datasrc":  `"datasourceTypes":[]`,
		"emptykey": `"commands":[]`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newStrictWorld(t)
			dir := t.TempDir()
			body := `{"id":"x.mixed","version":"1.0.0",` + head + `,"permissions":["viz:render"],"contributes":{"visualizations":[` + ty("x.viz.mixed", "") + `],` + extra + `}}`
			write(t, dir, "m", body)
			cat, errs := manifest.Scan(dir)
			if len(errs) > 0 {
				t.Skip("manifest validation already refuses this shape: ", errs)
			}
			ext := extensions.New(store.NewMemory(), cat, extensions.Config{AllowUnsigned: true, BasePath: "/base"})
			w.svc.o.Source = ext
			w.svc.o.Sandbox = func() *Sandbox { return &Sandbox{FrameURL: "/_sbx/frame/abc/frame.html", Rev: "abc"} }
			if _, err := ext.Install(as("A", "admin"), extensions.InstallRequest{ID: "x.mixed", GrantPermissions: []string{"viz:render"}}, false); err != nil {
				t.Fatal(err)
			}
			p := "default-on"
			if _, err := ext.Patch(as("A", "admin"), "x.mixed", extensions.PolicyPatch{Policy: &p}, false); err != nil {
				t.Fatal(err)
			}
			l, err := w.svc.List(as("A", "read"))
			if err != nil {
				t.Fatal(err)
			}
			if len(l.Items) != 1 || l.Items[0].State != "blocked" || l.Items[0].Runtime != "" || l.Items[0].Incompatible != MixedManifest {
				t.Fatalf("mixed extension must be blocked, never frame: %+v", l.Items)
			}
			if len(l.Packs) != 1 || l.Packs[0].Sandboxed {
				t.Fatalf("pack must not be sandboxed: %+v", l.Packs)
			}
		})
	}
}

func TestVizOnlyVerdict(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"contributes":{"visualizations":[{}]}}`:                            true,
		`{"contributes":{"visualizations":[{}],"nav":[{}]}}`:                 false,
		`{"contributes":{"visualizations":[{}]},"provides":{"points":[{}]}}`: false,
		`{"contributes":{}}`: false,
		`{`:                  false,
	} {
		if got := manifest.VizOnlyJSON([]byte(raw)); got != want {
			t.Errorf("%s: %v", raw, got)
		}
	}
}

func TestPureThirdPartyPackIsReportedSandboxed(t *testing.T) {
	w := newStrictWorld(t)
	w.svc.o.Sandbox = func() *Sandbox { return &Sandbox{FrameURL: "/f", Rev: "r"} }
	w.install(t, "A", "x.packa")
	l, _ := w.svc.List(as("A", "read"))
	if len(l.Packs) != 1 || !l.Packs[0].Sandboxed {
		t.Fatalf("%+v", l.Packs)
	}
}
