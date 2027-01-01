package extensions

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/apierr"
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

func newSvc(t *testing.T) *Service {
	dir := t.TempDir()
	write(t, dir, "plain", `{"id":"t.plain","name":"Plain","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"categories":["demo"]}`)
	write(t, dir, "perm", `{"id":"t.perm","name":"Perm","version":"2.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"permissions":["kv","datasource:prometheus"]}`)
	cat, errs := manifest.Scan(dir)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	return New(store.NewMemory(), cat, Config{AllowUnsigned: true, BasePath: "/base"})
}

func as(tenantID, user string, scopes ...string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tenantID, UserID: user, Roles: []string{"r"}, Scopes: scopes})
}

var (
	admin = func() context.Context { return as("A", "adm", "admin") }
	user1 = func() context.Context { return as("A", "u1", "read") }
	user2 = func() context.Context { return as("A", "u2", "read") }
)

func code(err error) string {
	var e *apierr.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func str(s string) *string { return &s }

func TestInstallRequiresAdminAndUnsignedConsent(t *testing.T) {
	s := newSvc(t)
	if _, err := s.Install(user1(), InstallRequest{ID: "t.plain"}, false); code(err) != "admin_required" {
		t.Errorf("non-admin install: %v", err)
	}
	s.cfg.AllowUnsigned = false
	if _, err := s.Install(admin(), InstallRequest{ID: "t.plain"}, false); code(err) != "unsigned_extension" {
		t.Errorf("unsigned without consent: %v", err)
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "t.plain", AllowUnsigned: true}, false); err != nil {
		t.Errorf("unsigned with consent: %v", err)
	}
}

func TestInstallValidation(t *testing.T) {
	s := newSvc(t)
	for name, tc := range map[string]struct {
		req  InstallRequest
		want string
	}{
		"unknown ext":     {InstallRequest{ID: "no.such"}, "not_found"},
		"wrong version":   {InstallRequest{ID: "t.plain", Version: "9.9.9"}, "not_found"},
		"remote registry": {InstallRequest{ID: "t.plain", Registry: "https://x"}, "validation_failed"},
		"foreign grant":   {InstallRequest{ID: "t.plain", GrantPermissions: []string{"kv"}}, "validation_failed"},
	} {
		if _, err := s.Install(admin(), tc.req, false); code(err) != tc.want {
			t.Errorf("%s: got %q (%v), want %s", name, code(err), err, tc.want)
		}
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "t.plain"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "t.plain"}, false); code(err) != "already_installed" {
		t.Errorf("duplicate: %v", err)
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	s := newSvc(t)
	v, err := s.Install(admin(), InstallRequest{ID: "t.plain"}, true)
	if err != nil || v.Policy != "blocked" {
		t.Fatalf("%v %v", v, err)
	}
	if p, _ := s.List(admin(), "", 0); len(p.Items) != 0 {
		t.Error("dry-run install persisted")
	}
	_, _ = s.Install(admin(), InstallRequest{ID: "t.plain"}, false)
	_, _ = s.Patch(admin(), "t.plain", PolicyPatch{Policy: str("opt-in")}, true)
	if v, _ := s.Get(admin(), "t.plain"); v.Policy != "blocked" {
		t.Error("dry-run patch persisted")
	}
}

func TestLifecycleOptIn(t *testing.T) {
	s := newSvc(t)
	_, _ = s.Install(admin(), InstallRequest{ID: "t.plain"}, false)

	// installed but not approved: invisible to users, not bootable
	if p, _ := s.List(user1(), "", 0); len(p.Items) != 0 {
		t.Error("blocked extension visible to a user")
	}
	if _, err := s.Get(user1(), "t.plain"); code(err) != "not_found" {
		t.Errorf("user get blocked: %v", err)
	}
	if _, err := s.SetMine(admin(), "t.plain", true); code(err) != "not_approved" {
		t.Errorf("enable before approval: %v", err)
	}
	if v, _ := s.Get(admin(), "t.plain"); v.State != "installed" {
		t.Errorf("admin sees state %s", v.State)
	}

	// approve as opt-in: visible, off by default
	if _, err := s.Patch(admin(), "t.plain", PolicyPatch{Policy: str("opt-in")}, false); err != nil {
		t.Fatal(err)
	}
	v, _ := s.Get(user1(), "t.plain")
	if v.State != "approved" {
		t.Errorf("state %s, want approved", v.State)
	}
	if b, _ := s.Boot(user1()); len(b.Extensions) != 0 || len(b.ImportMap.Imports) != 0 {
		t.Error("opt-in extension loaded without the user enabling it")
	}

	// user 1 enables; user 2 is unaffected
	if v, err := s.SetMine(user1(), "t.plain", true); err != nil || v.State != "enabled" {
		t.Fatalf("%v %v", v, err)
	}
	b, _ := s.Boot(user1())
	if len(b.Extensions) != 1 || b.ImportMap.Imports["@ext/t.plain"] != "/base/ext/t.plain/1.0.0/web/index.js" {
		t.Errorf("boot = %+v", b)
	}
	if b, _ := s.Boot(user2()); len(b.Extensions) != 0 {
		t.Error("user 2 got an extension user 1 enabled")
	}

	// user disables again
	_, _ = s.SetMine(user1(), "t.plain", false)
	if b, _ := s.Boot(user1()); len(b.Extensions) != 0 {
		t.Error("disabled extension still boots")
	}
}

