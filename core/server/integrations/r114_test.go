package integrations

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"
)

// R114-01: a webhook read from the list (masked URL) and sent back is refused; the stored URL stays.
func TestMaskedWebhookURLIsNotAccepted(t *testing.T) {
	e := newEnv(t)
	rc := newReceiver(t, 200)
	full := rc.URL + "/services/T000/B000/SECRETPATH"
	e.want(putHook(e, "admin-a", "h", full, "run.*"), 200, "")
	list := e.want(e.do("GET", "/v1/webhooks", "admin-a", nil), 200, "")
	it := list.JSON["items"].([]any)[0].(map[string]any)
	back := map[string]any{"url": it["url"], "events": []string{"run.*", "x.y"}, "enabled": false}
	e.want(e.do("PUT", "/v1/webhooks/h", "admin-a", back), 422, "")
	e.want(e.do("PUT", "/v1/webhooks/h?dryRun=true", "admin-a", back), 422, "")
	back["url"] = rc.URL + "/hook?token=***"
	e.want(e.do("PUT", "/v1/webhooks/h", "admin-a", back), 422, "")
	w, err := e.svc.getWebhook(context.Background(), "A", "h")
	if err != nil || w.URL != full || !w.Enabled {
		t.Errorf("the stored webhook changed: %+v %v", w, err)
	}
	e.svc.EmitFor(context.Background(), "A", "run.done", nil)
	e.svc.RunDue(context.Background())
	if len(rc.calls()) != 1 {
		t.Error("delivery to the stored URL")
	}
}

// R114-02: the callback exchange holds the integration lock, so a revoke during the exchange cannot be followed by a stored token.
func TestRevokeWaitsForTheCallbackExchange(t *testing.T) {
	e := newEnv(t)
	p := newProvider(t)
	e.want(e.putInt("admin-a", "gh", withEnabled(authInput(p))), 200, "")
	st := e.authorize("gh", p)
	p.hold, p.entered = make(chan struct{}), make(chan struct{}, 4)
	t.Cleanup(func() {
		select {
		case <-p.hold:
		default:
			close(p.hold)
		}
	})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); e.callback(st, "code-1") }()
	<-p.entered
	done := make(chan struct{})
	go func() { defer close(done); _ = e.svc.revokeIntegration(ctxFor("A", "adm", "admin"), "gh", false) }()
	select {
	case <-done:
		t.Fatal("revoke did not wait for the exchange in flight")
	case <-time.After(150 * time.Millisecond):
	}
	close(p.hold)
	wg.Wait()
	<-done
	v, _ := e.svc.vault()
	if _, err := v.Get(ctxFor("A", "x"), secretName("gh", "token")); err == nil {
		t.Error("a token is stored after the revoke")
	}
	if in, err := e.svc.getIntegration(context.Background(), "A", "gh"); err != nil || in.Connected || in.Enabled {
		t.Errorf("%+v %v", in, err)
	}
}

// R114-03: a name that cannot exist takes no lock and queries nothing; the lock map holds only locks in use; a person who is not granted does not wait behind a refresh.
func TestLockMapIsBoundedAndTheGrantIsCheckedFirst(t *testing.T) {
	e := newEnv(t)
	p := newProvider(t)
	connect(t, e, p)
	e.want(e.putInt("admin-a", "gh", withEnabled(authInput(p))), 200, "")
	for i := 0; i < 500; i++ {
		n := "Bad_" + strconv.Itoa(i)
		if _, err := e.svc.Token(ctxFor("A", "adm", "admin"), n); err == nil {
			t.Fatal("a bad name was accepted")
		}
		if r := e.do("POST", "/v1/integrations/"+n+"/test", "admin-a", nil); r.Status != 404 && r.Status != 422 {
			t.Fatalf("%s: %d", n, r.Status)
		}
	}
	for i := 0; i < 50; i++ { // well formed names that do not exist
		_, _ = e.svc.Token(ctxFor("A", "adm", "admin"), "none-"+strconv.Itoa(i))
	}
	e.svc.mu.Lock()
	n := len(e.svc.locks)
	e.svc.mu.Unlock()
	if n != 0 {
		t.Errorf("%d lock entries are left", n)
	}
	// a refresh in flight does not delay someone who is not granted
	e.clk.Add(2 * time.Hour)
	p.hold, p.entered = make(chan struct{}), make(chan struct{}, 4)
	t.Cleanup(func() {
		select {
		case <-p.hold:
		default:
			close(p.hold)
		}
	})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _, _ = e.svc.Token(ctxFor("A", "u1", "analyst"), "gh") }()
	<-p.entered
	got := make(chan error, 1)
	go func() { _, err := e.svc.Token(ctxFor("A", "nobody", "viewer"), "gh"); got <- err }()
	select {
	case err := <-got:
		if err == nil {
			t.Error("an ungranted person got a token")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("an ungranted person waited behind the refresh")
	}
	close(p.hold)
	wg.Wait()
	e.svc.mu.Lock()
	n = len(e.svc.locks)
	e.svc.mu.Unlock()
	if n != 0 {
		t.Errorf("%d lock entries are left after the refresh", n)
	}
}
