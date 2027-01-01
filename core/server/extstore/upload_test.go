package extstore

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"nebula.dev/nebula/core/server/manifest"
	"net/http"
	"net/netip"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/extsrc/exttest"
	"nebula.dev/nebula/core/server/extsrc/s3fake"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/sign"
)

func (h *harness) upload(token, query string, archive []byte, sig string, filename string) result {
	h.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if archive != nil {
		if filename == "" {
			filename = "x.nebulaext"
		}
		hd := textproto.MIMEHeader{}
		hd.Set("Content-Disposition", `form-data; name="package"; filename="`+filename+`"`)
		w, _ := mw.CreatePart(hd)
		w.Write(archive)
	}
	if sig != "" {
		mw.WriteField("signature", sig)
	}
	mw.Close()
	return h.rawUpload(token, query, mw.FormDataContentType(), &body)
}

func (h *harness) rawUpload(token, query, ctype string, body io.Reader) result {
	req, _ := http.NewRequest("POST", h.ts.URL+"/v1/extensions/upload"+query, body)
	req.Header.Set("Content-Type", ctype)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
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

func (h *harness) pkgFor(version string, perms []string) []byte {
	h.t.Helper()
	return exttest.Package(h.t, ext, version, perms)
}

func (h *harness) sigFor(a []byte, version string) string {
	return exttest.Sign(h.key, a, ext, version)
}

func installUpload(h *harness, token, version string) result {
	return h.do("POST", "/v1/store/extensions/"+ext+"/install", token, map[string]any{"version": version, "registry": "upload", "grantPermissions": []string{}})
}

func TestUploadReviewInstallUpdateRollbackE2E(t *testing.T) {
	h := newHarness(t)
	a1 := h.pkgFor("1.0.0", []string{"kv"})
	r := h.upload("adm-a", "?dryRun=true", a1, h.sigFor(a1, "1.0.0"), "")
	if r.Status != 201 || r.Body["stored"] != false || r.Body["signed"] != true || r.Body["id"] != ext || r.Body["source"] != "upload" {
		t.Fatalf("dry run review: %s", r.Raw)
	}
	if perms, _ := r.Body["permissions"].([]any); len(perms) != 1 || perms[0] != "kv" {
		t.Fatalf("review lists permissions: %s", r.Raw)
	}
	h.wantErr(installUpload(h, "adm-a", "1.0.0"), 404, "not_found")
	if len(h.audit("extension.upload")) != 0 {
		t.Fatal("a dry run must not write an audit row")
	}
	r = h.upload("adm-a", "", a1, h.sigFor(a1, "1.0.0"), "")
	if r.Status != 201 || r.Body["stored"] != true {
		t.Fatalf("upload: %s", r.Raw)
	}
	if ev := h.audit("extension.upload"); len(ev) != 1 || ev[0].Outcome != "ok" || ev[0].Target != ext+"@1.0.0" {
		t.Fatalf("audit: %+v", ev)
	}
	if _, ok, _ := h.st.GetExt(adminCtx("A", "x"), ext); ok {
		t.Fatal("upload must not install")
	}
	if r := installUpload(h, "adm-a", "1.0.0"); r.Status != 201 || sub(r.Body, "active")["version"] != "1.0.0" || sub(r.Body, "active")["registry"] != "upload" || sub(r.Body, "active")["signed"] != true {
		t.Fatalf("install: %s", r.Raw)
	}
	a2 := h.pkgFor("1.1.0", []string{"kv", "agent:invoke"})
	rv := h.upload("adm-a", "", a2, h.sigFor(a2, "1.1.0"), "")
	if rv.Body["installedVersion"] != "1.0.0" || rv.Body["downgrade"] != false {
		t.Fatalf("review shows what it replaces: %s", rv.Raw)
	}
	if r := h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{"version": "1.1.0", "registry": "upload"}); r.Status != 200 || sub(r.Body, "pending")["version"] != "1.1.0" {
		t.Fatalf("stage: %s", r.Raw)
	}
	if r := h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.1.0", "grantPermissions": []string{"kv", "agent:invoke"}}); r.Status != 200 || sub(r.Body, "active")["version"] != "1.1.0" {
		t.Fatalf("approve: %s", r.Raw)
	}
	if r := h.do("POST", "/v1/extensions/"+ext+"/rollback", "adm-a", nil); r.Status != 200 || sub(r.Body, "active")["version"] != "1.0.0" {
		t.Fatalf("rollback: %s", r.Raw)
	}
	refs, err := h.svc.pkgs.List(context.Background(), ext)
	if err != nil || len(refs) < 2 {
		t.Fatalf("package store must keep every version: %v %+v", err, refs)
	}
}

