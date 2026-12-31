package notify

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	T "nebula.dev/nebula/core/server/authz/authztest"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/tenant"
)

type recAudit struct {
	mu   sync.Mutex
	rows []audit.Entry
	fail bool
}

func (a *recAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fail {
		return context.DeadlineExceeded
	}
	a.rows = append(a.rows, e)
	return nil
}
func (a *recAudit) all() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	b, _ := json.Marshal(a.rows)
	return string(b)
}
func (a *recAudit) count(action string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, r := range a.rows {
		if r.Action == action {
			n++
		}
	}
	return n
}

type vaultMem struct {
	mu sync.Mutex
	m  map[string]map[string]string
}

func (v *vaultMem) key(ctx context.Context, n string) string {
	tn, _ := tenant.ID(ctx)
	return tn + "/" + n
}
func (v *vaultMem) Put(ctx context.Context, n string, vals map[string]string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.m[v.key(ctx, n)] = vals
	return nil
}
func (v *vaultMem) Get(ctx context.Context, n string) (map[string]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if x, ok := v.m[v.key(ctx, n)]; ok {
		return x, nil
	}
	return nil, io.EOF
}
func (v *vaultMem) Delete(ctx context.Context, n string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.m, v.key(ctx, n))
	return nil
}

type hit struct {
	path, body, auth, idem string
}

type env struct {
	dir    string
	opts   Options
	t      *testing.T
	svc    *Service
	w      *T.World
	aud    *recAudit
	vault  *vaultMem
	mu     sync.Mutex
	now    time.Time
	level  string
	hits   []hit
	status int
	third  bool
	allow  []string
	port   int
	typ    ChannelType
}

func (e *env) clock() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now }
func (e *env) advance(d time.Duration) {
	e.mu.Lock()
	e.now = e.now.Add(d)
	e.mu.Unlock()
}

func admin(tn, id string) tenant.Principal {
	return tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: tn, UserID: id, Roles: []string{"admin"}, Scopes: []string{"read", "write", "query", "admin"}}
}
func sender(tn, id string) tenant.Principal {
	return tenant.Principal{AuthMethod: tenant.AuthToken, TenantID: tn, UserID: id, Scopes: []string{"read", "notify:send"}}
}
func as(p tenant.Principal) context.Context { return tenant.WithPrincipal(context.Background(), p) }
func code(err error) string {
	if err == nil {
		return ""
	}
	return apierr.From(err).Code
}

func newEnv(t *testing.T, level string) *env {
	t.Helper()
	var ch authz.TypeDef
	for _, d := range authz.CoreTypes() {
		if d.Name == authz.ChannelType {
			ch = d
		}
	}
	e := &env{t: t, w: T.NewWorld(t, ch), aud: &recAudit{}, vault: &vaultMem{m: map[string]map[string]string{}}, now: time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC), level: level, status: 200, third: true}
	for _, u := range []string{"alice", "bot", "mallory", "carl"} {
		e.w.Person("A", u, nil)
	}
	srv, port, cfg := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		e.mu.Lock()
		e.hits = append(e.hits, hit{r.URL.RequestURI(), string(b), r.Header.Get("Authorization"), r.Header.Get("Idempotency-Key")})
		st := e.status
		e.mu.Unlock()
		w.WriteHeader(st)
		_, _ = w.Write([]byte("provider body"))
	})
	_ = srv
	e.port = port
	e.typ = ChannelType{ID: "test.hook", Title: "Hook", Protocol: "http-post", Method: "POST", ContentType: "application/json", Inject: "url", CredSlot: "target", Format: "text",
		BodyMap: map[string]string{"text": "{{summary}}", "title": "{{title}}", "link": "{{link}}", "state": "{{state}}"}, MaxBody: 4096, TimeoutMs: 3000, Recipients: "none"}
	d := NewDialer(DialerOptions{Resolve: fixed("127.0.0.1"), AllowLoopback: true, Ports: []int{port}, TLS: cfg})
	e.opts = Options{Authz: e.w.Eng, Audit: e.aud, Secrets: e.vault, Dialer: d, Now: e.clock, DialPort: port, Redact: redact.NewEngine(redact.Options{}),
		Types: func(_ context.Context, id string) (ChannelType, bool) {
			if id == e.typ.ID {
				return e.typ, true
			}
			return ChannelType{}, false
		},
		Level:      func(context.Context, string) string { return e.level },
		Origin:     func(context.Context, string) string { return "https://nebula.example" },
		ThirdParty: func(context.Context, string) bool { return e.third },
		AllowedHosts: func(context.Context) []string {
			e.mu.Lock()
			defer e.mu.Unlock()
			return e.allow
		},
	}
	e.dir = t.TempDir()
	svc, err := Open(e.dir, e.opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.svc.Close() })
	e.svc = svc
	return e
}

