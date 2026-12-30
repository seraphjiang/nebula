package center

import (
	"context"
	"testing"
)

// R143-02: removing a person empties the name and contact of their publisher profile and suspends it; the publisher and its keys stay.
func TestEraseUserEmptiesThePublisherProfile(t *testing.T) {
	e := newEnv(t)
	e.join("pat", "pubpat")
	e.join("quinn", "pubquinn")
	bound := e.invite("pat")
	_ = bound
	if err := e.s.EraseUser(context.Background(), "T", "pat"); err != nil {
		t.Fatal(err)
	}
	var name, contact, status string
	var keys int
	row := func(user string) {
		if err := e.s.db.QueryRow(`SELECT display_name, contact, status FROM publishers WHERE user_id=?`, user).Scan(&name, &contact, &status); err != nil {
			t.Fatal(err)
		}
	}
	row("pat")
	if name != "(removed)" || contact != "" || status != "suspended" {
		t.Errorf("profile after erasure: %q %q %q", name, contact, status)
	}
	_ = e.s.db.QueryRow(`SELECT COUNT(*) FROM publisher_keys`).Scan(&keys)
	if keys < 2 {
		t.Errorf("publisher keys were removed: %d", keys)
	}
	row("quinn")
	if name == "(removed)" || contact == "" {
		t.Errorf("another person's profile changed: %q %q", name, contact)
	}
	var n int
	_ = e.s.db.QueryRow(`SELECT COUNT(*) FROM invites WHERE bound_user='pat'`).Scan(&n)
	if n != 0 {
		t.Error("an invite is still bound to the removed person")
	}
}