func TestUploadedPackagesAreTenantScopedAndAdminOnly(t *testing.T) {
	h := newHarness(t)
	a := h.pkgFor("1.0.0", nil)
	sig := h.sigFor(a, "1.0.0")
	h.wantErr(h.upload("usr-a", "", a, sig, ""), 403, "insufficient_scope")
	if r := h.upload("", "", a, sig, ""); r.Status != 401 {
		t.Fatalf("anonymous upload: %d %s", r.Status, r.Raw)
	}
	if r := h.upload("adm-a", "", a, sig, ""); r.Status != 201 {
		t.Fatal(r.Raw)
	}
	h.wantErr(installUpload(h, "adm-b", "1.0.0"), 404, "not_found")
	if r := h.do("GET", "/v1/store/registries/upload/extensions", "adm-b", nil); r.Status != 200 || len(r.Body["items"].([]any)) != 0 {
		t.Fatalf("B lists A's uploads: %s", r.Raw)
	}
	if r := h.do("GET", "/v1/store/registries/upload/extensions", "adm-a", nil); len(r.Body["items"].([]any)) != 1 {
		t.Fatalf("A lists its upload: %s", r.Raw)
	}
}

type tarEnt struct {
	name, link string
	typ        byte
	body       []byte
}

// craft builds a tar.gz with a valid hash list over the regular files, so only the targeted flaw is under test.
func craft(t *testing.T, ents []tarEnt, withHashes bool) []byte {
	t.Helper()
	hashes := pkg.Hashes{Format: 1, Files: map[string]pkg.FileHash{}}
	for _, e := range ents {
		if e.typ == 0 || e.typ == tar.TypeReg {
			s := sha256.Sum256(e.body)
			hashes.Files[e.name] = pkg.FileHash{SHA256: hex.EncodeToString(s[:]), Size: int64(len(e.body))}
		}
	}
	hb, _ := json.Marshal(hashes)
	if withHashes {
		ents = append([]tarEnt{{name: pkg.HashesName, body: hb}}, ents...)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range ents {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		hd := &tar.Header{Name: e.name, Mode: 0o644, Typeflag: typ, Linkname: e.link}
		if typ == tar.TypeReg {
			hd.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(hd); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			tw.Write(e.body)
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func goodEnts() []tarEnt {
	return []tarEnt{{name: "nebula.json", body: []byte(exttest.Manifest(ext, "1.0.0", nil))}, {name: "web/index.js", body: []byte("export default {}")}}
}

func TestMaliciousUploadsAreRejectedAndNothingIsStored(t *testing.T) {
	h := newHarnessWith(t, func(c *Config) { c.MaxUploadBytes = 200 << 10 })
	zeros := bytes.Repeat([]byte{0}, 20<<20)
	var nb bytes.Buffer
	gz := gzip.NewWriter(&nb)
	gz.Write(craft(t, goodEnts(), true))
	gz.Close()
	with := func(extra ...tarEnt) []byte { return craft(t, append(goodEnts(), extra...), true) }
	cases := map[string][]byte{
		"path traversal":      with(tarEnt{name: "../../etc/evil", body: []byte("x")}),
		"absolute path":       with(tarEnt{name: "/etc/evil", body: []byte("x")}),
		"backslash path":      with(tarEnt{name: `web\..\evil`, body: []byte("x")}),
		"symlink escape":      with(tarEnt{name: "web/link", typ: tar.TypeSymlink, link: "/etc/passwd"}),
		"hardlink":            with(tarEnt{name: "web/hl", typ: tar.TypeLink, link: "nebula.json"}),
		"duplicate entries":   with(tarEnt{name: "WEB/INDEX.JS", body: []byte("y")}),
		"html in web":         with(tarEnt{name: "web/page.html", body: []byte("<script>1</script>")}),
		"svg in web":          with(tarEnt{name: "web/img/logo.SVG", body: []byte("<svg onload=1/>")}),
		"xml in web":          with(tarEnt{name: "web/data.xml", body: []byte("<a/>")}),
		"pdf in web":          with(tarEnt{name: "web/doc.pdf", body: []byte("%PDF")}),
		"unknown type in web": with(tarEnt{name: "web/blob.bin", body: []byte("x")}),
		"no hash list":        craft(t, goodEnts(), false),
		"not json manifest":   craft(t, []tarEnt{{name: "nebula.json", body: []byte("{nope")}, {name: "web/index.js", body: []byte("x")}}, true),
		"manifest missing id": craft(t, []tarEnt{{name: "nebula.json", body: []byte(`{"version":"1.0.0"}`)}, {name: "web/index.js", body: []byte("x")}}, true),
		"high ratio bomb":     with(tarEnt{name: "a.bin", body: zeros}, tarEnt{name: "b.bin", body: zeros}, tarEnt{name: "c.bin", body: zeros}),
		"gzip inside gzip":    nb.Bytes(),
		"truncated gzip":      []byte("\x1f\x8bnot really gzip"),
	}
	for name, a := range cases {
		t.Run(name, func(t *testing.T) {
			if r := h.upload("adm-a", "", a, "", ""); r.Status != 422 {
				t.Fatalf("want 422, got %d %s", r.Status, r.Raw)
			}
		})
	}
	if r := h.upload("adm-a", "", bytes.Repeat([]byte{0x1f, 0x8b}, 150<<10), "", ""); r.Status != 413 || r.Body["code"] != "payload_too_large" {
		t.Fatalf("over the configured size: %d %s", r.Status, r.Raw)
	}
	if r := h.upload("adm-a", "", []byte("plain"), "", ""); r.Status != 415 {
		t.Fatalf("not gzip: %d %s", r.Status, r.Raw)
	}
	if r := h.upload("adm-a", "", craft(t, goodEnts(), true), "", "evil.exe"); r.Status != 415 {
		t.Fatalf("wrong file name: %d %s", r.Status, r.Raw)
	}
	if r := h.rawUpload("adm-a", "", "application/json", strings.NewReader("{}")); r.Status != 415 {
		t.Fatalf("not multipart: %d %s", r.Status, r.Raw)
	}
	if r := h.upload("adm-a", "", nil, "", ""); r.Status != 422 {
		t.Fatalf("no package part: %d %s", r.Status, r.Raw)
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	mw.WriteField("extra", "1")
	mw.Close()
	if r := h.rawUpload("adm-a", "", mw.FormDataContentType(), &body); r.Status != 422 {
		t.Fatalf("unknown part: %d %s", r.Status, r.Raw)
	}
	if refs, _ := h.svc.pkgs.List(context.Background(), ""); len(refs) != 0 {
		t.Fatalf("rejected uploads left packages behind: %+v", refs)
	}
	up, _ := h.svc.Manager().Uploads(adminCtx("A", "alice"))
	if refs, _ := up.Refs(context.Background()); len(refs) != 0 {
		t.Fatalf("rejected uploads are stored: %+v", refs)
	}
}

func TestUploadSignatureAndVersionRules(t *testing.T) {
	h := newHarness(t)
	rogue, _ := exttest.Key(t)
	a := h.pkgFor("1.0.0", nil)
	h.wantErr(h.upload("adm-a", "", a, exttest.Sign(rogue, a, ext, "1.0.0"), ""), 403, "untrusted_publisher")
	h.wantErr(h.upload("adm-a", "", a, h.sigFor(a, "9.9.9"), ""), 403, "bad_signature")
	h.wantErr(h.upload("adm-a", "", a, "garbage", ""), 403, "bad_signature")
	if len(h.audit("extension.upload")) != 3 {
		t.Fatalf("failed uploads are audited: %+v", h.audit("extension.upload"))
	}
	r := h.upload("adm-a", "", a, "", "")
	if r.Status != 201 || r.Body["signed"] != false || len(r.Body["warnings"].([]any)) == 0 {
		t.Fatalf("unsigned upload: %s", r.Raw)
	}
	h.wantErr(installUpload(h, "adm-a", "1.0.0"), 403, "unsigned_extension")
	b := h.pkgFor("1.0.0", []string{"kv"})
	h.wantErr(h.upload("adm-a", "", b, "", ""), 409, "version_exists")
	if r := h.upload("adm-a", "", a, "", ""); r.Status != 201 {
		t.Fatal(r.Raw)
	}
	a2 := h.pkgFor("2.0.0", nil)
	h.upload("adm-a", "", a2, h.sigFor(a2, "2.0.0"), "")
	if r := installUpload(h, "adm-a", "2.0.0"); r.Status != 201 {
		t.Fatal(r.Raw)
	}
	old := h.pkgFor("1.5.0", nil)
	r = h.upload("adm-a", "", old, h.sigFor(old, "1.5.0"), "")
	if r.Body["downgrade"] != true || r.Body["installedVersion"] != "2.0.0" {
		t.Fatalf("downgrade must be flagged in the review: %s", r.Raw)
	}
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{"version": "1.5.0", "registry": "upload"}), 409, "downgrade_refused")
	h.svc.SetAllowUnsigned(adminCtx("A", "alice"), true, false)
	un := h.pkgFor("3.0.0", nil)
	h.upload("adm-a", "", un, "", "")
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{"version": "3.0.0", "registry": "upload", "allowUnsigned": true}), 403, "signature_downgrade")
}

func TestUploadsCanBeTurnedOff(t *testing.T) {
	h := newHarnessWith(t, func(c *Config) { c.UploadsDisabled = true })
	h.wantErr(h.upload("adm-a", "", h.pkgFor("1.0.0", nil), "", ""), 403, "uploads_disabled")
}

// R15-01: the operator ceiling. A tenant admin cannot turn on unsigned packages when the platform forbids them.
func TestOperatorCeilingForUnsignedPackages(t *testing.T) {
	h := newHarnessWith(t, func(c *Config) { c.ForbidUnsigned = true })
	h.wantErr(h.do("PUT", "/v1/store/policy", "adm-a", map[string]any{"allowUnsigned": true}), 403, "unsigned_blocked_by_operator")
	if p := h.do("GET", "/v1/store/policy", "adm-a", nil); p.Body["allowUnsigned"] != false || p.Body["blockedByOperator"] != true {
		t.Fatalf("policy: %s", p.Raw)
	}
	// even a policy row written earlier (before the operator tightened the server) is ignored
	if _, err := h.svc.db.Exec(`INSERT INTO tenant_policy (tenant, allow_unsigned) VALUES ('A', 1)`); err != nil {
		t.Fatal(err)
	}
	a := h.pkgFor("1.0.0", nil)
	r := h.upload("adm-a", "", a, "", "")
	if r.Status != 201 || !strings.Contains(r.Raw, "blocked by operator policy") {
		t.Fatalf("review must say why: %s", r.Raw)
	}
	h.wantErr(h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "registry": "upload", "allowUnsigned": true}), 403, "unsigned_extension")
	if _, ok, _ := h.st.GetExt(adminCtx("A", "x"), ext); ok {
		t.Fatal("installed")
	}
	// signed packages are unaffected
	a2 := h.pkgFor("1.1.0", nil)
	h.upload("adm-a", "", a2, h.sigFor(a2, "1.1.0"), "")
	if r := installUpload(h, "adm-a", "1.1.0"); r.Status != 201 {
		t.Fatalf("signed install: %s", r.Raw)
	}
}