// restart closes the service and opens a new one on the same data directory: a second process, with the notice rows of the first.
func (e *env) restart() {
	e.t.Helper()
	_ = e.svc.Close()
	svc, err := Open(e.dir, e.opts)
	if err != nil {
		e.t.Fatal(err)
	}
	e.svc = svc
}

// secretURL is a URL on the test host with the port of the test server; the port is part of the secret check, so tests that deliver use an
// allowed port through the secret check by writing the secret with the standard form and letting the dialer pin the test port.
func (e *env) mk(p tenant.Principal, name string) *Channel {
	e.t.Helper()
	c, err := e.svc.Create(as(p), CreateRequest{Name: name, Type: "test.hook", Host: "example.com"})
	if err != nil {
		e.t.Fatalf("create: %v", err)
	}
	return c
}

func (e *env) ready(p tenant.Principal, name string) *Channel {
	e.t.Helper()
	c := e.mk(p, name)
	if _, err := e.svc.SetSecret(as(p), c.ID, "target", "https://example.com/hook/SECRET-TOKEN-123?k=v", false); err != nil {
		e.t.Fatalf("secret: %v", err)
	}
	return c
}

func (e *env) grantUse(c *Channel, who string) {
	e.t.Helper()
	if err := e.w.Share(authz.FromTenant(admin("A", "alice")), e.svc.ref("A", c.ID), authz.KindUser, who, authz.Use); err != nil {
		e.t.Fatalf("share: %v", err)
	}
}

func (e *env) send(p tenant.Principal, ch, key string, vars map[string]any) (*SendResult, error) {
	if vars == nil {
		vars = map[string]any{"rule": "Checkout latency", "state": "firing", "count": 3, "link": "/alerting/groups/g1"}
	}
	return e.svc.Send(as(p), SendRequest{Template: "alert.group", Vars: vars, Target: Target{Channel: ch}, IdempotencyKey: key, Purpose: "alert.group"})
}

func TestChannelLifecycleAndSecretsAreWriteOnly(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	c := e.mk(a, "Ops webhook")
	if c.State != ChannelActive || c.External != true || c.Hash == "" || len(c.SecretsSet) != 0 {
		t.Fatalf("new channel %+v", c)
	}
	// a viewer cannot create
	if _, err := e.svc.Create(as(tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: "A", UserID: "vera", Scopes: []string{"read"}}), CreateRequest{Name: "Nope nope", Type: "test.hook", Host: "example.com"}); err == nil {
		t.Fatal("a viewer created a channel")
	}
	// bad input
	for _, r := range []CreateRequest{{Name: "ab", Type: "test.hook", Host: "example.com"}, {Name: "Fine name", Type: "nope", Host: "example.com"}, {Name: "Fine name", Type: "test.hook", Host: "127.0.0.1"},
		{Name: "Fine name", Type: "test.hook", Host: "Example.com"}, {Name: "Fine name", Type: "test.hook", Host: "example.com", Config: map[string]any{"x": "y"}}} {
		if _, err := e.svc.Create(as(a), r); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
	// the secret is checked: another host, http, user info and a fragment are refused
	for _, bad := range []string{"https://evil.example.org/x", "http://example.com/x", "https://u:p@example.com/x", "https://example.com/x#f", "https://example.com:8443/x", "x y", ""} {
		if _, err := e.svc.SetSecret(as(a), c.ID, "target", bad, false); err == nil {
			t.Errorf("secret %q accepted", bad)
		}
	}
	if _, err := e.svc.SetSecret(as(a), c.ID, "other", "https://example.com/x", false); err == nil {
		t.Error("an unknown slot was accepted")
	}
	got, err := e.svc.SetSecret(as(a), c.ID, "target", "https://example.com/hook/SECRET-TOKEN-123", false)
	if err != nil || len(got.SecretsSet) != 1 {
		t.Fatalf("set secret: %v %+v", err, got)
	}
	// NTF-S2: the value is in the vault only: not in the channel as the API shows it, not in the audit rows
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "SECRET-TOKEN") || strings.Contains(e.aud.all(), "SECRET-TOKEN") {
		t.Fatalf("the secret leaked: %s / %s", b, e.aud.all())
	}
	lst, err := e.svc.List(as(a))
	if err != nil || len(lst) != 1 {
		t.Fatalf("list: %v %v", err, lst)
	}
	// disable / enable / delete
	if d, err := e.svc.SetState(as(a), c.ID, "disable", false); err != nil || d.State != ChannelDisabled {
		t.Fatalf("disable: %v", err)
	}
	if d, err := e.svc.SetState(as(a), c.ID, "enable", false); err != nil || d.State != ChannelActive {
		t.Fatalf("enable: %v", err)
	}
	if err := e.svc.Delete(as(a), c.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Get(as(a), c.ID); code(err) != "not_found" {
		t.Fatalf("after delete: %v", err)
	}
	if _, ok := e.vault.m["A/"+vaultName(c.ID)]; ok {
		t.Fatal("the secret outlived the channel")
	}
	// the level: step-up is required above open and does not exist yet, so creating is refused (fail closed)
	e.level = "standard"
	if _, err := e.svc.Create(as(a), CreateRequest{Name: "Second one", Type: "test.hook", Host: "example.com"}); code(err) != "step_up_required" {
		t.Fatalf("standard without step-up: %v", err)
	}
	e.level = "hardened"
	if _, err := e.svc.Create(as(a), CreateRequest{Name: "Second one", Type: "test.hook", Host: "example.com"}); code(err) != "four_eyes_unavailable" {
		t.Fatalf("hardened: %v", err)
	}
}

