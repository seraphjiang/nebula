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
}
