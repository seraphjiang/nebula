package pkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const goodManifest = `{"id":"acme.hello","name":"Hello","version":"1.0.0","publisher":"acme","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"permissions":["kv"],"web":{"entry":"web/index.js"}}`

func srcDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "web"), 0o755)
	os.WriteFile(filepath.Join(d, "nebula.json"), []byte(goodManifest), 0o644)
	os.WriteFile(filepath.Join(d, "web", "index.js"), []byte("export default {}"), 0o644)
	return d
}

// rawTar builds an archive by hand so tests can craft hostile ones.
type ent struct {
	name, link string
	typ        byte
	body       string
}

func rawTar(t *testing.T, ents []ent, withHashes bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	h := Hashes{Format: 1, Files: map[string]FileHash{}}
	for _, e := range ents {
		if e.typ == 0 || e.typ == tar.TypeReg {
			s := sha256.Sum256([]byte(e.body))
			h.Files[e.name] = FileHash{hex.EncodeToString(s[:]), int64(len(e.body))}
		}
	}
	if withHashes {
		hb, _ := json.Marshal(h)
		ents = append([]ent{{name: HashesName, body: string(hb)}}, ents...)
	}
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
			tw.Write([]byte(e.body))
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestPackIsDeterministicAndRoundTrips(t *testing.T) {
	d := srcDir(t)
	a, err := Pack(d, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	// touch mtimes: output must not change
	os.Chtimes(filepath.Join(d, "web", "index.js"), timeNowPlus(), timeNowPlus())
	b, _ := Pack(d, Limits{})
	if !bytes.Equal(a, b) {
		t.Fatal("pack is not deterministic")
	}
	p, err := Read(a, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Manifest.ID != "acme.hello" || string(p.Files["web/index.js"]) != "export default {}" || p.Digest == "" {
		t.Fatalf("bad package: %+v", p.Manifest)
	}
	dest := filepath.Join(t.TempDir(), "out")
	if err := p.Extract(dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "web", "index.js")); string(got) != "export default {}" {
		t.Fatal("extract content")
	}
	if err := p.Extract(dest); err == nil {
		t.Fatal("extract onto existing dir must fail")
	}
}

func TestPackRejectsSymlinkAndReservedDir(t *testing.T) {
	d := srcDir(t)
	os.Symlink("/etc/passwd", filepath.Join(d, "web", "link.js"))
	if _, err := Pack(d, Limits{}); err == nil || !strings.Contains(err.Error(), "regular files") {
		t.Fatalf("symlink: %v", err)
	}
	d = srcDir(t)
	os.MkdirAll(filepath.Join(d, ".nebulaext"), 0o755)
	os.WriteFile(filepath.Join(d, ".nebulaext", "hashes.json"), []byte("{}"), 0o644)
	if _, err := Pack(d, Limits{}); err == nil {
		t.Fatal("reserved dir accepted")
	}
}

func TestReadRejectsHostileArchives(t *testing.T) {
	m := ent{name: "nebula.json", body: goodManifest}
	js := ent{name: "web/index.js", body: "x"}
	cases := map[string][]byte{
		"not gzip":          []byte("hello"),
		"empty":             nil,
		"path traversal":    rawTar(t, []ent{m, js, {name: "../evil.js", body: "x"}}, true),
		"absolute path":     rawTar(t, []ent{m, js, {name: "/etc/cron.d/x", body: "x"}}, true),
		"dot segment":       rawTar(t, []ent{m, js, {name: "web/../../x", body: "x"}}, true),
		"backslash":         rawTar(t, []ent{m, js, {name: "web\\..\\x", body: "x"}}, true),
		"symlink":           rawTar(t, []ent{m, js, {name: "web/l", typ: tar.TypeSymlink, link: "/etc/passwd"}}, true),
		"hardlink":          rawTar(t, []ent{m, js, {name: "web/h", typ: tar.TypeLink, link: "nebula.json"}}, true),
		"directory entry":   rawTar(t, []ent{m, js, {name: "web/d/", typ: tar.TypeDir}}, true),
		"device":            rawTar(t, []ent{m, js, {name: "dev", typ: tar.TypeChar}}, true),
		"duplicate":         rawTar(t, []ent{m, js, js}, true),
		"case duplicate":    rawTar(t, []ent{m, js, {name: "WEB/INDEX.JS", body: "y"}}, true),
		"no hash list":      rawTar(t, []ent{m, js}, false),
		"no manifest":       rawTar(t, []ent{js}, true),
		"bad manifest":      rawTar(t, []ent{{name: "nebula.json", body: `{"id":"x"}`}, js}, true),
		"missing web entry": rawTar(t, []ent{m}, true),
		"reserved dir":      rawTar(t, []ent{m, js, {name: ".nebulaext/other", body: "x"}}, true),
	}
	for name, a := range cases {
		if _, err := Read(a, Limits{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// sanity: the same builder with a clean set is accepted
	if _, err := Read(rawTar(t, []ent{m, js}, true), Limits{}); err != nil {
		t.Fatalf("control archive rejected: %v", err)
	}
}

func TestReadRejectsHashMismatchAndExtraFiles(t *testing.T) {
	good, _ := Pack(srcDir(t), Limits{})
	p, _ := Read(good, Limits{})
	// tamper with a file but keep the old hash list
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hb, _ := json.Marshal(p.Hashes)
	put := func(n, b string) {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(b)), Typeflag: tar.TypeReg})
		tw.Write([]byte(b))
	}
	put(HashesName, string(hb))
	put("nebula.json", goodManifest)
	put("web/index.js", "alert(1)")
	tw.Close()
	gz.Close()
	if _, err := Read(buf.Bytes(), Limits{}); err == nil || !strings.Contains(err.Error(), "hash list") {
		t.Fatalf("tamper: %v", err)
	}
	// a file present in the archive but missing from the hash list
	var b2 bytes.Buffer
	gz = gzip.NewWriter(&b2)
	tw = tar.NewWriter(gz)
	hb2, _ := json.Marshal(Hashes{Format: 1, Files: map[string]FileHash{}})
	put = func(n, b string) {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(b)), Typeflag: tar.TypeReg})
		tw.Write([]byte(b))
	}
	put(HashesName, string(hb2))
	put("nebula.json", goodManifest)
	tw.Close()
	gz.Close()
	if _, err := Read(b2.Bytes(), Limits{}); err == nil {
		t.Fatal("file missing from hash list accepted")
	}
}