func TestTenantRegistriesCanBeTurnedOff(t *testing.T) {
	h := newHarnessWith(t, func(c *Config) { c.TenantRegistriesDisabled = true })
	h.wantErr(h.do("POST", "/v1/store/registries", "adm-a", map[string]any{"name": "x", "type": "s3", "settings": map[string]any{"bucket": "exts"}}), 403, "tenant_registries_disabled")
}

// R15-02: concurrency and quota.
func TestUploadConcurrencyIsBounded(t *testing.T) {
	h := newHarnessWith(t, func(c *Config) { c.MaxConcurrentUploads = 1 })
	rel1, err := h.svc.AcquireUpload()
	if err != nil {
		t.Fatal(err)
	}
	r := h.upload("adm-a", "", h.pkgFor("1.0.0", nil), "", "")
	if r.Status != 429 || r.Body["code"] != "too_many_uploads" || r.Hdr.Get("Retry-After") == "" {
		t.Fatalf("second concurrent upload: %d %s", r.Status, r.Raw)
	}
	rel1()
	if r := h.upload("adm-a", "", h.pkgFor("1.0.0", nil), "", ""); r.Status != 201 {
		t.Fatalf("after release: %s", r.Raw)
	}
	// racing real requests never exceed the bound (the slot count is the invariant)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); h.upload("adm-a", "?dryRun=true", h.pkgFor("1.0.0", nil), "", "") }()
	}
	wg.Wait()
	if len(h.svc.upSem) != 0 {
		t.Fatal("upload slots leaked")
	}
}

