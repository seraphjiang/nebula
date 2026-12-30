package auth

import (
	"context"
	"errors"
	"sync"
	"testing"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/tenant"
)

// R157-01: the lock check, the password check and the failure count used to be three steps, so parallel wrong passwords all passed the check
// before the first one was counted. A try is now taken before the hash is checked: however many run at once, at most five wrong passwords are
// ever checked in a window and the rest are refused as locked.

func TestParallelWrongSignInsCheckAtMostFive(t *testing.T) {
	e := newEnv(t, opts{})
	e.adminSession()
	for _, user := range []string{"root", "nobody-here"} { // a known and an unknown name behave alike
		var wg sync.WaitGroup
		var mu sync.Mutex
		checked, locked := 0, 0
		for i := 0; i < 60; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := e.s.Login(context.Background(), "acme", user, "wrong")
				var le lockedError
				mu.Lock()
				defer mu.Unlock()
				switch {
				case errors.As(err, &le):
					locked++
				case errors.Is(err, errBadLogin):
					checked++
				default:
					t.Errorf("%s: %v", user, err)
				}
			}()
		}
		wg.Wait()
		if checked != 5 || locked != 55 {
			t.Fatalf("%s: %d wrong passwords were checked, %d refused (want 5 and 55)", user, checked, locked)
		}
	}
}

func TestParallelWrongStepUpsCheckAtMostFive(t *testing.T) {
	e := newEnv(t, opts{})
	e.adminSession()
	p := tenant.Principal{TenantID: "acme", UserID: e.userID("root")}
	var wg sync.WaitGroup
	var mu sync.Mutex
	checked, locked := 0, 0
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := e.s.ConfirmPassword(context.Background(), p, "wrong")
			var ae *apierr.Error
			mu.Lock()
			defer mu.Unlock()
			switch {
			case errors.As(err, &ae) && ae.Status == 403:
				checked++
			case errors.As(err, &ae) && ae.Status == 429:
				locked++
			default:
				t.Errorf("unexpected: %v", err)
			}
		}()
	}
	wg.Wait()
	if checked != 5 || locked != 55 {
		t.Fatalf("%d wrong passwords were checked, %d refused (want 5 and 55)", checked, locked)
	}
}

// A correct password is not lost among wrong ones in flight: while fewer than five tries are used, it still signs in and confirms, and it gives
// its try back (the counter starts again).
func TestCorrectPasswordWorksAmongParallelWrongOnes(t *testing.T) {
	e := newEnv(t, opts{})
	e.adminSession()
	p := tenant.Principal{TenantID: "acme", UserID: e.userID("root")}
	var wg sync.WaitGroup
	var okLogin, okStep bool
	for i := 0; i < 3; i++ { // three wrong ones plus the right one: four tries, under the limit
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = e.s.Login(context.Background(), "acme", "root", "wrong") }()
		go func() { defer wg.Done(); _ = e.s.ConfirmPassword(context.Background(), p, "wrong") }()
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err := e.s.Login(context.Background(), "acme", "root", adminPW)
		okLogin = err == nil
	}()
	go func() { defer wg.Done(); okStep = e.s.ConfirmPassword(context.Background(), p, adminPW) == nil }()
	wg.Wait()
	if !okLogin || !okStep {
		t.Fatalf("a correct password was refused among wrong ones: sign-in %v, step-up %v", okLogin, okStep)
	}
}

// The step-up lock and the sign-in lock stay apart under load.
func TestParallelStepUpFailuresDoNotLockSignIn(t *testing.T) {
	e := newEnv(t, opts{})
	e.adminSession()
	p := tenant.Principal{TenantID: "acme", UserID: e.userID("root")}
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = e.s.ConfirmPassword(context.Background(), p, "wrong") }()
	}
	wg.Wait()
	if _, err := e.s.Login(context.Background(), "acme", "root", adminPW); err != nil {
		t.Fatalf("sign-in after a step-up burst: %v", err)
	}
}
