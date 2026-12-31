package extstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

const ext = "acme.hello"

// pubRegistry builds a static registry directory the way a publisher's CI would.
type pubRegistry struct {
	t         *testing.T
	dir       string
	serial    int64
	entries   []registry.Version
	revoked   []registry.Revocation
	rotations []registry.KeyRotation
	mf        func(version string, perms []string) string // a test's own manifest text instead of manifestJSON
}

func newPubRegistry(t *testing.T) *pubRegistry { return &pubRegistry{t: t, dir: t.TempDir()} }

func manifestJSON(id, version string, perms []string) string {
	if perms == nil {
		perms = []string{}
	}
	p, _ := json.Marshal(perms)
	return fmt.Sprintf(`{"id":%q,"name":"Hello","version":%q,"publisher":"acme","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"permissions":%s,"web":{"entry":"web/index.js"}}`, id, version, p)
}

// release publishes version with perms. signer nil means unsigned; sigFor lets a test attach a signature made for
// another release.
func (r *pubRegistry) release(version string, perms []string, signer *sign.SecretKey) []byte {
	r.t.Helper()
	src := r.t.TempDir()
	os.MkdirAll(filepath.Join(src, "web"), 0o755)
	mtext := manifestJSON(ext, version, perms)
	if r.mf != nil {
		mtext = r.mf(version, perms)
	}
	os.WriteFile(filepath.Join(src, "nebula.json"), []byte(mtext), 0o644)
	os.WriteFile(filepath.Join(src, "web", "index.js"), []byte("export default {v:'"+version+"'}"), 0o644)
	archive, err := pkg.Pack(src, pkg.Limits{})
	if err != nil {
		r.t.Fatal(err)
	}
	r.publish(version, perms, archive)
	if signer != nil {
		r.sign(version, archive, signer, pkg.SignedComment(ext, version))
	}
	return archive
}

func (r *pubRegistry) publish(version string, perms []string, archive []byte) {
	vdir := filepath.Join(r.dir, ext, version)
	os.MkdirAll(vdir, 0o755)
	os.WriteFile(filepath.Join(vdir, ext+"-"+version+".nebulaext"), archive, 0o644)
	os.Remove(filepath.Join(vdir, ext+"-"+version+".nebulaext.minisig"))
	r.entries = append(r.entries, registry.Version{Version: version, Permissions: perms, SHA256: hexSum(archive), Size: int64(len(archive))})
	r.writeIndex()
}

func (r *pubRegistry) sign(version string, archive []byte, sk *sign.SecretKey, comment string) {
	os.WriteFile(filepath.Join(r.dir, ext, version, ext+"-"+version+".nebulaext.minisig"), []byte(sk.Sign(archive, comment).String()), 0o644)
}

func (r *pubRegistry) revoke(version, reason string) {
	r.revoked = append(r.revoked, registry.Revocation{ID: ext, Version: version, Reason: reason})
	r.writeIndex()
}

func (r *pubRegistry) revokeEntry(rv registry.Revocation) {
	r.revoked = append(r.revoked, rv)
	r.writeIndex()
}

func (r *pubRegistry) dropRevocations() {
	r.revoked = nil
	r.writeIndex()
}

func (r *pubRegistry) writeIndex() []byte {
	r.serial++
	b, _ := json.Marshal(registry.Index{Schema: 1, Serial: r.serial, Extensions: []registry.Extension{{ID: ext, Name: "Hello", Publisher: "acme", Versions: r.entries, Rotations: r.rotations}}, Revoked: r.revoked})
	os.WriteFile(filepath.Join(r.dir, "index.json"), b, 0o644)
	return b
}

type harness struct {
	t      *testing.T
	pub    *pubRegistry
	svc    *Service
	log    *audit.Log
	ext    *extensions.Service
	st     store.Store
	ts     *httptest.Server
	key    sign.SecretKey
	dbDir  string
	cat    *manifest.Catalog
	cfgMod func(*Config)
}

func adminCtx(tn, user string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: user, Scopes: []string{"admin"}})
}

