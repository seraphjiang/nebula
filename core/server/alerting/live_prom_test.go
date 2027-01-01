package alerting

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/connector/prometheus"
	"nebula.dev/nebula/core/server/notify"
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
