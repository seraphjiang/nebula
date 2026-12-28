package auth

import (
	"context"
	"errors"
	"testing"
)

// S-029 / R48-03: removing a user runs the erasure hooks first; a failing hook keeps the user so the removal can be retried.
func TestDeleteUserRunsErasureHooks(t *testing.T) {
	e := newEnv(t, opts{})
	ctx := context.Background()
	u, err := e.s.CreateUser(ctx, "acme", "gone", "correct horse battery 1", []string{"viewer"})
	if err != nil {
		t.Fatal(err)
	}
	var got [2]string
	fail := true
	e.s.OnUserRemoved(func(_ context.Context, tn, id string) error {
		got = [2]string{tn, id}
		if fail {
			return errors.New("boom")
		}
		return nil
	})
	if err := e.s.DeleteUser(ctx, "acme", u.ID); err == nil {
		t.Fatal("hook failure must fail the removal")
	}
	if x, _ := e.s.userByID(ctx, "acme", u.ID); x == nil {
		t.Fatal("user deleted although the erasure hook failed")
	}
	fail = false
	if err := e.s.DeleteUser(ctx, "acme", u.ID); err != nil {
		t.Fatal(err)
	}
	if got != [2]string{"acme", u.ID} {
		t.Errorf("hook got %v", got)
	}
	if x, _ := e.s.userByID(ctx, "acme", u.ID); x != nil {
		t.Error("user still present")
	}
	if err := e.s.DeleteUser(ctx, "acme", u.ID); err == nil {
		t.Error("second removal should be not found")
	}
}

// R49-10: the person's sessions are gone before the erasure hooks run (a session still valid during the hook could write an orphan row).
func TestDeleteUserEndsSessionsBeforeTheHooks(t *testing.T) {
	e := newEnv(t, opts{})
	ctx := context.Background()
	u, err := e.s.CreateUser(ctx, "acme", "gone2", "correct horse battery 1", []string{"viewer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.db.ExecContext(ctx, `INSERT INTO sessions(hash,csrf_hash,tenant_id,user_id,created_at,last_seen,expires_at) VALUES('h1','c1','acme',?,1,1,9999999999)`, u.ID); err != nil {
		t.Fatal(err)
	}
	left := -1
	e.s.OnUserRemoved(func(c context.Context, tn, id string) error {
		_ = e.s.db.QueryRowContext(c, `SELECT COUNT(*) FROM sessions WHERE tenant_id=? AND user_id=?`, tn, id).Scan(&left)
		return nil
	})
	if err := e.s.DeleteUser(ctx, "acme", u.ID); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("%d sessions were still live when the erasure hook ran", left)
	}
}

// SERVICE-IDENTITIES 7: a person is never called svc:... so an audit row or an access list cannot confuse them with a service identity
func TestUsernamesStartingWithSvcAreReserved(t *testing.T) {
	e := newEnv(t, opts{})
	for _, n := range []string{"svc:bot", "SVC:Bot", " svc:x"} {
		if _, err := e.s.CreateUser(context.Background(), "acme", n, "correct horse battery 1", []string{"viewer"}); err == nil {
			t.Errorf("%q was created", n)
		}
	}
	if _, err := e.s.CreateUser(context.Background(), "acme", "svcbot", "correct horse battery 1", []string{"viewer"}); err != nil {
		t.Fatal(err)
	}
}
