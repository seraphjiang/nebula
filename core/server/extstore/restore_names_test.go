package extstore

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/pkg"
)

// R172-01: content that was installed is loaded with the lenient reader, so a name the rules refuse today still comes back after a restart.
func TestRestoreUsesTheLenientReaderForInstalledContent(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	raw := strings.Replace(manifestJSON(ext, "1.0.0", []string{"kv"}), `"name":"Hello"`, `"name":"Certified Tools"`, 1)
	if err := os.WriteFile(filepath.Join(dir, "nebula.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := manifest.Load(dir); err == nil {
		t.Fatal("the install reader must refuse this name")
	}
	rev := "1.0.0-abc"
	d := filepath.Join(filepath.Dir(dir), rev)
	if err := os.Rename(dir, d); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.publish("A", ext, d); err != nil {
		t.Fatalf("publish of installed content: %v", err)
	}
	if _, ok := h.cat.Content(ext, rev); !ok {
		t.Error("the version is not in the catalog")
	}
	if len(h.cat.Dropped()) != 0 {
		t.Errorf("dropped %v", h.cat.Dropped())
	}
}

func framedManifest(title string) func(string, []string) string {
	return func(version string, perms []string) string {
		return `{"id":"` + ext + `","name":"Hello","version":"` + version + `","publisher":"acme","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"permissions":["kv"],"web":{"entry":"web/index.js","isolation":"iframe"},"contributes":{"nav":[{"id":"p","title":"` + title + `","route":"/pages/` + ext + `"}]}}`
	}
}

// R172-01, R172-03: a stored version that no longer loads at restart is recorded for the workspace that ran it, and only that one.
func TestRestartRecordsAVersionThatNoLongerLoadsForItsWorkspaceOnly(t *testing.T) {
	h := newHarness(t)
	h.pub.mf = framedManifest("Quuxblat Board")
	h.pub.release("1.0.0", []string{"kv"}, &h.key)
	if r := h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}}); r.Status != 201 {
		t.Fatal(r.Raw)
	}
	if _, ok := h.cat.ForTenant("A", ext, "1.0.0"); !ok {
		t.Fatal("not loaded after install")
	}
	manifest.ReserveTitles("Quuxblat Board") // a first-party extension took the title after the install
	h.cat = manifest.NewCatalog()
	h.open()
	if _, ok := h.cat.ForTenant("A", ext, "1.0.0"); ok {
		t.Error("a version whose title is now first-party's is loaded")
	}
	d := h.cat.Dropped()
	if len(d) != 1 || d[0].ID != ext || len(d[0].Tenants) != 1 || d[0].Tenants[0] != "A" || d[0].Local || !strings.HasPrefix(d[0].Version, "1.0.0-") {
		t.Errorf("Dropped %+v: want one record, for workspace A only, with the real id", d)
	}
}

// versionTitles gives each version of a framed test package its own navigation title.
func versionTitles(titles map[string]string) func(string, []string) string {
	return func(version string, perms []string) string { return framedManifest(titles[version])(version, perms) }
}

// R172-01: approval and rollback fail closed when the manifest no longer passes (here a title that a first-party extension has taken since the version was
// staged), instead of skipping the type id and dependency checks. The extracted files are repaired from the stored package first, so tampering with the
// run cache cannot be what makes it pass or fail.
func TestApprovalFailsClosedWhenTheStoredManifestNoLongerPasses(t *testing.T) {
	h := newHarness(t)
	h.pub.mf = versionTitles(map[string]string{"1.0.0": "Fluxwick Alpha", "1.1.0": "Fluxwick Beta"})
	h.pub.release("1.0.0", []string{"kv"}, &h.key)
	h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}})
	h.pub.release("1.1.0", []string{"kv"}, &h.key)
	if r := h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{}); r.Status != 200 {
		t.Fatal(r.Raw)
	}
	manifest.ReserveTitles("Fluxwick Beta")
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.1.0"}), 409, "version_unavailable")
	if te, _, _ := h.st.GetExt(adminCtx("A", "x"), ext); te.Version != "1.0.0" {
		t.Fatalf("approval went ahead: %s", te.Version)
	}
}