func TestUploadQuotaPrunesUnreferencedThenRefuses(t *testing.T) {
	h := newHarnessWith(t, func(c *Config) { c.UploadQuotaVersions = 3 })
	up := func(v string) result {
		a := h.pkgFor(v, nil)
		return h.upload("adm-a", "", a, h.sigFor(a, v), "")
	}
	for _, v := range []string{"1.0.0", "1.1.0", "1.2.0"} {
		if r := up(v); r.Status != 201 {
			t.Fatal(r.Raw)
		}
	}
	if r := installUpload(h, "adm-a", "1.0.0"); r.Status != 201 { // 1.0.0 is now referenced by an install
		t.Fatal(r.Raw)
	}
	if r := up("1.3.0"); r.Status != 201 { // prunes the oldest unreferenced one (1.1.0), keeps the installed 1.0.0
		t.Fatalf("over quota with prunable versions: %s", r.Raw)
	}
	ms, _ := h.do("GET", "/v1/store/registries/upload/extensions", "adm-a", nil), 0
	if !strings.Contains(ms.Raw, `"1.0.0"`) || strings.Contains(ms.Raw, `"1.1.0"`) || !strings.Contains(ms.Raw, `"1.3.0"`) {
		t.Fatalf("pruning must drop the oldest unreferenced version only: %s", ms.Raw)
	}
	if len(h.audit("extension.upload.prune")) != 1 {
		t.Fatal("pruning is audited")
	}
	// another tenant's quota is its own
	b := h.pkgFor("1.0.0", nil)
	if r := h.upload("adm-b", "", b, "", ""); r.Status == 413 {
		t.Fatalf("tenant B must not be limited by A's uploads: %s", r.Raw)
	}
	// size quota: a package that cannot fit even after pruning is refused with 413
	h2 := newHarnessWith(t, func(c *Config) { c.UploadQuotaBytes = 1 })
	a := h2.pkgFor("1.0.0", nil)
	h2.wantErr(h2.upload("adm-a", "", a, h2.sigFor(a, "1.0.0"), ""), 413, "upload_quota_exceeded")
}

