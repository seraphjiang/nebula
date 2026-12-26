package extstore

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/extdeps"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
	"nebula.dev/nebula/core/server/store"
)

// multiReg is a static registry holding several extensions, the way a publisher's CI would build one.
type multiReg struct {
	t    *testing.T
	dir  string
	ser  int64
	exts map[string][]registry.Version
}

func newMultiReg(t *testing.T) *multiReg {
	return &multiReg{t: t, dir: t.TempDir(), exts: map[string][]registry.Version{}}
}

// add publishes id@version; extra is a JSON fragment (with leading comma) for the manifest; signer nil = unsigned.
func (r *multiReg) add(id, version, extra string, signer *sign.SecretKey) {
	r.t.Helper()
	src := r.t.TempDir()
	os.MkdirAll(filepath.Join(src, "web"), 0o755)
	m := fmt.Sprintf(`{"id":%q,"name":%q,"version":%q,"publisher":"acme","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"}%s}`, id, id, version, extra)
	os.WriteFile(filepath.Join(src, "nebula.json"), []byte(m), 0o644)
	os.WriteFile(filepath.Join(src, "web", "index.js"), []byte("export default {id:'"+id+"',v:'"+version+"',reg:'"+r.dir+"'}"), 0o644)
	archive, err := pkg.Pack(src, pkg.Limits{})
	if err != nil {
		r.t.Fatal(err)
	}
	vdir := filepath.Join(r.dir, id, version)
	os.MkdirAll(vdir, 0o755)
	os.WriteFile(filepath.Join(vdir, id+"-"+version+".nebulaext"), archive, 0o644)
	if signer != nil {
		os.WriteFile(filepath.Join(vdir, id+"-"+version+".nebulaext.minisig"), []byte(signer.Sign(archive, pkg.SignedComment(id, version)).String()), 0o644)
	}
	r.exts[id] = append(r.exts[id], registry.Version{Version: version, Permissions: []string{}, SHA256: hexSum(archive), Size: int64(len(archive))})
	r.write()
}

func (r *multiReg) write() {
	r.ser++
	var list []registry.Extension
	for id, vs := range r.exts {
		list = append(list, registry.Extension{ID: id, Name: id, Publisher: "acme", Versions: vs})
	}
	b, _ := json.Marshal(registry.Index{Schema: 1, Serial: r.ser, Extensions: list})
	os.WriteFile(filepath.Join(r.dir, "index.json"), b, 0o644)
}

type depsWorld struct {
	t    *testing.T
	svc  *Service
	deps *extdeps.Service
	st   store.Store
	key  sign.SecretKey
}

