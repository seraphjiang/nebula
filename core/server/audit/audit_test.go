package audit

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/corr"
	"nebula.dev/nebula/core/server/tenant"
)

func ctxFor(tn, user string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: user, Scopes: []string{"admin"}})
}

func open(t *testing.T) *Log {
	t.Helper()
	l, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func TestRecordAndQueryWithFiltersAndPaging(t *testing.T) {
	l := open(t)
	a := ctxFor("t1", "alice")
	for i := 0; i < 5; i++ {
		act := "extension.install"
		if i%2 == 1 {
			act = "extension.rollback"
		}
		if err := l.Record(a, Entry{Action: act, Target: "x" + strconv.Itoa(i), RequestID: "req-" + strconv.Itoa(i), Detail: map[string]any{"i": i}}); err != nil {
			t.Fatal(err)
		}
	}
	p, err := l.Query(a, Filter{Limit: 2})
	if err != nil || len(p.Items) != 2 || p.NextCursor == nil || p.Items[0].Target != "x4" {
		t.Fatalf("page1: %v %+v", err, p)
	}
	p2, _ := l.Query(a, Filter{Limit: 2, Cursor: *p.NextCursor})
	if len(p2.Items) != 2 || p2.Items[0].Target != "x2" {
		t.Fatalf("page2: %+v", p2.Items)
	}
	if e := p.Items[0]; e.Actor != "alice" || e.Tenant != "t1" || e.RequestID != "req-4" || e.Outcome != "ok" || string(e.Detail) != `{"i":4}` {
		t.Fatalf("fields: %+v", e)
	}
	f, _ := l.Query(a, Filter{Action: "extension.rollback"})
	if len(f.Items) != 2 {
		t.Fatalf("action filter: %d", len(f.Items))
	}
	if f, _ := l.Query(a, Filter{Actor: "bob"}); len(f.Items) != 0 {
		t.Fatal("actor filter")
	}
	if f, _ := l.Query(a, Filter{Since: time.Now().Add(time.Hour)}); len(f.Items) != 0 {
		t.Fatal("since filter")
	}
	if _, err := l.Query(a, Filter{Cursor: "abc"}); err == nil {
		t.Fatal("bad cursor accepted")
	}
	if _, err := l.Query(context.Background(), Filter{}); err == nil {
		t.Fatal("query without principal accepted")
	}
}

func TestTenantIsolation(t *testing.T) {
	l := open(t)
	l.Record(ctxFor("t1", "a"), Entry{Action: "x", Target: "secret-of-t1"})
	l.Record(ctxFor("t2", "b"), Entry{Action: "x", Target: "t2-thing"})
	l.Record(context.Background(), Entry{Action: "revocation.sync", Target: "reg"})
	p, _ := l.Query(ctxFor("t2", "b"), Filter{})
	if len(p.Items) != 1 || p.Items[0].Target != "t2-thing" {
		t.Fatalf("t2 sees: %+v", p.Items)
	}
	// even filtering on t1's target from t2 yields nothing
	if p, _ := l.Query(ctxFor("t2", "b"), Filter{Target: "secret-of-t1"}); len(p.Items) != 0 {
		t.Fatal("cross-tenant read")
	}
	if err := l.Verify(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestAppendOnlyAndTamperDetection(t *testing.T) {
	l := open(t)
	c := ctxFor("t1", "a")
	for i := 0; i < 3; i++ {
		l.Record(c, Entry{Action: "a"})
	}
	if _, err := l.db.Exec(`UPDATE audit_events SET actor = 'mallory' WHERE seq = 2`); err == nil {
		t.Fatal("UPDATE succeeded")
	}
	if _, err := l.db.Exec(`DELETE FROM audit_events WHERE seq = 2`); err == nil {
		t.Fatal("DELETE succeeded")
	}
	// someone with raw file access drops the triggers and edits a row: the chain reveals it
	l.db.Exec(`DROP TRIGGER audit_no_update`)
	l.db.Exec(`UPDATE audit_events SET actor = 'mallory' WHERE seq = 2`)
	if err := l.Verify(c); err == nil {
		t.Fatal("tampering not detected")
	}
}

func TestConcurrentRecordsKeepChainValid(t *testing.T) {
	l := open(t)
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			for j := 0; j < 10; j++ {
				l.Record(ctxFor("t", "u"), Entry{Action: "a"})
			}
			done <- struct{}{}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}
	if err := l.Verify(context.Background()); err != nil {
		t.Fatal(err)
	}
	p, _ := l.Query(ctxFor("t", "u"), Filter{Limit: 200})
	if len(p.Items) != 80 {
		t.Fatalf("got %d", len(p.Items))
	}
}

// X43.2: the correlation id of the request goes into the hashed detail and the request id falls back to the context's.
func TestRecordCarriesCorrelationID(t *testing.T) {
	l := open(t)
	ctx := corr.Detached(ctxFor("t1", "alice"))
	in := map[string]any{"k": "v"}
	if err := l.Record(ctx, Entry{Action: "x.y", Target: "t", Detail: in}); err != nil {
		t.Fatal(err)
	}
	p, err := l.Query(ctx, Filter{Limit: 5})
	if err != nil || len(p.Items) != 1 {
		t.Fatal(err, p)
	}
	ev := p.Items[0]
	var d map[string]any
	_ = json.Unmarshal(ev.Detail, &d)
	if d["correlationId"] != corr.CorrelationID(ctx) || d["k"] != "v" || ev.RequestID != corr.From(ctx).RequestID {
		t.Errorf("%+v", ev)
	}
	if _, has := in["correlationId"]; has {
		t.Error("caller's map was changed")
	}
	if err := l.Verify(ctx); err != nil {
		t.Errorf("chain: %v", err)
	}
}

// X32.2c: an entry written while serving a call made with an extension token names the extension and the token, whatever the handler put in
// its own detail, and the person is still the actor. A handler cannot name a different "via".
func TestRecordNamesTheExtensionTokenAsVia(t *testing.T) {
	l := open(t)
	ctx := corr.Detached(tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "t1", UserID: "alice", Scopes: []string{"read"}, ExtID: "acme.page", TokenID: "ext:j1"}))
	in := map[string]any{"k": "v", "via": "forged"}
	if err := l.Record(ctx, Entry{Action: "x.y", Target: "t", Detail: in}); err != nil {
		t.Fatal(err)
	}
	p, err := l.Query(ctx, Filter{Limit: 5})
	if err != nil || len(p.Items) != 1 {
		t.Fatal(err, p)
	}
	var d struct {
		K   string
		Via struct{ Extension, Token string }
	}
	_ = json.Unmarshal(p.Items[0].Detail, &d)
	if d.K != "v" || d.Via.Extension != "acme.page" || d.Via.Token != "ext:j1" || p.Items[0].Actor != "alice" {
		t.Errorf("%+v %s", p.Items[0], p.Items[0].Detail)
	}
	if in["via"] != "forged" {
		t.Error("caller's map was changed")
	}
	// An ordinary session entry carries no via.
	if err := l.Record(corr.Detached(ctxFor("t1", "alice")), Entry{Action: "x.z", Target: "t"}); err != nil {
		t.Fatal(err)
	}
	p, _ = l.Query(ctx, Filter{Action: "x.z", Limit: 5})
	if len(p.Items) != 1 || strings.Contains(string(p.Items[0].Detail), "via") {
		t.Errorf("session entry: %s", p.Items[0].Detail)
	}
}