func newHarness(t *testing.T) *harness { return newHarnessWith(t, nil) }

// newHarnessWith lets a test change the service configuration (package store, sources, upload limits) before it opens.
func newHarnessWith(t *testing.T, mod func(*Config)) *harness { return newHarnessPre(t, nil, mod) }

// newHarnessPre runs prep on the (still empty) database directory before the service opens it: a test builds an older database there.
func newHarnessPre(t *testing.T, prep func(dir string), mod func(*Config)) *harness {
	t.Helper()
	h := &harness{t: t, pub: newPubRegistry(t), dbDir: t.TempDir(), st: store.NewMemory(), cfgMod: mod}
	if prep != nil {
		prep(h.dbDir)
	}
	var err error
	if h.log, err = audit.Open(h.dbDir); err != nil {
		t.Fatal(err)
	}
	// a local catalog entry with the same id (version 1.0.0, the "local registry") for tenants that install locally
	cdir := t.TempDir()
	d := filepath.Join(cdir, "hello")
	os.MkdirAll(filepath.Join(d, "web"), 0o755)
	os.WriteFile(filepath.Join(d, "nebula.json"), []byte(manifestJSON(ext, "1.0.0", []string{"kv"})), 0o644)
	os.WriteFile(filepath.Join(d, "web", "index.js"), []byte("x"), 0o644)
	cat, errs := manifest.Scan(cdir)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	h.cat = cat
	h.open()
	h.ext = extensions.New(h.st, cat, extensions.Config{})
	h.ext.SetGate(h.svc)
	sp, _ := spec.Parse(api.Spec)
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, Modules: []httpapi.Module{Module(h.svc, h.log)}, Auth: []httpapi.Authenticator{httpapi.TokenAuth{
		"adm-a": {TenantID: "A", UserID: "alice", Scopes: []string{"admin"}},
		"adm-b": {TenantID: "B", UserID: "bob", Scopes: []string{"admin"}},
		"usr-a": {TenantID: "A", UserID: "carol", Scopes: []string{"read"}},
	}}}, sp, h.ext, cat)
	if err != nil {
		t.Fatal(err)
	}
	h.ts = httptest.NewServer(srv)
	t.Cleanup(func() { h.ts.Close(); h.svc.Close(); h.log.Close() })
	sk, pk, _ := sign.GenerateKey()
	h.key = sk
	if _, err := h.svc.AddTrustedKey(adminCtx("A", "alice"), pk.File(), "acme", false); err != nil {
		t.Fatal(err)
	}
	return h
}

// open (re)opens the service on the same database directory, as a restart would.
func (h *harness) open() {
	if h.svc != nil {
		h.svc.Close()
	}
	cfg := Config{DBDir: h.dbDir, Dir: filepath.Join(h.dbDir, "store"), Catalog: h.cat, RegistryRevokeNamespaces: []string{"acme."}}
	if h.cfgMod != nil {
		h.cfgMod(&cfg)
	}
	svc, err := OpenWithState(cfg, h.st, h.log, func(st registry.State) ([]*registry.Client, error) {
		c, err := registry.New("main", h.pub.dir, registry.Options{State: st})
		return []*registry.Client{c}, err
	})
	if err != nil {
		h.t.Fatal(err)
	}
	h.svc = svc
	if h.ext != nil {
		h.ext.SetGate(svc)
	}
}

type result struct {
	Status int
	Hdr    http.Header
	Body   map[string]any
	Raw    string
}

func (h *harness) do(method, path, token string, body any) result {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, h.ts.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	r := result{Status: resp.StatusCode, Hdr: resp.Header, Raw: string(raw)}
	_ = json.Unmarshal(raw, &r.Body)
	return r
}

func (h *harness) wantErr(r result, status int, code string) {
	h.t.Helper()
	if r.Status != status || r.Body["code"] != code {
		h.t.Fatalf("want %d %s, got %d %s", status, code, r.Status, r.Raw)
	}
}

