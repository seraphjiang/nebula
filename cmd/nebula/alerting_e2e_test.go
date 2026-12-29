package main

import "testing"

// X34.2d-1 through the real binary: the routes are mounted, authorized and refuse what they must. The full lifecycle is covered by the
// service tests in core/server/alerting.
func TestAlertingRoutesEndToEnd(t *testing.T) {
	s := startAuthzServerEnv(t, "NEBULA_SERVICEIDENTITY_LEVEL=open")
	adminA, viewerA, adminB := s.Login("admin", "ta"), s.Login("viewer", "ta"), s.Login("admin", "tb")
	s.mustStatus(t, "list groups", s.Do("GET", "/v1/alerting/groups", adminA, nil), 200)
	if l := items(s.Do("GET", "/v1/alerting/groups", adminB, nil)); len(l) != 0 {
		t.Fatalf("tenant B lists %v", l)
	}
	if r := s.Do("POST", "/v1/alerting/groups", viewerA, map[string]any{"name": "Core checks", "interval": "1m", "identity": "x"}); r.Status != 403 {
		t.Errorf("viewer create group: %d %s", r.Status, r.Raw)
	}
	const missing, missingR = "ag_aaaaaaaaaaaaaaaaaaaaaaaaaa", "ar_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, p := range []string{"/v1/alerting/groups/" + missing, "/v1/alerting/rules/" + missingR, "/v1/alerting/rules/" + missingR + "/instances", "/v1/alerting/rules/" + missingR + "/history"} {
		if r := s.Do("GET", p, adminA, nil); r.Status != 404 {
			t.Errorf("GET %s: %d %s", p, r.Status, r.Raw)
		}
	}
	if r := s.Do("POST", "/v1/alerting/groups/"+missing+"/approve", adminA, map[string]any{"hash": "x"}); r.Status != 404 {
		t.Errorf("approve missing: %d %s", r.Status, r.Raw)
	}
	tok, _ := s.MintToken(adminA, "admin")
	if r := s.Do("POST", "/v1/alerting/groups/"+missing+"/approve", tok, map[string]any{"hash": "x"}); r.Status != 403 {
		t.Errorf("token approve: %d %s", r.Status, r.Raw)
	}

	// X34.2d-2: silences, pauses and the routing policy
	s.mustStatus(t, "list silences", s.Do("GET", "/v1/alerting/silences", adminA, nil), 200)
	const missingS = "as_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	s.mustStatus(t, "missing silence", s.Do("GET", "/v1/alerting/silences/"+missingS, adminA, nil), 404)
	s.mustStatus(t, "expire missing silence", s.Do("DELETE", "/v1/alerting/silences/"+missingS, adminA, nil), 404)
	s.mustStatus(t, "viewer silence", s.Do("POST", "/v1/alerting/silences", viewerA, map[string]any{"ruleIds": []string{missingR}, "reason": "maintenance", "endsAt": "2099-01-01T00:00:00Z"}), 403)
	s.mustStatus(t, "pause missing group", s.Do("POST", "/v1/alerting/groups/"+missing+"/pause", adminA, map[string]any{"reason": "maintenance", "until": "2099-01-01T00:00:00Z"}), 404)
	s.mustStatus(t, "resume missing group", s.Do("POST", "/v1/alerting/groups/"+missing+"/resume", adminA, nil), 404)
	pol := s.Do("GET", "/v1/alerting/policy", adminA, nil)
	s.mustStatus(t, "policy", pol, 200)
	s.mustStatus(t, "viewer policy", s.Do("GET", "/v1/alerting/policy", viewerA, nil), 403)
	// R94-03: the routing policy needs the administrator right to read, not alerts:read: a token of an administrator with only read or write scopes is refused
	for _, sc := range []string{"read", "write"} {
		at, _ := s.MintToken(adminA, sc)
		s.mustStatus(t, "policy with only "+sc, s.Do("GET", "/v1/alerting/policy", at, nil), 403)
		s.mustStatus(t, "policy versions with only "+sc, s.Do("GET", "/v1/alerting/policy/versions", at, nil), 403)
	}
	s.mustStatus(t, "viewer policy versions", s.Do("GET", "/v1/alerting/policy/versions", viewerA, nil), 403)
	s.mustStatus(t, "admin policy versions", s.Do("GET", "/v1/alerting/policy/versions", adminA, nil), 200)
	banner := map[string]any{"receivers": []any{map[string]any{"id": "banner"}}, "routes": []any{}, "default": "banner"}
	s.mustStatus(t, "token writes the policy", s.Do("PUT", "/v1/alerting/policy", tok, banner), 403)
	s.mustStatus(t, "viewer dry run", s.Do("POST", "/v1/alerting/policy/dry-run", viewerA, banner), 403)
	s.mustStatus(t, "dry run", s.Do("POST", "/v1/alerting/policy/dry-run", adminA, banner), 200)
	s.mustStatus(t, "token system silence", s.Do("POST", "/v1/alerting/system-silence", tok, map[string]any{"reason": "maintenance", "until": "2099-01-01T00:00:00Z"}), 403)
	s.mustStatus(t, "system silence over four hours", s.Do("POST", "/v1/alerting/system-silence", adminA, map[string]any{"reason": "maintenance", "until": "2099-01-01T00:00:00Z"}), 422)
}
