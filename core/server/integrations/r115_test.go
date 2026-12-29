package integrations

import (
	"errors"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

// R115-04: token() reads the integration again under the lock. A caller that passed the grant check and then waited behind a refresh must see a
// change made meanwhile (here: the integration was switched off) and be refused, not served from the stale copy.
func TestTokenSeesAChangeMadeWhileItWaitedForTheLock(t *testing.T) {
	e := newEnv(t)
	p := newProvider(t)
	connect(t, e, p)
	e.want(e.putInt("admin-a", "gh", withEnabled(authInput(p))), 200, "")
	e.clk.Add(2 * time.Hour) // stale: the first caller refreshes
	p.hold, p.entered = make(chan struct{}), make(chan struct{}, 4)
	t.Cleanup(func() {
		select {
		case <-p.hold:
		default:
			close(p.hold)
		}
	})
	base := len(p.grantList()) // the authorization code exchange of connect()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _, _ = e.svc.Token(ctxFor("A", "u1", "analyst"), "gh") }()
	<-p.entered // A holds the lock inside the provider call
	second := make(chan error, 1)
	go func() { _, err := e.svc.Token(ctxFor("A", "u1", "analyst"), "gh"); second <- err }() // passes the grant check, then waits for the lock
	time.Sleep(150 * time.Millisecond)
	if _, err := e.svc.db.sql.Exec(`UPDATE integrations SET enabled=0 WHERE tenant='A' AND name='gh'`); err != nil { // the change, without the lock
		t.Fatal(err)
	}
	close(p.hold)
	wg.Wait()
	select {
	case err := <-second:
		var ae *apierr.Error
		if !errors.As(err, &ae) || ae.Code != "integration_not_allowed" {
			t.Fatalf("the waiting caller was served from the stale copy: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second caller did not finish")
	}
	if got := len(p.grantList()); got != base+1 {
		t.Errorf("the provider saw %d requests, only the first refresh should reach it", got)
	}
	rows := e.aud.actions("integration.use")
	if len(rows) == 0 || rows[len(rows)-1].Detail["reason"] != "disabled" {
		t.Errorf("%+v", rows)
	}
}