func (h *harness) audit(action string) []audit.Event {
	p, err := h.log.Query(adminCtx("A", "alice"), audit.Filter{Action: action, Limit: 200})
	if err != nil {
		h.t.Fatal(err)
	}
	return p.Items
}

func sub(m map[string]any, k string) map[string]any { v, _ := m[k].(map[string]any); return v }

// ---- tests ----

func TestInstallRequiresTrustedSignatureAndPolicy(t *testing.T) {
	h := newHarness(t)
	path := "/v1/store/extensions/" + ext + "/install"

	// unsigned release: refused by default, and allowUnsigned in the request alone is not enough
	h.pub.release("1.0.0", []string{"kv"}, nil)
	h.wantErr(h.do("POST", path, "adm-a", map[string]any{"version": "1.0.0"}), 403, "unsigned_extension")
	h.wantErr(h.do("POST", path, "adm-a", map[string]any{"version": "1.0.0", "allowUnsigned": true}), 403, "unsigned_extension")
	// admin turns the tenant policy on; now the per-request opt-in works
	if r := h.do("PUT", "/v1/store/policy", "adm-a", map[string]any{"allowUnsigned": true}); r.Status != 200 {
		t.Fatal(r.Raw)
	}
	h.wantErr(h.do("POST", path, "adm-a", map[string]any{"version": "1.0.0"}), 403, "unsigned_extension")
	// tenant B did not enable it
	h.wantErr(h.do("POST", path, "adm-b", map[string]any{"version": "1.0.0", "allowUnsigned": true}), 403, "unsigned_extension")
	r := h.do("POST", path, "adm-a", map[string]any{"version": "1.0.0", "allowUnsigned": true})
	if r.Status != 201 || sub(r.Body, "active")["signed"] != false {
		t.Fatalf("unsigned install: %s", r.Raw)
	}
}

func TestSignatureFailuresAreNeverOverriddenByAllowUnsigned(t *testing.T) {
	h := newHarness(t)
	h.svc.SetAllowUnsigned(adminCtx("A", "alice"), true, false)
	path := "/v1/store/extensions/" + ext + "/install"
	rogue, _, _ := sign.GenerateKey()

	// 1. signed by a key the tenant does not trust
	a := h.pub.release("1.0.0", nil, &rogue)
	h.wantErr(h.do("POST", path, "adm-a", map[string]any{"version": "1.0.0", "allowUnsigned": true}), 403, "untrusted_publisher")
	// 2. trusted key, but the package bytes changed after signing (registry hash updated by an attacker)
	h.pub.release("1.0.1", nil, &h.key)
	evil := append(bytes.Clone(a[:len(a)-1]), a[len(a)-1]^0xff)
	h.pub.publish("1.0.2", nil, evil)
	h.pub.sign("1.0.2", a, &h.key, pkg.SignedComment(ext, "1.0.2")) // signature over the original bytes
	h.wantErr(h.do("POST", path, "adm-a", map[string]any{"version": "1.0.2", "allowUnsigned": true}), 403, "bad_signature")
	// 3. valid signature for 1.0.1 attached to another version (re-labelling)
	b := h.pub.release("2.0.0", nil, nil)
	h.pub.sign("2.0.0", b, &h.key, pkg.SignedComment(ext, "1.0.1"))
	h.wantErr(h.do("POST", path, "adm-a", map[string]any{"version": "2.0.0", "allowUnsigned": true}), 403, "bad_signature")
	// 4. corrupted signature text
	h.pub.release("3.0.0", nil, &h.key)
	sigPath := filepath.Join(h.pub.dir, ext, "3.0.0", ext+"-3.0.0.nebulaext.minisig")
	raw, _ := os.ReadFile(sigPath)
	os.WriteFile(sigPath, bytes.Replace(raw, []byte("\ntrusted comment: "), []byte("\ntrusted comment: x"), 1), 0o644)
	h.wantErr(h.do("POST", path, "adm-a", map[string]any{"version": "3.0.0", "allowUnsigned": true}), 403, "bad_signature")
	// nothing was installed by any of the attempts, and each refusal is in the audit log
	if _, ok, _ := h.st.GetExt(adminCtx("A", "x"), ext); ok {
		t.Fatal("a rejected install left state behind")
	}
	if ev := h.audit("extension.install"); len(ev) != 4 || ev[0].Outcome != "denied" {
		t.Fatalf("audit: %+v", ev)
	}
	// finally a good one works
	h.pub.release("4.0.0", []string{"kv"}, &h.key)
	if r := h.do("POST", path, "adm-a", map[string]any{"version": "4.0.0", "grantPermissions": []string{"kv"}}); r.Status != 201 {
		t.Fatal(r.Raw)
	}
}