func TestUploadedPackageIsRevokedLikeAnyOther(t *testing.T) {
	h := newHarness(t)
	h.pub.release("1.0.0", nil, &h.key)
	h.pub.revoke("1.0.0", "bad")
	if _, err := h.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	a := h.pkgFor("1.0.0", nil)
	h.wantErr(h.upload("adm-a", "", a, h.sigFor(a, "1.0.0"), ""), 403, "revoked")
}

// ---- registries ----

type fakeVault map[string]map[string]string

func (v fakeVault) Put(ctx context.Context, n string, m map[string]string) error {
	v[n] = m
	return nil
}
func (v fakeVault) Get(ctx context.Context, n string) (map[string]string, error) {
	if m, ok := v[n]; ok {
		return m, nil
	}
	return nil, os.ErrNotExist
}
func (v fakeVault) Delete(ctx context.Context, n string) error { delete(v, n); return nil }

// The operator's index key in tests: network registries (S-005 gap 3) must serve a signed index.
var testIdxSK, testIdxPK, _ = sign.GenerateKey()

func signedPub(t *testing.T, put func(string, []byte)) *exttest.Publisher {
	p := exttest.NewPublisher(t, put)
	p.IndexKey = &testIdxSK
	return p
}

func s3Harness(t *testing.T, vault fakeVault, mod func(*Config)) *harness {
	return newHarnessWith(t, func(c *Config) {
		c.SourceEnv = extsrc.Env{
			HTTP: func() *http.Client { return http.DefaultClient },
			Secret: func(ctx context.Context, sc extsrc.Scope, ref string) (map[string]string, error) {
				return extsrc.ResolveSecret(ctx, func() extsrc.SecretStore { return vault }, sc, ref)
			},
		}
		c.SourceEnv.IndexKeys = sign.NewKeyring(testIdxPK)
		c.Secrets = func() extsrc.SecretStore { return vault }
		if mod != nil {
			mod(c)
		}
	})
}

func fakeS3(t *testing.T) *s3fake.Server {
	srv := s3fake.New()
	srv.Access, srv.Secret = "AKIAFAKEKEY", "fake-secret-0123"
	t.Cleanup(srv.Close)
	return srv
}

func TestTenantS3RegistryAddInstallRemove(t *testing.T) {
	srv, vault := fakeS3(t), fakeVault{}
	h := s3Harness(t, vault, nil)
	signedPub(t, func(rel string, b []byte) { srv.Seed("exts", "reg/"+rel, b) }).Release(ext, "1.0.0", []string{"kv"}, &h.key)
	add := map[string]any{"name": "team-bucket", "type": "s3", "settings": map[string]any{"bucket": "exts", "prefix": "reg/", "endpoint": srv.URL, "credentialsRef": "vault:extsrc/team-bucket"}}
	r := h.do("POST", "/v1/store/registries", "adm-a", add)
	if r.Status != 201 || sub(r.Body, "check")["ok"] != false {
		t.Fatalf("add without credentials: %s", r.Raw)
	}
	h.wantErr(h.do("POST", "/v1/store/registries", "adm-a", add), 409, "registry_name_taken")
	h.do("PUT", "/v1/store/registries/team-bucket/credentials", "adm-a", map[string]any{"accessKeyId": srv.Access, "secretAccessKey": "wrong"})
	if r := h.do("GET", "/v1/store/registries/team-bucket/extensions", "adm-a", nil); r.Status == 200 {
		t.Fatalf("wrong credentials listed extensions: %s", r.Raw)
	}
	if r := h.do("PUT", "/v1/store/registries/team-bucket/credentials", "adm-a", map[string]any{"accessKeyId": srv.Access, "secretAccessKey": srv.Secret}); r.Status != 204 {
		t.Fatal(r.Raw)
	}
	if strings.Contains(h.do("GET", "/v1/store/registries", "adm-a", nil).Raw, srv.Secret) {
		t.Fatal("credentials leaked through the registry listing")
	}
	ls := h.do("GET", "/v1/store/registries/team-bucket/extensions", "adm-a", nil)
	if ls.Status != 200 || len(ls.Body["items"].([]any)) != 1 {
		t.Fatalf("list: %s", ls.Raw)
	}
	if r := h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"registry": "team-bucket", "grantPermissions": []string{"kv"}}); r.Status != 201 || sub(r.Body, "active")["registry"] != "team-bucket" {
		t.Fatalf("install from the bucket: %s", r.Raw)
	}
	if r := h.do("GET", "/v1/store/registries", "adm-b", nil); strings.Contains(r.Raw, "team-bucket") {
		t.Fatalf("B sees A's registry: %s", r.Raw)
	}
	h.wantErr(h.do("DELETE", "/v1/store/registries/team-bucket", "adm-b", nil), 404, "not_found")
	h.wantErr(h.do("GET", "/v1/store/registries/team-bucket/extensions", "adm-b", nil), 404, "not_found")
	h.wantErr(h.do("POST", "/v1/store/registries", "usr-a", add), 403, "insufficient_scope")
	for _, act := range []string{"registry.add", "registry.credentials.set"} {
		if len(h.audit(act)) == 0 {
			t.Fatalf("no audit row for %s", act)
		}
	}
	all, _ := json.Marshal(h.audit(""))
	if strings.Contains(string(all), srv.Secret) {
		t.Fatal("secret in audit rows")
	}
	if r := h.do("DELETE", "/v1/store/registries/team-bucket", "adm-a", nil); r.Status != 204 {
		t.Fatal(r.Raw)
	}
	if _, ok := vault["extsrc/team-bucket"]; ok {
		t.Fatal("credentials must be deleted with the registry")
	}
	if r := h.do("GET", "/v1/extensions/"+ext+"/versions", "adm-a", nil); sub(r.Body, "active")["version"] != "1.0.0" {
		t.Fatalf("%s", r.Raw)
	}
}

