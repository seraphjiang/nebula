package alerting

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/connector/prometheus"
	"nebula.dev/nebula/core/server/notify"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/tenant"
)

// webhookSink is a local HTTP endpoint that records every body posted to it.
type webhookSink struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
}

func newWebhookSink(t *testing.T) *webhookSink {
	s := &webhookSink{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var m map[string]any
		if json.Unmarshal(b, &m) == nil {
			s.mu.Lock()
			s.bodies = append(s.bodies, m)
			s.mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *webhookSink) got() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.bodies...)
}

// webhookNotifier hands each notice of the evaluator to an HTTP endpoint as a JSON POST (the wire of a webhook channel), so the test proves that the
// notice leaves the process and arrives, not just that the evaluator called an interface.
type webhookNotifier struct{ url string }

func (w webhookNotifier) SendCore(ctx context.Context, _, _ string, req notify.SendRequest) (*notify.SendResult, error) {
	b, _ := json.Marshal(req)
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, w.url, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	hr.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(hr)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	return &notify.SendResult{Status: "queued"}, nil
}
func (webhookNotifier) Signal(context.Context, string, string, string, map[string]any, string) int {
	return 0
}

// G12.1: the whole alerting path against the real dev Prometheus (the datastack CI job runs it, and it names the test in require-ran so a skip fails the
// job): a PromQL rule whose query the Prometheus answers breaches, the rule fires, the notice arrives at a local webhook sink, and the state history shows
// the transition. It runs only with NEBULA_DEVDATA=1 (a laptop without the stack skips). Nothing here touches a real cloud account: the sink and the
// store are in memory or on loopback.
func TestLiveAlertPromQLRuleFiresToWebhookSink(t *testing.T) {
	if os.Getenv("NEBULA_DEVDATA") != "1" {
		t.Skip("set NEBULA_DEVDATA=1 with the dev stack running (npm run devdata:up)")
	}
	old := netguard.Platform()
	t.Cleanup(func() { netguard.SetPlatform(old) })
	netguard.SetPlatform(netguard.Policy{BlockPrivate: true, Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}})
	port := os.Getenv("NEBULA_DEV_PROM_PORT")
	if port == "" {
		port = "19090"
	}
	cfg, _ := json.Marshal(map[string]any{"baseUrl": "http://127.0.0.1:" + port})
	inst := connector.Instance{ID: "devdata", Config: cfg}
	prom := prometheus.New(prometheus.Options{})
	qctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := prom.Test(qctx, inst); err != nil {
		t.Fatalf("the dev Prometheus is not reachable: %v", err)
	}

	sink := newWebhookSink(t)
	ee := newEvalEnv(t)
	ee.policy()
	ee.svc.o.Notify = webhookNotifier{url: sink.srv.URL}
	ee.svc.o.Query = func(ctx context.Context, q QueryRequest) ([]connector.Frame, error) {
		body, _ := json.Marshal(map[string]any{"type": "instant", "expr": q.Text})
		return prom.Query(ctx, inst, connector.Request{Query: body})
	}

	// Prometheus scrapes itself, so `up` for its own job is 1: ten times that is 10, which breaches "> 5" with no seeded data needed.
	const expr = `10 * sum(up{job="prometheus"})`
	g := ee.group(ee.ed, "live prom")
	r := ee.ruleQ(g, "Live PromQL breach", expr)
	ee.approve(ee.ed, g)

	res, err := ee.eval(g)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if res.Changes != 1 || res.Notified != 1 {
		t.Fatalf("the breach must change state once and send one notice: %+v", res)
	}

	posts := sink.got()
	if len(posts) != 1 {
		t.Fatalf("the webhook sink must have received exactly one notice, got %d: %v", len(posts), posts)
	}
	vars, _ := posts[0]["vars"].(map[string]any)
	if posts[0]["template"] != "alert.group" || vars["state"] != "firing" || vars["rule"] != "Live PromQL breach" {
		t.Fatalf("the notice at the sink: %v", posts[0])
	}
	if fmt.Sprint(vars["value"]) != "10" {
		t.Fatalf("the notice carries the value Prometheus answered (10): %v", vars["value"])
	}

	evs, err := ee.svc.History(as(ee.ed), r.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, e := range evs {
		if e.To == StateFiring {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("the state history must show the transition into firing: %+v", evs)
	}
	if bad, _ := ee.svc.VerifyHistory(context.Background(), "A"); bad != 0 {
		t.Fatal("history chain")
	}
}

// liveVault is an in-memory vault for the real notify service of the test below (the target address of the channel is a secret in it).
type liveVault struct {
	mu sync.Mutex
	m  map[string]map[string]string
}

func (v *liveVault) key(ctx context.Context, n string) string {
	tn, _ := tenant.ID(ctx)
	return tn + "/" + n
}
func (v *liveVault) Put(ctx context.Context, n string, vals map[string]string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.m[v.key(ctx, n)] = vals
	return nil
}
func (v *liveVault) Get(ctx context.Context, n string) (map[string]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if x, ok := v.m[v.key(ctx, n)]; ok {
		return x, nil
	}
	return nil, io.EOF
}
func (v *liveVault) Delete(ctx context.Context, n string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.m, v.key(ctx, n))
	return nil
}

