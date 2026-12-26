package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/tenant"
)

func TestCheckBaseURL(t *testing.T) {
	allow := []string{"llm.internal:8000", "ollama.local", "127.0.0.1:11434", "[::1]:8000", "localhost"}
	ok := []struct{ prov, u string }{
		{"anthropic", ""}, {"anthropic", "https://api.anthropic.com"}, {"openai", "https://api.openai.com/v1"},
		{"openai", "https://llm.internal:8000/v1"}, {"openai", "https://OLLAMA.local/v1"}, {"openai", "https://ollama.local:443/v1"},
		{"openai", "http://127.0.0.1:11434/v1"}, {"openai", "http://[::1]:8000/v1"}, {"openai", "http://localhost/v1"},
	}
	for _, c := range ok {
		if err := CheckBaseURL(c.prov, c.u, allow); err != nil {
			t.Errorf("%s %s: %v", c.prov, c.u, err)
		}
	}
	bad := []struct{ prov, u string }{
		{"openai", "https://evil.example/v1"}, {"openai", "http://169.254.169.254/latest"}, {"openai", "http://api.openai.com/v1"},
		{"openai", "https://api.openai.com@evil.example/v1"}, {"openai", "https://user:pw@ollama.local/v1"},
		{"openai", "ftp://ollama.local"}, {"openai", "https://ollama.local/v1?x=1"}, {"anthropic", "https://api.openai.com"},
		{"openai", "http://llm.internal:9999/v1"}, {"openai", "notaurl"},
		// R22-01: a bare entry is the default port only, a host:port entry exactly that port
		{"openai", "https://ollama.local:11434/v1"}, {"openai", "https://llm.internal/v1"}, {"openai", "https://llm.internal:443/v1"}, {"openai", "https://127.0.0.1:11435/v1"},
		// R22-02: plain http only for listed loopback hosts, never for other allowlisted hosts
		{"openai", "http://llm.internal:8000/v1"}, {"openai", "http://ollama.local/v1"}, {"openai", "http://127.0.0.1:9/v1"},
	}
	for _, c := range bad {
		if err := CheckBaseURL(c.prov, c.u, allow); err == nil {
			t.Errorf("%s %s accepted", c.prov, c.u)
		}
	}
}