func TestRegistryAdminGuards(t *testing.T) {
	srv, vault := fakeS3(t), fakeVault{}
	h := s3Harness(t, vault, nil)
	st := map[string]any{"bucket": "exts", "endpoint": srv.URL}
	bad := []map[string]any{
		{"name": "x1", "type": "s3", "settings": map[string]any{"bucket": "exts", "credentialsRef": "env:HOME"}},
		{"name": "x2", "type": "s3", "settings": map[string]any{"bucket": "exts", "credentialsRef": "file:/etc/passwd"}},
		{"name": "x3", "type": "s3", "settings": map[string]any{"bucket": "exts", "credentialsRef": "vault:datasource/prod"}},
		{"name": "x4", "type": "s3", "settings": map[string]any{"bucket": "exts", "secretAccessKey": "inline"}},
		{"name": "x5", "type": "localdir", "settings": map[string]any{"path": "/etc"}},
		{"name": "x6", "type": "builtin", "settings": map[string]any{}},
		{"name": "x7", "type": "registry", "settings": map[string]any{"url": "/etc"}},
		{"name": "x8", "type": "registry", "settings": map[string]any{"url": "file:///etc"}},
		{"name": "x9", "type": "nope", "settings": st},
		{"name": "Bad Name!", "type": "s3", "settings": st},
		{"name": "upload", "type": "s3", "settings": st},
		{"name": "main", "type": "s3", "settings": st},
	}
	for _, b := range bad {
		if r := h.do("POST", "/v1/store/registries", "adm-a", b); r.Status < 400 || r.Status >= 500 {
			t.Errorf("%v accepted: %d %s", b["name"], r.Status, r.Raw)
		}
	}
	if r := h.do("GET", "/v1/store/registries", "adm-a", nil); len(r.Body["items"].([]any)) != 2 {
		t.Fatalf("rejected registries must not be stored: %s", r.Raw)
	}
	h.wantErr(h.do("DELETE", "/v1/store/registries/main", "adm-a", nil), 409, "registry_platform")
	h.wantErr(h.do("DELETE", "/v1/store/registries/upload", "adm-a", nil), 409, "registry_builtin")
	h.wantErr(h.do("PUT", "/v1/store/registries/main/credentials", "adm-a", map[string]any{"accessKeyId": "a", "secretAccessKey": "b"}), 404, "not_found")
	if r := h.do("GET", "/v1/store/registry-types", "adm-a", nil); !strings.Contains(r.Raw, `"s3"`) || !strings.Contains(r.Raw, "localdir") {
		t.Fatalf("types: %s", r.Raw)
	}
	ok := map[string]any{"name": "dry", "type": "s3", "settings": map[string]any{"bucket": "exts", "endpoint": srv.URL}}
	if r := h.do("POST", "/v1/store/registries?dryRun=true", "adm-a", ok); r.Status != 201 {
		t.Fatal(r.Raw)
	}
	if r := h.do("GET", "/v1/store/registries", "adm-a", nil); strings.Contains(r.Raw, `"dry"`) {
		t.Fatal("dry run stored the registry")
	}
}