func TestPolicies(t *testing.T) {
	s := newSvc(t)
	_, _ = s.Install(admin(), InstallRequest{ID: "t.plain"}, false)

	_, _ = s.Patch(admin(), "t.plain", PolicyPatch{Policy: str("default-on")}, false)
	if b, _ := s.Boot(user1()); len(b.Extensions) != 1 {
		t.Error("default-on not enabled")
	}
	_, _ = s.SetMine(user1(), "t.plain", false)
	if b, _ := s.Boot(user1()); len(b.Extensions) != 0 {
		t.Error("default-on could not be turned off")
	}
	if b, _ := s.Boot(user2()); len(b.Extensions) != 1 {
		t.Error("user 1's choice affected user 2")
	}

	_, _ = s.Patch(admin(), "t.plain", PolicyPatch{Policy: str("required")}, false)
	if b, _ := s.Boot(user1()); len(b.Extensions) != 1 {
		t.Error("required not enabled for everyone")
	}
	if _, err := s.SetMine(user2(), "t.plain", false); code(err) != "required_extension" {
		t.Errorf("disabling required: %v", err)
	}

	_, _ = s.Patch(admin(), "t.plain", PolicyPatch{Policy: str("blocked")}, false)
	if b, _ := s.Boot(user1()); len(b.Extensions) != 0 {
		t.Error("blocked extension still boots")
	}
}

func TestPermissionsMustBeGrantedToApprove(t *testing.T) {
	s := newSvc(t)
	_, _ = s.Install(admin(), InstallRequest{ID: "t.perm"}, false)
	if _, err := s.Patch(admin(), "t.perm", PolicyPatch{Policy: str("opt-in")}, false); code(err) != "validation_failed" {
		t.Fatalf("approved without grants: %v", err)
	}
	if _, err := s.Patch(admin(), "t.perm", PolicyPatch{Policy: str("opt-in"), GrantPermissions: []string{"kv"}}, false); code(err) != "validation_failed" {
		t.Fatalf("approved with partial grants: %v", err)
	}
	if _, err := s.Patch(admin(), "t.perm", PolicyPatch{GrantPermissions: []string{"root"}}, false); code(err) != "validation_failed" {
		t.Fatalf("granted permission it never requested: %v", err)
	}
	v, err := s.Patch(admin(), "t.perm", PolicyPatch{Policy: str("opt-in"), GrantPermissions: []string{"kv", "datasource:prometheus"}}, false)
	if err != nil || len(v.PendingPermissions) != 0 || !slices.Equal(v.GrantedPermissions, []string{"datasource:prometheus", "kv"}) {
		t.Fatalf("%+v %v", v, err)
	}
}