// shippedWebhookType reads the channel type of the webhook extension that ships with the product (the conversion of cmd/nebula/wire_notify.go).
func shippedWebhookType(t *testing.T) notify.ChannelType {
	t.Helper()
	b, err := os.ReadFile("../../../extensions/notify-webhook/nebula.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Contributes struct {
			Notifications []struct {
				ID, Title string
				Adapter   struct {
					Protocol string
					Request  struct {
						Method, ContentType string
						BodyMap             map[string]string
					}
					Credential struct{ Slot, Inject string }
				}
				Egress     struct{ Hosts []string }
				Format     string
				Limits     struct{ MaxBodyBytes, MaxPerMinute, TimeoutMs int }
				Recipients struct{ Kind string }
			}
		}
	}
	if err := json.Unmarshal(b, &m); err != nil || len(m.Contributes.Notifications) != 1 {
		t.Fatalf("the shipped webhook manifest: %v", err)
	}
	n := m.Contributes.Notifications[0]
	return notify.ChannelType{ID: n.ID, Title: n.Title, Extension: n.ID, Protocol: n.Adapter.Protocol, Method: n.Adapter.Request.Method, ContentType: n.Adapter.Request.ContentType,
		BodyMap: n.Adapter.Request.BodyMap, CredSlot: n.Adapter.Credential.Slot, Inject: n.Adapter.Credential.Inject, Hosts: n.Egress.Hosts, Format: n.Format,
		MaxBody: n.Limits.MaxBodyBytes, PerMinute: n.Limits.MaxPerMinute, TimeoutMs: n.Limits.TimeoutMs, Recipients: n.Recipients.Kind}
}