func TestSendNeedsScopeUseAndAKnownChannel(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	c := e.ready(a, "Ops webhook")
	bot := sender("A", "bot")
	// no notify:send scope: refused
	if _, err := e.send(tenant.Principal{AuthMethod: tenant.AuthToken, TenantID: "A", UserID: "bot", Scopes: []string{"read"}}, c.ID, "k0", nil); code(err) != "insufficient_scope" {
		t.Fatalf("without scope: %v", err)
	}
	// the scope without `use` on the channel: the channel looks unknown
	if r, err := e.send(bot, c.ID, "k1", nil); err != nil || r.Status != "refused" || r.Reason != RefChannelUnknown {
		t.Fatalf("without use: %+v %v", r, err)
	}
	// write or admin never implies use
	if r, _ := e.send(admin("A", "alice"), c.ID, "k1b", nil); r != nil && r.Status == "queued" {
		t.Fatal("an administrator without notify:send queued a message")
	}
	e.grantUse(c, "bot")
	r, err := e.send(bot, c.ID, "k2", nil)
	if err != nil || r.Status != "queued" || r.ID == "" {
		t.Fatalf("with use: %+v %v", r, err)
	}
	// the same idempotency key is the same message
	again, _ := e.send(bot, c.ID, "k2", nil)
	if again.ID != r.ID {
		t.Fatalf("a repeated key queued a second message: %s %s", again.ID, r.ID)
	}
	// other tenant: nothing
	if r2, _ := e.send(sender("B", "bot"), c.ID, "k3", nil); r2 == nil || r2.Status != "refused" {
		t.Fatalf("another tenant: %+v", r2)
	}
	// bad template, bad vars, system class, receiver
	for _, rq := range []struct {
		req SendRequest
		ref Refusal
	}{
		{SendRequest{Template: "nope", Target: Target{Channel: c.ID}, IdempotencyKey: "z1", Purpose: "test.x"}, RefTemplateUnknown},
		{SendRequest{Template: "alert.group", Vars: map[string]any{"rule": "x"}, Target: Target{Channel: c.ID}, IdempotencyKey: "z2", Purpose: "test.x"}, RefVarsInvalid},
		{SendRequest{Template: "alert.group", Vars: map[string]any{"rule": "x", "state": "firing", "count": 1, "link": "https://evil.example/x"}, Target: Target{Channel: c.ID}, IdempotencyKey: "z3", Purpose: "test.x"}, RefVarsInvalid},
		{SendRequest{Template: "system.scheduler_lag", Vars: map[string]any{"lagSeconds": 10, "link": "/x"}, Target: Target{Channel: c.ID}, IdempotencyKey: "z4", Purpose: "test.x"}, RefNotAllowed},
		{SendRequest{Template: "test", Target: Target{Receiver: "oncall"}, IdempotencyKey: "z5", Purpose: "test.x"}, RefPolicy},
		{SendRequest{Template: "test", Target: Target{Channel: c.ID, Recipients: []string{"a@b.example"}}, IdempotencyKey: "z6", Purpose: "test.x"}, RefRecipientNotOK},
	} {
		if got, err := e.svc.Send(as(bot), rq.req); err != nil || got.Status != "refused" || got.Reason != rq.ref {
			t.Errorf("%s: %+v %v, want %s", rq.req.Template, got, err, rq.ref)
		}
	}
	if e.aud.count("notify.refused") < 5 {
		t.Errorf("refusals audited: %d", e.aud.count("notify.refused"))
	}
}