// newDepsWorld opens a store with the given registries (name -> registry), operator trusted, plus the shared signing key.
func newDepsWorld(t *testing.T, regs map[string]*multiReg, order ...string) *depsWorld {
	t.Helper()
	w := &depsWorld{t: t, st: store.NewMemory()}
	cat := manifest.NewCatalog()
	w.deps = extdeps.New(w.st, cat)
	al, err := audit.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { al.Close() })
	w.deps.SetAudit(al)
	dbDir := t.TempDir()
	svc, err := OpenWithState(Config{DBDir: dbDir, Dir: filepath.Join(dbDir, "store"), Catalog: cat, Deps: w.deps}, w.st, al, func(st registry.State) ([]*registry.Client, error) {
		var out []*registry.Client
		for _, n := range order {
			c, err := registry.New(n, regs[n].dir, registry.Options{State: st})
			if err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	w.svc = svc
	sk, pk, _ := sign.GenerateKey()
	w.key = sk
	if _, err := svc.AddTrustedKey(adminCtx("A", "alice"), pk.File(), "acme", false); err != nil {
		t.Fatal(err)
	}
	return w
}

func apiCode(err error) string {
	if ae, ok := err.(*apierr.Error); ok {
		return ae.Code
	}
	if ae, ok := errorsAs(err); ok {
		return ae.Code
	}
	return ""
}

func errorsAs(err error) (*apierr.Error, bool) {
	for err != nil {
		if ae, ok := err.(*apierr.Error); ok {
			return ae, true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return nil, false
		}
		err = u.Unwrap()
	}
	return nil, false
}

func (w *depsWorld) plan(id string, sources map[string]string) extdeps.Plan {
	w.t.Helper()
	p, err := w.deps.Plan(adminCtx("A", "alice"), extdeps.PlanRequest{Action: "install", ID: id, Sources: sources}, w.deps.Offers)
	if err != nil {
		w.t.Fatal(err)
	}
	return p
}

func problemCodes(p extdeps.Plan) []string {
	var out []string
	for _, x := range p.Problems {
		out = append(out, x.Code+":"+x.ID)
	}
	return out
}

var app = `,"dependencies":[{"id":"acme.lib","range":"^1.0.0"}]`

func TestRegistryDependencyPlanPinsSourceAndDigestAndInstallsExactlThat(t *testing.T) {
	main := newMultiReg(t)
	main.add("acme.lib", "1.1.0", "", nil)
	main.add("acme.app", "1.0.0", app, nil)
	w := newDepsWorld(t, map[string]*multiReg{"main": main}, "main")
	w.svc.SetAllowUnsigned(adminCtx("A", "alice"), true, false)

	p := w.plan("acme.app", nil)
	if !p.OK || len(p.Steps) != 2 || p.Steps[0].ID != "acme.lib" {
		t.Fatalf("plan = %+v", p)
	}
	for _, st := range p.Steps {
		if st.Source != "main" || st.Digest == "" || st.Trust != "operator" {
			t.Errorf("step is not pinned: %+v", st)
		}
	}
	req := InstallRequest{AllowUnsigned: true, WithDependencies: true}
	ctx := adminCtx("A", "alice")
	// no token, wrong token: refused, nothing installed
	if _, err := w.svc.Install(ctx, "acme.app", req, false); apiCode(err) != "dependencies_required" {
		t.Fatalf("no token: %v", err)
	}
	req.Confirm = "plan-deadbeef"
	if _, err := w.svc.Install(ctx, "acme.app", req, false); apiCode(err) != "dependencies_required" {
		t.Fatalf("wrong token: %v", err)
	}
	if l, _ := w.st.ListExt(ctx); len(l) != 0 {
		t.Fatalf("refused installs installed %v", l)
	}
	req.Confirm = p.Confirm
	if _, err := w.svc.Install(ctx, "acme.app", req, false); err != nil {
		t.Fatal(err)
	}
	l, _ := w.st.ListExt(ctx)
	if len(l) != 2 || l[0].ID != "acme.app" && l[1].ID != "acme.app" {
		t.Fatalf("installed %v", l)
	}
}

func TestChangedRegistryAfterPlanInvalidatesTheToken(t *testing.T) {
	main := newMultiReg(t)
	main.add("acme.lib", "1.1.0", "", nil)
	main.add("acme.app", "1.0.0", app, nil)
	w := newDepsWorld(t, map[string]*multiReg{"main": main}, "main")
	w.svc.SetAllowUnsigned(adminCtx("A", "alice"), true, false)
	p := w.plan("acme.app", nil)
	// the registry publishes different content for the same dependency version after the admin looked
	os.RemoveAll(filepath.Join(main.dir, "acme.lib"))
	main.exts = map[string][]registry.Version{"acme.app": main.exts["acme.app"]}
	main.add("acme.lib", "1.1.0", `,"description":"swapped"`, nil)
	ctx := adminCtx("A", "alice")
	_, err := w.svc.Install(ctx, "acme.app", InstallRequest{AllowUnsigned: true, WithDependencies: true, Confirm: p.Confirm}, false)
	if apiCode(err) != "dependencies_required" {
		t.Fatalf("a changed registry must invalidate the plan token, got %v", err)
	}
	if l, _ := w.st.ListExt(ctx); len(l) != 0 {
		t.Errorf("installed %v", l)
	}
	if p2 := w.plan("acme.app", nil); p2.Confirm == p.Confirm {
		t.Error("token did not change although the digest did")
	}
}

func TestExecutionFailsWhenDependencyChangesBetweenPlanAndFetch(t *testing.T) {
	main := newMultiReg(t)
	main.add("acme.lib", "1.1.0", "", nil)
	main.add("acme.app", "1.0.0", app, nil)
	w := newDepsWorld(t, map[string]*multiReg{"main": main}, "main")
	w.svc.SetAllowUnsigned(adminCtx("A", "alice"), true, false)
	steps := w.plan("acme.app", nil).Steps[:1]
	// content swapped after the plan but before the dependency is fetched for install
	os.RemoveAll(filepath.Join(main.dir, "acme.lib"))
	main.exts = map[string][]registry.Version{"acme.app": main.exts["acme.app"]}
	main.add("acme.lib", "1.1.0", `,"description":"swapped"`, nil)
	err := w.svc.installDependencies(adminCtx("A", "alice"), steps, InstallRequest{AllowUnsigned: true})
	if err == nil || !strings.Contains(err.Error(), "plan_changed") {
		t.Fatalf("got %v", err)
	}
}

func TestSameIdInTwoRegistriesIsAmbiguousNeverFirstHit(t *testing.T) {
	good, shadow := newMultiReg(t), newMultiReg(t)
	w0 := newDepsWorld(t, map[string]*multiReg{"good": good, "shadow": shadow}, "good", "shadow")
	good.add("acme.lib", "1.1.0", "", &w0.key)
	shadow.add("acme.lib", "1.1.0", `,"description":"same version, different code"`, nil) // unsigned shadow of a signed id
	good.add("acme.app", "1.0.0", app, &w0.key)
	w0.svc.SetAllowUnsigned(adminCtx("A", "alice"), true, false)

	p := w0.plan("acme.app", nil)
	if p.OK || len(p.Problems) == 0 || p.Problems[0].Code != extdeps.CodeAmbiguousSource {
		t.Fatalf("plan must refuse to choose: %+v", p)
	}
	offers := p.Problems[0].Detail["offers"].([]map[string]any)
	if len(offers) != 2 {
		t.Fatalf("offers = %v", offers)
	}
	ctx := adminCtx("A", "alice")
	_, err := w0.svc.Install(ctx, "acme.app", InstallRequest{AllowUnsigned: true, WithDependencies: true, Confirm: "x"}, false)
	if apiCode(err) != extdeps.CodeAmbiguousSource {
		t.Fatalf("install must refuse too: %v", err)
	}
	// the admin picks the signed one explicitly
	p = w0.plan("acme.app", map[string]string{"acme.lib": "good"})
	if !p.OK || p.Steps[0].Source != "good" || !p.Steps[0].Signed {
		t.Fatalf("pick = %+v", p)
	}
	if _, err := w0.svc.Install(ctx, "acme.app", InstallRequest{AllowUnsigned: true, WithDependencies: true, Confirm: p.Confirm, Sources: map[string]string{"acme.lib": "good"}}, false); err != nil {
		t.Fatal(err)
	}
	// and a pick of a source that does not offer it is an error, not a fallback
	if p := w0.plan("acme.app", map[string]string{"acme.lib": "nowhere"}); p.OK {
		t.Error("a pick naming an unknown source must fail")
	}
}

func TestUnsignedShadowIsNotOfferedWhenTenantForbidsUnsigned(t *testing.T) {
	good, shadow := newMultiReg(t), newMultiReg(t)
	w := newDepsWorld(t, map[string]*multiReg{"good": good, "shadow": shadow}, "good", "shadow")
	good.add("acme.lib", "1.1.0", "", &w.key)
	shadow.add("acme.lib", "1.1.0", `,"description":"evil"`, nil)
	good.add("acme.app", "1.0.0", app, &w.key)
	p := w.plan("acme.app", nil) // tenant policy: no unsigned
	if !p.OK || p.Steps[0].Source != "good" {
		t.Fatalf("plan = %+v", p)
	}
}
