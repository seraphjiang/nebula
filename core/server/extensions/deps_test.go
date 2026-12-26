package extensions

import (
	"slices"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/extdeps"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/store"
)

const eng = `"engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"}`

func newDepsSvc(t *testing.T) (*Service, *audit.Log) {
	dir := t.TempDir()
	write(t, dir, "base", `{"id":"x.base","version":"1.2.0",`+eng+`,"provides":{"apiVersion":"1.0.0"}}`)
	write(t, dir, "mid", `{"id":"x.mid","version":"1.0.0",`+eng+`,"dependencies":[{"id":"x.base","range":"^1.0.0"}]}`)
	write(t, dir, "top", `{"id":"x.top","version":"1.0.0",`+eng+`,"dependencies":[{"id":"x.mid","range":"^1.0.0"},{"id":"x.opt","optional":true}]}`)
	write(t, dir, "opt", `{"id":"x.opt","version":"1.0.0",`+eng+`}`)
	write(t, dir, "old", `{"id":"x.old","version":"1.0.0",`+eng+`,"dependencies":[{"id":"x.base","range":"^2.0.0"}]}`)
	write(t, dir, "owner", `{"id":"x.owner","version":"1.0.0",`+eng+`,"provides":{"points":[{"id":"owner.src","version":"1.0.0","schema":{"type":"object","required":["id"],"properties":{"id":{"type":"string"}},"additionalProperties":false}}]}}`)
	write(t, dir, "contrib", `{"id":"x.contrib","version":"1.0.0",`+eng+`,"dependencies":[{"id":"x.owner","range":"^1.0.0"}],"contributes":{"points":{"owner.src":[{"id":"one"},{"id":"two"}]}}}`)
	cat, errs := manifest.Scan(dir)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	st := store.NewMemory()
	s := New(st, cat, Config{AllowUnsigned: true, BasePath: "/base"})
	d := extdeps.New(st, cat)
	al, err := audit.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { al.Close() })
	d.SetAudit(al)
	s.SetDeps(d)
	return s, al
}

func ids(p Page) []string {
	var out []string
	for _, e := range p.Items {
		out = append(out, e.ID)
	}
	return out
}

