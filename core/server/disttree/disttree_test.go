package disttree

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

func archive(t *testing.T, id, version string) []byte {
	t.Helper()
	d := t.TempDir()
	_ = os.MkdirAll(filepath.Join(d, "web"), 0o755)
	m := fmt.Sprintf(`{"id":%q,"name":"N %s","version":%q,"publisher":"acme","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"permissions":["kv"],"web":{"entry":"web/index.js"}}`, id, id, version)
	_ = os.WriteFile(filepath.Join(d, "nebula.json"), []byte(m), 0o644)
	_ = os.WriteFile(filepath.Join(d, "web", "index.js"), []byte("export default {}// "+id+version), 0o644)
	b, err := pkg.Pack(d, pkg.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func key(t *testing.T) sign.SecretKey {
	t.Helper()
	sk, _, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return sk
}

func build(t *testing.T, sk sign.SecretKey, label string, serial int64, ver string, arch ...[]byte) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "tree")
	if _, err := Build(BuildOptions{Out: out, Archives: arch, Key: sk, Label: label, Version: ver, Serial: serial, Now: time.Unix(1_700_000_000, 0),
		Extra: map[string][]byte{"README.txt": []byte("read me\n")}}); err != nil {
		t.Fatal(err)
	}
	return out
}

func ring(sk sign.SecretKey) *sign.Keyring { return sign.NewKeyring(sk.Public()) }

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestATreeBuiltHereVerifiesAndSaysWhoSignedIt(t *testing.T) {
	sk := key(t)
	dir := build(t, sk, LabelEphemeral, 7, "1.2.3", archive(t, "acme.a", "1.0.0"), archive(t, "acme.b", "2.0.0"))
	rep, err := Verify(context.Background(), Dir(dir), VerifyOptions{Keys: ring(sk), Files: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Label != LabelEphemeral || rep.Serial != 7 || len(rep.Verified) != 2 || rep.KeyID != sk.ID.String() {
		t.Fatalf("%+v", rep)
	}
	if _, err := Verify(context.Background(), Dir(dir), VerifyOptions{Keys: ring(sk), RequireRelease: true}); err == nil || !strings.Contains(err.Error(), "ci-ephemeral") {
		t.Fatalf("an ephemeral tree passed as a release: %v", err)
	}
	rel := build(t, sk, LabelRelease, 8, "1.2.3", archive(t, "acme.a", "1.0.0"))
	if _, err := Verify(context.Background(), Dir(rel), VerifyOptions{Keys: ring(sk), RequireRelease: true, Files: true}); err != nil {
		t.Fatal(err)
	}
}

func TestATreeIsRefusedWhenAnythingIsChangedOrTheKeyIsNotTheOneThatWasPinned(t *testing.T) {
	sk := key(t)
	dir := build(t, sk, LabelEphemeral, 1, "1", archive(t, "acme.a", "1.0.0"))
	pk := filepath.Join(dir, "acme.a", "1.0.0", "acme.a-1.0.0.nebulaext")
	cases := map[string]func(t *testing.T){
		"package bytes": func(t *testing.T) {
			b, _ := os.ReadFile(pk)
			b[len(b)/2] ^= 0xff
			_ = os.WriteFile(pk, b, 0o644)
		},
		"package signature removed": func(t *testing.T) { _ = os.Remove(pk + ".minisig") },
		"index edited": func(t *testing.T) {
			p := filepath.Join(dir, "index.json")
			b, _ := os.ReadFile(p)
			_ = os.WriteFile(p, []byte(strings.Replace(string(b), `"serial": 1`, `"serial": 2`, 1)), 0o644)
		},
		"index signature removed": func(t *testing.T) { _ = os.Remove(filepath.Join(dir, "index.json.minisig")) },
		"unlisted file":           func(t *testing.T) { _ = os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("x"), 0o644) },
		"readme edited":           func(t *testing.T) { _ = os.WriteFile(filepath.Join(dir, "README.txt"), []byte("changed"), 0o644) },
		"sums edited": func(t *testing.T) {
			p := filepath.Join(dir, SumsName)
			b, _ := os.ReadFile(p)
			_ = os.WriteFile(p, []byte(strings.Replace(string(b), "0", "1", 1)), 0o644)
		},
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			d := t.TempDir()
			copyTree(t, dir, d)
			old := dir
			dir = d
			pk = filepath.Join(dir, "acme.a", "1.0.0", "acme.a-1.0.0.nebulaext")
			mut(t)
			dir, pk = old, filepath.Join(old, "acme.a", "1.0.0", "acme.a-1.0.0.nebulaext")
			if _, err := Verify(context.Background(), Dir(d), VerifyOptions{Keys: ring(sk), Files: true}); err == nil {
				t.Fatalf("%s was not caught", name)
			}
		})
	}
	// the tree itself is fine, and another key (the pinned one is not the signer) is refused
	if _, err := Verify(context.Background(), Dir(dir), VerifyOptions{Keys: ring(sk), Files: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(context.Background(), Dir(dir), VerifyOptions{Keys: ring(key(t)), Files: true}); err == nil {
		t.Fatal("a tree signed by another key passed")
	}
}

// a package signed for another id or version cannot be moved into the tree: the signature binds both.
func TestASignatureForAnotherVersionIsRefused(t *testing.T) {
	sk := key(t)
	dir := build(t, sk, LabelEphemeral, 1, "1", archive(t, "acme.a", "1.0.0"), archive(t, "acme.a", "1.1.0"))
	a := filepath.Join(dir, "acme.a", "1.0.0", "acme.a-1.0.0.nebulaext.minisig")
	b := filepath.Join(dir, "acme.a", "1.1.0", "acme.a-1.1.0.nebulaext.minisig")
	sb, _ := os.ReadFile(b)
	_ = os.WriteFile(a, sb, 0o644)
	if _, err := Verify(context.Background(), Dir(dir), VerifyOptions{Keys: ring(sk)}); err == nil {
		t.Fatal("a signature of 1.1.0 was accepted for 1.0.0")
	}
}

func TestInstallPutsTheNewestVersionAndRefusesADowngradeOrAReplay(t *testing.T) {
	sk := key(t)
	ctx := context.Background()
	ext := t.TempDir()
	v1 := build(t, sk, LabelEphemeral, 10, "1", archive(t, "acme.a", "1.0.0"), archive(t, "acme.b", "1.0.0"))
	res, err := Install(ctx, Dir(v1), InstallOptions{Keys: ring(sk), ExtDir: ext, Log: quiet()})
	if err != nil || len(res.Installed) != 2 {
		t.Fatalf("%v %+v", err, res)
	}
	for _, id := range []string{"acme.a", "acme.b"} {
		if _, err := os.Stat(filepath.Join(ext, id, "nebula.json")); err != nil {
			t.Fatal(err)
		}
	}
	// the same tree again: nothing to do
	res, err = Install(ctx, Dir(v1), InstallOptions{Keys: ring(sk), ExtDir: ext, Log: quiet()})
	if err != nil || len(res.Installed) != 0 || len(res.Kept) != 2 {
		t.Fatalf("%v %+v", err, res)
	}
	// an edited file in place is restored
	web := filepath.Join(ext, "acme.a", "web", "index.js")
	_ = os.WriteFile(web, []byte("evil"), 0o644)
	if res, err = Install(ctx, Dir(v1), InstallOptions{Keys: ring(sk), ExtDir: ext, Log: quiet()}); err != nil || len(res.Installed) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	if b, _ := os.ReadFile(web); strings.Contains(string(b), "evil") {
		t.Fatal("the edit stayed")
	}
	// an upgrade
	v2 := build(t, sk, LabelEphemeral, 11, "2", archive(t, "acme.a", "1.1.0"), archive(t, "acme.b", "1.0.0"))
	if res, err = Install(ctx, Dir(v2), InstallOptions{Keys: ring(sk), ExtDir: ext, Log: quiet()}); err != nil || len(res.Installed) != 1 || !strings.HasPrefix(res.Installed[0], "acme.a@1.1.0") {
		t.Fatalf("%v %+v", err, res)
	}
	// a replay of the older tree (serial 10 < 11) changes nothing
	if _, err = Install(ctx, Dir(v1), InstallOptions{Keys: ring(sk), ExtDir: ext, Log: quiet()}); err == nil || !strings.Contains(err.Error(), "older") {
		t.Fatalf("the older tree was accepted: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(ext, "acme.a", "nebula.json")); !strings.Contains(string(b), "1.1.0") {
		t.Fatal("the downgrade went through")
	}
	// a newer serial that offers an older version of one extension: that extension stays
	v3 := build(t, sk, LabelEphemeral, 12, "3", archive(t, "acme.a", "1.0.0"), archive(t, "acme.b", "1.0.0"))
	res, err = Install(ctx, Dir(v3), InstallOptions{Keys: ring(sk), ExtDir: ext, Log: quiet()})
	if err != nil || len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], "downgrade") {
		t.Fatalf("%v %+v", err, res)
	}
	if b, _ := os.ReadFile(filepath.Join(ext, "acme.a", "nebula.json")); !strings.Contains(string(b), "1.1.0") {
		t.Fatal("version went down")
	}
}

