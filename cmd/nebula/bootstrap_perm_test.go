package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/sign"
)

func healthzBody(t *testing.T, s *distServer) string {
	t.Helper()
	resp, err := http.Get("http://" + s.addr + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// adminNotes is what an administrator reads in GET /v1/config under "notes".
func adminNotes(t *testing.T, s *distServer) []string {
	t.Helper()
	req, _ := http.NewRequest("GET", "http://"+s.addr+"/v1/config", nil)
	req.Header.Set("Authorization", "Bearer "+distToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out struct {
		Notes []struct{ Code, Text string } `json:"notes"`
	}
	if resp.StatusCode != 200 || json.Unmarshal(b, &out) != nil {
		t.Fatalf("GET /v1/config: %d %s", resp.StatusCode, tail(string(b), 300))
	}
	var codes []string
	for _, n := range out.Notes {
		codes = append(codes, n.Code+": "+n.Text)
	}
	return codes
}

// R161-02: a key file or tree that others can write is not trusted. The server still starts, installs nothing from the tree, logs the
// reason with the path, and /healthz says the bootstrap was skipped. A symlink into a writable place is refused the same way.
func TestBootstrapRefusesATreeOrKeyOthersCanWrite(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary")
	}
	bin := distCoreBinary(t)
	sk, _, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	arch := distArchive(t, "acme.a", "1.0.0")

	refused := func(name, tree, key, reason string) {
		t.Run(name, func(t *testing.T) {
			t.Setenv("NEBULA_EXTENSIONS_BOOTSTRAP_TREE", tree)
			t.Setenv("NEBULA_EXTENSIONS_BOOTSTRAP_KEY", key)
			s := startDist(t, bin, t.TempDir())
			defer s.stop()
			if got := s.catalog(); len(got) != 0 {
				t.Fatalf("installed from an untrusted place: %v", got)
			}
			log := s.stderr.String()
			if !strings.Contains(log, "extension bootstrap was skipped") || !strings.Contains(log, reason) {
				t.Fatalf("no plain refusal (%q) in the log:\n%s", reason, log)
			}
			// R162-02: the unauthenticated /healthz stays a status word; the fact is for administrators
			if h := healthzBody(t, s); strings.Contains(h, "bootstrap") || strings.Contains(h, "skipped") {
				t.Fatalf("healthz tells anyone that a tree was rejected: %s", h)
			}
			if n := adminNotes(t, s); len(n) != 1 || !strings.HasPrefix(n[0], "extension_bootstrap_skipped: The extension tree") {
				t.Fatalf("the administrator is not told: %v", n)
			}
		})
	}

	// world-writable key
	tree := buildTree(t, sk, 5, arch)
	key := writePub(t, sk)
	if err := os.Chmod(key, 0o666); err != nil {
		t.Fatal(err)
	}
	refused("world-writable key", tree, key, "the key file can be written")

	// group-writable tree directory
	tree = buildTree(t, sk, 5, arch)
	if err := os.Chmod(tree, 0o775); err != nil {
		t.Fatal(err)
	}
	refused("group-writable tree", tree, writePub(t, sk), "the tree directory can be written")

	// a group-writable parent of the tree
	tree = buildTree(t, sk, 5, arch)
	if err := os.Chmod(filepath.Dir(tree), 0o775); err != nil {
		t.Fatal(err)
	}
	refused("group-writable parent", tree, writePub(t, sk), "a parent directory of the tree directory can be written")

	// a symlink into a writable place
	real := buildTree(t, sk, 5, arch)
	if err := os.Chmod(filepath.Dir(real), 0o777); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	refused("symlink into a writable place", link, writePub(t, sk), "a symlink to")

	// control: a symlink to a tree nobody else can write is fine
	t.Run("safe symlink installs", func(t *testing.T) {
		safe := buildTree(t, sk, 5, arch)
		l := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(safe, l); err != nil {
			t.Fatal(err)
		}
		t.Setenv("NEBULA_EXTENSIONS_BOOTSTRAP_TREE", l)
		t.Setenv("NEBULA_EXTENSIONS_BOOTSTRAP_KEY", writePub(t, sk))
		s := startDist(t, bin, t.TempDir())
		defer s.stop()
		if got := s.catalog(); strings.Join(got, ",") != "acme.a" {
			t.Fatalf("a safe tree was not installed: %v\n%s", got, s.stderr.String())
		}
		if n := adminNotes(t, s); len(n) != 0 {
			t.Fatalf("a note for a good tree: %v", n)
		}
	})
}

// R161-02: deleting <extensions dir>/.nebula-tree.json must not accept an older tree: the highest serial is also kept in the data directory.
func TestDeletedStateFileDoesNotResetReplayProtection(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary")
	}
	bin := distCoreBinary(t)
	sk, _, err := sign.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("NEBULA_EXTENSIONS_BOOTSTRAP_KEY", writePub(t, sk))
	home := t.TempDir()
	t.Setenv("NEBULA_EXTENSIONS_BOOTSTRAP_TREE", buildTree(t, sk, 11, distArchive(t, "acme.a", "1.1.0")))
	s := startDist(t, bin, home)
	s.stop()
	if err := os.Remove(filepath.Join(home, "extensions", ".nebula-tree.json")); err != nil {
		t.Fatal(err)
	}
	// remove the installed copy too, so an accepted old tree would show
	if err := os.RemoveAll(filepath.Join(home, "extensions", "acme.a")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NEBULA_EXTENSIONS_BOOTSTRAP_TREE", buildTree(t, sk, 10, distArchive(t, "acme.a", "1.0.0")))
	s = startDist(t, bin, home)
	defer s.stop()
	if got := s.catalog(); len(got) != 0 {
		t.Fatalf("an older tree was accepted after the state file was deleted: %v\n%s", got, s.stderr.String())
	}
	if !strings.Contains(s.stderr.String(), "was not installed") {
		t.Fatalf("no refusal logged:\n%s", s.stderr.String())
	}
}

// R162-01: a key file or tree directory (or a parent) owned by another account is refused even at mode 0644: its owner can rewrite it. There is no second
// account in a test, so the owner comes through the fileOwner seam.
func TestBootstrapRefusesAKeyOrTreeOwnedByAnotherAccount(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no owner rule")
	}
	root := t.TempDir()
	tree := filepath.Join(root, "sub", "tree")
	if err := os.MkdirAll(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(root, "index.pub")
	if err := os.WriteFile(key, []byte("k"), 0o644); err != nil {
		t.Fatal(err)
	}
	data := root
	oldOwner, oldUID := fileOwner, serverUID
	defer func() { fileOwner, serverUID = oldOwner, oldUID }()
	serverUID = func() int { return 1000 }
	owners := map[string]int{}
	fileOwner = func(p string, _ os.FileInfo) (int, bool) {
		if u, ok := owners[p]; ok {
			return u, true
		}
		return 1000, true
	}
	if why := bootstrapUnsafe(key, tree, data); why != "" {
		t.Fatalf("everything is the server's own and was refused: %s", why)
	}
	cases := []struct {
		name, path, want string
		uid              int
	}{
		{"key owned by another account", key, "the key file is owned by another account", 1234},
		{"tree owned by another account", tree, "the tree directory is owned by another account", 1234},
		{"parent owned by another account", filepath.Dir(tree), "a parent directory of the tree directory is owned by another account", 1234},
	}
	for _, c := range cases {
		owners = map[string]int{c.path: c.uid}
		if why := bootstrapUnsafe(key, tree, data); why != c.want {
			t.Errorf("%s: got %q, want %q", c.name, why, c.want)
		}
	}
	// root owns it: fine (a package manager put it there); the server's own account too
	owners = map[string]int{key: 0, tree: 0, filepath.Dir(tree): 0}
	if why := bootstrapUnsafe(key, tree, data); why != "" {
		t.Errorf("root owned files were refused: %s", why)
	}
	// the key file's own directory is walked too
	other := t.TempDir()
	key2 := filepath.Join(other, "index.pub")
	if err := os.WriteFile(key2, []byte("k"), 0o644); err != nil {
		t.Fatal(err)
	}
	owners = map[string]int{other: 77}
	if why := bootstrapUnsafe(key2, tree, data); !strings.Contains(why, "owned by another account") {
		t.Errorf("the key's directory owned by another account: %q", why)
	}
}
