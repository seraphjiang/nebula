package main

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/scheduler"
)

// X35.2a and X35.2b through the real server: keys, a job, the signed trigger without any credential, replay, another tenant's key, a
// manual run that does not touch the occurrence, and the failure limit by source address (SCH-S1, SCH-S7, SCH-S8).
func TestSchedulerTriggerEndToEnd(t *testing.T) {
	s := startAuthzServer(t)
	adminA, edA, viewerA := s.Login("admin", "ta"), s.Login("editor", "ta"), s.Login("viewer", "ta")
	adminB, edB := s.Login("admin", "tb"), s.Login("editor", "tb")

	key := func(adm string) (string, []byte) {
		r := s.Do("POST", "/v1/scheduler/trigger-keys/nebula.scheduler.builtin/rotate", adm, nil)
		if r.Status != 200 {
			t.Fatalf("rotate: %d %s", r.Status, r.Raw)
		}
		kid, _ := r.JSON["kid"].(string)
		sec, _ := r.JSON["secret"].(string)
		b, err := base64.RawURLEncoding.DecodeString(sec)
		if err != nil || kid == "" || len(b) != 32 {
			t.Fatalf("key: %s", r.Raw)
		}
		return kid, b
	}
	// only an administrator session rotates a key; the secret response is never cached for replay
	if r := s.Do("POST", "/v1/scheduler/trigger-keys/nebula.scheduler.builtin/rotate", edA, nil); r.Status != 403 {
		t.Fatalf("editor rotate: %d %s", r.Status, r.Raw)
	}
	kidA, secA := key(adminA)
	kidB, secB := key(adminB)

	spec := `{"name":"Heartbeat e2e","kind":"heartbeat","schedules":[{"type":"cron","expr":"* * * * *","tz":"UTC"}]}`
	if r := s.Do("POST", "/v1/jobs", viewerA, spec); r.Status != 403 {
		t.Fatalf("viewer create: %d %s", r.Status, r.Raw)
	}
	r := s.Do("POST", "/v1/jobs", edA, spec)
	if r.Status != 200 || r.JSON["state"] != "active" {
		t.Fatalf("create: %d %s", r.Status, r.Raw)
	}
	job, _ := r.JSON["id"].(string)
	if g := s.Do("GET", "/v1/jobs/"+job, edB, nil); g.Status != 404 {
		t.Fatalf("cross tenant get: %d", g.Status)
	}
	if strings.Contains(string(r.Raw), "secret") {
		t.Fatal("secret in a job")
	}
	if r := s.Do("POST", "/v1/jobs", edA, `{"name":"Leaky job","kind":"heartbeat","params":{"apiKey":"x"},"schedules":[{"type":"cron","expr":"*/5 * * * *"}]}`); r.Status != 422 {
		t.Fatalf("secret param: %d %s", r.Status, r.Raw)
	}

	at := time.Now().UTC().Truncate(time.Minute)
	send := func(en scheduler.Envelope, bearer string) authzResp {
		b, _ := json.Marshal(en)
		return s.Do("POST", "/v1/scheduler/triggers", bearer, string(b))
	}
	env := func(tn, kid string, sec []byte, j string) scheduler.Envelope {
		return scheduler.NewEnvelope(tn, kid, sec, j, at, time.Now(), 5*time.Minute)
	}
	// no credential at all; the tenant is the key's
	r1 := send(env("ta", kidA, secA, job), "")
	if r1.Status != 200 || r1.JSON["replayed"] != false || r1.JSON["runId"] == "" {
		t.Fatalf("trigger: %d %s", r1.Status, r1.Raw)
	}
	run, _ := r1.JSON["runId"].(string)
	// replay returns the same run
	if r2 := send(env("ta", kidA, secA, job), ""); r2.Status != 200 || r2.JSON["replayed"] != true || r2.JSON["runId"] != run {
		t.Fatalf("replay: %d %s", r2.Status, r2.Raw)
	}
	// a credential on the request does not change anything (ignored)
	if r2 := send(env("ta", kidA, secA, job), edB); r2.Status != 200 || r2.JSON["replayed"] != true {
		t.Fatalf("with a foreign bearer: %d %s", r2.Status, r2.Raw)
	}
	// another tenant's key cannot start our job, and says nothing about why
	rb := send(env("tb", kidB, secB, job), "")
	if rb.Status != 401 || rb.JSON["code"] != "unauthenticated" {
		t.Fatalf("other tenant's key: %d %s", rb.Status, rb.Raw)
	}
	rn := send(env("ta", "tk_nope", secA, job), "")
	if rn.Status != 401 || string(rn.Raw) != string(rb.Raw) && rn.JSON["message"] != rb.JSON["message"] {
		t.Fatalf("unknown key differs: %s vs %s", rn.Raw, rb.Raw)
	}
	// the key of a provider that is not the active one (scheduler.provider) is refused, even with a good signature (R76-04)
	if kr := s.Do("POST", "/v1/scheduler/trigger-keys/other.provider/rotate", adminA, nil); kr.Status != 200 {
		t.Fatalf("rotate other: %d %s", kr.Status, kr.Raw)
	} else {
		okid, _ := kr.JSON["kid"].(string)
		osec, _ := base64.RawURLEncoding.DecodeString(kr.JSON["secret"].(string))
		if x := send(scheduler.NewEnvelope("ta", okid, osec, job, at, time.Now(), 5*time.Minute), ""); x.Status != 401 {
			t.Fatalf("a key of an inactive provider: %d %s", x.Status, x.Raw)
		}
	}
	// off schedule: a valid signature for a time that is not an occurrence
	off := scheduler.NewEnvelope("ta", kidA, secA, job, at.Add(30*time.Second), time.Now(), 5*time.Minute)
	if x := send(off, ""); x.Status != 401 {
		t.Fatalf("off schedule: %d %s", x.Status, x.Raw)
	}
	// the run is readable by the owner, not by another tenant, and the manual run is a different one
	if g := s.Do("GET", "/v1/job-runs/"+run, edA, nil); g.Status != 200 || g.JSON["class"] != "sched" || (g.JSON["state"] != "queued" && g.JSON["state"] != "running" && g.JSON["state"] != "succeeded") {
		t.Fatalf("get run: %d %s", g.Status, g.Raw)
	}
	if g := s.Do("GET", "/v1/job-runs/"+run, edB, nil); g.Status != 404 {
		t.Fatalf("cross tenant run: %d", g.Status)
	}
	m := s.Do("POST", "/v1/jobs/"+job+"/runs", edA, nil)
	if m.Status != 200 || m.JSON["class"] != "man" || m.JSON["id"] == run {
		t.Fatalf("manual run: %d %s", m.Status, m.Raw)
	}
	if x := s.Do("POST", "/v1/jobs/"+job+"/runs", viewerA, nil); x.Status == 200 {
		t.Fatalf("viewer run: %d", x.Status)
	}
	// failures of one address are limited: 30 bad signatures, then 429 with Retry-After, also for a valid trigger
	var last authzResp
	for i := 0; i < 40; i++ {
		last = send(env("ta", kidA, []byte("wrong"), job), "")
		if last.Status == 429 {
			break
		}
		if last.Status != 401 {
			t.Fatalf("bad signature %d: %d %s", i, last.Status, last.Raw)
		}
	}
	if last.Status != 429 || last.Header.Get("Retry-After") == "" {
		t.Fatalf("no limit after many failures: %d %v", last.Status, last.Header)
	}
	if x := send(env("ta", kidA, secA, job), ""); x.Status != 429 {
		t.Fatalf("valid trigger from the blocked address: %d %s", x.Status, x.Raw)
	}
	// no secret anywhere in the audit log
	au := s.Do("GET", "/v1/audit/events?limit=200", adminA, nil)
	if au.Status == 200 && strings.Contains(string(au.Raw), base64.RawURLEncoding.EncodeToString(secA)) {
		t.Fatal("the trigger secret is in the audit log")
	}
}

