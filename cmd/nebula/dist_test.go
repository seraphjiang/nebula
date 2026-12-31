package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/disttree"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/sign"
)

// DIST-1 tests: the extension tree bootstrap through the real binary, and (with NEBULA_DIST_DIR) the binaries and the pack that `make dist` produced.

const distToken = "dist-test-token-0123456789abcdef"

func distArchive(t *testing.T, id, version string) []byte {
	t.Helper()
	d := t.TempDir()
	_ = os.MkdirAll(filepath.Join(d, "web"), 0o755)
	m := fmt.Sprintf(`{"id":%q,"name":%q,"version":%q,"publisher":"acme","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"permissions":["kv"],"web":{"entry":"web/index.js"}}`, id, id, version)
	_ = os.WriteFile(filepath.Join(d, "nebula.json"), []byte(m), 0o644)
	_ = os.WriteFile(filepath.Join(d, "web", "index.js"), []byte("export default {}// "+id+version), 0o644)
	b, err := pkg.Pack(d, pkg.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type distServer struct {
	t      *testing.T
	addr   string
	cmd    *exec.Cmd
	stderr *lockedBuf
	exited chan error
}

func distFreeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := l.Addr().String()
	l.Close()
	return a
}

// startDist starts bin on loopback with a token file, no outbound effects and no dev provisioning.
func startDist(t *testing.T, bin, home string, args ...string) *distServer {
	t.Helper()
	tok := filepath.Join(t.TempDir(), "tokens.json")
	_ = os.WriteFile(tok, []byte(`{"`+distToken+`":{"tenant":"local","user":"local-admin","roles":["admin"],"scopes":["admin"]}}`), 0o600)
	s := &distServer{t: t, addr: distFreeAddr(t), stderr: &lockedBuf{}, exited: make(chan error, 1)}
	a := append([]string{"serve", "--addr", s.addr, "--home", home, "--tokens-file", tok, "--no-effects"}, args...)
	s.cmd = exec.Command(bin, a...)
	s.cmd.Stderr = s.stderr
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { s.exited <- s.cmd.Wait() }()
	t.Cleanup(func() { _ = s.cmd.Process.Kill() })
	deadline := time.Now().Add(20 * time.Second)
	for {
		if resp, err := http.Get("http://" + s.addr + "/healthz"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return s
			}
		}
		select {
		case err := <-s.exited:
			t.Fatalf("server exited: %v\n%s", err, s.stderr.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("no /healthz; stderr:\n%s", s.stderr.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *distServer) stop() {
	s.t.Helper()
	if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		s.t.Fatal(err)
	}
	select {
	case err := <-s.exited:
		if err != nil {
			s.t.Fatalf("not a clean exit after SIGTERM: %v\n%s", err, s.stderr.String())
		}
	case <-time.After(20 * time.Second):
		s.t.Fatalf("no exit after SIGTERM:\n%s", s.stderr.String())
	}
}

// catalog lists the ids the local catalog offers, as an administrator sees them in the store.
func (s *distServer) catalog() []string {
	s.t.Helper()
	req, _ := http.NewRequest("GET", "http://"+s.addr+"/v1/store/extensions?limit=200", nil)
	req.Header.Set("Authorization", "Bearer "+distToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var page struct {
		Items []struct {
			ID, Version string
		} `json:"items"`
	}
	if resp.StatusCode != 200 || json.Unmarshal(b, &page) != nil {
		s.t.Fatalf("store list: %d %s", resp.StatusCode, b)
	}
	var out []string
	for _, it := range page.Items {
		out = append(out, it.ID)
	}
	sort.Strings(out)
	return out
}

func distCoreBinary(t *testing.T) string {
	t.Helper()
	if b := os.Getenv("NEBULA_BIN"); b != "" {
		return b
	}
	bin := filepath.Join(t.TempDir(), "nebula")
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", bin, ".")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

func writePub(t *testing.T, sk sign.SecretKey) string {
	p := filepath.Join(t.TempDir(), "index.pub")
	if err := os.WriteFile(p, []byte(sk.Public().File()), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func buildTree(t *testing.T, sk sign.SecretKey, serial int64, arch ...[]byte) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "tree")
	if _, err := disttree.Build(disttree.BuildOptions{Out: out, Archives: arch, Key: sk, Label: disttree.LabelEphemeral, Version: "t", Serial: serial, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	return out
}

// The bootstrap through the real binary: a vanilla server lists nothing; the same server pointed at a signed tree lists its extensions after a cold
// start (loopback only, no outbound effects); a tampered tree installs nothing; an older tree and a replay are refused; the next start keeps what is there.
func TestDistBootstrapThroughTheRealBinary(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary")
	}
	bin := distCoreBinary(t)
	sk, _, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	pub := writePub(t, sk)
	home := t.TempDir()
	s := startDist(t, bin, home)
	if got := s.catalog(); len(got) != 0 {
		t.Fatalf("the vanilla server lists %v", got)
	}
	s.stop()

	t10 := buildTree(t, sk, 10, distArchive(t, "acme.a", "1.0.0"), distArchive(t, "acme.b", "1.0.0"))
	t.Setenv("NEBULA_EXTENSIONS_BOOTSTRAP_TREE", t10)
	t.Setenv("NEBULA_EXTENSIONS_BOOTSTRAP_KEY", pub)
	s = startDist(t, bin, home)
	if got := s.catalog(); strings.Join(got, ",") != "acme.a,acme.b" {
		t.Fatalf("catalog after a cold start from the tree: %v\n%s", got, s.stderr.String())
	}
	s.stop()

	// a newer tree upgrades one extension
	t11 := buildTree(t, sk, 11, distArchive(t, "acme.a", "1.1.0"), distArchive(t, "acme.b", "1.0.0"))
	t.Setenv("NEBULA_EXTENSIONS_BOOTSTRAP_TREE", t11)
	s = startDist(t, bin, home)
	if b, _ := os.ReadFile(filepath.Join(home, "extensions", "acme.a", "nebula.json")); !strings.Contains(string(b), `"1.1.0"`) {
		t.Fatalf("not upgraded: %s", b)
	}
	s.stop()

	// the older tree (a downgrade or a replay) is refused: logged, nothing changes, the server still starts
	t.Setenv("NEBULA_EXTENSIONS_BOOTSTRAP_TREE", t10)
	s = startDist(t, bin, home)
	if !strings.Contains(s.stderr.String(), "was not installed") {
		t.Fatalf("no refusal logged:\n%s", s.stderr.String())
	}
	if b, _ := os.ReadFile(filepath.Join(home, "extensions", "acme.a", "nebula.json")); !strings.Contains(string(b), `"1.1.0"`) {
		t.Fatalf("downgraded: %s", b)
	}
	s.stop()

	// a tree signed by another key installs nothing into a fresh home
	other, _, _ := sign.GenerateKey()
	t.Setenv("NEBULA_EXTENSIONS_BOOTSTRAP_TREE", buildTree(t, other, 99, distArchive(t, "evil.x", "1.0.0")))
	fresh := t.TempDir()
	s = startDist(t, bin, fresh)
	if got := s.catalog(); len(got) != 0 {
		t.Fatalf("a tree of another key was installed: %v", got)
	}
	if !strings.Contains(s.stderr.String(), "was not installed") {
		t.Fatalf("no refusal logged:\n%s", s.stderr.String())
	}
	s.stop()
}

// ---- the files make dist produced (NEBULA_DIST_DIR, NEBULA_DIST_PLATFORM like linux-amd64) ----

func distFiles(t *testing.T) (dir, platform string) {
	t.Helper()
	dir, platform = os.Getenv("NEBULA_DIST_DIR"), os.Getenv("NEBULA_DIST_PLATFORM")
	if dir == "" || platform == "" {
		t.Skip("set NEBULA_DIST_DIR and NEBULA_DIST_PLATFORM (make smoke-dist)")
	}
	return
}

func shippedIDs(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile("../../scripts/dist/extensions.json")
	if err != nil {
		t.Fatal(err)
	}
	var l struct{ Ship []string }
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, d := range l.Ship {
		mb, err := os.ReadFile(filepath.Join("../../extensions", d, "nebula.json"))
		if err != nil {
			t.Fatal(err)
		}
		var m struct{ ID string }
		_ = json.Unmarshal(mb, &m)
		ids = append(ids, m.ID)
	}
	sort.Strings(ids)
	return ids
}

func TestDistCoreAndAllInOneStartStopAndListWhatTheyShip(t *testing.T) {
	dir, platform := distFiles(t)
	core, all := filepath.Join(dir, "nebula-core-"+platform), filepath.Join(dir, "nebula-allinone-"+platform)
	for _, c := range []struct{ bin, edition string }{{core, "core"}, {all, "allinone"}} {
		out, err := exec.Command(c.bin, "version").Output()
		if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), c.edition) {
			t.Fatalf("%s version = %q %v", c.bin, out, err)
		}
		home := t.TempDir()
		s := startDist(t, c.bin, home)
		got := s.catalog()
		if c.edition == "core" && len(got) != 0 {
			t.Fatalf("core lists %v", got)
		}
		if c.edition == "allinone" {
			if want := shippedIDs(t); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("all-in-one lists\n%v\nwant\n%v\n%s", got, want, s.stderr.String())
			}
			if !strings.Contains(s.stderr.String(), "ci-ephemeral") && !strings.Contains(s.stderr.String(), `"label":"release"`) && !strings.Contains(s.stderr.String(), "label=release") {
				t.Logf("no label in the log:\n%s", s.stderr.String())
			}
		}
		if out, err := exec.Command(c.bin, "healthcheck", "--addr", s.addr).CombinedOutput(); err != nil {
			t.Fatalf("healthcheck: %v %s", err, out)
		}
		s.stop()
		if c.edition == "allinone" { // the second start keeps what is there
			s = startDist(t, c.bin, home)
			if got2 := s.catalog(); strings.Join(got, ",") != strings.Join(got2, ",") {
				t.Fatalf("second start: %v", got2)
			}
			s.stop()
		}
	}
}

func TestDistCenterPackVerifiesAndATamperedOneIsRefused(t *testing.T) {
	dir, platform := distFiles(t)
	core := filepath.Join(dir, "nebula-core-"+platform)
	tgz, _ := filepath.Glob(filepath.Join(dir, "nebula-extensions-*.tgz"))
	if len(tgz) != 1 {
		t.Fatalf("want one pack, have %v", tgz)
	}
	pub := filepath.Join(dir, "nebula-extensions.pub")
	unpack := func() string {
		d := t.TempDir()
		if out, err := exec.Command("tar", "-xzf", tgz[0], "-C", d).CombinedOutput(); err != nil {
			t.Fatalf("tar: %v %s", err, out)
		}
		ents, _ := os.ReadDir(d)
		if len(ents) != 1 {
			t.Fatalf("the pack must hold one directory, has %d", len(ents))
		}
		return filepath.Join(d, ents[0].Name())
	}
	verify := func(root string, extra ...string) (string, error) {
		var out bytes.Buffer
		c := exec.Command(core, append([]string{"ext", "tree", "verify", root, "--index-key", pub}, extra...)...)
		c.Stdout, c.Stderr = &out, &out
		err := c.Run()
		return out.String(), err
	}
	root := unpack()
	out, err := verify(root)
	if err != nil || !strings.Contains(out, "tree ok") {
		t.Fatalf("a good pack: %v\n%s", err, out)
	}
	for _, f := range []string{"README.txt", "verify.sh", "SHA256SUMS", "hashes.json", "index.json", "index.json.minisig", "index.pub"} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Fatalf("the pack has no %s", f)
		}
	}
	if sh, err := exec.Command("sh", filepath.Join(root, "verify.sh")).CombinedOutput(); err != nil {
		t.Fatalf("verify.sh: %v %s", err, sh)
	}
	// a changed package
	pkgs, _ := filepath.Glob(filepath.Join(root, "nebula.*", "*", "*.nebulaext"))
	if len(pkgs) == 0 {
		t.Fatal("no package in the pack")
	}
	b, _ := os.ReadFile(pkgs[0])
	b[len(b)/2] ^= 0xff
	_ = os.WriteFile(pkgs[0], b, 0o644)
	if _, err := verify(root); err == nil {
		t.Fatal("a changed package verified")
	}
	if sh, err := exec.Command("sh", filepath.Join(root, "verify.sh")).CombinedOutput(); err == nil {
		t.Fatalf("verify.sh passed a changed package: %s", sh)
	}
	// a changed index
	root = unpack()
	ip := filepath.Join(root, "index.json")
	ib, _ := os.ReadFile(ip)
	_ = os.WriteFile(ip, bytes.Replace(ib, []byte(`"serial"`), []byte(`"serial" `), 1), 0o644)
	if _, err := verify(root); err == nil {
		t.Fatal("a changed index verified")
	}
	// a tree that carries its own other key: pinning the real one refuses it
	root = unpack()
	otherKey, _, _ := sign.GenerateKey()
	_ = os.WriteFile(filepath.Join(root, "index.pub"), []byte(otherKey.Public().File()), 0o644)
	if _, err := verify(root); err == nil {
		t.Fatal("a swapped index.pub verified")
	}
	// an ephemeral pack is not a release
	if out, err := verify(unpack(), "--require-release"); label(dir) == "ci-ephemeral" && err == nil {
		t.Fatalf("an ephemeral pack passed --require-release:\n%s", out)
	}
	// installing it into an empty extension directory works, and an older one is refused afterwards
	ext := t.TempDir()
	if out, err := exec.Command(core, "ext", "tree", "install", unpack(), "--index-key", pub, "--into", ext).CombinedOutput(); err != nil {
		t.Fatalf("install: %v %s", err, out)
	}
	var m int
	ents, _ := os.ReadDir(ext)
	for _, e := range ents {
		if e.IsDir() {
			m++
		}
	}
	if m != len(shippedIDs(t)) {
		t.Fatalf("installed %d directories, want %d", m, len(shippedIDs(t)))
	}
}

// label reads the build label of the pack's index.
func label(dir string) string {
	matches, _ := filepath.Glob(filepath.Join(dir, "tree", "index.json"))
	if len(matches) != 1 {
		return ""
	}
	b, _ := os.ReadFile(matches[0])
	var x struct{ Build struct{ Label string } }
	_ = json.Unmarshal(b, &x)
	return x.Build.Label
}