func TestUpdateStaysPendingUntilPermissionsApproved(t *testing.T) {
	h := newHarness(t)
	h.pub.release("1.0.0", []string{"kv"}, &h.key)
	if r := h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}}); r.Status != 201 {
		t.Fatal(r.Raw)
	}
	h.pub.release("1.1.0", []string{"kv", "agent:invoke"}, &h.key)
	r := h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{})
	pend := sub(r.Body, "pending")
	if r.Status != 200 || pend["version"] != "1.1.0" || fmt.Sprint(pend["newPermissions"]) != "[agent:invoke]" || sub(r.Body, "active")["version"] != "1.0.0" {
		t.Fatalf("stage: %s", r.Raw)
	}
	// the tenant still runs 1.0.0 with only the old grants
	te, _, _ := h.st.GetExt(adminCtx("A", "x"), ext)
	if te.Version != "1.0.0" || len(te.Granted) != 1 {
		t.Fatalf("pending update leaked into installed state: %+v", te)
	}
	// approving without the new permission, or the wrong version, fails
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.1.0"}), 422, "validation_failed")
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.0.5", "grantPermissions": []string{"agent:invoke"}}), 409, "version_mismatch")
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.1.0", "grantPermissions": []string{"http:evil.example"}}), 422, "validation_failed")
	// non-admin and other tenants cannot approve
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update/approve", "usr-a", map[string]any{"version": "1.1.0", "grantPermissions": []string{"agent:invoke"}}), 403, "insufficient_scope")
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-b", map[string]any{"version": "1.1.0", "grantPermissions": []string{"agent:invoke"}}), 404, "not_found")
	// dry run changes nothing
	if r := h.do("POST", "/v1/extensions/"+ext+"/update/approve?dryRun=true", "adm-a", map[string]any{"version": "1.1.0", "grantPermissions": []string{"agent:invoke"}}); r.Status != 200 || sub(r.Body, "active")["version"] != "1.1.0" {
		t.Fatalf("dry run: %s", r.Raw)
	}
	if te, _, _ := h.st.GetExt(adminCtx("A", "x"), ext); te.Version != "1.0.0" {
		t.Fatal("dry run applied the update")
	}
	// real approval
	r = h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.1.0", "grantPermissions": []string{"agent:invoke"}})
	if r.Status != 200 || sub(r.Body, "active")["version"] != "1.1.0" || sub(r.Body, "previous")["version"] != "1.0.0" || r.Body["rollbackAvailable"] != true {
		t.Fatalf("approve: %s", r.Raw)
	}
	te, _, _ = h.st.GetExt(adminCtx("A", "x"), ext)
	if te.Version != "1.1.0" || len(te.Granted) != 2 {
		t.Fatalf("installed state: %+v", te)
	}
	// rollback goes back to 1.0.0 and keeps grants; a second rollback has nothing to go to
	r = h.do("POST", "/v1/extensions/"+ext+"/rollback", "adm-a", nil)
	if r.Status != 200 || sub(r.Body, "active")["version"] != "1.0.0" || r.Body["previous"] != nil {
		t.Fatalf("rollback: %s", r.Raw)
	}
	if te, _, _ := h.st.GetExt(adminCtx("A", "x"), ext); te.Version != "1.0.0" || len(te.Granted) != 2 {
		t.Fatalf("after rollback: %+v", te)
	}
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/rollback", "adm-a", nil), 409, "no_previous_version")

	// every step is in the audit log with actor, tenant and the request id of a real request
	for _, a := range []string{"extension.install", "extension.update.stage", "extension.update.approve", "extension.rollback"} {
		ev := h.audit(a)
		if len(ev) == 0 {
			t.Fatalf("no audit event for %s", a)
		}
		var okEv *audit.Event
		for i := range ev {
			if ev[i].Outcome == "ok" {
				okEv = &ev[i]
			}
		}
		if okEv == nil || okEv.Actor != "alice" || okEv.Tenant != "A" || len(okEv.RequestID) < 8 {
			t.Fatalf("%s: %+v", a, ev)
		}
	}
	if err := h.log.Verify(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestDowngradeAndSignatureDowngradeRefused(t *testing.T) {
	h := newHarness(t)
	h.pub.release("2.0.0", nil, &h.key)
	h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "2.0.0"})
	h.pub.release("1.5.0", nil, &h.key)
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{"version": "1.5.0"}), 409, "downgrade_refused")
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{"version": "2.0.0"}), 409, "already_current")
	// an unsigned newer release cannot replace a signed install, even with the tenant policy on
	h.svc.SetAllowUnsigned(adminCtx("A", "alice"), true, false)
	h.pub.release("3.0.0", nil, nil)
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{"version": "3.0.0", "allowUnsigned": true}), 403, "signature_downgrade")
	if v := h.do("GET", "/v1/extensions/"+ext+"/versions", "adm-a", nil); v.Body["pending"] != nil {
		t.Fatalf("refused update left a pending row: %s", v.Raw)
	}
}

