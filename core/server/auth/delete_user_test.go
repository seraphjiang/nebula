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