// NTF-S2, S4: delivery puts the secret in, redacts and escapes, never keeps the body or the provider text, and the audit holds a hash.
func TestDeliveryRedactsKeepsNoBodyAndNoProviderText(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	c := e.ready(a, "Ops webhook")
	e.grantUse(c, "bot")
	bot := sender("A", "bot")
	// a rule name that carries a token: the redaction floor masks it before anything is stored or sent
	r, err := e.send(bot, c.ID, "d1", map[string]any{"rule": "Latency Bearer abcdefghijklmnopqrstuvwxyz0123456789 high", "state": "firing", "count": 2, "link": "/alerting/groups/g1"})
	if err != nil || r.Status != "queued" {
		t.Fatalf("%+v %v", r, err)
	}
	if n := e.svc.Tick(context.Background()); n != 1 {
		t.Fatalf("tick handled %d", n)
	}
	if len(e.hits) != 1 {
		t.Fatalf("hits %d", len(e.hits))
	}
	h := e.hits[0]
	if h.path != "/hook/SECRET-TOKEN-123?k=v" {
		t.Errorf("the secret URL path was not used: %s", h.path)
	}
	if strings.Contains(h.body, "abcdefghijklmnopqrstuvwxyz0123456789") {
		t.Errorf("a token reached the provider: %s", h.body)
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(h.body), &m); err != nil || m["link"] != "https://nebula.example/alerting/groups/g1" || !strings.Contains(m["title"], "Latency") {
		t.Errorf("body %s (%v)", h.body, err)
	}
	if h.idem == "" {
		t.Error("no idempotency header")
	}
	x, err := e.svc.Delivery(as(bot), r.ID)
	if err != nil || x.Status != "sent" || x.Attempts != 1 || x.BodyHash == "" || x.HTTPStatus != 200 {
		t.Fatalf("delivery %+v %v", x, err)
	}
	if x.Redactions == 0 {
		t.Error("the redaction count is not kept")
	}
	// the body is not kept for an alert, and the provider's text is nowhere
	row, _ := e.svc.db.delivery(context.Background(), "A", r.ID)
	if len(row.Payload) != 0 {
		t.Error("the body of an alert was kept")
	}
	b, _ := json.Marshal(x)
	if strings.Contains(string(b)+e.aud.all(), "provider body") || strings.Contains(e.aud.all(), "SECRET-TOKEN") || strings.Contains(e.aud.all(), "abcdefghijklmnop") {
		t.Errorf("leak: %s %s", b, e.aud.all())
	}
	if e.aud.count("notify.delivery") != 1 || e.aud.count("notify.send") != 1 {
		t.Errorf("audit rows: delivery %d send %d", e.aud.count("notify.delivery"), e.aud.count("notify.send"))
	}
	// another person cannot read the delivery; the channel's reader can
	if _, err := e.svc.Delivery(as(sender("A", "mallory")), r.ID); code(err) != "not_found" {
		t.Errorf("a stranger read the delivery: %v", err)
	}
	if _, err := e.svc.Delivery(as(a), r.ID); err != nil {
		t.Errorf("the channel admin could not: %v", err)
	}
}