func TestPackageSwapAndHostilePackagesRejected(t *testing.T) {
	h := newHarness(t)
	h.svc.SetAllowUnsigned(adminCtx("A", "alice"), true, false)
	path := "/v1/store/extensions/" + ext + "/install"
	// index says 1.0.0 but the archive inside is 9.9.9
	a := h.pub.release("9.9.9", nil, nil)
	h.pub.publish("1.0.0", nil, a)
	if r := h.do("POST", path, "adm-a", map[string]any{"version": "1.0.0", "allowUnsigned": true}); r.Status != 422 || !strings.Contains(r.Raw, "registry listed") {
		t.Fatalf("swap: %s", r.Raw)
	}
	// garbage and traversal archives
	h.pub.publish("1.1.0", nil, []byte("this is not an archive at all"))
	h.wantErr(h.do("POST", path, "adm-a", map[string]any{"version": "1.1.0", "allowUnsigned": true}), 422, "validation_failed")
	if _, ok, _ := h.st.GetExt(adminCtx("A", "x"), ext); ok {
		t.Fatal("hostile package installed")
	}
	if _, err := os.Stat(filepath.Join(h.dbDir, "store", ext, "1.1.0")); err == nil {
		t.Fatal("hostile package extracted")
	}
}

func TestRevocationDisablesVersionFleetWideAndBlocksReinstall(t *testing.T) {
	h := newHarness(t)
	h.pub.release("1.0.0", []string{"kv"}, &h.key)
	h.pub.release("1.1.0", []string{"kv"}, &h.key)
	h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}})
	h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{})
	h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.1.0"})
	// the extension is installed in tenant A and enabled by policy there
	ctxA := adminCtx("A", "alice")
	if _, err := h.ext.Patch(ctxA, ext, extensions.PolicyPatch{Policy: ptr("required")}, false); err != nil {
		t.Fatal(err)
	}
	// plain local install in tenant B of the same id and version (catalog has 1.0.0)
	ctxB := adminCtx("B", "bob")
	h.st.PutExt(ctxB, store.TenantExt{ID: ext, Version: "1.0.0", Policy: "required", Granted: []string{"kv"}})
	bootOn := func(c context.Context) int { b, _ := h.ext.Boot(c); return len(b.Extensions) }
	if bootOn(adminCtx("B", "bob")) != 1 {
		t.Fatal("setup: B should have it enabled")
	}
	// publisher revokes 1.0.0
	h.pub.revoke("1.0.0", "CVE-2026-0001")
	r := h.do("POST", "/v1/store/revocations/refresh", "adm-a", nil)
	if r.Status != 200 || len(r.Body["revoked"].([]any)) != 1 || len(r.Body["affected"].([]any)) != 2 {
		t.Fatalf("refresh: %s", r.Raw)
	}
	if bootOn(adminCtx("B", "bob")) != 0 {
		t.Fatal("revoked version still loads in tenant B (installed outside the registry flow)")
	}
	if v, _ := h.ext.Get(ctxB, ext); v.State != "revoked" {
		t.Fatalf("state = %s", v.State)
	}
	if bootOn(ctxA) != 1 {
		t.Fatal("A runs 1.1.0 which is not revoked")
	}
	// A's rollback target is revoked: refused
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/rollback", "adm-a", nil), 403, "revoked")
	v := h.do("GET", "/v1/extensions/"+ext+"/versions", "adm-a", nil)
	if sub(v.Body, "previous")["revoked"] != true || v.Body["rollbackAvailable"] != false {
		t.Fatalf("versions: %s", v.Raw)
	}
	// every affected tenant gets an audit event: A through its registry install, B through a plain local install
	if ev := h.audit("extension.revoked"); len(ev) != 1 || ev[0].Target != ext+"@1.0.0" || ev[0].Actor != "system" {
		t.Fatalf("tenant A audit: %+v", ev)
	}
	pb, err := h.log.Query(adminCtx("B", "bob"), audit.Filter{Action: "extension.revoked", Limit: 10})
	if err != nil || len(pb.Items) != 1 || pb.Items[0].Target != ext+"@1.0.0" {
		t.Fatalf("tenant B audit (non-registry install): %+v %v", pb.Items, err)
	}
	if l := h.do("GET", "/v1/store/revocations", "adm-a", nil); len(l.Body["items"].([]any)) != 1 {
		t.Fatalf("list: %s", l.Raw)
	}
	// the revocation survives a restart (gate loads from the database)
	h.open()
	if _, rev := h.svc.Revoked(ext, "1.0.0"); !rev {
		t.Fatal("revocation lost on restart")
	}
	// a fresh install of a revoked version is refused
	h.st.DeleteExt(ctxA, ext)
	h.wantErr(h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0"}), 409, "registry_error")
}