func TestInstallNeverTouchesADirectoryOfTheOperatorOrAnUnsignedTree(t *testing.T) {
	sk := key(t)
	ctx := context.Background()
	ext := t.TempDir()
	own := filepath.Join(ext, "acme.a")
	_ = os.MkdirAll(own, 0o755)
	_ = os.WriteFile(filepath.Join(own, "mine.txt"), []byte("mine"), 0o644)
	dir := build(t, sk, LabelEphemeral, 1, "1", archive(t, "acme.a", "1.0.0"), archive(t, "acme.b", "1.0.0"))
	res, err := Install(ctx, Dir(dir), InstallOptions{Keys: ring(sk), ExtDir: ext, Log: quiet()})
	if err != nil || len(res.Skipped) != 1 || len(res.Installed) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	if _, err := os.Stat(filepath.Join(own, "mine.txt")); err != nil {
		t.Fatal("the operator's directory was replaced")
	}
	// a tampered tree installs nothing at all
	ext2 := t.TempDir()
	pk := filepath.Join(dir, "acme.b", "1.0.0", "acme.b-1.0.0.nebulaext")
	b, _ := os.ReadFile(pk)
	b[len(b)/2] ^= 1
	_ = os.WriteFile(pk, b, 0o644)
	if _, err := Install(ctx, Dir(dir), InstallOptions{Keys: ring(sk), ExtDir: ext2, Log: quiet()}); err == nil {
		t.Fatal("a tampered tree installed")
	}
	if ents, _ := os.ReadDir(ext2); len(ents) != 0 {
		t.Fatalf("something was written: %v", ents)
	}
}