func TestRetryBackoffDeadLetterAndPermanentFailures(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	c := e.ready(a, "Ops webhook")
	e.grantUse(c, "bot")
	bot := sender("A", "bot")
	e.status = 503
	r, _ := e.send(bot, c.ID, "r1", nil)
	for i := 0; i < 6; i++ { // first attempt and five retries, then dead
		if e.svc.Tick(context.Background()) != 1 {
			t.Fatalf("attempt %d: nothing was due", i+1)
		}
		if e.svc.Tick(context.Background()) != 0 {
			t.Fatalf("attempt %d: retried at once, no backoff", i+1)
		}
		e.advance(20 * time.Minute)
	}
	x, _ := e.svc.Delivery(as(bot), r.ID)
	if x.Status != "dead" || x.Reason != Result5xx || x.Attempts != 6 {
		t.Fatalf("after retries: %+v", x)
	}
	// a 4xx other than 408 and 429 is final at once
	e.status = 404
	r2, _ := e.send(bot, c.ID, "r2", nil)
	e.svc.Tick(context.Background())
	if x, _ := e.svc.Delivery(as(bot), r2.ID); x.Status != "failed" || x.Reason != Result4xx || x.Attempts != 1 {
		t.Fatalf("404: %+v", x)
	}
	// the channel health: consecutive failures flip it to failing, a success brings it back
	ch, _ := e.svc.Get(as(a), c.ID)
	if ch.Health.ConsecutiveFailures < 5 || ch.State != ChannelFailing || ch.Health.LastError == "" {
		t.Fatalf("health %+v state %s", ch.Health, ch.State)
	}
	if e.aud.count("notify.channel.health") != 1 {
		t.Errorf("health audit rows: %d", e.aud.count("notify.channel.health"))
	}
	e.status = 200
	if _, err := e.svc.SetState(as(a), c.ID, "enable", false); err != nil {
		t.Fatal(err)
	}
	r3, _ := e.send(bot, c.ID, "r3", nil)
	e.svc.Tick(context.Background())
	if x, _ := e.svc.Delivery(as(bot), r3.ID); x.Status != "queued" || x.Reason != "circuit_open" {
		t.Fatalf("the breaker is open for five minutes after five failures in a row: %+v", x)
	}
	e.advance(6 * time.Minute) // then one probe goes through
	e.svc.Tick(context.Background())
	if x, _ := e.svc.Delivery(as(bot), r3.ID); x.Status != "sent" {
		t.Fatalf("after recovery: %+v", x)
	}
	if ch, _ := e.svc.Get(as(a), c.ID); ch.Health.ConsecutiveFailures != 0 {
		t.Fatalf("failures not reset: %+v", ch.Health)
	}
}

// NTF-S8: an edit of host, recipients or configuration stops sending until a reviewer approves the new hash.
func TestEditSendsTheChannelToReviewAndStopsQueuedMessages(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	c := e.ready(a, "Ops webhook")
	e.grantUse(c, "bot")
	bot := sender("A", "bot")
	queued, _ := e.send(bot, c.ID, "q1", nil)
	// a rename alone keeps it active
	nm := "Ops hook two"
	if got, err := e.svc.Update(as(a), c.ID, UpdateRequest{Name: &nm}); err != nil || got.State != ChannelActive {
		t.Fatalf("rename: %v %v", err, got)
	}
	rec := Recipients{Users: []string{"carol"}}
	got, err := e.svc.Update(as(a), c.ID, UpdateRequest{Recipients: &rec})
	if err != nil || got.State != ChannelPendingReview {
		t.Fatalf("recipients: %v %v", err, got)
	}
	if r, _ := e.send(bot, c.ID, "q2", nil); r.Status != "refused" || r.Reason != RefDisabled {
		t.Fatalf("a channel in review accepted a message: %+v", r)
	}
	e.svc.Tick(context.Background())
	if x, _ := e.svc.Delivery(as(bot), queued.ID); x.Status != "suppressed" || len(e.hits) != 0 {
		t.Fatalf("a message queued before the edit was delivered: %+v hits %d", x, len(e.hits))
	}
	// review needs the current hash
	if _, err := e.svc.Review(as(a), c.ID, "stale", false); code(err) != "hash_mismatch" {
		t.Fatalf("stale review: %v", err)
	}
	if got, err := e.svc.Review(as(a), c.ID, got.Hash, false); err != nil || got.State != ChannelActive {
		t.Fatalf("review: %v %v", err, got)
	}
	// a host change drops the secret (a URL secret names its host)
	h := "hooks.example.org"
	e.third = true
	e.svc.o.Dialer = NewDialer(DialerOptions{Resolve: fixed("93.184.216.34")})
	got2, err := e.svc.Update(as(a), c.ID, UpdateRequest{Host: &h})
	if err != nil || len(got2.SecretsSet) != 0 || got2.State != ChannelPendingReview {
		t.Fatalf("host change: %v %+v", err, got2)
	}
}