func ptr[T any](v T) *T { return &v }

func TestReplayedOlderIndexCannotUnrevoke(t *testing.T) {
	h := newHarness(t)
	h.pub.release("1.0.0", nil, &h.key)
	old, _ := os.ReadFile(filepath.Join(h.pub.dir, "index.json"))
	h.pub.revoke("1.0.0", "bad")
	if _, err := h.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, rev := h.svc.Revoked(ext, "1.0.0"); !rev {
		t.Fatal("not revoked")
	}
	// attacker serves the pre-revocation index; even after a restart the persisted serial rejects it
	os.WriteFile(filepath.Join(h.pub.dir, "index.json"), old, 0o644)
	h.open()
	res, err := h.svc.Refresh(context.Background())
	if err != nil || len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "older") {
		t.Fatalf("replay not reported: %+v %v", res, err)
	}
	if _, rev := h.svc.Revoked(ext, "1.0.0"); !rev {
		t.Fatal("replayed index un-revoked the version")
	}
	if p, _ := h.log.Query(adminCtx(audit.SystemTenant, "x"), audit.Filter{Action: "store.revocations.refresh"}); len(p.Items) == 0 {
		t.Fatal("failed refresh not audited")
	}
}

func TestAuditAPIAdminOnlyTenantScopedAndMCP(t *testing.T) {
	h := newHarness(t)
	h.pub.release("1.0.0", nil, &h.key)
	h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{})
	h.do("PUT", "/v1/store/policy", "adm-b", map[string]any{"allowUnsigned": true})

	h.wantErr(h.do("GET", "/v1/audit", "usr-a", nil), 403, "insufficient_scope")
	h.wantErr(h.do("GET", "/v1/audit", "nope", nil), 401, "unauthenticated")
	r := h.do("GET", "/v1/audit?action=extension.install&limit=5", "adm-a", nil)
	items, _ := r.Body["items"].([]any)
	if r.Status != 200 || len(items) != 1 || items[0].(map[string]any)["target"] != ext+"@" {
		t.Fatalf("query: %s", r.Raw)
	}
	for _, it := range h.do("GET", "/v1/audit", "adm-a", nil).Body["items"].([]any) {
		if it.(map[string]any)["tenant"] != "A" {
			t.Fatalf("tenant A saw %v", it)
		}
	}
	rb := h.do("GET", "/v1/audit", "adm-b", nil)
	if len(rb.Body["items"].([]any)) != 1 || rb.Body["items"].([]any)[0].(map[string]any)["action"] != "store.policy.set" {
		t.Fatalf("tenant B: %s", rb.Raw)
	}
	h.wantErr(h.do("GET", "/v1/audit?since=yesterday", "adm-a", nil), 422, "validation_failed")
	// exposed to agents as a read-only MCP tool
	llms := h.do("GET", "/llms.txt", "adm-a", nil)
	if !strings.Contains(llms.Raw, "listAuditEvents") || strings.Contains(llms.Raw, "listAuditEvents (planned") {
		t.Fatalf("llms.txt: %s", llms.Raw)
	}
	mcp := h.do("POST", "/mcp", "adm-a", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if !strings.Contains(mcp.Raw, "listAuditEvents") {
		t.Fatalf("mcp tools: %s", mcp.Raw)
	}
}