func TestAnIndexMustNameItsBuild(t *testing.T) {
	sk := key(t)
	dir := build(t, sk, LabelRelease, 1, "1", archive(t, "acme.a", "1.0.0"))
	p := filepath.Join(dir, "index.json")
	b, _ := os.ReadFile(p)
	idx := strings.Replace(string(b), `"label": "release"`, `"label": "official"`, 1)
	_ = os.WriteFile(p, []byte(idx), 0o644)
	// re-sign with the same key so only the label is wrong
	_ = os.WriteFile(p+".minisig", []byte(sk.Sign([]byte(idx), "nebula-center-index serial=1").String()), 0o644)
	if _, err := Verify(context.Background(), Dir(dir), VerifyOptions{Keys: ring(sk)}); err == nil || !strings.Contains(err.Error(), "label") {
		t.Fatalf("%v", err)
	}
	_ = registry.AttestationType
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.Walk(from, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		dst := filepath.Join(to, rel)
		if info.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// the signer is right but the signature was made for another id or version, or the attestation does not cover this digest
func TestAValidKeyWithTheWrongBindingIsRefused(t *testing.T) {
	sk := key(t)
	ctx := context.Background()
	mk := func() (string, string) {
		dir := build(t, sk, LabelEphemeral, 1, "1", archive(t, "acme.a", "1.0.0"))
		return dir, filepath.Join(dir, "acme.a", "1.0.0", "acme.a-1.0.0.nebulaext")
	}
	dir, pk := mk()
	raw, _ := os.ReadFile(pk)
	_ = os.WriteFile(pk+".minisig", []byte(sk.Sign(raw, pkg.SignedComment("acme.a", "9.9.9")).String()), 0o644)
	if _, err := Verify(ctx, Dir(dir), VerifyOptions{Keys: ring(sk)}); err == nil || !strings.Contains(err.Error(), "bound") {
		t.Fatalf("a signature bound to another version passed: %v", err)
	}
	dir, _ = mk()
	p := filepath.Join(dir, "index.json")
	b, _ := os.ReadFile(p)
	idx := strings.Replace(string(b), `"approval": "release-1"`, `"approval": "release-2"`, 1) // the attestation covered the old approval id
	_ = os.WriteFile(p, []byte(idx), 0o644)
	_ = os.WriteFile(p+".minisig", []byte(sk.Sign([]byte(idx), "nebula-center-index serial=1").String()), 0o644)
	if _, err := Verify(ctx, Dir(dir), VerifyOptions{Keys: ring(sk)}); err == nil || !strings.Contains(err.Error(), "attestation") {
		t.Fatalf("an attestation that does not cover the version passed: %v", err)
	}
}