func TestReadEnforcesLimits(t *testing.T) {
	m := ent{name: "nebula.json", body: goodManifest}
	js := ent{name: "web/index.js", body: "x"}
	big := ent{name: "web/big.txt", body: strings.Repeat("A", 4<<20)}
	a := rawTar(t, []ent{m, js, big}, true)
	if _, err := Read(a, Limits{MaxFileSize: 1 << 20}); err == nil || !strings.Contains(err.Error(), "file limit") {
		t.Fatalf("file size: %v", err)
	}
	if _, err := Read(a, Limits{MaxTotalSize: 1 << 20}); err == nil {
		t.Fatal("total size accepted")
	}
	if _, err := Read(a, Limits{}); err == nil || !strings.Contains(err.Error(), "zip bomb") {
		t.Fatalf("ratio (4MiB of A compresses past 100:1): %v", err)
	}
	if _, err := Read(a, Limits{MaxArchive: 10}); err == nil {
		t.Fatal("archive size accepted")
	}
	many := []ent{m, js}
	for i := 0; i < 20; i++ {
		many = append(many, ent{name: "web/f" + string(rune('a'+i)), body: string(rune('a' + i))})
	}
	if _, err := Read(rawTar(t, many, true), Limits{MaxFiles: 10}); err == nil {
		t.Fatal("file count accepted")
	}
	// trailing garbage after the gzip member
	good, _ := Pack(srcDir(t), Limits{})
	if _, err := Read(append(bytes.Clone(good), 'x'), Limits{}); err == nil {
		t.Fatal("trailing data accepted")
	}
}