func TestS3RegistryIsSubjectToTheOperatorNetworkPolicy(t *testing.T) {
	srv, vault := fakeS3(t), fakeVault{}
	h := s3Harness(t, vault, func(c *Config) {
		c.SourceEnv.HTTP = func() *http.Client { return netguard.NewClient(netguard.Options{}) } // production client
	})
	signedPub(t, func(rel string, b []byte) { srv.Seed("exts", rel, b) }).Release(ext, "1.0.0", nil, &h.key)
	add := map[string]any{"name": "ssrf", "type": "s3", "settings": map[string]any{"bucket": "exts", "endpoint": srv.URL, "credentialsRef": "vault:extsrc/ssrf"}}
	vault["extsrc/ssrf"] = map[string]string{"accessKeyId": srv.Access, "secretAccessKey": srv.Secret}
	r := h.do("POST", "/v1/store/registries", "adm-a", add)
	if r.Status != 201 || sub(r.Body, "check")["ok"] != false || !strings.Contains(r.Raw, "not allowed") {
		t.Fatalf("loopback must be refused by default: %s", r.Raw)
	}
	if srv.Count("GET", "/exts/index.json") != 0 {
		t.Fatal("the request reached the blocked server")
	}
	old := netguard.Platform()
	defer netguard.SetPlatform(old)
	netguard.SetPlatform(netguard.Policy{Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}, BlockPrivate: true})
	h.do("DELETE", "/v1/store/registries/ssrf", "adm-a", nil)
	vault["extsrc/ssrf"] = map[string]string{"accessKeyId": srv.Access, "secretAccessKey": srv.Secret}
	if r := h.do("POST", "/v1/store/registries", "adm-a", add); sub(r.Body, "check")["ok"] != true {
		t.Fatalf("an operator allowlist entry must open it: %s", r.Raw)
	}
}

func TestPlatformS3RegistryRevocationAndReplay(t *testing.T) {
	srv := fakeS3(t)
	t.Setenv("NEBULA_TEST_S3_CREDS", `{"accessKeyId":"`+srv.Access+`","secretAccessKey":"`+srv.Secret+`"}`)
	pub := signedPub(t, func(rel string, b []byte) { srv.Seed("exts", "p/"+rel, b) })
	h := newHarnessWith(t, func(c *Config) {
		c.SourceEnv = extsrc.Env{HTTP: func() *http.Client { return http.DefaultClient }, IndexKeys: sign.NewKeyring(testIdxPK),
			Secret: func(ctx context.Context, sc extsrc.Scope, ref string) (map[string]string, error) {
				return extsrc.ResolveSecret(ctx, nil, sc, ref)
			}}
		c.PlatformSources = []extsrc.Config{{Name: "corp", Type: "s3", Settings: json.RawMessage(`{"bucket":"exts","prefix":"p/","revokeNamespaces":["acme."],"endpoint":"` + srv.URL + `","credentialsRef":"env:NEBULA_TEST_S3_CREDS","refreshSeconds":0}`)}}
	})
	pub.Release(ext, "1.0.0", nil, &h.key)
	if r := h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"registry": "corp"}); r.Status != 201 || sub(r.Body, "active")["signed"] != true {
		t.Fatalf("install from the platform bucket: %s", r.Raw)
	}
	idx, _ := srv.Object("exts", "p/index.json")
	pub.Release(ext, "1.1.0", nil, &h.key)
	if r := h.do("GET", "/v1/store/registries/corp/extensions", "adm-a", nil); r.Status != 200 { // the server sees the newer serial
		t.Fatal(r.Raw)
	}
	srv.Seed("exts", "p/index.json", idx)
	if r := h.do("GET", "/v1/store/registries/corp/extensions", "adm-a", nil); r.Status == 200 {
		t.Fatalf("a replayed older index must be refused: %s", r.Raw)
	}
	pub.Revoke(ext, "1.0.0", "compromised")
	if res, err := h.svc.Refresh(context.Background()); err != nil || len(res.Revoked) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	if r := h.do("GET", "/v1/extensions/"+ext+"/versions", "adm-a", nil); sub(r.Body, "active")["revoked"] != true {
		t.Fatalf("%s", r.Raw)
	}
}

// ---- package storage ----

func TestStoredPackagesAreIntegrityCheckedOnLoad(t *testing.T) {
	var warned []string
	h := newHarnessWith(t, func(c *Config) { c.Log = func(msg string, a ...any) { warned = append(warned, msg) } })
	a := h.pkgFor("1.0.0", nil)
	h.upload("adm-a", "", a, h.sigFor(a, "1.0.0"), "")
	if r := installUpload(h, "adm-a", "1.0.0"); r.Status != 201 {
		t.Fatal(r.Raw)
	}
	vs, _ := h.svc.view(adminCtx("A", "alice"), "A", ext)
	dir := filepath.Join(h.dbDir, "store", ext, "1.0.0-"+vs.Active.Digest[:16])
	os.WriteFile(filepath.Join(dir, "web", "index.js"), []byte("evil()"), 0o644)
	h.open()
	if b, _ := os.ReadFile(filepath.Join(dir, "web", "index.js")); string(b) == "evil()" {
		t.Fatal("tampered extraction was loaded")
	}
	os.RemoveAll(dir)
	h.open()
	if _, err := os.Stat(filepath.Join(dir, "nebula.json")); err != nil {
		t.Fatalf("directory not restored: %v", err)
	}
	shared := filepath.Join(h.dbDir, "store", "_packages", ext, "1.0.0-"+vs.Active.Digest+".nebulaext")
	sb, err := os.ReadFile(shared)
	if err != nil {
		t.Fatal(err)
	}
	sb[len(sb)/2] ^= 0xff
	os.WriteFile(shared, sb, 0o644)
	os.RemoveAll(dir)
	warned = nil
	h.open()
	if len(warned) == 0 {
		t.Fatal("a corrupted stored package must be reported")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("a corrupted package must not be extracted")
	}
}