// G12.1b: the same path as above, but the delivery goes through the REAL notify service and the shipped webhook channel type, not a test-local
// notifier: the rule fires on the dev Prometheus, the evaluator hands the notice to the service by the receiver of the routing policy, the service
// queues it on the channel and its dispatcher delivers it through the guarded egress dialer (resolve, check, pin, TLS) to a loopback TLS sink. The
// dialer's loopback allowance is the existing unit-test-only option (DialerOptions.AllowLoopback, never set from configuration) plus the test-local
// platform policy below (restored at the end); no production code is changed and no guard is weakened.
func TestLiveAlertPromQLRuleDeliversThroughRealNotifyWebhook(t *testing.T) {
	if os.Getenv("NEBULA_DEVDATA") != "1" {
		t.Skip("set NEBULA_DEVDATA=1 with the dev stack running (npm run devdata:up)")
	}
	// The connector to the dev Prometheus needs loopback: the platform policy allows 127.0.0.1 for the length of this test (restored at the end).
	old := netguard.Platform()
	t.Cleanup(func() { netguard.SetPlatform(old) })
	netguard.SetPlatform(netguard.Policy{BlockPrivate: true, Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}})
	port := os.Getenv("NEBULA_DEV_PROM_PORT")
	if port == "" {
		port = "19090"
	}
	cfg, _ := json.Marshal(map[string]any{"baseUrl": "http://127.0.0.1:" + port})
	inst := connector.Instance{ID: "devdata", Config: cfg}
	prom := prometheus.New(prometheus.Options{})
	qctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := prom.Test(qctx, inst); err != nil {
		t.Fatalf("the dev Prometheus is not reachable: %v", err)
	}

	// the loopback sink: TLS, because the shipped channel speaks https only
	var mu sync.Mutex
	var posts []map[string]any
	var paths []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		mu.Lock()
		posts = append(posts, m)
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	su, _ := url.Parse(srv.URL)
	sinkPort, _ := strconv.Atoi(su.Port())
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())

	var chID string // the channel the receiver "oncall" resolves to, set once the channel exists
	ee := newEvalEnv(t)
	ct := shippedWebhookType(t)
	const host = "hooks.example.com" // a name the test resolver answers with loopback; the real resolver is not asked
	resolve := func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	nsvc, err := notify.Open(t.TempDir(), notify.Options{
		Authz: ee.w.Eng, Audit: ee.aud, Secrets: &liveVault{m: map[string]map[string]string{}}, Redact: redact.NewEngine(redact.Options{}),
		Dialer:     notify.NewDialer(notify.DialerOptions{Resolve: resolve, AllowLoopback: true, Ports: []int{sinkPort}, TLS: &tls.Config{RootCAs: pool}}),
		DialPort:   sinkPort,
		Types:      func(_ context.Context, id string) (notify.ChannelType, bool) { return ct, id == ct.ID },
		Level:      func(context.Context, string) string { return "open" },
		ThirdParty: func(context.Context, string) bool { return true },
		Origin:     func(context.Context, string) string { return "https://nebula.example" },
		Receivers: func(_ context.Context, _, receiver string) (string, []string, bool) {
			if receiver == "oncall" {
				return chID, nil, true
			}
			return "", nil, receiver == "banner"
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = nsvc.Close() })

	ad := adminP("A", "alice")
	ch, err := nsvc.Create(as(ad), notify.CreateRequest{Name: "Live webhook", Type: ct.ID, Host: host})
	if err != nil {
		t.Fatalf("create the channel: %v", err)
	}
	chID = ch.ID
	if _, err := nsvc.SetSecret(as(ad), ch.ID, "target", "https://"+host+"/services/live-token", false); err != nil {
		t.Fatalf("set the target address: %v", err)
	}
	ee.channels[ch.ID] = nil
	ee.svc.o.Notify = nsvc
	ee.svc.o.Query = func(ctx context.Context, q QueryRequest) ([]connector.Frame, error) {
		body, _ := json.Marshal(map[string]any{"type": "instant", "expr": q.Text})
		return prom.Query(ctx, inst, connector.Request{Query: body})
	}
	if _, err := ee.svc.PutPolicy(as(ad), Policy{
		Receivers: []Receiver{{ID: "banner"}, {ID: "oncall", Channel: ch.ID, LabelsIncluded: []string{"team"}}},
		Routes:    []Route{{Match: []Matcher{eq("severity", "critical")}, Receiver: "oncall"}},
		Default:   "banner",
	}, false); err != nil {
		t.Fatal(err)
	}

	const expr = `10 * sum(up{job="prometheus"})`
	g := ee.group(ee.ed, "live prom real notify")
	r := ee.ruleQ(g, "Live PromQL breach", expr)
	ee.approve(ee.ed, g)
	res, err := ee.eval(g)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if res.Changes != 1 || res.Notified != 1 {
		t.Fatalf("the breach must change state once and send one notice: %+v", res)
	}

	// the service queues; its dispatcher delivers. Drive it until the sink has the notice (bounded), then once more to prove nothing else is sent.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		nsvc.Tick(context.Background())
		mu.Lock()
		n := len(posts)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	nsvc.Tick(context.Background())
	mu.Lock()
	got := append([]map[string]any(nil), posts...)
	gotPaths := append([]string(nil), paths...)
	mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("the sink must have received exactly one POST through the real notify service, got %d: %v", len(got), got)
	}
	if gotPaths[0] != "/services/live-token" {
		t.Fatalf("the channel's target path: %q", gotPaths[0])
	}
	b := got[0]
	if b["state"] != "firing" || b["severity"] != "critical" || fmt.Sprint(b["title"]) == "" || fmt.Sprint(b["text"]) == "" {
		t.Fatalf("the payload of the shipped webhook body map: %v", b)
	}
	if s := fmt.Sprint(b["title"], b["text"]); !strings.Contains(s, "Live PromQL breach") {
		t.Fatalf("the payload must name the rule: %v", b)
	}

	evs, err := ee.svc.History(as(ee.ed), r.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, e := range evs {
		if e.To == StateFiring {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("the state history must show the transition into firing: %+v", evs)
	}
	if bad, _ := ee.svc.VerifyHistory(context.Background(), "A"); bad != 0 {
		t.Fatal("history chain")
	}
}