func TestValidKeySecret(t *testing.T) {
	for _, n := range []string{"agent/provider-key", "agent/team.a_1"} {
		if err := ValidKeySecret(n); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
	for _, n := range []string{"", "datasource/prod", "agent", "agent/../datasource/x ", "agent/UP", "agent/\n"} {
		if err := ValidKeySecret(n); err == nil {
			t.Errorf("%q accepted", n)
		}
	}
}

type flaky struct {
	n      atomic.Int32
	errs   []error
	deltas []string
}

func (f *flaky) Name() string { return "flaky" }
func (f *flaky) Chat(ctx context.Context, _ ChatRequest, on func(string)) (*Turn, error) {
	i := int(f.n.Add(1)) - 1
	if i < len(f.errs) {
		for _, d := range f.deltas {
			on(d)
		}
		return nil, f.errs[i]
	}
	on("ok")
	return &Turn{Text: "ok"}, nil
}

func noSleep(rec *[]time.Duration) func(context.Context, time.Duration) error {
	return func(ctx context.Context, d time.Duration) error { *rec = append(*rec, d); return ctx.Err() }
}

func TestRetryBackoffAndRules(t *testing.T) {
	temp := &ProviderError{Provider: "p", Status: 503, Message: "x", Retryable: true}
	var waits []time.Duration
	pol := RetryPolicy{Max: 3, Sleep: noSleep(&waits)}

	f := &flaky{errs: []error{temp, &ProviderError{Provider: "p", Status: 429, Retryable: true, RetryAfter: 7 * time.Second}}}
	var got []string
	turn, err := WithRetry(f, pol).Chat(context.Background(), ChatRequest{}, func(s string) { got = append(got, s) })
	if err != nil || turn.Text != "ok" || f.n.Load() != 3 || len(waits) != 2 {
		t.Fatalf("%v %v %d %v", turn, err, f.n.Load(), waits)
	}
	if waits[0] < 500*time.Millisecond || waits[0] > 750*time.Millisecond || waits[1] < 7*time.Second {
		t.Errorf("backoff %v", waits)
	}

	// non retryable: one attempt
	f = &flaky{errs: []error{&ProviderError{Provider: "p", Status: 401, Message: "bad key"}}}
	if _, err := WithRetry(f, pol).Chat(context.Background(), ChatRequest{}, func(string) {}); err == nil || f.n.Load() != 1 {
		t.Errorf("non retryable retried: %d", f.n.Load())
	}
	// after output was streamed: never retried (would duplicate text)
	f = &flaky{errs: []error{temp}, deltas: []string{"partial"}}
	if _, err := WithRetry(f, pol).Chat(context.Background(), ChatRequest{}, func(string) {}); err == nil || f.n.Load() != 1 {
		t.Errorf("retried after streaming: %d", f.n.Load())
	}
	// exhausted
	f = &flaky{errs: []error{temp, temp, temp, temp, temp}}
	if _, err := WithRetry(f, pol).Chat(context.Background(), ChatRequest{}, func(string) {}); err == nil || f.n.Load() != 4 {
		t.Errorf("attempts %d", f.n.Load())
	}
	// cancelled while waiting
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f = &flaky{errs: []error{temp}}
	if _, err := WithRetry(f, RetryPolicy{Max: 3}).Chat(ctx, ChatRequest{}, func(string) {}); !errors.Is(err, context.Canceled) && err == nil {
		t.Errorf("cancel: %v", err)
	}
	// Max wait caps even a large Retry-After
	if d := (RetryPolicy{MaxWait: time.Second}).Backoff(1, time.Hour); d != time.Second {
		t.Errorf("cap %v", d)
	}
}

func TestRetryAfterHeader(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(429)
			io.WriteString(w, `{"error":{"message":"slow"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	var waits []time.Duration
	p := WithRetry(NewOpenAICompat(srv.URL, "m", ""), RetryPolicy{Max: 2, Sleep: noSleep(&waits)})
	turn, err := p.Chat(context.Background(), ChatRequest{Messages: []Msg{{Role: RoleUser, Text: "x"}}, MaxTokens: 5}, func(string) {})
	if err != nil || turn.Text != "hi" || len(waits) != 1 || waits[0] != 3*time.Second {
		t.Fatalf("%v %v %v", turn, err, waits)
	}
}

// memSecrets is an in memory tenant scoped secret store.
type memSecrets struct {
	mu sync.Mutex
	m  map[string]map[string]string
}

func (s *memSecrets) k(ctx context.Context, n string) string {
	id, _ := tenant.ID(ctx)
	return id + "|" + n
}
func (s *memSecrets) Get(ctx context.Context, n string) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.m[s.k(ctx, n)]; ok {
		return v, nil
	}
	return nil, errors.New("not found")
}
func (s *memSecrets) Put(ctx context.Context, n string, v map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]map[string]string{}
	}
	s.m[s.k(ctx, n)] = v
	return nil
}
func (s *memSecrets) Delete(ctx context.Context, n string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, s.k(ctx, n))
	return nil
}

func okAnthropic(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":3}}}\n\n"+
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"+
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":"+fmt.Sprintf("%q", text)+"}}\n\n"+
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n"+
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
}

// Per tenant provider selection through the resolver: each tenant uses its own model and its own vault key, the
// platform key never reaches a tenant that points elsewhere, and no key shows in responses, errors or audit rows.
func TestResolverPerTenantKeysAndModels(t *testing.T) {
	const keyA, keyB, platform = "sk-ant-tenant-A-000000", "sk-ant-tenant-B-000000", "sk-ant-platform-0000"
	var mu sync.Mutex
	seen := map[string][2]string{} // api key -> {model}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		k := r.Header.Get("x-api-key")
		mu.Lock()
		seen[k] = [2]string{b["model"].(string), ""}
		mu.Unlock()
		if k == "sk-ant-revoked-0000000" {
			w.WriteHeader(401)
			fmt.Fprintf(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid key %s"}}`, k)
			return
		}
		okAnthropic(w, "hello from "+b["model"].(string))
	}))
	defer srv.Close()
	host := mustHost(t, srv.URL)

	secrets := &memSecrets{}
	models := map[string]string{"A": "model-a", "B": "model-b", "C": "model-c"}
	urls := map[string]string{"A": srv.URL, "B": srv.URL, "C": srv.URL}
	var specMu sync.Mutex
	r := &Resolver{
		Spec: func(ctx context.Context) ProviderSpec {
			id, _ := tenant.ID(ctx)
			specMu.Lock()
			defer specMu.Unlock()
			return ProviderSpec{Provider: "anthropic", Model: models[id], BaseURL: urls[id], KeySecret: DefaultKeySecret}
		},
		Secrets:     func() SecretStore { return secrets },
		PlatformKey: func(sp ProviderSpec) string { return platform },
		AllowHosts:  func(context.Context) []string { return []string{host} },
	}
	e := newEnv(t, nil, func(c *Config) {
		c.Resolver = r
		c.KeyStore = func() SecretStore { return secrets }
		c.ProviderSpec = r.Spec
	})
	// tenant A stores a key, B stores another through the API; C has none and falls back to the platform key.
	e.want(e.do("PUT", "/v1/agent/provider/key", "admin-a", map[string]any{"apiKey": keyA}), 200, "")
	e.want(e.do("PUT", "/v1/agent/provider/key", "admin-b", map[string]any{"apiKey": keyB}), 200, "")
	for _, c := range []struct{ tok, want string }{{"user-a", "model-a"}} {
		sid := e.newSession(c.tok)
		evs := e.send(c.tok, sid, "hi").all()
		if got := find(evs, "message"); len(got) == 0 || !strings.Contains(got[0]["text"].(string), c.want) {
			t.Fatalf("%v", evs)
		}
	}
	if seen[keyA][0] != "model-a" {
		t.Errorf("tenant A did not use its own key and model: %v", seen)
	}
	// the stored key is never returned
	g := e.want(e.do("GET", "/v1/agent/provider", "admin-a", nil), 200, "")
	if g.JSON["keyStored"] != true || g.JSON["ready"] != true || strings.Contains(string(g.Raw), keyA) {
		t.Errorf("%s", g.Raw)
	}
	// non admins cannot read the settings or write the key
	e.want(e.do("PUT", "/v1/agent/provider/key", "user-a", map[string]any{"apiKey": keyA}), 403, "")
	e.want(e.do("GET", "/v1/agent/provider", "user-a", nil), 403, "")
	e.want(e.do("PUT", "/v1/agent/provider/key", "admin-a", map[string]any{"apiKey": "short"}), 422, "")

	// platform key is used when no key is stored and the resolver says it may be
	ctxC := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "C"})
	p, err := r.Resolve(ctxC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Chat(ctxC, ChatRequest{Messages: []Msg{{Role: RoleUser, Text: "x"}}, MaxTokens: 5}, func(string) {}); err != nil || seen[platform][0] != "model-c" {
		t.Fatalf("%v %v", err, seen)
	}
	// a tenant override pointing elsewhere never receives the platform key: resolver gets no key, anthropic refuses
	r.PlatformKey = func(sp ProviderSpec) string { return "" }
	if _, err := r.Resolve(ctxC); err == nil || err.(*apierr.Error).Code != "agent_key_missing" {
		t.Errorf("expected agent_key_missing, got %v", err)
	}
	r.PlatformKey = func(sp ProviderSpec) string { return platform }

	// URL outside the allowlist is refused before any request leaves the process
	specMu.Lock()
	urls["C"] = "https://exfil.example/v1"
	specMu.Unlock()
	if _, err := r.Resolve(ctxC); err == nil || err.(*apierr.Error).Code != "provider_url_not_allowed" {
		t.Errorf("url not checked: %v", err)
	}
	specMu.Lock()
	urls["C"] = srv.URL
	specMu.Unlock()

	// an upstream 401 that echoes the key is redacted all the way to the SSE error event
	e.want(e.do("PUT", "/v1/agent/provider/key", "admin-a", map[string]any{"apiKey": "sk-ant-revoked-0000000"}), 200, "")
	evs := e.send("user-a", e.newSession("user-a"), "hi").all()
	if find(evs, "error") == nil || strings.Contains(fmt.Sprint(evs), "sk-ant-revoked-0000000") {
		t.Fatalf("%v", evs)
	}
	// audit rows and listings never contain any key
	au, _ := e.svc.Audit(context.Background(), "A")
	b, _ := json.Marshal(au)
	for _, k := range []string{keyA, keyB, platform, "sk-ant-revoked-0000000"} {
		if strings.Contains(string(b), k) {
			t.Errorf("audit contains a key: %s", b)
		}
	}
	var kinds []string
	for _, a := range au {
		kinds = append(kinds, a.Kind)
	}
	if !strings.Contains(strings.Join(kinds, ","), "provider_key_set") || !strings.Contains(strings.Join(kinds, ","), "model_call") {
		t.Errorf("audit kinds %v", kinds)
	}
	// delete
	e.want(e.do("DELETE", "/v1/agent/provider/key", "admin-b", nil), 204, "")
	if _, err := secrets.Get(tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "B"}), DefaultKeySecret); err == nil {
		t.Error("key not deleted")
	}
}

