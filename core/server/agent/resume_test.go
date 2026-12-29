package agent

import (
	"bufio"
	"bytes"
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// resume opens GET /events with Last-Event-ID (empty: none).
func (e *env) resume(token, sid, last string) (*stream, int, string) {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/v1/agent/sessions/"+sid+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if last != "" {
		req.Header.Set("Last-Event-ID", last)
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { cancel(); r.Body.Close() })
	return &stream{t: e.t, body: r.Body, br: bufio.NewReader(r.Body), cancel: cancel, Status: r.StatusCode}, r.StatusCode, r.Header.Get("Content-Type")
}

// M2b.6: a second stream replays what came after Last-Event-ID and follows the run to its end.
func TestResumeReplaysAfterLastEventID(t *testing.T) {
	fake := &Scripted{Steps: []Step{{Calls: []ToolCall{installCall("c1")}}, {Text: "done now"}}}
	e := newEnv(t, fake)
	sid := e.newSession("admin-a")
	st := e.send("admin-a", sid, "install")
	aid := st.until("approval_request")["approvalId"].(string)
	seen := len(st.Events) // events are numbered 1..n
	full, status, ct := e.resume("admin-a", sid, "")
	if status != 200 || ct != "text/event-stream" {
		t.Fatalf("%d %s", status, ct)
	}
	for i := 0; i < seen; i++ {
		full.next()
	}
	if full.Events[seen-1]["type"] != "approval_request" {
		t.Fatalf("without Last-Event-ID everything is replayed: %s", full.types())
	}
	tail, _, _ := e.resume("admin-a", sid, strconv.Itoa(seen))
	e.want(e.resolve("admin-a", sid, aid, "approve", ""), 204, "")
	evs := tail.all()
	if len(evs) == 0 || evs[len(evs)-1]["type"] != "done" || len(find(evs, "approval_request")) != 0 {
		t.Fatalf("only the events after the id: %s", tail.types())
	}
	st.all()
	if len(evs) != len(st.Events)-seen {
		t.Errorf("the resumed tail and the first stream agree: %d vs %d", len(evs), len(st.Events)-seen)
	}
}

func TestResumeIsOwnerOnlyAndNeedsARun(t *testing.T) {
	fake := &Scripted{Steps: []Step{{Text: "hi"}}}
	e := newEnv(t, fake)
	sid := e.newSession("user-a")
	e.want(e.do("GET", "/v1/agent/sessions/"+sid+"/events", "user-a", nil), 409, "no_active_run")
	if r := e.do("GET", "/v1/agent/sessions/"+sid+"/events", "user2-a", nil); r.Status != 404 && r.Status != 403 {
		t.Fatalf("another user: %d %s", r.Status, r.Raw)
	}
	e.want(e.do("GET", "/v1/agent/sessions/"+sid+"/events", "ro-a", nil), 403, "")
	e.want(e.do("GET", "/v1/agent/sessions/"+sid+"/events?lastEventId=x", "user-a", nil), 422, "")
}

// The run survives a lost stream for the grace period when a resume stream attaches; without one it is cancelled when the grace ends.
func TestLostStreamKeepsTheRunForTheGrace(t *testing.T) {
	fake := &Scripted{Steps: []Step{{Calls: []ToolCall{installCall("c1")}}, {Text: "ok"}}}
	e := newEnv(t, fake, func(c *Config) { c.ResumeGrace = 3 * time.Second })
	sid := e.newSession("admin-a")
	st := e.send("admin-a", sid, "install")
	aid := st.until("approval_request")["approvalId"].(string)
	seen := len(st.Events)
	st.cancel() // the connection dropped
	time.Sleep(200 * time.Millisecond)
	if e.do("GET", "/v1/agent/sessions/"+sid, "admin-a", nil).JSON["running"] != true {
		t.Fatal("the run must wait for a resume stream")
	}
	tail, _, _ := e.resume("admin-a", sid, strconv.Itoa(seen))
	e.want(e.resolve("admin-a", sid, aid, "approve", ""), 204, "")
	evs := tail.all()
	if len(evs) == 0 || evs[len(evs)-1]["type"] != "done" {
		t.Fatalf("%s", tail.types())
	}
}