func TestExtractCleansUpOnFailure(t *testing.T) {
	p := &Package{Files: map[string][]byte{"ok": []byte("1"), "../bad": []byte("2")}}
	root := t.TempDir()
	if err := p.Extract(filepath.Join(root, "x")); err == nil {
		t.Fatal("bad path extracted")
	}
	if ents, _ := os.ReadDir(root); len(ents) != 0 {
		t.Fatalf("leftovers: %v", ents)
	}
}

func timeNowPlus() time.Time { return time.Now().Add(48 * time.Hour) }

func TestReadRejectsNonZeroDataAfterTarEnd(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	p, _ := Read(mustPack(t), Limits{})
	hb, _ := json.Marshal(p.Hashes)
	for _, e := range []ent{{name: HashesName, body: string(hb)}, {name: "nebula.json", body: goodManifest}, {name: "web/index.js", body: "export default {}"}} {
		tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(e.body))
	}
	tw.Close()
	gz.Write([]byte("smuggled"))
	gz.Close()
	if _, err := Read(buf.Bytes(), Limits{}); err == nil {
		t.Fatal("smuggled bytes accepted")
	}
}

func mustPack(t *testing.T) []byte {
	b, err := Pack(srcDir(t), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestWebTreeRefusesDocumentsAndUnknownTypes(t *testing.T) {
	m := ent{name: "nebula.json", body: goodManifest}
	js := ent{name: "web/index.js", body: "x"}
	for _, name := range []string{"web/a.html", "web/a.HTM", "web/sub/a.xhtml", "web/i.svg", "web/i.Svg", "web/d.xml", "web/d.pdf", "web/x.exe", "web/noext", "Web/a.html"} {
		_, err := Read(rawTar(t, []ent{m, js, {name: name, body: "x"}}, true), Limits{})
		if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "web/") {
			t.Errorf("%s: want a clear refusal naming the file, got %v", name, err)
		}
	}
	for _, name := range []string{"web/a.css", "web/a.json", "web/a.map", "web/a.png", "web/a.woff2", "web/a.wasm", "web/src/a.tsx", "web/README.md", "docs/guide.html", "server/ext.wasm"} {
		if _, err := Read(rawTar(t, []ent{m, js, {name: name, body: "x"}}, true), Limits{}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// R172-01: a package already installed is read the way a restart reads it: the name rule of install does not apply, everything else does.
func TestReadInstalledSkipsOnlyTheNameRule(t *testing.T) {
	legacy := strings.Replace(goodManifest, `"name":"Hello"`, `"name":"Certified Tools"`, 1)
	arc := rawTar(t, []ent{{name: "nebula.json", body: legacy}, {name: "web/index.js", body: "export default {}"}}, true)
	if _, err := Read(arc, Limits{}); err == nil {
		t.Error("an install must refuse a name that claims to be certified")
	}
	if _, err := ReadInstalled(arc, Limits{}); err != nil {
		t.Errorf("an installed package keeps loading: %v", err)
	}
	bad := rawTar(t, []ent{{name: "nebula.json", body: `{"id":"acme.x"}`}, {name: "web/index.js", body: "x"}}, true)
	if _, err := ReadInstalled(bad, Limits{}); err == nil {
		t.Error("an invalid manifest is still refused")
	}
	extra := rawTar(t, []ent{{name: "nebula.json", body: legacy}, {name: "web/index.js", body: "x"}, {name: "../evil", body: "x"}}, true)
	if _, err := ReadInstalled(extra, Limits{}); err == nil {
		t.Error("hostile archives are still refused")
	}
}