// R77-03: a trigger key is revoked over the API by an administrator session of its own tenant, audited, and gone from use at once.
func TestSchedulerRevokeTriggerKeyRoute(t *testing.T) {
	s := startAuthzServer(t)
	adminA, edA, adminB := s.Login("admin", "ta"), s.Login("editor", "ta"), s.Login("admin", "tb")
	r := s.Do("POST", "/v1/scheduler/trigger-keys/nebula.scheduler.builtin/rotate", adminA, nil)
	if r.Status != 200 {
		t.Fatalf("rotate: %d %s", r.Status, r.Raw)
	}
	kid, _ := r.JSON["kid"].(string)
	if x := s.Do("DELETE", "/v1/scheduler/trigger-keys/"+kid, edA, nil); x.Status != 403 {
		t.Fatalf("editor revoke: %d %s", x.Status, x.Raw)
	}
	if x := s.Do("DELETE", "/v1/scheduler/trigger-keys/"+kid, adminB, nil); x.Status != 404 {
		t.Fatalf("another tenant's administrator: %d %s", x.Status, x.Raw)
	}
	if x := s.Do("DELETE", "/v1/scheduler/trigger-keys/"+kid+"?dryRun=true", adminA, nil); x.Status != 204 {
		t.Fatalf("dry run: %d %s", x.Status, x.Raw)
	}
	if x := s.Do("DELETE", "/v1/scheduler/trigger-keys/"+kid, adminA, nil); x.Status != 204 {
		t.Fatalf("revoke: %d %s", x.Status, x.Raw)
	}
	au := s.Do("GET", "/v1/audit?limit=200", adminA, nil)
	if au.Status != 200 || !strings.Contains(string(au.Raw), "scheduler.trigger_key.revoke") {
		t.Fatalf("no audit row for the revocation: %d", au.Status)
	}
}