func TestS3PackageStoreBackend(t *testing.T) {
	srv := fakeS3(t)
	h := newHarnessWith(t, func(c *Config) {
		env := extsrc.Env{HTTP: func() *http.Client { return http.DefaultClient }, Scope: extsrc.ScopePlatform,
			Secret: func(context.Context, extsrc.Scope, string) (map[string]string, error) {
				return map[string]string{"accessKeyId": srv.Access, "secretAccessKey": srv.Secret}, nil
			}}
		st, err := extsrc.NewStore(env, "s3", json.RawMessage(`{"bucket":"pkgs","prefix":"nebula/","endpoint":"`+srv.URL+`","credentialsRef":"env:X"}`))
		if err != nil {
			t.Fatal(err)
		}
		c.Packages = st
	})
	for _, v := range []string{"1.0.0", "1.1.0"} {
		a := h.pkgFor(v, nil)
		h.upload("adm-a", "", a, h.sigFor(a, v), "")
	}
	installUpload(h, "adm-a", "1.0.0")
	h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{"version": "1.1.0", "registry": "upload"})
	h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.1.0"})
	if n := len(srv.Keys("pkgs")); n < 4 {
		t.Fatalf("packages must be in the bucket: %v", srv.Keys("pkgs"))
	}
	os.RemoveAll(filepath.Join(h.dbDir, "store", ext))
	h.open()
	// (the HTTP server still holds the pre-restart service, so call the reopened one directly)
	if v, err := h.svc.Rollback(adminCtx("A", "alice"), ext, false); err != nil || v.Active == nil || v.Active.Version != "1.0.0" {
		t.Fatalf("rollback from the bucket: %v %+v", err, v)
	}
	if _, err := os.Stat(filepath.Join(h.dbDir, "store", ext)); err != nil {
		t.Fatal("run cache not rebuilt from the bucket")
	}
}

var _ = time.Second

// R187-04: install, staging, approval and rollback take the surface claim (OnInstallHold) when they write, a dry run takes none, and each releases it when it ends.
func TestWritingOperationsHoldTheSurfaceClaimAndReleaseIt(t *testing.T) {
	h := newHarness(t)
	held, released := 0, 0
	h.svc.OnInstallHold(func(ctx context.Context, m *manifest.Manifest) (func(), error) {
		held++
		return func() { released++ }, nil
	})
	a1 := h.pkgFor("1.0.0", []string{"kv"})
	a2 := h.pkgFor("1.1.0", []string{"kv", "agent:invoke"})
	for _, x := range []struct {
		b   []byte
		ver string
	}{{a1, "1.0.0"}, {a2, "1.1.0"}} {
		if r := h.upload("adm-a", "", x.b, h.sigFor(x.b, x.ver), ""); r.Status != 201 {
			t.Fatal(r.Raw)
		}
	}
	if r := h.do("POST", "/v1/store/extensions/"+ext+"/install?dryRun=true", "adm-a", map[string]any{"version": "1.0.0", "registry": "upload", "grantPermissions": []string{}}); held != 0 {
		t.Fatalf("a dry run install took a claim: %d %s", held, r.Raw)
	}
	if r := installUpload(h, "adm-a", "1.0.0"); r.Status != 201 || held != 1 {
		t.Fatalf("install: held %d %s", held, r.Raw)
	}
	if r := h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{"version": "1.1.0", "registry": "upload"}); r.Status != 200 || held != 2 {
		t.Fatalf("stage: held %d %s", held, r.Raw)
	}
	if r := h.do("POST", "/v1/extensions/"+ext+"/update/approve?dryRun=true", "adm-a", map[string]any{"version": "1.1.0", "grantPermissions": []string{"kv", "agent:invoke"}}); held != 2 {
		t.Fatalf("a dry run approval took a claim: %d %s", held, r.Raw)
	}
	if r := h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.1.0", "grantPermissions": []string{"kv", "agent:invoke"}}); r.Status != 200 || held != 3 {
		t.Fatalf("approve: held %d %s", held, r.Raw)
	}
	if r := h.do("POST", "/v1/extensions/"+ext+"/rollback", "adm-a", nil); r.Status != 200 || held != 4 {
		t.Fatalf("rollback: held %d %s", held, r.Raw)
	}
	if released != held {
		t.Fatalf("claims held %d, released %d", held, released)
	}
}
