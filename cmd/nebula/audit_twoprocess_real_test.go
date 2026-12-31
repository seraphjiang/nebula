package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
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

// passesSeen counts the settled looks of the audit watch in the server's log.
func passesSeen(s *authzServer) int {
	return len(regexp.MustCompile(`"msg":"audit watch pass"[^\n]*"ready":true`).FindAllString(s.stderr.String(), -1))
}

// waitPasses waits for n more settled looks of the audit watch than there were when it was called.
func waitPasses(t *testing.T, s *authzServer, n int) {
	t.Helper()
	want := passesSeen(s) + n
	for deadline := time.Now().Add(60 * time.Second); passesSeen(s) < want; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the audit watch did not look again:\n%s", tail(s.stderr.String(), 1500))
		}
	}
}

// R160-01: a process holds the checkpoint file lock. Requests are not slowed, /healthz says degraded once the head has waited longer than
// audit.checkpoint_late_after, the administrators get audit.checkpoint_late once, and both clear after the lock is released and the head is written.
func TestAHeldCheckpointLockIsVisibleAndClearsAfterTheRelease(t *testing.T) {
	c := &chainSite{t: t, home: t.TempDir(), dir: t.TempDir(), every: "5"}
	c.extra = []string{"NEBULA_AUDIT_CHECKPOINT_LATE_AFTER=1ms", "NEBULA_AUDIT_WATCH_EVERY=50ms"}
	c.start()
	c.root = c.s.Setup("root", chainPass)
	cp := filepath.Join(c.dir, "audit.checkpoints")
	if c.healthz() != "ok" {
		t.Fatalf("healthz = %s", c.healthz())
	}
	f, err := os.OpenFile(cp, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	before := lines(cp)
	start := time.Now()
	for i := 0; lines(cp) == before && c.healthz() == "ok"; i++ { // writes until the head waits: the real condition
		if i > 60 {
			t.Fatal("the head never waited behind the held lock")
		}
		serverWrites(t, c.s, c.root, fmt.Sprintf("held%d", i), 2)
	}
	if time.Since(start) > 20*time.Second {
		t.Fatalf("requests behind a held lock took %v", time.Since(start))
	}
	// healthz becomes degraded once the 1 ms threshold has passed (the clock is the real one; the loop is on the condition)
	for deadline := time.Now().Add(30 * time.Second); c.healthz() != "degraded"; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("healthz never said degraded while the head waited")
		}
	}
	waitPasses(t, c.s, 2)
	st, unread := c.noticeStates(c.s.SignIn("root", chainPass))
	if st["audit.checkpoint_late"] != "open" || unread < 1 {
		t.Fatalf("no notice for a late checkpoint: %v unread %v", st, unread)
	}
	if n := lines(cp); n != before {
		t.Fatalf("a checkpoint was written through the held lock: %d -> %d", before, n)
	}
	// the notice is raised once: several more looks do not add rows
	waitPasses(t, c.s, 2)
	rd := c.s.Do("GET", "/v1/notices", "", nil, c.s.SignIn("root", chainPass)...)
	late := 0
	for _, it := range items(rd) {
		if it["kind"] == "audit.checkpoint_late" {
			late++
		}
	}
	if late != 1 {
		t.Fatalf("%d late notices", late)
	}
	// read, and still late for several looks: a repeat would open it unread again (R157-02), so raised once means it stays read
	for _, it := range items(rd) {
		if it["kind"] == "audit.checkpoint_late" {
			id, _ := it["id"].(string)
			c.s.mustStatus(t, "read", c.s.Do("POST", "/v1/notices/"+id+"/read", "", nil, c.s.SignIn("root", chainPass)...), 204)
		}
	}
	waitPasses(t, c.s, 3)
	if _, unread := c.noticeStates(c.s.SignIn("root", chainPass)); unread != 0 {
		t.Fatalf("the late notice came back unread while the same episode lasted: %v", unread)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	waitPasses(t, c.s, 2)
	if c.healthz() != "ok" {
		t.Fatalf("healthz after the release = %s", c.healthz())
	}
	if st, _ := c.noticeStates(c.s.SignIn("root", chainPass)); st["audit.checkpoint_late"] != "resolved" {
		t.Fatalf("the notice did not resolve: %v", st)
	}
	if lines(cp) <= before {
		t.Fatal("the kept head was not written after the release")
	}
	c.s.StopClean()
	if code, out := c.cli(); code != 0 {
		t.Fatalf("verify after the release: %d\n%s", code, out)
	}
}

// X25.p24-8: a held checkpoint lock is not "late" until a checkpoint is due. With the default audit.checkpoint_every (here 1000) a drill that holds the lock
// and writes a few rows never makes the server attempt a write, so no head waits and /healthz stays ok: nothing is behind. Once rows pass the interval the
// attempt fails on the held lock and the state turns late (the same as TestAHeldCheckpointLockIsVisibleAndClearsAfterTheRelease). docs/AUDIT.md says so.
func TestAHeldCheckpointLockWithNoCheckpointDueIsNotLate(t *testing.T) {
	c := &chainSite{t: t, home: t.TempDir(), dir: t.TempDir(), every: "1000"}
	c.extra = []string{"NEBULA_AUDIT_CHECKPOINT_LATE_AFTER=1ms", "NEBULA_AUDIT_WATCH_EVERY=50ms"}
	c.start()
	c.root = c.s.Setup("root", chainPass)
	cp := filepath.Join(c.dir, "audit.checkpoints")
	f, err := os.OpenFile(cp, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	before := lines(cp)
	for i := 0; i < 3; i++ {
		serverWrites(t, c.s, c.root, fmt.Sprintf("due%d", i), 2)
	}
	waitPasses(t, c.s, 3) // several looks of the watch, each past the 1 ms limit
	if c.healthz() != "ok" {
		t.Fatalf("healthz = %s with no checkpoint due", c.healthz())
	}
	if st, _ := c.noticeStates(c.s.SignIn("root", chainPass)); st["audit.checkpoint_late"] != "" {
		t.Fatalf("a late notice with no checkpoint due: %v", st)
	}
	if lines(cp) != before {
		t.Fatal("a checkpoint was written through the held lock")
	}
}