func TestTrustedKeysPerTenantAndRemoval(t *testing.T) {
	h := newHarness(t)
	h.pub.release("1.0.0", nil, &h.key)
	path := "/v1/store/extensions/" + ext + "/install"
	// tenant B never trusted the key
	h.wantErr(h.do("POST", path, "adm-b", map[string]any{}), 403, "untrusted_publisher")
	pol := h.do("GET", "/v1/store/policy", "adm-a", nil)
	keys := pol.Body["trustedKeys"].([]any)
	if len(keys) != 1 {
		t.Fatalf("policy: %s", pol.Raw)
	}
	id := keys[0].(map[string]any)["keyId"].(string)
	if r := h.do("DELETE", "/v1/store/trust/"+id+"?dryRun=true", "adm-a", nil); r.Status != 204 {
		t.Fatal(r.Raw)
	}
	if r := h.do("DELETE", "/v1/store/trust/"+id, "adm-a", nil); r.Status != 204 {
		t.Fatal(r.Raw)
	}
	h.wantErr(h.do("POST", path, "adm-a", map[string]any{}), 403, "untrusted_publisher")
	h.wantErr(h.do("DELETE", "/v1/store/trust/"+id, "adm-a", nil), 404, "not_found")
	h.wantErr(h.do("POST", "/v1/store/trust", "adm-a", map[string]any{"publicKey": "not a key"}), 422, "validation_failed")
	if len(h.audit("store.trust.remove")) != 1 {
		t.Fatal("trust removal not audited")
	}
}

func TestInstalledStateIsTenantScoped(t *testing.T) {
	h := newHarness(t)
	h.pub.release("1.0.0", nil, &h.key)
	h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{})
	// another tenant sees no versions of it (P9-16: an empty answer, not a 404)
	if v := h.do("GET", "/v1/extensions/"+ext+"/versions", "adm-b", nil); v.Status != 200 || v.Body["active"] != nil || v.Body["pending"] != nil || v.Body["previous"] != nil {
		t.Fatalf("adm-b must see no versions: %d %v", v.Status, v.Raw)
	}
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/rollback", "adm-b", nil), 409, "no_previous_version")
}

func hexSum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// ---- hot-loaded catalog (M1b.6) ----

func bootImports(t *testing.T, h *harness, tn, user string) map[string]string {
	t.Helper()
	b, err := h.ext.Boot(adminCtx(tn, user))
	if err != nil {
		t.Fatal(err)
	}
	return b.ImportMap.Imports
}

