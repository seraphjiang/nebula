package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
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
			if !strings.Contains(healthzBody(t, s), `"bootstrap":"skipped"`) {
				t.Fatalf("healthz does not list the bootstrap as skipped: %s", healthzBody(t, s))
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
		if strings.Contains(healthzBody(t, s), "bootstrap") {
			t.Fatalf("healthz lists a bootstrap note for a good tree: %s", healthzBody(t, s))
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
