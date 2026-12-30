package datasource_test

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/datasource"
)

// R27-01b: the server-side health record.

type clock struct{ ns atomic.Int64 }

func (c *clock) now() time.Time          { return time.Unix(0, c.ns.Load()).UTC() }
func (c *clock) advance(d time.Duration) { c.ns.Add(int64(d)) }

// meteredFake is a second type that bills per call.
type meteredFake struct{ *fake }

func (m meteredFake) Type() string         { return "meteredfake" }
func (m meteredFake) MeteredBackend() bool { return true }

type healthEnv struct {
	*env
	clk     *clock
	metered *fake
	opt     atomic.Value // []string
	conc    atomic.Int32
}

func newHealthEnv(t *testing.T, interval time.Duration) *healthEnv {
	t.Helper()
	h := &healthEnv{clk: &clock{}, metered: &fake{}}
	h.clk.ns.Store(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC).UnixNano())
	h.opt.Store([]string{})
	h.conc.Store(4)
	h.env = newEnv(t, func(c *datasource.Config) {
		c.Registry.Register(meteredFake{h.metered})
		c.HealthTick, c.Now = 5*time.Millisecond, h.clk.now
		c.Health = func() datasource.HealthSettings {
			return datasource.HealthSettings{Interval: interval, MaxBackoff: time.Hour, RefreshMin: 30 * time.Second, Concurrency: int(h.conc.Load()), PerTenant: 2, MeteredOptIn: h.opt.Load().([]string)}
		}
	})
	return h
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 4000; i++ {
		if f() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", what)
}

func (h *healthEnv) status(token, id string) (string, string) {
	r := h.do("GET", "/v1/datasources/health", token, nil)
	h.want(r, 200, "")
	for _, it := range r.JSON["items"].([]any) {
		m := it.(map[string]any)
		if m["id"] == id {
			reason, _ := m["reason"].(string)
			return m["status"].(string), reason
		}
	}
	return "absent", ""
}

// checkedAt is when the last probe of a datasource was recorded (the fake clock's time), or "".
func (h *healthEnv) checkedAt(token, id string) string {
	r := h.do("GET", "/v1/datasources/health", token, nil)
	h.want(r, 200, "")
	for _, it := range r.JSON["items"].([]any) {
		if m := it.(map[string]any); m["id"] == id {
			c, _ := m["checkedAt"].(string)
			return c
		}
	}
	return ""
}

func (h *healthEnv) createBad(token, name string) string {
	r := h.do("POST", "/v1/datasources", token, map[string]any{"name": name, "type": "fake", "config": map[string]any{"url": "http://bad"}, "secrets": map[string]any{"password": canary}})
	h.want(r, 201, "")
	return r.JSON["id"].(string)
}

// createWrongPassword makes a datasource whose address is fine and whose password is wrong: the case a credential replacement fixes.
func (h *healthEnv) createWrongPassword(token, name string) string {
	r := h.do("POST", "/v1/datasources", token, map[string]any{"name": name, "type": "fake", "config": map[string]any{"url": "http://good"}, "secrets": map[string]any{"password": "wrong"}})
	h.want(r, 201, "")
	return r.JSON["id"].(string)
}

func TestHealthManyReadersCauseOneProbePerInterval(t *testing.T) {
	h := newHealthEnv(t, 5*time.Minute)
	id := h.create("admin-a", "main")
	eventually(t, "first probe", func() bool { s, _ := h.status("user-a", id); return s == "ok" })
	if n := h.fake.tests.Load(); n != 1 {
		t.Fatalf("probes after the first interval: %d", n)
	}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ { // ten users open Home
		wg.Add(1)
		go func() { defer wg.Done(); h.status("user-a", id) }()
	}
	wg.Wait()
	h.clk.advance(4 * time.Minute)
	time.Sleep(60 * time.Millisecond)
	if n := h.fake.tests.Load(); n != 1 {
		t.Fatalf("reads or a sweep inside the interval caused %d probes", n)
	}
	h.clk.advance(2 * time.Minute) // past the 5 minute interval
	eventually(t, "second probe", func() bool { return h.fake.tests.Load() == 2 })
	time.Sleep(60 * time.Millisecond)
	if n := h.fake.tests.Load(); n != 2 {
		t.Fatalf("one probe per interval, got %d", n)
	}
}

func TestHealthReadsAndProbesWriteNoAudit(t *testing.T) {
	h := newHealthEnv(t, 5*time.Minute)
	id := h.create("admin-a", "main")
	before := len(h.aud.ev)
	eventually(t, "probe", func() bool { s, _ := h.status("user-a", id); return s == "ok" })
	h.do("GET", "/v1/datasources/health", "ro-a", nil)
	h.aud.mu.Lock()
	defer h.aud.mu.Unlock()
	if len(h.aud.ev) != before {
		t.Fatalf("health reads or probes wrote audit events: %+v", h.aud.ev[before:])
	}
}