func (h *harness) asset(rev string) int { return h.assetAs("adm-a", rev) }

func (h *harness) assetAs(token, rev string) int {
	h.t.Helper()
	req, _ := http.NewRequest("GET", h.ts.URL+"/ext/"+ext+"/"+rev+"/web/index.js", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestRegistryInstallsAreHotLoadedPerTenant(t *testing.T) {
	h := newHarness(t)
	h.pub.release("1.0.0", []string{"kv"}, &h.key)
	h.pub.release("1.1.0", []string{"kv"}, &h.key)
	// tenant B trusts the same key and installs 1.0.0 too
	ctxA, ctxB := adminCtx("A", "alice"), adminCtx("B", "bob")
	// B needs the publisher key: reuse the secret key's public half through the harness trust call
	h.svc.AddTrustedKey(ctxB, h.key.Public().File(), "acme", false)

	h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}})
	h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-b", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}})
	for _, c := range []context.Context{ctxA, ctxB} {
		if _, err := h.ext.Patch(c, ext, extensions.PolicyPatch{Policy: ptr("required")}, false); err != nil {
			t.Fatal(err)
		}
	}
	imp := func(c string) string { return bootImports(t, h, c, "u")["@ext/"+ext] }
	a0, b0 := imp("A"), imp("B")
	if !strings.Contains(a0, "/ext/"+ext+"/1.0.0-") || a0 != b0 {
		t.Fatalf("install is visible in boot without restart and is content addressed: %q %q", a0, b0)
	}
	rev0 := strings.Split(a0, "/")[3]
	if h.asset(rev0) != 200 {
		t.Fatal("installed asset not served without restart")
	}
	// A stages and approves 1.1.0; B must not change
	h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{})
	if imp("A") != a0 || h.asset("1.1.0") == 200 {
		t.Fatal("a pending update changed what runs")
	}
	h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.1.0"})
	a1 := imp("A")
	if !strings.Contains(a1, "/1.1.0-") || imp("B") != b0 {
		t.Fatalf("after approve A=%s B=%s (B must stay on 1.0.0)", a1, imp("B"))
	}
	if h.asset(strings.Split(a1, "/")[3]) != 200 {
		t.Fatal("approved version asset not served")
	}
	// S-001: content is per tenant and per login: B cannot fetch A's 1.1.0 by its address, nobody anonymous can fetch anything
	if h.assetAs("adm-b", strings.Split(a1, "/")[3]) != 404 || h.assetAs("", rev0) != 404 || h.assetAs("adm-b", rev0) != 200 {
		t.Fatal("extension assets are not tenant scoped and authenticated")
	}
	// the view reflects the tenant's own version
	if v, _ := h.ext.Get(ctxB, ext); v.Version != "1.0.0" {
		t.Fatalf("B view: %s", v.Version)
	}
	// rollback is immediate
	h.do("POST", "/v1/extensions/"+ext+"/rollback", "adm-a", nil)
	if imp("A") != a0 {
		t.Fatalf("rollback not applied: %s", imp("A"))
	}
	// a revoked version's public assets stop being served immediately
	rev1 := strings.Split(a1, "/")[3]
	h.pub.revoke("1.1.0", "bad")
	h.do("POST", "/v1/store/revocations/refresh", "adm-a", nil)
	if h.asset(rev1) != 404 {
		t.Fatal("revoked asset still served")
	}
	// restart: catalog is rebuilt from the database
	h.cat = manifest.NewCatalog()
	h.open()
	h.ext = extensions.New(h.st, h.cat, extensions.Config{})
	h.ext.SetGate(h.svc)
	if imp("A") == "" || imp("B") == "" {
		t.Fatal("catalog not restored after restart")
	}
	// revocation stops serving the assets and removes it from boot at once
	h.pub.revoke("1.0.0", "bad")
	if _, err := h.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if imp("B") != "" {
		t.Fatal("revoked version still in B's boot")
	}
}