func actions(t *testing.T, al *audit.Log) []string {
	t.Helper()
	pg, err := al.Query(admin(), audit.Filter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range pg.Items {
		out = append(out, e.Action+" "+e.Target+" "+e.Outcome)
	}
	return out
}

func installChain(t *testing.T, s *Service) {
	t.Helper()
	if _, err := s.Install(admin(), InstallRequest{ID: "x.top", WithDependencies: true, Confirm: planToken(t, s, "x.top")}, false); err != nil {
		t.Fatal(err)
	}
}

func planToken(t *testing.T, s *Service, id string) string {
	t.Helper()
	p, err := s.deps.Plan(admin(), extdeps.PlanRequest{Action: "install", ID: id}, s.deps.Offers)
	if err != nil || !p.OK {
		t.Fatalf("plan %s: %+v %v", id, p, err)
	}
	return p.Confirm
}

func TestInstallRefusedWithoutDependenciesThenAccepted(t *testing.T) {
	s, al := newDepsSvc(t)
	_, err := s.Install(admin(), InstallRequest{ID: "x.top"}, false)
	if code(err) != "dependencies_required" || !strings.Contains(err.Error(), "x.mid") {
		t.Fatalf("got %v", err)
	}
	if p, _ := s.List(admin(), "", 0); len(p.Items) != 0 {
		t.Error("a refused install must not install anything")
	}
	// A dry run with the confirmation changes nothing either.
	if _, err := s.Install(admin(), InstallRequest{ID: "x.top", WithDependencies: true, Confirm: planToken(t, s, "x.top")}, true); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.List(admin(), "", 0); len(p.Items) != 0 {
		t.Error("dry run installed")
	}
	installChain(t, s)
	p, _ := s.List(admin(), "", 0)
	if !slices.Equal(ids(p), []string{"x.base", "x.mid", "x.top"}) {
		t.Errorf("installed = %v (the optional x.opt must not be pulled in)", ids(p))
	}
	for _, e := range p.Items {
		if e.Policy != "blocked" || len(e.GrantedPermissions) != 0 {
			t.Errorf("%s installed as %s with grants %v", e.ID, e.Policy, e.GrantedPermissions)
		}
	}
	if a := actions(t, al); !slices.Contains(a, "extension.install x.top ok") || !slices.Contains(a, "extension.install x.top failed") {
		t.Errorf("audit = %v", a)
	}
}

func TestInstallRangeAndNonAdmin(t *testing.T) {
	s, _ := newDepsSvc(t)
	if _, err := s.Install(admin(), InstallRequest{ID: "x.base"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "x.old", WithDependencies: true, Confirm: "x"}, false); code(err) != "version_out_of_range" {
		t.Errorf("out of range: %v", err)
	}
	if _, err := s.Install(user1(), InstallRequest{ID: "x.mid", WithDependencies: true, Confirm: "x"}, false); code(err) != "admin_required" {
		t.Errorf("non admin: %v", err)
	}
}

func approve(t *testing.T, s *Service, id, pol string, with bool) error {
	t.Helper()
	_, err := s.Patch(admin(), id, PolicyPatch{Policy: &pol, WithDependencies: with}, false)
	return err
}

func TestPolicyOrderingOnApprove(t *testing.T) {
	s, _ := newDepsSvc(t)
	installChain(t, s)
	if err := approve(t, s, "x.top", "opt-in", false); code(err) != "policy_conflict" {
		t.Fatalf("approving over blocked dependencies: %v", err)
	}
	if v, _ := s.Get(admin(), "x.top"); v.Policy != "blocked" {
		t.Error("a refused approval changed the policy")
	}
	if err := approve(t, s, "x.base", "opt-in", false); err != nil {
		t.Fatal(err) // a dependency may always be approved first
	}
	if err := approve(t, s, "x.mid", "opt-in", false); err != nil {
		t.Fatal(err)
	}
	if err := approve(t, s, "x.top", "default-on", false); code(err) != "policy_conflict" {
		t.Errorf("default-on over opt-in dependencies: %v", err)
	}
	if err := approve(t, s, "x.top", "default-on", true); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"x.base", "x.mid", "x.top"} {
		if v, _ := s.Get(admin(), id); v.Policy != "default-on" {
			t.Errorf("%s = %s, want default-on", id, v.Policy)
		}
	}
	// Lowering a dependency under an approved dependent is refused.
	if err := approve(t, s, "x.base", "opt-in", false); code(err) != "policy_conflict" {
		t.Errorf("lowering a dependency: %v", err)
	}
}