func TestHealthFailingDatasourceBacksOffAndNeverLeaksTheSecret(t *testing.T) {
	h := newHealthEnv(t, 5*time.Minute)
	id := h.createBad("admin-a", "broken")
	eventually(t, "first failure", func() bool { s, _ := h.status("user-a", id); return s == "error" })
	firstAt := h.checkedAt("user-a", id)
	r := h.do("GET", "/v1/datasources/health", "user-a", nil)
	if string(r.Raw) == "" || contains(string(r.Raw), canary) {
		t.Fatalf("health leaks the credential: %s", r.Raw)
	}
	h.clk.advance(6 * time.Minute) // longer than the interval, shorter than the 15 minute failure floor
	time.Sleep(60 * time.Millisecond)
	if n := h.fake.tests.Load(); n != 1 {
		t.Fatalf("a failing credential was probed again after 6 minutes: %d", n)
	}
	h.clk.advance(10 * time.Minute) // 16 minutes since the failure
	eventually(t, "second try", func() bool { return h.fake.tests.Load() == 2 })
	// The probe is counted when it starts but its failure (and so the 30 minute wait) is stamped when it ends: on a loaded machine the
	// clock must not move before that, or the wait would run from a later time than the test assumes.
	eventually(t, "second failure recorded", func() bool { c := h.checkedAt("user-a", id); return c != "" && c != firstAt })
	h.clk.advance(16 * time.Minute) // the wait after the second failure is 30 minutes
	time.Sleep(60 * time.Millisecond)
	if n := h.fake.tests.Load(); n != 2 {
		t.Fatalf("backoff did not grow: %d probes", n)
	}
	h.clk.advance(15 * time.Minute)
	eventually(t, "third try", func() bool { return h.fake.tests.Load() == 3 })
}

func contains(s, sub string) bool {
	return len(sub) > 0 && (len(s) >= len(sub)) && indexOf(s, sub) >= 0
}
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestHealthMeteredTypesAreNeverProbedUnlessOptedIn(t *testing.T) {
	h := newHealthEnv(t, 5*time.Minute)
	r := h.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "billed", "type": "meteredfake", "config": map[string]any{"url": "http://x"}, "secrets": map[string]any{"password": canary}})
	h.want(r, 201, "")
	id := r.JSON["id"].(string)
	other := h.create("admin-a", "plain")
	eventually(t, "the plain one is probed", func() bool { s, _ := h.status("user-a", other); return s == "ok" })
	time.Sleep(60 * time.Millisecond)
	if st, why := h.status("user-a", id); st != "skipped" || why != "metered" {
		t.Fatalf("status %s %s", st, why)
	}
	if n := h.metered.tests.Load(); n != 0 {
		t.Fatalf("a metered backend was called %d times without opt-in", n)
	}
	h.opt.Store([]string{"meteredfake"})
	eventually(t, "opted in", func() bool { s, _ := h.status("user-a", id); return s == "ok" && h.metered.tests.Load() == 1 })
}

func TestHealthTenantsAreIsolated(t *testing.T) {
	h := newHealthEnv(t, 5*time.Minute)
	id := h.create("admin-a", "a-main")
	eventually(t, "probe", func() bool { s, _ := h.status("user-a", id); return s == "ok" })
	if s, _ := h.status("admin-b", id); s != "absent" {
		t.Fatalf("tenant B sees tenant A's datasource health: %s", s)
	}
	if r := h.do("GET", "/v1/datasources/health", "admin-b", nil); len(r.JSON["items"].([]any)) != 0 {
		t.Fatalf("%s", r.Raw)
	}
	// a datasource hidden from a token by its allowlist is hidden from the health list too
	if s, _ := h.status("tok-none", id); s != "absent" {
		t.Fatalf("allowlist ignored: %s", s)
	}
	// tenant B refreshing neither probes nor is rate limited by tenant A's refresh
	h.want(h.do("POST", "/v1/datasources/health/refresh", "admin-a", nil), 200, "")
	h.want(h.do("POST", "/v1/datasources/health/refresh", "admin-b", nil), 200, "")
}