func TestLostStreamWithoutResumeCancelsAfterTheGrace(t *testing.T) {
	fake := &Scripted{Steps: []Step{{Calls: []ToolCall{installCall("c1")}}, {Text: "ok"}}}
	e := newEnv(t, fake, func(c *Config) { c.ResumeGrace = 150 * time.Millisecond })
	sid := e.newSession("admin-a")
	st := e.send("admin-a", sid, "install")
	aid := st.until("approval_request")["approvalId"].(string)
	st.cancel()
	waitFor(t, func() bool { return e.do("GET", "/v1/agent/sessions/"+sid, "admin-a", nil).JSON["running"] == false })
	e.want(e.resolve("admin-a", sid, aid, "approve", ""), 409, "approval_cancelled")
	if len(e.extensionIDs("admin-a")) != 0 {
		t.Error("tool ran for a cancelled run")
	}
}

func TestResumeGapWhenTheBufferMovedOn(t *testing.T) {
	rs := newRunState(func() {}, 0, 0)
	for i := 0; i < maxFrames+10; i++ {
		rs.append("message", []byte(`{"type":"message"}`))
	}
	if _, _, ok, _, _ := rs.since(0); ok {
		t.Fatal("the first events are gone: a reader at 0 cannot be served")
	}
	out, newest, ok, _, _ := rs.since(maxFrames + 5)
	if !ok || len(out) != 5 || newest != maxFrames+10 {
		t.Fatalf("%d %d %v", len(out), newest, ok)
	}
}

// R106-03: the buffer is also capped by bytes; the oldest frames go first and a reader that needs one gets a gap.
func TestResumeBufferIsCappedByBytes(t *testing.T) {
	rs := newRunState(func() {}, 0, 0)
	big := []byte(`{"type":"tool_result","output":"` + strings.Repeat("x", 32<<10) + `"}`)
	for i := 0; i < 100; i++ { // 100 x 32 KiB = 3.2 MiB: under the cap, nothing dropped
		rs.append("tool_result", big)
	}
	if _, _, ok, _, _ := rs.since(0); !ok {
		t.Fatal("3.2 MiB fits")
	}
	for i := 0; i < 100; i++ {
		rs.append("tool_result", big)
	}
	if rs.bytes > maxFrameBytes || len(rs.frames) >= 200 {
		t.Fatalf("buffer holds %d bytes in %d frames", rs.bytes, len(rs.frames))
	}
	if _, _, ok, _, _ := rs.since(0); ok {
		t.Fatal("the first events were dropped: a reader at 0 needs them")
	}
	if out, newest, ok, _, _ := rs.since(195); !ok || len(out) != 5 || newest != 200 {
		t.Fatalf("recent events still served: %d %d %v", len(out), newest, ok)
	}
	rs.append("tool_result", bytes.Repeat([]byte("y"), 2*maxFrameBytes)) // one oversize frame is kept alone
	if len(rs.frames) != 1 {
		t.Fatalf("%d frames", len(rs.frames))
	}
}

// R106-02: ids continue across the turns of a session, so an id from an earlier turn is a 409 while the next turn runs, never a silent partial replay.
func TestStaleEventIDFromEarlierTurnIsAGap(t *testing.T) {
	fake := &Scripted{Steps: []Step{{Text: "one"}, {Calls: []ToolCall{installCall("c1")}}, {Text: "two"}}}
	e := newEnv(t, fake)
	sid := e.newSession("admin-a")
	st1 := e.send("admin-a", sid, "first")
	st1.all()
	n := len(st1.Events)
	if n < 2 {
		t.Fatalf("turn 1 has %d events", n)
	}
	st2 := e.send("admin-a", sid, "install")
	st2.until("approval_request")
	e.want(e.do("GET", "/v1/agent/sessions/"+sid+"/events?lastEventId=1", "admin-a", nil), 409, "resume_gap")
	e.want(e.do("GET", "/v1/agent/sessions/"+sid+"/events?lastEventId="+strconv.Itoa(n-1), "admin-a", nil), 409, "resume_gap")
	tail, status, _ := e.resume("admin-a", sid, "")
	if status != 200 {
		t.Fatalf("%d", status)
	}
	if tail.next()["type"] == nil {
		t.Fatal("no events")
	}
}