func TestDisableAndUninstallCascadeNeedsConfirmation(t *testing.T) {
	s, al := newDepsSvc(t)
	installChain(t, s)
	_ = approve(t, s, "x.top", "opt-in", true)
	blocked := "blocked"
	_, err := s.Patch(admin(), "x.base", PolicyPatch{Policy: &blocked}, false)
	if code(err) != "has_dependents" {
		t.Fatalf("disable with dependents: %v", err)
	}
	token := extdeps.ConfirmToken("x.base", []string{"x.mid", "x.top"})
	if !strings.Contains(err.Error()+err.(interface{ Error() string }).Error(), "x.mid") {
		t.Errorf("error does not name dependents: %v", err)
	}
	for name, patch := range map[string]PolicyPatch{
		"cascade without confirm": {Policy: &blocked, Cascade: true},
		"stale confirm":           {Policy: &blocked, Cascade: true, Confirm: extdeps.ConfirmToken("x.base", []string{"x.mid"})},
	} {
		if _, err := s.Patch(admin(), "x.base", patch, false); code(err) != "confirmation_required" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if v, _ := s.Get(admin(), "x.top"); v.Policy != "opt-in" {
		t.Error("a refused cascade changed something")
	}
	if _, err := s.Patch(admin(), "x.base", PolicyPatch{Policy: &blocked, Cascade: true, Confirm: token}, false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"x.base", "x.mid", "x.top"} {
		if v, _ := s.Get(admin(), id); v.Policy != "blocked" {
			t.Errorf("%s = %s after cascade", id, v.Policy)
		}
	}
	if a := actions(t, al); !slices.Contains(a, "extension.policy x.base ok") {
		t.Errorf("audit = %v", a)
	}

	// Uninstall: refused, refused without the exact confirm, then cascades dependents first.
	if err := s.Uninstall(admin(), "x.base"); code(err) != "has_dependents" {
		t.Fatalf("uninstall with dependents: %v", err)
	}
	if err := s.UninstallCascade(admin(), "x.base", true, "nope"); code(err) != "confirmation_required" {
		t.Errorf("bad confirm: %v", err)
	}
	if p, _ := s.List(admin(), "", 0); len(p.Items) != 3 {
		t.Errorf("refusals removed things: %v", ids(p))
	}
	if err := s.UninstallCascade(admin(), "x.base", true, token); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.List(admin(), "", 0); len(p.Items) != 0 {
		t.Errorf("left %v", ids(p))
	}
	if a := actions(t, al); !slices.Contains(a, "extension.uninstall x.base ok") {
		t.Errorf("audit = %v", a)
	}
}

func TestUninstallLeafAndOptionalDependentsNeedNoConfirmation(t *testing.T) {
	s, _ := newDepsSvc(t)
	installChain(t, s)
	if _, err := s.Install(admin(), InstallRequest{ID: "x.opt"}, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Uninstall(admin(), "x.opt"); err != nil { // x.top only depends on it optionally
		t.Errorf("optional dependency: %v", err)
	}
	if err := s.Uninstall(admin(), "x.top"); err != nil {
		t.Errorf("leaf: %v", err)
	}
}

func TestDependencyGateAtBootAndEnabled(t *testing.T) {
	s, _ := newDepsSvc(t)
	installChain(t, s)
	for _, id := range []string{"x.base", "x.mid", "x.top"} {
		_ = approve(t, s, id, "default-on", id == "x.top")
	}
	b, _ := s.Boot(user1())
	if len(b.Extensions) != 3 {
		t.Fatalf("boot = %d extensions", len(b.Extensions))
	}
	// The user turns the dependency off at the store level behind the service's back (admin tooling, revocation):
	// dependents must stop loading too.
	if err := s.st.SetUserPref(user1(), "x.base", false); err != nil {
		t.Fatal(err)
	}
	b, _ = s.Boot(user1())
	if len(b.Extensions) != 0 {
		var got []string
		for _, e := range b.Extensions {
			got = append(got, e.ID)
		}
		t.Errorf("dependents of a disabled extension still load: %v", got)
	}
	if on, _ := s.Enabled(user1(), "x.top"); on {
		t.Error("Enabled says x.top is on although x.base is off")
	}
	if v, _ := s.Get(user1(), "x.top"); v.State == "enabled" {
		t.Error("state of a dependent of a disabled extension must not be enabled")
	}
	// Another user is unaffected.
	if b, _ := s.Boot(user2()); len(b.Extensions) != 3 {
		t.Errorf("user2 boot = %d", len(b.Extensions))
	}
}

func TestSetMineEnablesDependenciesAndRefusesBreakingThem(t *testing.T) {
	s, _ := newDepsSvc(t)
	installChain(t, s)
	_ = approve(t, s, "x.base", "opt-in", false)
	_ = approve(t, s, "x.mid", "opt-in", false)
	_ = approve(t, s, "x.top", "opt-in", false)
	if _, err := s.SetMine(user1(), "x.top", true); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"x.base", "x.mid", "x.top"} {
		if on, _ := s.Enabled(user1(), id); !on {
			t.Errorf("%s is not enabled for the user who enabled x.top", id)
		}
	}
	if _, err := s.SetMine(user1(), "x.base", false); code(err) != "has_dependents" {
		t.Fatalf("disabling a dependency in use: %v", err)
	}
	token := extdeps.ConfirmToken("x.base", []string{"x.mid", "x.top"})
	if _, err := s.SetMineCascade(user1(), "x.base", false, true, token); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"x.base", "x.mid", "x.top"} {
		if on, _ := s.Enabled(user1(), id); on {
			t.Errorf("%s still on after the cascade", id)
		}
	}
	// A dependency that an admin blocked behind the resolver's back (state restored from a backup, say) stops the user.
	te, _, _ := s.st.GetExt(admin(), "x.base")
	te.Policy = "blocked"
	_ = s.st.PutExt(admin(), te)
	if _, err := s.SetMine(user2(), "x.top", true); code(err) != "not_approved" {
		t.Errorf("enabling over a blocked dependency: %v", err)
	}
}