func TestHealthRefreshIsAdminOnlyAndRateLimited(t *testing.T) {
	h := newHealthEnv(t, 0) // background probe off
	id := h.create("admin-a", "main")
	time.Sleep(50 * time.Millisecond)
	if st, _ := h.status("user-a", id); st != "unknown" || h.fake.tests.Load() != 0 {
		t.Fatalf("with health_interval 0 nothing is probed on its own: %s, %d", st, h.fake.tests.Load())
	}
	h.want(h.do("POST", "/v1/datasources/health/refresh", "user-a", nil), 403, "")
	h.want(h.do("POST", "/v1/datasources/health/refresh?dryRun=true", "admin-a", nil), 200, "")
	if h.fake.tests.Load() != 0 {
		t.Fatal("dryRun probed")
	}
	h.want(h.do("POST", "/v1/datasources/health/refresh", "admin-a", nil), 200, "")
	eventually(t, "refresh probe", func() bool { s, _ := h.status("user-a", id); return s == "ok" })
	r := h.do("POST", "/v1/datasources/health/refresh", "admin-a", nil)
	h.want(r, 429, "rate_limited")
	if h.fake.tests.Load() != 1 {
		t.Fatalf("a rate limited refresh probed: %d", h.fake.tests.Load())
	}
	h.clk.advance(31 * time.Second)
	h.want(h.do("POST", "/v1/datasources/health/refresh", "admin-a", nil), 200, "")
	eventually(t, "second refresh probe", func() bool { return h.fake.tests.Load() == 2 })
}

func TestHealthConcurrencyIsCapped(t *testing.T) {
	h := newHealthEnv(t, 5*time.Minute)
	h.conc.Store(2)
	h.fake.testDelay.Store(int64(40 * time.Millisecond))
	var ids []string
	for i := 0; i < 6; i++ {
		ids = append(ids, h.create("admin-a", fmt.Sprintf("ds%d", i)))
	}
	eventually(t, "all probed", func() bool { return h.fake.tests.Load() == 6 })
	if m := h.fake.maxTest.Load(); m > 2 {
		t.Fatalf("%d probes ran at once with a cap of 2", m)
	}
	_ = ids
}

func TestHealthFollowsEditAndDelete(t *testing.T) {
	h := newHealthEnv(t, 5*time.Minute)
	id := h.createBad("admin-a", "broken")
	eventually(t, "failure", func() bool { s, _ := h.status("user-a", id); return s == "error" })
	// fixing the connection settings makes it due at once, not after the failure floor
	h.want(h.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"config": map[string]any{"url": "http://good"}, "secrets": map[string]any{"password": canary}}), 200, "")
	eventually(t, "reprobed after the edit", func() bool { s, _ := h.status("user-a", id); return s == "ok" })
	h.want(h.do("DELETE", "/v1/datasources/"+id, "admin-a", nil), 204, "")
	if s, _ := h.status("user-a", id); s != "absent" {
		t.Fatalf("deleted datasource still listed: %s", s)
	}
}

// R28-01: a reader sees a stable code and a generic sentence; only an administrator gets the connector's detail (which may name addresses).
func TestHealthErrorDetailIsForAdminsOnly(t *testing.T) {
	h := newHealthEnv(t, 5*time.Minute)
	leak := "dial tcp 10.0.3.7:9200: destination 10.0.3.7 is private (db-internal.corp)"
	h.fake.failMsg.Store(&leak)
	id := h.createWrongPassword("admin-a", "broken")
	eventually(t, "failure", func() bool { s, _ := h.status("user-a", id); return s == "error" })
	item := func(token string) map[string]any {
		r := h.do("GET", "/v1/datasources/health", token, nil)
		for _, it := range r.JSON["items"].([]any) {
			if m := it.(map[string]any); m["id"] == id {
				return m
			}
		}
		t.Fatal("datasource missing")
		return nil
	}
	u := item("user-a")
	if u["reason"] != "failed" || u["message"] == "" {
		t.Fatalf("reader should get a stable code and a generic message: %v", u)
	}
	for _, bad := range []string{"10.0.3.7", "db-internal", "dial tcp"} {
		if m, _ := u["message"].(string); contains(m, bad) {
			t.Fatalf("reader sees %q in %q", bad, m)
		}
	}
	if a, _ := item("admin-a")["message"].(string); !contains(a, "10.0.3.7") {
		t.Fatalf("admin lost the detail: %q", a)
	}
}

// R28-02: replacing only a credential (the usual fix for an auth failure) re-probes at once, however far away the backoff had put the next check.
func TestHealthCredentialReplacementReprobesAtOnce(t *testing.T) {
	h := newHealthEnv(t, 5*time.Minute)
	id := h.createWrongPassword("admin-a", "broken")
	eventually(t, "failure", func() bool { s, _ := h.status("user-a", id); return s == "error" })
	before := h.fake.tests.Load()
	h.want(h.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"secrets": map[string]any{"password": canary}}), 200, "")
	eventually(t, "reprobed after only the credential changed", func() bool { s, _ := h.status("user-a", id); return s == "ok" })
	if h.fake.tests.Load() <= before {
		t.Fatal("no new probe")
	}
}