func TestRollbackFailsClosedWhenThePreviousManifestNoLongerPasses(t *testing.T) {
	h := newHarness(t)
	h.pub.mf = versionTitles(map[string]string{"1.0.0": "Gadgetron Alpha", "1.1.0": "Gadgetron Beta"})
	h.pub.release("1.0.0", []string{"kv"}, &h.key)
	h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}})
	h.pub.release("1.1.0", []string{"kv"}, &h.key)
	h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{})
	if r := h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.1.0"}); r.Status != 200 {
		t.Fatal(r.Raw)
	}
	manifest.ReserveTitles("Gadgetron Alpha")
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/rollback", "adm-a", nil), 409, "version_unavailable")
	if te, _, _ := h.st.GetExt(adminCtx("A", "x"), ext); te.Version != "1.1.0" {
		t.Fatalf("rollback went ahead: %s", te.Version)
	}
}

// legacyArchive builds a package by hand whose manifest name the install rules refuse today (pkg.Pack uses the install reader).
func legacyArchive(t *testing.T, name string) []byte { return legacyArchiveV(t, name, "1.0.0") }

func legacyArchiveV(t *testing.T, name, version string) []byte {
	t.Helper()
	files := map[string]string{
		"nebula.json":  strings.Replace(manifestJSON(ext, version, []string{"kv"}), `"name":"Hello"`, `"name":"`+name+`"`, 1),
		"web/index.js": "export default {}",
	}
	hl := map[string]map[string]any{}
	for n, b := range files {
		sum := sha256.Sum256([]byte(b))
		hl[n] = map[string]any{"sha256": hex.EncodeToString(sum[:]), "size": len(b)}
	}
	hb, _ := json.Marshal(map[string]any{"format": pkg.FormatV1, "files": hl})
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	put := func(n, b string) {
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Typeflag: tar.TypeReg, Size: int64(len(b))}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(b))
	}
	put(pkg.HashesName, string(hb))
	for _, n := range []string{"nebula.json", "web/index.js"} {
		put(n, files[n])
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// R172-01: the stored package of an installed version is read leniently at restore, so a name the rules refuse today does not keep the tenant without it.
func TestActivateRestoresAStoredPackageWithAnOlderName(t *testing.T) {
	h := newHarness(t)
	arc := legacyArchive(t, "Certified Tools")
	if _, err := pkg.Read(arc, pkg.Limits{}); err == nil {
		t.Fatal("the install reader must refuse this name")
	}
	ref, err := h.svc.pkgs.Put(context.Background(), ext, "1.0.0", arc, "")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(h.dbDir, "store", ext, "1.0.0-"+ref.Digest[:12])
	if err := h.svc.activate(context.Background(), "A", ext, "1.0.0", ref.Digest, dir); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if _, ok := h.cat.Content(ext, filepath.Base(dir)); !ok {
		t.Error("the version is not in the catalog")
	}
	if len(h.cat.Dropped()) != 0 {
		t.Errorf("dropped %+v", h.cat.Dropped())
	}
}

// R172-01: a version that cannot be put into the catalog is recorded for its workspace, with the id the store knows.
func TestPublishFailureIsRecordedForTheWorkspace(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nebula.json"), []byte(`{"id":`), 0o644)
	if err := h.svc.publish("A", ext, dir); err == nil {
		t.Fatal("an unreadable manifest must not publish")
	}
	other := t.TempDir()
	os.WriteFile(filepath.Join(other, "nebula.json"), []byte(manifestJSON("acme.other", "1.0.0", nil)), 0o644)
	if err := h.svc.publish("A", ext, other); err == nil {
		t.Fatal("another id must not publish")
	}
	d := h.cat.Dropped()
	if len(d) != 2 {
		t.Fatalf("dropped %+v", d)
	}
	for _, x := range d {
		if x.ID != ext || len(x.Tenants) != 1 || x.Tenants[0] != "A" || x.Local || x.Reason == "" || x.Category == "" {
			t.Errorf("%+v", x)
		}
	}
}

// R173-04: approving a staged version is a new install decision. A package staged under an older rule whose name the rules now refuse is not activated
// (it reads strictly), while restoring or rolling back to a version that was already active still reads it leniently.
func TestApprovalReadsTheStagedVersionStrictly(t *testing.T) {
	h := newHarness(t)
	h.pub.release("1.0.0", []string{"kv"}, &h.key)
	h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}})
	h.pub.release("1.1.0", []string{"kv"}, &h.key)
	if r := h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{}); r.Status != 200 {
		t.Fatal(r.Raw)
	}
	// the staged bytes are swapped for a package that an older word list let in (the install reader cannot build one today)
	arc := legacyArchiveV(t, "Certified Tools", "1.1.0")
	ref, err := h.svc.pkgs.Put(context.Background(), ext, "1.1.0", arc, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.db.Exec(`UPDATE versions SET digest = ?, dir = ? WHERE tenant = 'A' AND ext_id = ? AND status = 'pending'`, ref.Digest, filepath.Join(h.dbDir, "store", ext, "1.1.0-"+ref.Digest[:12]), ext); err != nil {
		t.Fatal(err)
	}
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.1.0"}), 409, "version_unavailable")
	if te, _, _ := h.st.GetExt(adminCtx("A", "x"), ext); te.Version != "1.0.0" {
		t.Fatalf("a refused name became active: %s", te.Version)
	}
}

// R172-01, R173-04: going back to a version that was already active reads it leniently, so a name refused today does not trap the tenant on the newer one.
func TestRollbackReadsThePreviousVersionLeniently(t *testing.T) {
	h := newHarness(t)
	h.pub.release("1.0.0", []string{"kv"}, &h.key)
	h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}})
	h.pub.release("1.1.0", []string{"kv"}, &h.key)
	h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{})
	if r := h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.1.0"}); r.Status != 200 {
		t.Fatal(r.Raw)
	}
	arc := legacyArchiveV(t, "Certified Tools", "1.0.0")
	ref, err := h.svc.pkgs.Put(context.Background(), ext, "1.0.0", arc, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.db.Exec(`UPDATE versions SET digest = ?, dir = ? WHERE tenant = 'A' AND ext_id = ? AND status = 'previous'`, ref.Digest, filepath.Join(h.dbDir, "store", ext, "1.0.0-"+ref.Digest[:12]), ext); err != nil {
		t.Fatal(err)
	}
	if r := h.do("POST", "/v1/extensions/"+ext+"/rollback", "adm-a", nil); r.Status != 200 {
		t.Fatalf("rollback to what was installed: %s", r.Raw)
	}
}

// R177-02b: a stored version whose id is over the install limit still loads at restart, for its workspace, with a warning (not a drop) so the
// administrators are told.
func TestRestoreLoadsALongIDAndWarnsItsWorkspaceOnly(t *testing.T) {
	h := newHarness(t)
	long := "acme." + strings.Repeat("a", 100)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nebula.json"), []byte(manifestJSON(long, "1.0.0", []string{"kv"})), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := manifest.Load(dir); err == nil {
		t.Fatal("a new install must refuse a long id")
	}
	rev := "1.0.0-abc"
	d := filepath.Join(filepath.Dir(dir), rev)
	if err := os.Rename(dir, d); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.publish("A", long, d); err != nil {
		t.Fatalf("publish of installed content: %v", err)
	}
	if _, ok := h.cat.Content(long, rev); !ok {
		t.Error("the long id was not loaded")
	}
	dr := h.cat.Dropped()
	if len(dr) != 1 || !dr[0].Loaded || dr[0].ID != long || dr[0].Category != "id-length" || len(dr[0].Tenants) != 1 || dr[0].Tenants[0] != "A" || dr[0].Local {
		t.Errorf("Dropped %+v: want one warning for workspace A", dr)
	}
	// an ordinary id raises nothing
	h2 := newHarness(t)
	dir2 := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir2, "nebula.json"), []byte(manifestJSON(ext, "1.0.0", []string{"kv"})), 0o644)
	d2 := filepath.Join(filepath.Dir(dir2), "1.0.0-def")
	_ = os.Rename(dir2, d2)
	if err := h2.svc.publish("A", ext, d2); err != nil || len(h2.cat.Dropped()) != 0 {
		t.Errorf("an ordinary id: %v %+v", err, h2.cat.Dropped())
	}
}