func TestHostPolicyThirdPartyAndOperatorAllowlist(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	// third party channels are off by default
	e.third = false
	if _, err := e.svc.Create(as(a), CreateRequest{Name: "Ops webhook", Type: "test.hook", Host: "example.com"}); code(err) != "third_party_off" {
		t.Fatal(err)
	}
	e2 := newEnv(t, "open")
	e2.third = false
	e2.svc.o.InternalHosts = func(context.Context) []string { return []string{"example.com"} }
	if c, err := e2.svc.Create(as(a), CreateRequest{Name: "Ops webhook", Type: "test.hook", Host: "example.com"}); err != nil || c.External {
		t.Fatalf("internal host: %v %+v", err, c)
	}
	// an operator allowlist excludes others at create and at send
	e3 := newEnv(t, "open")
	e3.third = true
	e3.allow = []string{"other.example.net"}
	if _, err := e3.svc.Create(as(a), CreateRequest{Name: "Ops webhook", Type: "test.hook", Host: "example.com"}); code(err) != "host_not_allowed" {
		t.Fatalf("allowlist: %v", err)
	}
	e3.allow = nil
	c := e3.ready(a, "Ops webhook")
	e3.grantUse(c, "bot")
	e3.allow = []string{"other.example.net"} // the operator cuts the host off after the channel exists: read at every send
	if r, _ := e3.send(sender("A", "bot"), c.ID, "p1", nil); r.Status != "refused" || r.Reason != RefPolicy {
		t.Fatalf("send after the cut: %+v", r)
	}
	// strict: a third party host must be operator allowlisted
	e4 := newEnv(t, "strict")
	e4.third = true
	e4.svc.o.StepUp = func(context.Context, tenant.Principal) bool { return true }
	if _, err := e4.svc.Create(as(a), CreateRequest{Name: "Ops webhook", Type: "test.hook", Host: "example.com"}); code(err) != "third_party_level" {
		t.Fatalf("strict: %v", err)
	}
	e4.allow = []string{"example.com"}
	if _, err := e4.svc.Create(as(a), CreateRequest{Name: "Ops webhook", Type: "test.hook", Host: "example.com"}); err != nil {
		t.Fatalf("strict with the host on the allowlist: %v", err)
	}
}

// R85-03 at the service: a name that resolves to an internal address is refused at create and at delivery, even when the name passed ValidHost.
func TestNameResolvingInternallyIsRefusedAtCreateAndAtDelivery(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	e.svc.o.Dialer = NewDialer(DialerOptions{Resolve: fixed("127.0.0.1")}) // production policy: loopback refused
	if _, err := e.svc.Create(as(a), CreateRequest{Name: "Ops webhook", Type: "test.hook", Host: "localtest.me"}); code(err) != "validation_failed" && apierr.From(err).Status != 422 {
		t.Fatalf("localtest.me: %v", err)
	}
	// created while the name pointed to a public address, later rebinds to an internal one: the delivery is refused, nothing is sent
	e2 := newEnv(t, "open")
	e2.svc.o.Dialer = NewDialer(DialerOptions{Resolve: fixed("93.184.216.34")})
	c := e2.ready(a, "Ops webhook")
	e2.grantUse(c, "bot")
	r, _ := e2.send(sender("A", "bot"), c.ID, "n1", nil)
	e2.svc.o.Dialer = NewDialer(DialerOptions{Resolve: fixed("10.1.2.3")})
	e2.svc.Tick(context.Background())
	x, _ := e2.svc.Delivery(as(sender("A", "bot")), r.ID)
	if x.Status != "failed" || x.Reason != ResultBlocked || len(e2.hits) != 0 {
		t.Fatalf("rebinding: %+v hits %d", x, len(e2.hits))
	}
}