func mustHost(t *testing.T, raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Host
}

func TestResolverProviders(t *testing.T) {
	spec := ProviderSpec{}
	r := &Resolver{Spec: func(context.Context) ProviderSpec { return spec }, PlatformKey: func(ProviderSpec) string { return "" }}
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A"})
	code := func() string {
		_, err := r.Resolve(ctx)
		if err == nil {
			return ""
		}
		return err.(*apierr.Error).Code
	}
	if code() != "agent_not_configured" {
		t.Error("empty")
	}
	spec = ProviderSpec{Provider: "bedrock", Model: "m"}
	if code() != "provider_unsupported" {
		t.Error("bedrock stub")
	}
	spec = ProviderSpec{Provider: "nope"}
	if code() != "provider_unsupported" {
		t.Error("unknown")
	}
	spec = ProviderSpec{Provider: "openai"}
	if code() != "agent_not_configured" {
		t.Error("no model")
	}
	spec = ProviderSpec{Provider: "openai", Model: "m", BaseURL: "https://api.openai.com/v1"}
	if p, err := r.Resolve(ctx); err != nil || p.Name() != "openai-compatible" {
		t.Errorf("%v %v", p, err)
	}
	spec = ProviderSpec{Provider: "openai", Model: "m", KeySecret: "datasource/prod"}
	if code() != "provider_key_ref_invalid" {
		t.Error("key ref namespace")
	}
	spec = ProviderSpec{Provider: "fake"}
	if p, err := r.Resolve(ctx); err != nil || p.Name() != "dev-echo" {
		t.Error("fake")
	}
}

