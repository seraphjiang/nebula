package extstore

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/extsrc/exttest"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

// R145-01: a center a tenant subscribed to revokes what that tenant installed from it, for that tenant only, inside the namespaces granted.

type stubCenter struct {
	t      *testing.T
	dir    string
	srv    *httptest.Server
	pub    *exttest.Publisher
	idx    sign.SecretKey
	idxPub sign.PublicKey
	serial int64
	signer string
}

func newStubCenter(t *testing.T, h *harness) *stubCenter {
	dir := t.TempDir()
	c := &stubCenter{t: t, dir: dir, serial: 100, signer: h.signerID()}
	c.idx, c.idxPub = exttest.Key(t)
	c.pub = exttest.NewPublisher(t, exttest.DirPut(t, dir))
	c.srv = httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(c.srv.Close)
	return c
}

// seal writes the signed index: attestation on every version, the namespaces map, the given revocations, a fresh serial.
func (c *stubCenter) seal(revoked ...registry.Revocation) {
	b, err := os.ReadFile(filepath.Join(c.dir, "index.json"))
	if err != nil {
		c.t.Fatal(err)
	}
	var idx registry.Index
	if err := json.Unmarshal(b, &idx); err != nil {
		c.t.Fatal(err)
	}
	c.serial++
	idx.Serial = c.serial
	idx.Namespaces = map[string][]string{"acme.": {c.signer}, "evil.": {c.signer}}
	idx.Revoked = revoked
	for i := range idx.Extensions {
		e := &idx.Extensions[i]
		for j := range e.Versions {
			v := &e.Versions[j]
			sig := c.idx.Sign(registry.AttestationMessage(e.ID, v.Version, v.SHA256, "ap1"), registry.AttestationComment)
			v.Attestations = []registry.Attestation{{Type: registry.AttestationType, KeyID: c.idxPub.ID.String(), Approval: "ap1", Sig: sig.String()}}
		}
	}
	out, _ := json.Marshal(idx)
	os.WriteFile(filepath.Join(c.dir, "index.json"), out, 0o644)
	os.WriteFile(filepath.Join(c.dir, "index.json.minisig"), []byte(c.idx.Sign(out, "index").String()), 0o644)
}

type noticeLog struct {
	mu   sync.Mutex
	rows []map[string]any
}

func (n *noticeLog) add(_ context.Context, tn, key, tpl string, vars map[string]any) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rows = append(n.rows, map[string]any{"tenant": tn, "key": key, "template": tpl, "vars": vars})
}

// tenantCenterHarness is a harness whose service lets a tenant subscribe to a stub center on a loopback listener. The two seams are
// Env.AllowInsecureTenantCenter (http) and a netguard client that allows loopback: both exist only in this test configuration.
func tenantCenterHarness(t *testing.T) (*harness, *stubCenter, *noticeLog) {
	nl := &noticeLog{}
	h := newHarnessWith(t, func(c *Config) {
		c.Notice = nl.add
		c.SourceEnv.AllowInsecureTenantCenter = true
		c.SourceEnv.HTTP = func() *http.Client { return netguard.NewClient(netguard.Options{AllowLoopback: true}) }
	})
	return h, newStubCenter(t, h), nl
}

func (h *harness) subscribe(tn, name string, c *stubCenter, grants ...string) {
	h.t.Helper()
	set, _ := json.Marshal(map[string]any{"url": c.srv.URL, "indexKey": c.idxPub.File(), "namespaces": grants, "refreshSeconds": 0})
	if _, err := h.svc.AddRegistry(adminCtx(tn, "u-"+tn), AddRegistryRequest{Name: name, Type: "center", Settings: set}, false); err != nil {
		h.t.Fatalf("subscribe %s: %v", tn, err)
	}
}

func (h *harness) state(token, id string) string {
	h.t.Helper()
	r := h.do("GET", "/v1/extensions/"+id, token, nil)
	s, _ := r.Body["state"].(string)
	return s
}