func TestPatchRequiresAdminAndKnownVersion(t *testing.T) {
	s := newSvc(t)
	_, _ = s.Install(admin(), InstallRequest{ID: "t.plain"}, false)
	_, _ = s.Patch(admin(), "t.plain", PolicyPatch{Policy: str("opt-in")}, false)
	if _, err := s.Patch(user1(), "t.plain", PolicyPatch{Policy: str("required")}, false); code(err) != "admin_required" {
		t.Errorf("user patch: %v", err)
	}
	if _, err := s.Patch(admin(), "t.plain", PolicyPatch{PinVersion: str("0.0.1")}, false); code(err) != "validation_failed" {
		t.Errorf("pin unknown version: %v", err)
	}
	if err := s.Uninstall(user1(), "t.plain"); code(err) != "admin_required" {
		t.Errorf("user uninstall: %v", err)
	}
	if err := s.Uninstall(admin(), "t.plain"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(admin(), "t.plain"); code(err) != "not_found" {
		t.Errorf("after uninstall: %v", err)
	}
}

func TestTenantIsolation(t *testing.T) {
	s := newSvc(t)
	_, _ = s.Install(admin(), InstallRequest{ID: "t.plain"}, false)
	_, _ = s.Patch(admin(), "t.plain", PolicyPatch{Policy: str("required")}, false)
	other := as("B", "adm", "admin")
	if p, _ := s.List(other, "", 0); len(p.Items) != 0 {
		t.Error("tenant B sees tenant A's extension")
	}
	if b, _ := s.Boot(other); len(b.Extensions) != 0 {
		t.Error("tenant B boots tenant A's extension")
	}
	if _, err := s.Patch(other, "t.plain", PolicyPatch{Policy: str("blocked")}, false); code(err) != "not_found" {
		t.Errorf("tenant B patched tenant A: %v", err)
	}
	if err := s.Uninstall(other, "t.plain"); code(err) != "not_found" {
		t.Errorf("tenant B uninstalled tenant A: %v", err)
	}
	if v, _ := s.Get(admin(), "t.plain"); v.Policy != "required" {
		t.Error("tenant A changed")
	}
}

func TestNoPrincipalIsRejected(t *testing.T) {
	s := newSvc(t)
	ctx := context.Background()
	for name, err := range map[string]error{
		"list":  func() error { _, e := s.List(ctx, "", 0); return e }(),
		"boot":  func() error { _, e := s.Boot(ctx); return e }(),
		"get":   func() error { _, e := s.Get(ctx, "x"); return e }(),
		"store": func() error { _, e := s.Search(ctx, "", "", "", 0); return e }(),
	} {
		var e *apierr.Error
		if !errors.As(err, &e) || e.Status != http.StatusUnauthorized {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSearchAndPagination(t *testing.T) {
	s := newSvc(t)
	p, _ := s.Search(user1(), "", "", "", 0)
	if len(p.Items) != 2 || p.Items[0].ID != "t.perm" {
		t.Fatalf("%+v", p)
	}
	if p, _ := s.Search(user1(), "plain", "", "", 0); len(p.Items) != 1 || p.Items[0].ID != "t.plain" {
		t.Errorf("query: %+v", p)
	}
	if p, _ := s.Search(user1(), "", "demo", "", 0); len(p.Items) != 1 {
		t.Errorf("category: %+v", p)
	}
	one, _ := s.Search(user1(), "", "", "", 1)
	if len(one.Items) != 1 || one.NextCursor == nil {
		t.Fatalf("page 1: %+v", one)
	}
	two, _ := s.Search(user1(), "", "", *one.NextCursor, 1)
	if len(two.Items) != 1 || two.Items[0].ID != "t.plain" || two.NextCursor != nil {
		t.Errorf("page 2: %+v", two)
	}
	_, _ = s.Install(admin(), InstallRequest{ID: "t.plain"}, false)
	if p, _ := s.Search(user1(), "plain", "", "", 0); !p.Items[0].Installed {
		t.Error("installed flag not set")
	}
}

func TestListPagination(t *testing.T) {
	s := newSvc(t)
	_, _ = s.Install(admin(), InstallRequest{ID: "t.plain"}, false)
	_, _ = s.Install(admin(), InstallRequest{ID: "t.perm", GrantPermissions: []string{"kv"}}, false)
	a, _ := s.List(admin(), "", 1)
	if len(a.Items) != 1 || a.NextCursor == nil || a.Items[0].ID != "t.perm" {
		t.Fatalf("%+v", a)
	}
	b, _ := s.List(admin(), *a.NextCursor, 1)
	if len(b.Items) != 1 || b.Items[0].ID != "t.plain" || b.NextCursor != nil {
		t.Fatalf("%+v", b)
	}
}

func TestEnabledIsPerTenantAndFollowsPolicyAndPrefs(t *testing.T) {
	s := newSvc(t)
	if on, err := s.Enabled(admin(), "t.plain"); err != nil || on {
		t.Fatalf("not installed must be disabled: %v %v", on, err)
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "t.plain"}, false); err != nil {
		t.Fatal(err)
	}
	if on, _ := s.Enabled(admin(), "t.plain"); on {
		t.Fatal("blocked after install")
	}
	if _, err := s.Patch(admin(), "t.plain", PolicyPatch{Policy: str("opt-in")}, false); err != nil {
		t.Fatal(err)
	}
	if on, _ := s.Enabled(user1(), "t.plain"); on {
		t.Fatal("opt-in without user choice is off")
	}
	if _, err := s.SetMine(user1(), "t.plain", true); err != nil {
		t.Fatal(err)
	}
	if on, _ := s.Enabled(user1(), "t.plain"); !on {
		t.Fatal("user opted in")
	}
	if on, _ := s.Enabled(user2(), "t.plain"); on {
		t.Fatal("another user did not opt in")
	}
	if on, _ := s.Enabled(as("B", "x", "admin"), "t.plain"); on {
		t.Fatal("tenant B has not installed it")
	}
	if _, err := s.Enabled(context.Background(), "t.plain"); err == nil {
		t.Fatal("no principal must fail")
	}
}

func TestOnUninstallHookRunsOnlyAfterASuccessfulUninstall(t *testing.T) {
	s := newSvc(t)
	var got []string
	s.OnUninstall(func(_ context.Context, tenantID, id string) { got = append(got, tenantID+"/"+id) })
	_, _ = s.Install(admin(), InstallRequest{ID: "t.plain"}, false)
	_ = s.Uninstall(user1(), "t.plain") // refused: not an admin
	if len(got) != 0 {
		t.Fatalf("hook ran for a refused uninstall: %v", got)
	}
	if err := s.Uninstall(admin(), "t.plain"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "A/t.plain" {
		t.Errorf("hook calls: %v", got)
	}
}

type revokeGate map[string]bool

func (g revokeGate) Revoked(id, version string) (string, bool) { return "bad", g[id+"@"+version] }

// S-009: the local install path refuses a revoked version and runs the install checks, for the extension and for dependencies.
func TestLocalInstallRunsTheGateAndTheChecks(t *testing.T) {
	s := newSvc(t)
	s.SetGate(revokeGate{"t.plain@1.0.0": true})
	if _, err := s.Install(admin(), InstallRequest{ID: "t.plain"}, false); code(err) != "revoked" {
		t.Fatalf("a revoked version was installable: %v", err)
	}
	ran := 0
	s.OnInstallCheck(func(_ context.Context, m *manifest.Manifest) error {
		ran++
		if m.ID == "t.perm" {
			return apierr.Conflict("viz_id_clash", "no", "")
		}
		return nil
	})
	if _, err := s.Install(admin(), InstallRequest{ID: "t.perm", GrantPermissions: []string{"kv"}}, false); code(err) != "viz_id_clash" || ran == 0 {
		t.Fatalf("install checks did not run: %v ran=%d", err, ran)
	}
}

// X25.p38-6: an extension whose manifest the catalog refused is answered with that problem, not "is not in any registry"; an id nobody knows still is.
func TestInstallOfARefusedManifestSaysTheManifestProblem(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "good", `{"id":"t.good","name":"Good","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"}}`)
	write(t, dir, "bad", `{"id":"t.bad","name":"Bad","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"permissions":["not a permission!"]}`)
	cat, _ := manifest.Scan(dir) // the bad one is dropped, the scan goes on
	s := New(store.NewMemory(), cat, Config{AllowUnsigned: true, BasePath: "/base"})
	_, err := s.Install(admin(), InstallRequest{ID: "t.bad"}, true)
	var e *apierr.Error
	if !errors.As(err, &e) || e.Status != http.StatusNotFound {
		t.Fatalf("a refused manifest: %v", err)
	}
	if strings.Contains(e.Message, "not in any registry") || !strings.Contains(e.Message, "manifest has a problem") || !strings.Contains(e.Message, "t.bad") || !strings.Contains(e.Hint, "nebula ext validate") {
		t.Errorf("message %q hint %q", e.Message, e.Hint)
	}
	if len(e.Message) > 400 {
		t.Errorf("the text is bounded: %d", len(e.Message))
	}
	_, err = s.Install(admin(), InstallRequest{ID: "t.nobody"}, true)
	if !errors.As(err, &e) || !strings.Contains(e.Message, "is not in any registry") {
		t.Errorf("an unknown id: %v", err)
	}
}
