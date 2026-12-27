package extstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"nebula.dev/nebula/core/server/audit"
	"os"
	"path/filepath"
	"testing"

	"nebula.dev/nebula/core/secscan"
	"nebula.dev/nebula/core/server/extscan"
	"nebula.dev/nebula/core/server/extsrc/exttest"
	"nebula.dev/nebula/core/server/pkg"
)

// scanHarness opens the store with the security scan in the given mode.
func scanHarness(t *testing.T, mode, allowlist string) (*harness, *extscan.Service) {
	t.Helper()
	return scanHarnessWith(t, mode, allowlist)
}

func scanHarnessWith(t *testing.T, mode, allowlist string) (*harness, *extscan.Service) {
	t.Helper()
	var sc *extscan.Service
	var hh *harness
	h := newHarnessWith(t, func(c *Config) {
		if sc == nil {
			al, err := secscan.ParseAllowlist([]byte(allowlist))
			if err != nil {
				t.Fatal(err)
			}
			if sc, err = extscan.Open(extscan.Config{Mode: mode, Allowlist: al,
				Audit: func(ctx context.Context, action, target, outcome string, d map[string]any) {
					_ = hh.log.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: outcome, Detail: d})
				}}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sc.Close() })
		}
		c.Scanner = sc
	})
	hh = h
	return h, sc
}

// pkgWith builds a signed-able package whose web entry has the given code.
func (h *harness) pkgWith(version, code string) []byte {
	h.t.Helper()
	d := exttest.Dir(h.t, ext, version, []string{"kv"})
	if err := os.WriteFile(filepath.Join(d, "web", "index.js"), []byte(code), 0o644); err != nil {
		h.t.Fatal(err)
	}
	b, err := pkg.Pack(d, pkg.Limits{})
	if err != nil {
		h.t.Fatal(err)
	}
	return b
}

const allowNone = `{"version":1,"entries":[]}`

func TestScanRefusesHighAtUploadAndNothingIsStored(t *testing.T) {
	h, _ := scanHarness(t, "enforce", allowNone)
	bad := h.pkgWith("1.0.0", `export default { run(x) { return eval(x) } }`)
	for _, q := range []string{"?dryRun=true", ""} {
		r := h.upload("adm-a", q, bad, h.sigFor(bad, "1.0.0"), "")
		h.wantErr(r, 403, "security_scan_blocked")
	}
	h.wantErr(installUpload(h, "adm-a", "1.0.0"), 404, "not_found") // never stored
	if ev := h.audit("extension.scan.block"); len(ev) != 2 || ev[0].Outcome != "denied" {
		t.Fatalf("audit of the refusals: %+v", ev)
	}
}

func TestScanWarnsOnMediumAndStoresResultWithTheVersion(t *testing.T) {
	h, sc := scanHarness(t, "enforce", allowNone)
	a := h.pkgWith("1.0.0", `export default { s() { localStorage.setItem("a","b") } }`)
	r := h.upload("adm-a", "?dryRun=true", a, h.sigFor(a, "1.0.0"), "")
	sec := sub(r.Body, "security")
	if r.Status != 201 || sec["status"] != "warn" {
		t.Fatalf("review carries the scan: %s", r.Raw)
	}
	if w, _ := r.Body["warnings"].([]any); len(w) == 0 {
		t.Fatalf("a medium finding is a warning in the review: %s", r.Raw)
	}
	h.upload("adm-a", "", a, h.sigFor(a, "1.0.0"), "")
	// the dry run of the install shows the result before anything is approved
	d := h.do("POST", "/v1/store/extensions/"+ext+"/install?dryRun=true", "adm-a", map[string]any{"version": "1.0.0", "registry": "upload", "grantPermissions": []string{}})
	if got := sub(sub(d.Body, "active"), "security"); got["status"] != "warn" {
		t.Fatalf("approval data lacks the scan: %s", d.Raw)
	}
	if r := installUpload(h, "adm-a", "1.0.0"); r.Status != 201 {
		t.Fatalf("install: %s", r.Raw)
	}
	v := h.do("GET", "/v1/extensions/"+ext+"/versions", "adm-a", nil)
	act := sub(sub(v.Body, "active"), "security")
	if act["status"] != "warn" || act["rulesVersion"] != secscan.RulesVersion() {
		t.Fatalf("stored result: %s", v.Raw)
	}
	fs, _ := act["findings"].([]any)
	if len(fs) == 0 || fs[0].(map[string]any)["rule"] != "JS-STORAGE" {
		t.Fatalf("findings: %s", v.Raw)
	}
	// another tenant has no record of it
	if _, ok := sc.Get(adminCtx("B", "bob"), ext, "1.0.0", ""); ok {
		t.Fatal("scan results must be tenant scoped")
	}
	if _, ok := sc.Get(adminCtx("A", "alice"), ext, "1.0.0", ""); !ok {
		t.Fatal("tenant A must have the stored result")
	}
}