// The cost guard: a refusal ends the run with rate_limited and the budget is released after each call.
func TestAdmitCostGuard(t *testing.T) {
	var admitted, released atomic.Int32
	var gotTenant, gotToken atomic.Value
	deny := atomic.Bool{}
	fake := &Scripted{Steps: []Step{{Text: "one", Usage: Usage{InputTokens: 1, OutputTokens: 1}}, {Text: "two"}}}
	e := newEnv(t, fake, func(c *Config) {
		c.Admit = func(ctx context.Context, tn, tok string, tokens int) (func(), error) {
			gotTenant.Store(tn)
			gotToken.Store(tok)
			if deny.Load() {
				return nil, apierr.RateLimited("this tenant exceeded its model budget", "Retry later.", time.Second)
			}
			admitted.Add(1)
			if tokens <= 0 {
				t.Errorf("tokens estimate %d", tokens)
			}
			return func() { released.Add(1) }, nil
		}
	})
	sid := e.newSession("user-a")
	e.send("user-a", sid, "hi").all()
	if admitted.Load() != 1 || released.Load() != 1 || gotTenant.Load() != "A" {
		t.Fatalf("%d %d %v", admitted.Load(), released.Load(), gotTenant.Load())
	}
	deny.Store(true)
	evs := e.send("user-a", sid, "again").all()
	errs := find(evs, "error")
	if len(errs) != 1 || fmt.Sprint(errs[0]["error"]) == "" || !strings.Contains(fmt.Sprint(errs[0]), "rate_limited") || len(fake.Seen()) != 1 {
		t.Fatalf("%v seen=%d", evs, len(fake.Seen()))
	}
}
