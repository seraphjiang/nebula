package main

import "testing"

// X34.2b through the real binary: the routes are mounted, authorized and refuse what they must. Channel types come from installed extensions
// (none ship yet: the webhook type is X34.4a), so the full send path is covered by the service tests in core/server/notify.
func TestNotifyRoutesEndToEnd(t *testing.T) {
	s := startAuthzServerEnv(t, "NEBULA_SERVICEIDENTITY_LEVEL=open")
	adminA, viewerA, adminB := s.Login("admin", "ta"), s.Login("viewer", "ta"), s.Login("admin", "tb")
	body := map[string]any{"name": "Ops webhook", "type": "nebula.notify.webhook", "host": "hooks.example.com"}

	// the list is empty and open to a reader of the type; nobody sees another tenant's channels
	s.mustStatus(t, "list", s.Do("GET", "/v1/notify/channels", adminA, nil), 200)
	if l := items(s.Do("GET", "/v1/notify/channels", adminB, nil)); len(l) != 0 {
		t.Fatalf("tenant B lists %v", l)
	}
	// create: only an administrator with a session, and only a type that an installed extension provides
	s.mustStatus(t, "viewer create", s.Do("POST", "/v1/notify/channels", viewerA, body), 403)
	tok, _ := s.MintToken(adminA, "admin")
	s.mustStatus(t, "token create", s.Do("POST", "/v1/notify/channels", tok, body), 403)
	s.mustStatus(t, "unknown type", s.Do("POST", "/v1/notify/channels", adminA, body), 422)
	s.mustStatus(t, "extra field", s.Do("POST", "/v1/notify/channels", adminA, map[string]any{"name": "Ops webhook", "type": "x", "state": "active"}), 422)
	// a channel id that does not exist is hidden, in every tenant
	const missing = "nc_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, c := range []struct{ m, p string }{{"GET", ""}, {"DELETE", ""}, {"POST", "/test"}, {"POST", "/state"}, {"POST", "/review"}} {
		var b any
		switch c.p {
		case "/state":
			b = map[string]any{"action": "disable"}
		case "/review":
			b = map[string]any{"expectHash": "x"}
		}
		if r := s.Do(c.m, "/v1/notify/channels/"+missing+c.p, adminA, b); r.Status != 404 {
			t.Errorf("%s %s: %d %s", c.m, c.p, r.Status, r.Raw)
		}
	}
	s.mustStatus(t, "secret on a missing channel", s.Do("PUT", "/v1/notify/channels/"+missing+"/secrets/target", adminA, map[string]any{"value": "https://hooks.example.com/x"}), 404)
	// sending needs the notify:send scope, which neither a session administrator nor a token with admin has
	send := map[string]any{"template": "test", "target": map[string]any{"channel": missing}, "idempotencyKey": "k1", "purpose": "channel.test"}
	s.mustStatus(t, "admin send", s.Do("POST", "/v1/notify/send", adminA, send), 403)
	s.mustStatus(t, "admin token send", s.Do("POST", "/v1/notify/send", tok, send), 403)
	s.mustStatus(t, "delivery that does not exist", s.Do("GET", "/v1/notify/deliveries/nd_aaaaaaaaaaaaaaaaaaaaaaaaaa", adminA, nil), 404)
}