func TestTenantsAreIndependent(t *testing.T) {
	s, _ := newDepsSvc(t)
	adminB := as("B", "adm", "admin")
	installChain(t, s)
	// Tenant B has base only: installing x.top there is refused although tenant A has everything.
	if _, err := s.Install(adminB, InstallRequest{ID: "x.base"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(adminB, InstallRequest{ID: "x.top"}, false); code(err) != "dependencies_required" {
		t.Errorf("tenant B: %v", err)
	}
	// And B's base has no dependents, so removing it is fine while A's is protected.
	if err := s.Uninstall(adminB, "x.base"); err != nil {
		t.Errorf("tenant B uninstall: %v", err)
	}
	if err := s.Uninstall(admin(), "x.base"); code(err) != "has_dependents" {
		t.Errorf("tenant A uninstall: %v", err)
	}
}

func TestPointsServerSideResolution(t *testing.T) {
	s, _ := newDepsSvc(t)
	d := s.deps
	if _, err := s.Install(admin(), InstallRequest{ID: "x.owner"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "x.contrib"}, false); err != nil {
		t.Fatal(err)
	}
	pts, _ := d.Points(user1(), "")
	if len(pts) != 0 {
		t.Fatalf("blocked extensions provide nothing: %+v", pts)
	}
	_ = approve(t, s, "x.owner", "default-on", false)
	pts, _ = d.Points(user1(), "")
	if len(pts) != 1 || len(pts[0].Contributions) != 0 {
		t.Fatalf("owner enabled, contributor blocked: %+v", pts)
	}
	_ = approve(t, s, "x.contrib", "default-on", false)
	pts, _ = d.Points(user1(), "owner.src")
	if len(pts) != 1 || len(pts[0].Contributions) != 2 || pts[0].Contributions[0].Extension != "x.contrib" {
		t.Fatalf("points = %+v", pts)
	}
	// The user switches the contributor off: the owner stops receiving it, for this user only.
	_ = s.st.SetUserPref(user1(), "x.contrib", false)
	pts, _ = d.Points(user1(), "")
	if len(pts[0].Contributions) != 0 {
		t.Errorf("a disabled contributor is still delivered: %+v", pts[0].Contributions)
	}
	pts, _ = d.Points(user2(), "")
	if len(pts[0].Contributions) != 2 {
		t.Errorf("user2 lost the contributions: %+v", pts[0].Contributions)
	}
	// Another tenant sees nothing of tenant A.
	pts, _ = d.Points(as("B", "u", "read"), "")
	if len(pts) != 0 {
		t.Errorf("tenant B sees %+v", pts)
	}
}

func TestPlanThroughService(t *testing.T) {
	s, _ := newDepsSvc(t)
	d := s.deps
	if _, err := d.Plan(user1(), extdeps.PlanRequest{Action: "install", ID: "x.top"}, d.Offers); code(err) != "admin_required" {
		t.Errorf("plan needs admin: %v", err)
	}
	p, err := d.Plan(admin(), extdeps.PlanRequest{Action: "install", ID: "x.top"}, d.Offers)
	if err != nil || !p.OK || len(p.Steps) != 3 || p.Steps[0].ID != "x.base" {
		t.Errorf("plan = %+v %v", p, err)
	}
	if _, err := d.Plan(admin(), extdeps.PlanRequest{Action: "frobnicate", ID: "x.top"}, d.Offers); code(err) != "validation_failed" {
		t.Errorf("unknown action: %v", err)
	}
	if p, _ := s.List(admin(), "", 0); len(p.Items) != 0 {
		t.Error("planning installed something")
	}
	info, err := d.Describe(admin(), "x.top", d.Offers)
	if err != nil || len(info.Dependencies) != 2 || info.Dependencies[0].Installed {
		t.Errorf("describe = %+v %v", info, err)
	}
}
