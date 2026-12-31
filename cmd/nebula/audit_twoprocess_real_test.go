package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// R159-06: the audit log with real second processes. A real server writes audit rows through the API while `nebula auth unlock` and `nebula audit
// verify` run as child processes of the same binary on the same data directory. Every verify must be sound, so is the last one, and the command line
// must never fork the checkpoint chain or write a row that reads as a downgrade (p69a, p69b). Two servers on one directory are legal (they share the
// data lock), so a second server writes checkpoints from its own view too: the file lock and the re-read of the last line are what keep that chain
// whole. The only waits are loops on real conditions (the checkpoint file's line count); nothing sleeps to order two processes.
//
// What this cannot force: a command that starts before the very first checkpoint (its reference would be empty). The server writes that checkpoint
// at start, before any person exists to unlock, so no real process can be in that state; that case is TestASecondWriterNamesTheCheckpointsWritten
// AfterItStarted in core/server/audit.

func cliArgs(c *chainSite, args ...string) []string {
	return append(args, "--home", c.home, "--db", filepath.Join(c.dir, "nebula.db"), "--auth-tenant", "local")
}

// runChild runs the command to its end and returns its exit code and output.
func runChild(t *testing.T, bin string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if err == nil {
		return 0, out.String()
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), out.String()
	}
	t.Fatalf("%s %v: %v", bin, args, err)
	return -1, ""
}

func (c *chainSite) verifyChild(t *testing.T) {
	t.Helper()
	code, out := runChild(t, c.s.Bin, "audit", "verify", "--home", c.home, "--db", filepath.Join(c.dir, "nebula.db"))
	if code != 0 {
		t.Fatalf("nebula audit verify = %d, not sound:\n%s", code, out)
	}
}

// serverWrites makes the server record n datasource create and delete pairs (two audit rows each) through the API.
func serverWrites(t *testing.T, s *authzServer, root []string, prefix string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("%s-%d", prefix, i)
		r := s.Do("POST", "/v1/datasources", "", map[string]any{"name": name, "type": "static", "config": map[string]any{}}, root...)
		s.mustStatus(t, "create datasource", r, 201)
		id, _ := r.JSON["id"].(string)
		s.mustStatus(t, "delete datasource", s.Do("DELETE", "/v1/datasources/"+id, "", nil, root...), 204)
	}
}

// serverUnlocks makes the server record n audit rows by unlocking a person through the API (one row each; the route writes nothing else a second
// server on the same directory would collide with: two servers on one directory are not a supported way to run, only a state the audit log must
// survive).
func serverUnlocks(t *testing.T, s *authzServer, root []string, userID string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		s.mustStatus(t, "unlock", s.Do("POST", "/v1/auth/users/"+userID+"/unlock", "", map[string]any{"password": chainPass}, root...), 200)
	}
}

func lines(path string) int {
	b, _ := os.ReadFile(path)
	return strings.Count(string(b), "\n")
}

func TestRealSecondProcessesNeverBreakTheAuditChain(t *testing.T) {
	c := &chainSite{t: t, home: t.TempDir(), dir: t.TempDir(), every: "8"}
	c.start()
	c.root = c.s.Setup("root", chainPass)
	c.s.AddUser(c.root, "ann", chainPass, "viewer")
	cp := filepath.Join(c.dir, "audit.checkpoints")
	if n := lines(cp); n < 1 {
		t.Fatalf("a server that has written rows has no checkpoint at all: %d", n) // the first one is written at start, before any person exists
	}
	bin := c.s.Bin

	// 1. The server crosses its first checkpoints before any command runs, so the command starts on a file that has several lines.
	at := lines(cp)
	for i := 0; lines(cp) < at+3; i++ { // the real condition: three more checkpoints exist
		if i > 40 {
			t.Fatalf("the server wrote no checkpoints: %d lines", lines(cp))
		}
		serverWrites(t, c.s, c.root, fmt.Sprintf("first%d", i), 3)
	}
	c.verifyChild(t)

	// 2. Many rounds: the server writes while unlock and verify children run at the same time.
	for round := 0; round < 12; round++ {
		var wg sync.WaitGroup
		errs := make(chan string, 8)
		wg.Add(3)
		go func() { defer wg.Done(); serverWrites(t, c.s, c.root, fmt.Sprintf("r%d", round), 4) }()
		go func() {
			defer wg.Done()
			if code, out := runChild(t, bin, cliArgs(c, "auth", "unlock", "ann")...); code != 0 {
				errs <- fmt.Sprintf("round %d unlock = %d\n%s", round, code, out)
			}
		}()
		go func() {
			defer wg.Done()
			if code, out := runChild(t, bin, "audit", "verify", "--home", c.home, "--db", filepath.Join(c.dir, "nebula.db")); code != 0 {
				errs <- fmt.Sprintf("round %d verify = %d\n%s", round, code, out)
			}
		}()
		wg.Wait()
		close(errs)
		for e := range errs {
			t.Fatal(e)
		}
	}
	c.verifyChild(t)

	// 3. A second server on the same directory writes rows and checkpoints from its own view of the file, while the first does, and the command line runs.
	annID := ""
	for _, u := range items(c.s.Do("GET", "/v1/auth/users", "", nil, c.root...)) {
		if u["username"] == "ann" {
			annID, _ = u["id"].(string)
		}
	}
	s2 := startRealServerAt(t, c.home, "NEBULA_DB="+filepath.Join(c.dir, "nebula.db"), "NEBULA_AUDIT_CHECKPOINT_EVERY=8")
	root2 := s2.SignIn("root", chainPass)
	before := lines(cp)
	// The two servers write different modules' databases (datasources, sign-in) so that only the audit log is shared between them; the command line
	// here is `audit verify`, which reads.
	for round := 0; round < 8; round++ {
		var wg sync.WaitGroup
		errs := make(chan string, 8)
		wg.Add(3)
		go func() { defer wg.Done(); serverWrites(t, c.s, c.root, fmt.Sprintf("a%d", round), 3) }()
		go func() { defer wg.Done(); serverUnlocks(t, s2, root2, annID, 6) }()
		go func() {
			defer wg.Done()
			if code, out := runChild(t, bin, "audit", "verify", "--home", c.home, "--db", filepath.Join(c.dir, "nebula.db")); code != 0 {
				errs <- fmt.Sprintf("two servers, round %d verify = %d\n%s", round, code, out)
			}
		}()
		wg.Wait()
		close(errs)
		for e := range errs {
			t.Fatal(e)
		}
	}
	if lines(cp) <= before {
		t.Fatal("the two servers wrote no checkpoints")
	}
	s2.StopClean()
	c.s.StopClean()
	c.verifyChild(t) // the last one, with no server running
}