func TestTenantSubscriptionRevokesWhatThatTenantInstalled(t *testing.T) {
	h, c, nl := tenantCenterHarness(t)
	bg := context.Background()
	c.pub.Release(ext, "1.0.0", []string{"kv"}, &h.key)
	c.pub.Release(ext, "1.1.0", []string{"kv"}, &h.key)
	c.pub.Release("evil.other", "1.0.0", []string{"kv"}, &h.key)
	c.seal()
	h.subscribe("A", "ctr", c, "acme.")
	if r := h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "registry": "ctr", "grantPermissions": []string{"kv"}}); r.Status != 201 {
		t.Fatalf("install from the center: %s", r.Raw)
	}
	// tenant B runs the very same signed package, installed from its own upload, and subscribed to nothing
	if _, err := h.svc.AddTrustedKey(adminCtx("B", "bob"), h.key.Public().File(), "acme", false); err != nil {
		t.Fatal(err)
	}
	a := exttest.Package(t, ext, "1.0.0", []string{"kv"})
	if r := h.upload("adm-b", "", a, exttest.Sign(h.key, a, ext, "1.0.0"), ""); r.Status != 201 {
		t.Fatalf("B upload: %s", r.Raw)
	}
	if r := h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-b", map[string]any{"version": "1.0.0", "registry": "upload", "grantPermissions": []string{"kv"}}); r.Status != 201 {
		t.Fatalf("B install: %s", r.Raw)
	}
	if h.state("adm-a", ext) == "revoked" {
		t.Fatal("revoked before any revocation")
	}

	// the center revokes the publisher key's versions (what a key revoke publishes: one entry per signed version), and an id of a namespace
	// the tenant did not grant, and a first-party id
	c.seal(
		registry.Revocation{ID: ext, Version: "1.0.0", Reason: "publisher key reported stolen"},
		registry.Revocation{ID: ext, Version: "1.1.0", Reason: "publisher key reported stolen"},
		registry.Revocation{ID: "evil.other", Version: "1.0.0", Reason: "out of grant"},
		registry.Revocation{ID: "nebula.dashboards", Version: "*", Reason: "first party"},
	)
	res, err := h.svc.Refresh(bg)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range res.Errors {
		if !strings.HasPrefix(e, "registry main:") { // the harness's platform registry has nothing published
			t.Fatalf("refresh error: %v", e)
		}
	}
	if got := h.state("adm-a", ext); got != "revoked" {
		t.Fatalf("A's installed copy after the refresh: %q", got)
	}
	if got := h.state("adm-b", ext); got == "revoked" {
		t.Fatal("tenant B has no subscription: its copy must keep running")
	}
	if len(res.Rejected) != 2 {
		t.Errorf("entries outside the grants are ignored and reported: %v", res.Rejected)
	}
	if rows := h.audit("store.revocation.rejected"); len(rows) != 2 || rows[0].Outcome == "ok" {
		t.Errorf("rejected entries are audited for the tenant: %+v", rows)
	}
	// a second refresh logs nothing new
	if _, err := h.svc.Refresh(bg); err != nil {
		t.Fatal(err)
	}
	if rows := h.audit("store.revocation.rejected"); len(rows) != 2 {
		t.Errorf("logged once: %d", len(rows))
	}
	// the audit row names what and why, for A only
	rev := h.audit("extension.revoked")
	if len(rev) != 1 || rev[0].Target != ext+"@1.0.0" || !strings.Contains(string(mustJSON(rev[0].Detail)), "publisher key reported stolen") {
		t.Fatalf("audit of the block: %+v", rev)
	}
	// the notice: one, to A, plain words, no reason in it
	nl.mu.Lock()
	if len(nl.rows) != 1 || nl.rows[0]["tenant"] != "A" || nl.rows[0]["template"] != "store.version_blocked" || strings.Contains(string(mustJSON(nl.rows[0])), "stolen") {
		t.Errorf("notices: %+v", nl.rows)
	}
	nl.mu.Unlock()
	// the admin reads the reason; B's list has nothing of it
	if r := h.do("GET", "/v1/store/revocations", "adm-a", nil); !strings.Contains(r.Raw, "publisher key reported stolen") {
		t.Errorf("A's revocations list: %s", r.Raw)
	}
	if r := h.do("GET", "/v1/store/revocations", "adm-b", nil); strings.Contains(r.Raw, ext) {
		t.Errorf("B's revocations list leaks A's: %s", r.Raw)
	}
	// the version cannot be installed again, nor can the other revoked one
	if r := h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{"version": "1.1.0", "registry": "ctr"}); r.Status < 400 || !strings.Contains(r.Raw, "revoked") { // the center source itself refuses it too
		t.Fatalf("a revoked version was staged: %s", r.Raw)
	}

	// restart: still blocked
	h.open()
	if got := h.state("adm-a", ext); got != "revoked" {
		t.Fatalf("after a restart: %q", got)
	}
	// sticky: the center stops listing it, the block stays
	c.seal()
	if _, err := h.svc.Refresh(bg); err != nil {
		t.Fatal(err)
	}
	if got := h.state("adm-a", ext); got != "revoked" {
		t.Fatalf("a revocation the source stops listing stays: %q", got)
	}
	// a withdrawal from the same source lifts it
	c.seal(registry.Revocation{ID: ext, Version: "1.0.0", Withdrawn: true})
	if _, err := h.svc.Refresh(bg); err != nil {
		t.Fatal(err)
	}
	if got := h.state("adm-a", ext); got == "revoked" {
		t.Fatalf("withdrawn, still revoked: %q", got)
	}
	// and a revocation again blocks again, with a new notice
	c.seal(registry.Revocation{ID: ext, Version: "1.0.0", Reason: "again"})
	if _, err := h.svc.Refresh(bg); err != nil {
		t.Fatal(err)
	}
	if got := h.state("adm-a", ext); got != "revoked" {
		t.Fatalf("revoked again: %q", got)
	}
}