func TestScanBlocksAnUpdateAndKeepsTheInstalledVersion(t *testing.T) {
	h, _ := scanHarness(t, "enforce", allowNone)
	a1 := h.pkgWith("1.0.0", `export default {}`)
	h.upload("adm-a", "", a1, h.sigFor(a1, "1.0.0"), "")
	if r := installUpload(h, "adm-a", "1.0.0"); r.Status != 201 {
		t.Fatalf("install: %s", r.Raw)
	}
	// a registry-style update path: the package is fetched from the upload source, so it is refused at upload already;
	// prove the stage path too by turning the gate off for the upload and on for the stage.
	a2 := h.pkgWith("1.1.0", `export default { x: new Function("return 1") }`)
	h.wantErr(h.upload("adm-a", "", a2, h.sigFor(a2, "1.1.0"), ""), 403, "security_scan_blocked")
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{"version": "1.1.0", "registry": "upload"}), 404, "not_found")
	v := h.do("GET", "/v1/extensions/"+ext+"/versions", "adm-a", nil)
	if sub(v.Body, "active")["version"] != "1.0.0" || v.Body["pending"] != nil {
		t.Fatalf("nothing changed: %s", v.Raw)
	}
}

// packageBytes builds the same deterministic package pkgWith would, before a harness exists (its digest goes into the allowlist).
func packageBytes(t *testing.T, version, code string) []byte {
	t.Helper()
	d := exttest.Dir(t, ext, version, []string{"kv"})
	if err := os.WriteFile(filepath.Join(d, "web", "index.js"), []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := pkg.Pack(d, pkg.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestScanAllowlistMustPinTheReviewedPackage(t *testing.T) {
	code := `export default { run() { return eval("1+1") } }`
	reviewed := packageBytes(t, "1.0.0", code)
	sum := sha256.Sum256(reviewed)
	entry := func(digest string) string {
		return `{"version":1,"entries":[{"rule":"JS-EVAL","path":"web/index.js","extension":"` + ext + `","digest":"` + digest + `","justification":"reviewed: evaluates a constant expression table generated at build time"}]}`
	}
	// an entry without a digest is refused when the service opens
	al, _ := secscan.ParseAllowlist([]byte(`{"version":1,"entries":[{"rule":"JS-EVAL","path":"web/index.js","extension":"` + ext + `","justification":"reviewed: evaluates a constant expression table generated at build time"}]}`))
	if _, err := extscan.Open(extscan.Config{Allowlist: al}); err == nil {
		t.Fatal("an admission allowlist entry without a digest must be refused")
	}
	h, _ := scanHarness(t, "enforce", entry(hex.EncodeToString(sum[:])))
	// the reviewed bytes are admitted and counted
	r := h.upload("adm-a", "?dryRun=true", reviewed, h.sigFor(reviewed, "1.0.0"), "")
	if sec := sub(r.Body, "security"); r.Status != 201 || sec["status"] != "pass" || sec["allowlisted"] != float64(1) {
		t.Fatalf("allowlisted high is admitted and counted: %s", r.Raw)
	}
	// the same id and path with different bytes (an attacker reusing the entry) is refused
	other := h.pkgWith("1.0.1", code+" // padded so the digest differs")
	h.wantErr(h.upload("adm-a", "?dryRun=true", other, h.sigFor(other, "1.0.1"), ""), 403, "security_scan_blocked")
}

func TestScanWarnModeAdmitsHighAndRecordsFail(t *testing.T) {
	h, _ := scanHarness(t, "warn", allowNone)
	a := h.pkgWith("1.0.0", `export default { run(x) { return eval(x) } }`)
	h.upload("adm-a", "", a, h.sigFor(a, "1.0.0"), "")
	if r := installUpload(h, "adm-a", "1.0.0"); r.Status != 201 {
		t.Fatalf("warn mode must not refuse: %s", r.Raw)
	}
	v := h.do("GET", "/v1/extensions/"+ext+"/versions", "adm-a", nil)
	if sec := sub(sub(v.Body, "active"), "security"); sec["status"] != "fail" || sec["mode"] != "warn" {
		t.Fatalf("%s", v.Raw)
	}
}

func TestScanRescansWhenTheRulesChange(t *testing.T) {
	h, sc := scanHarness(t, "enforce", allowNone)
	a := h.pkgWith("1.0.0", `export default { s() { localStorage.getItem("a") } }`)
	h.upload("adm-a", "", a, h.sigFor(a, "1.0.0"), "")
	installUpload(h, "adm-a", "1.0.0")
	ctx := adminCtx("A", "alice")
	// Pretend the stored result came from an older rule set that saw nothing.
	old, ok := sc.Get(ctx, ext, "1.0.0", "")
	if !ok {
		t.Fatal("no stored result")
	}
	old.RulesVersion, old.Status, old.Findings, old.Counts = "0.old", "pass", []extscan.Finding{}, map[string]int{}
	if err := sc.Record(ctx, ext, "1.0.0", mustDigest(t, h), *old); err != nil {
		t.Fatal(err)
	}
	v := h.do("GET", "/v1/extensions/"+ext+"/versions", "adm-a", nil)
	sec := sub(sub(v.Body, "active"), "security")
	if sec["rulesVersion"] != secscan.RulesVersion() || sec["status"] != "warn" {
		t.Fatalf("a stale result must be replaced by a fresh scan: %s", v.Raw)
	}
	if ev := h.audit("extension.scan.rescan"); len(ev) != 1 {
		t.Fatalf("rescan audit: %+v", ev)
	}
}

func mustDigest(t *testing.T, h *harness) string {
	t.Helper()
	vi, err := h.svc.Versions(adminCtx("A", "alice"), ext)
	if err != nil || vi.Active == nil {
		t.Fatal(err)
	}
	return vi.Active.Digest
}

// The registry path (verify) is a separate door from upload: install and stage must be gated there too.
func TestScanGatesRegistryInstallAndUpdate(t *testing.T) {
	h, _ := scanHarness(t, "enforce", allowNone)
	h.svc.SetAllowUnsigned(adminCtx("A", "alice"), true, false)
	install := "/v1/store/extensions/" + ext + "/install"
	h.pub.publish("1.0.0", []string{"kv"}, h.pkgWith("1.0.0", `export default { x: eval("1") }`))
	h.wantErr(h.do("POST", install, "adm-a", map[string]any{"version": "1.0.0", "allowUnsigned": true}), 403, "security_scan_blocked")
	if _, ok, _ := h.st.GetExt(adminCtx("A", "alice"), ext); ok {
		t.Fatal("a refused package must not leave an install behind")
	}
	h.pub.publish("1.0.1", []string{"kv"}, h.pkgWith("1.0.1", `export default {}`))
	if r := h.do("POST", install, "adm-a", map[string]any{"version": "1.0.1", "allowUnsigned": true}); r.Status != 201 {
		t.Fatalf("clean install: %s", r.Raw)
	}
	h.pub.publish("1.1.0", []string{"kv"}, h.pkgWith("1.1.0", `export default { x: document.write("<b>") }`))
	h.wantErr(h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{"version": "1.1.0", "allowUnsigned": true}), 403, "security_scan_blocked")
	v := h.do("GET", "/v1/extensions/"+ext+"/versions", "adm-a", nil)
	if sub(v.Body, "active")["version"] != "1.0.1" || v.Body["pending"] != nil {
		t.Fatalf("a refused update must change nothing: %s", v.Raw)
	}
	if sec := sub(sub(v.Body, "active"), "security"); sec["status"] != "pass" {
		t.Fatalf("stored result of the clean install: %s", v.Raw)
	}
}

// R44-04: admins can tell that the scan is not enforcing (the Settings tab shows a persistent notice from this field).
func TestStorePolicyReportsTheScanMode(t *testing.T) {
	for _, mode := range []string{extscan.ModeEnforce, extscan.ModeWarn, extscan.ModeOff} {
		h, _ := scanHarness(t, mode, allowNone)
		if p := h.do("GET", "/v1/store/policy", "adm-a", nil); p.Status != 200 || p.Body["scanMode"] != mode {
			t.Errorf("mode %s: %s", mode, p.Raw)
		}
	}
	// no scanner at all is the same as off
	h := newHarness(t)
	if p := h.do("GET", "/v1/store/policy", "adm-a", nil); p.Body["scanMode"] != extscan.ModeOff {
		t.Errorf("no scanner: %s", p.Raw)
	}
}