func TestRateLimitsQueueAndTests(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	c := e.ready(a, "Ops webhook")
	e.grantUse(c, "bot")
	e.svc.o.Limits = func(context.Context, string) Limits {
		l := DefaultLimits()
		l.ChannelPerMin = 3
		l.QueueMax = 10
		return l
	}
	bot := sender("A", "bot")
	for i := 0; i < 3; i++ {
		if r, _ := e.send(bot, c.ID, "m"+string(rune('a'+i)), nil); r.Status != "queued" {
			t.Fatalf("message %d: %+v", i, r)
		}
	}
	if r, _ := e.send(bot, c.ID, "mz", nil); r.Status != "refused" || r.Reason != RefRate {
		t.Fatalf("over the channel rate: %+v", r)
	}
	e.advance(2 * time.Minute)
	if r, _ := e.send(bot, c.ID, "mz2", nil); r.Status != "queued" {
		t.Fatalf("after the minute: %+v", r)
	}
	// test messages: the person needs `use`, and five an hour
	if _, err := e.svc.Test(as(admin("A", "carl")), c.ID); err == nil {
		t.Fatal("test without use")
	}
	e.svc.o.Limits = nil // alice created the channel, so she holds use on it
	for i := 0; i < 5; i++ {
		if _, err := e.svc.Test(as(a), c.ID); err != nil {
			t.Fatalf("test %d: %v", i, err)
		}
	}
	if _, err := e.svc.Test(as(a), c.ID); code(err) != "rate_limited" {
		t.Fatalf("sixth test: %v", err)
	}
	e.svc.Tick(context.Background())
	e.svc.Tick(context.Background())
	// the body of a test is kept (debugging) and holds no data; an alert body is not
	var kept int
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_delivery WHERE class='test' AND payload IS NOT NULL AND state='sent'`).Scan(&kept)
	if kept == 0 {
		t.Error("the body of a test message was not kept")
	}
}

func TestSystemClassBypassesTheTenantRateAndIsAudited(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	c := e.ready(a, "Ops webhook")
	e.svc.o.Limits = func(context.Context, string) Limits { l := DefaultLimits(); l.TenantPerMin = 1; return l }
	for i := 0; i < 3; i++ {
		r, err := e.svc.SendCore(context.Background(), "A", "_scheduler", SendRequest{Template: "system.scheduler_lag", Vars: map[string]any{"lagSeconds": 120, "link": "/scheduler"}, Target: Target{Channel: c.ID}, IdempotencyKey: "lag" + string(rune('a'+i)), Purpose: "scheduler.lag"})
		if err != nil || r.Status != "queued" {
			t.Fatalf("system message %d: %+v %v", i, r, err)
		}
	}
	if e.aud.count("notify.system") != 3 {
		t.Errorf("system audit rows: %d", e.aud.count("notify.system"))
	}
}

func TestAuditDownRefusesChannelChanges(t *testing.T) {
	e := newEnv(t, "open")
	e.aud.fail = true
	if _, err := e.svc.Create(as(admin("A", "alice")), CreateRequest{Name: "Ops webhook", Type: "test.hook", Host: "example.com"}); code(err) != "audit_unavailable" {
		t.Fatalf("create without audit: %v", err)
	}
	if n, _ := e.svc.db.countChannels(context.Background(), "A"); n != 0 {
		t.Fatal("a channel was created without its audit row")
	}
}

func TestRecipientMatcher(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	c := &Channel{}
	if c.RecipientAllowed("a@b.example", now) {
		t.Fatal("an empty allowlist allows nobody")
	}
	c.Recipients = Recipients{Users: []string{"carol"}, Domains: []string{"corp.example"}, External: []External{{Address: "x@ext.example", Until: now.Add(time.Hour).Format(time.RFC3339)}, {Address: "old@ext.example", Until: now.Add(-time.Hour).Format(time.RFC3339)}}}
	for addr, want := range map[string]bool{"carol": true, "bob": false, "z@corp.example": true, "z@CORP.example": true, "z@evil.example": false, "x@ext.example": true, "old@ext.example": false, "z@sub.corp.example": false} {
		if got := c.RecipientAllowed(addr, now); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}
	if err := checkRecipients(Recipients{External: []External{{Address: "x@ext.example", Until: "2020-01-01T00:00:00Z"}}}, now); err == nil {
		t.Error("an expired external approval was accepted")
	}
}

var _ = tls.VersionTLS12