// Tenant B's subscription to the same center with a different grant does not take A's id, and B's admin triggering a refresh never reads A's sources.
func TestRevocationsAreScopedToTheSubscribingTenant(t *testing.T) {
	h, c, _ := tenantCenterHarness(t)
	c.pub.Release(ext, "1.0.0", []string{"kv"}, &h.key)
	c.seal()
	h.subscribe("A", "ctr", c, "acme.")
	h.subscribe("B", "ctr", c, "evil.") // B granted a namespace that does not contain the id
	if r := h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "registry": "ctr", "grantPermissions": []string{"kv"}}); r.Status != 201 {
		t.Fatalf("install: %s", r.Raw)
	}
	c.seal(registry.Revocation{ID: ext, Version: "1.0.0", Reason: "bad"})
	// B's admin asks for a refresh: only B's own sources are read, so A's copy is untouched; B's subscription grants nothing for the id
	if _, err := h.svc.RefreshAs(adminCtx("B", "bob")); err != nil {
		t.Fatal(err)
	}
	if h.state("adm-a", ext) == "revoked" {
		t.Fatal("B's refresh revoked A's copy")
	}
	if _, err := h.svc.RefreshAs(adminCtx("A", "alice")); err != nil {
		t.Fatal(err)
	}
	if h.state("adm-a", ext) != "revoked" {
		t.Fatal("A's own refresh did not block its copy")
	}
	// B never gets a row for A's id
	var n int
	h.svc.db.QueryRow(`SELECT COUNT(*) FROM tenant_revocations WHERE tenant = 'B'`).Scan(&n)
	if n != 0 {
		t.Fatalf("B has %d revocation rows", n)
	}
	// the platform tables are untouched
	if rv, _ := h.svc.isRevoked(ext, "1.0.0"); rv {
		t.Fatal("a tenant source revoked fleet wide")
	}
}

// The seam for a local stub center is not reachable from production configuration.
func TestNoProductionCodeAllowsInsecureTenantCenter(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	for _, dir := range []string{"cmd", "core"} {
		filepath.Walk(filepath.Join(root, dir), func(p string, fi os.FileInfo, err error) error {
			if err != nil || fi.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			b, _ := os.ReadFile(p)
			if strings.Contains(string(b), "AllowInsecureTenantCenter") && !strings.HasSuffix(p, "extsrc/types.go") && !strings.HasSuffix(p, "extsrc/source_center.go") {
				t.Errorf("%s uses AllowInsecureTenantCenter", p)
			}
			return nil
		})
	}
	// and an https-only tenant still cannot subscribe over http without the seam
	var _ = extsrc.Env{}
	h := newHarness(t)
	set, _ := json.Marshal(map[string]any{"url": "http://example.com/", "indexKey": "x", "namespaces": []string{"acme."}})
	if _, err := h.svc.AddRegistry(adminCtx("A", "alice"), AddRegistryRequest{Name: "c", Type: "center", Settings: set}, true); err == nil {
		t.Fatal("http center accepted without the test seam")
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }
