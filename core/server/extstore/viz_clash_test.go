package extstore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/extsrc/exttest"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/sign"
	"nebula.dev/nebula/core/server/viz"
)

type noSettings struct{}

func (noSettings) Disabled(context.Context, string) []string   { return nil }
func (noSettings) Set(context.Context, string, []string) error { return nil }

// vizPkg builds a package that contributes the given visualization types (and requests viz:render, as it must).
func vizPkg(t *testing.T, id, version string, types ...string) []byte {
	t.Helper()
	var vs []string
	for _, ty := range types {
		vs = append(vs, fmt.Sprintf(`{"id":%q,"version":"1.0.0","title":"T","accepts":[{"shape":"table"}]}`, ty))
	}
	d := t.TempDir()
	if err := os.MkdirAll(filepath.Join(d, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := fmt.Sprintf(`{"id":%q,"name":"Viz","version":%q,"publisher":"acme","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"permissions":["viz:render"],"web":{"entry":"web/index.js"},"contributes":{"visualizations":[%s]}}`, id, version, strings.Join(vs, ","))
	if err := os.WriteFile(filepath.Join(d, "nebula.json"), []byte(m), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "web", "index.js"), []byte("export default {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := pkg.Pack(d, pkg.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (h *harness) uploadViz(id, version string, dry bool, types ...string) result {
	a := vizPkg(h.t, id, version, types...)
	q := ""
	if dry {
		q = "?dryRun=true"
	}
	return h.upload("adm-a", q, a, exttest.Sign(h.key, a, id, version), "")
}

func (h *harness) installViz(id, version string) result {
	return h.do("POST", "/v1/store/extensions/"+id+"/install", "adm-a", map[string]any{"version": version, "registry": "upload", "grantPermissions": []string{"viz:render"}})
}

// R41-03: the same id clash hook runs on upload review, install, update (stage and approve) and rollback of the store.
func TestVizIdClashIsCheckedOnEveryStorePath(t *testing.T) {
	h := newHarness(t)
	h.svc.OnInstallCheck(viz.New(viz.Options{Source: h.ext, Settings: noSettings{}}).CheckInstall)

	// the legitimate pack owns acme.viz.pie
	if r := h.uploadViz("acme.good", "1.0.0", false, "acme.viz.pie"); r.Status != 201 {
		t.Fatalf("upload good: %s", r.Raw)
	}
	if r := h.installViz("acme.good", "1.0.0"); r.Status != 201 {
		t.Fatalf("install good: %s", r.Raw)
	}

	// 1. a clashing upload is refused at review (dry run too), nothing is stored
	h.wantErr(h.uploadViz("evil.pack", "1.0.0", true, "acme.viz.pie"), 409, "viz_id_clash")
	h.wantErr(h.uploadViz("evil.pack", "1.0.0", false, "acme.viz.pie"), 409, "viz_id_clash")
	h.wantErr(h.installViz("evil.pack", "1.0.0"), 404, "not_found")

	// 2. an update of another pack that takes the id is refused when staged
	if r := h.uploadViz("acme.other", "1.0.0", false, "acme.viz.x"); r.Status != 201 {
		t.Fatalf("upload other: %s", r.Raw)
	}
	if r := h.installViz("acme.other", "1.0.0"); r.Status != 201 {
		t.Fatalf("install other: %s", r.Raw)
	}
	// the clashing 1.1.0 cannot even be uploaded while acme.good is installed
	h.wantErr(h.uploadViz("acme.other", "1.1.0", false, "acme.viz.pie"), 409, "viz_id_clash")
	// a clean update works
	if r := h.uploadViz("acme.other", "1.2.0", false, "acme.viz.y"); r.Status != 201 {
		t.Fatalf("upload 1.2.0: %s", r.Raw)
	}
	if r := h.do("POST", "/v1/extensions/acme.other/update", "adm-a", map[string]any{"version": "1.2.0", "registry": "upload"}); r.Status != 200 {
		t.Fatalf("stage: %s", r.Raw)
	}
	// 3. between staging and approval another pack takes the new id: approve is refused
	if r := h.uploadViz("acme.third", "1.0.0", false, "acme.viz.y"); r.Status != 201 {
		t.Fatalf("upload third: %s", r.Raw)
	}
	if r := h.installViz("acme.third", "1.0.0"); r.Status != 201 {
		t.Fatalf("install third (the pending update does not own the id yet): %s", r.Raw)
	}
	h.wantErr(h.do("POST", "/v1/extensions/acme.other/update/approve", "adm-a", map[string]any{"version": "1.2.0", "grantPermissions": []string{"viz:render"}}), 409, "viz_id_clash")
}

func TestVizIdClashBlocksRollback(t *testing.T) {
	h := newHarness(t)
	h.svc.OnInstallCheck(viz.New(viz.Options{Source: h.ext, Settings: noSettings{}}).CheckInstall)
	for _, v := range []struct{ ver, ty string }{{"1.0.0", "acme.viz.old"}, {"1.1.0", "acme.viz.new"}} {
		if r := h.uploadViz("acme.pack", v.ver, false, v.ty); r.Status != 201 {
			t.Fatalf("upload %s: %s", v.ver, r.Raw)
		}
	}
	if r := h.installViz("acme.pack", "1.0.0"); r.Status != 201 {
		t.Fatalf("install: %s", r.Raw)
	}
	if r := h.do("POST", "/v1/extensions/acme.pack/update", "adm-a", map[string]any{"version": "1.1.0", "registry": "upload"}); r.Status != 200 {
		t.Fatalf("stage: %s", r.Raw)
	}
	if r := h.do("POST", "/v1/extensions/acme.pack/update/approve", "adm-a", map[string]any{"version": "1.1.0", "grantPermissions": []string{"viz:render"}}); r.Status != 200 {
		t.Fatalf("approve: %s", r.Raw)
	}
	// acme.viz.old is free now; another pack takes it
	if r := h.uploadViz("acme.squat", "1.0.0", false, "acme.viz.old"); r.Status != 201 {
		t.Fatalf("upload squat: %s", r.Raw)
	}
	if r := h.installViz("acme.squat", "1.0.0"); r.Status != 201 {
		t.Fatalf("install squat: %s", r.Raw)
	}
	h.wantErr(h.do("POST", "/v1/extensions/acme.pack/rollback", "adm-a", nil), 409, "viz_id_clash")
}

// R44-01: what counts as first-party for store content. A tenant's own upload does not, unless the first-party key signed it;
// content from an operator configured source does (the operator vouches for what it curates).
func TestFirstPartyProvenanceOfStoreContent(t *testing.T) {
	fpSK, fpPK, _ := sign.GenerateKey()
	h := newHarnessWith(t, func(c *Config) { c.FirstPartyKeys = sign.NewKeyring(fpPK) })
	ctx := adminCtx("A", "alice")
	if _, err := h.svc.AddTrustedKey(ctx, fpPK.File(), "first-party", false); err != nil {
		t.Fatal(err)
	}
	a := h.pkgFor("1.0.0", []string{"kv"})
	if r := h.upload("adm-a", "", a, h.sigFor(a, "1.0.0"), ""); r.Status != 201 {
		t.Fatal(r.Raw)
	}
	if r := installUpload(h, "adm-a", "1.0.0"); r.Status != 201 {
		t.Fatal(r.Raw)
	}
	if h.svc.FirstParty(ctx, ext, "1.0.0") {
		t.Fatal("a tenant upload signed by a tenant-trusted key is not first-party")
	}
	b := h.pkgFor("1.1.0", []string{"kv"})
	if r := h.upload("adm-a", "", b, exttest.Sign(fpSK, b, ext, "1.1.0"), ""); r.Status != 201 {
		t.Fatal(r.Raw)
	}
	h.do("DELETE", "/v1/extensions/"+ext, "adm-a", nil)
	if r := installUpload(h, "adm-a", "1.1.0"); r.Status != 201 {
		t.Fatal(r.Raw)
	}
	if !h.svc.FirstParty(ctx, ext, "1.1.0") {
		t.Fatal("a version signed by the first-party key is first-party")
	}
	if h.svc.FirstParty(adminCtx("B", "bob"), ext, "1.1.0") {
		t.Fatal("another tenant has not installed it")
	}
}
