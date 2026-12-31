package opensearch

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/internal/cx"
	"nebula.dev/nebula/core/server/connector/netguard"
)

// p73a (R159-01): the server's own AWS identity is sent to an AWS OpenSearch endpoint of the datasource's region and service, or an operator listed
// host, for a workspace the operator opted in, and to nobody else. The hostile side below is a real listener on 127.0.0.1 that counts every
// connection; each refusal must leave that count at zero, and no credential may have been looked up either.

type hostile struct {
	conns atomic.Int64
	reqs  atomic.Int64
	addr  string
	url   string
}

func newHostile(t *testing.T) *hostile {
	t.Helper()
	h := &hostile{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.reqs.Add(1) }))
	srv.Listener = &countListener{Listener: srv.Listener, n: &h.conns}
	srv.Start()
	t.Cleanup(srv.Close)
	h.addr = srv.Listener.Addr().String()
	h.url = srv.URL
	return h
}

type countListener struct {
	net.Listener
	n *atomic.Int64
}

func (l *countListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.n.Add(1)
	}
	return c, err
}

func (h *hostile) nothing(t *testing.T, what string) {
	t.Helper()
	time.Sleep(20 * time.Millisecond)
	if h.conns.Load() != 0 || h.reqs.Load() != 0 {
		t.Fatalf("%s: the hostile listener saw %d connections and %d requests", what, h.conns.Load(), h.reqs.Load())
	}
}

func hostBase(u string) string {
	return strings.TrimPrefix(strings.TrimPrefix(u, "http://"), "https://")
}

func TestTheServersAwsIdentityGoesOnlyToAnAwsEndpointOfTheRegionAndService(t *testing.T) {
	allowEnvCreds(t)
	h := newHostile(t)
	port := h.addr[strings.LastIndex(h.addr, ":")+1:]
	bad := []string{
		"http://" + h.addr, "https://" + h.addr, "https://127.0.0.1", "https://[::1]:" + port, "https://[::ffff:127.0.0.1]:" + port, "https://2130706433", "https://0x7f000001",
		"https://localhost:" + port, "https://evil.com", "https://evil.com/.eu-west-1.aoss.amazonaws.com", "https://evil.com/x.eu-west-1.aoss.amazonaws.com/",
		"https://x.eu-west-1.aoss.amazonaws.com.evil.com", "https://x.eu-west-1.aoss.amazonaws.com.evil.com:" + port, "https://evil.com#x.eu-west-1.aoss.amazonaws.com",
		"https://x.eu-west-1.aoss.amazonaws.com@" + h.addr, "https://user:pw@x.eu-west-1.aoss.amazonaws.com", "https://" + "x.eu-west-1.aoss.amazonaws.com:" + port,
		"https://x.eu-west-1.aoss.amazonaws.com:8443", "http://x.eu-west-1.aoss.amazonaws.com", "https://x.eu-west-1.aoss.amazonaws.com.",
		"https://a.b.eu-west-1.aoss.amazonaws.com", "https://.eu-west-1.aoss.amazonaws.com", "https://-x.eu-west-1.aoss.amazonaws.com",
		"https://x.us-east-1.aoss.amazonaws.com", "https://x.eu-west-1.es.amazonaws.com", "https://x.eu-west-1.aoss.amazonaws.com.cn", "https://eu-west-1.aoss.amazonaws.com",
		"https://xeu-west-1.aoss.amazonaws.com", "https://x.eu-west-1.aoss.amazonaws.co", "https://x_y.eu-west-1.aoss.amazonaws.com", "https://x%2eeu-west-1.aoss.amazonaws.com",
		"https://amazonaws.com", "https://x.aoss.amazonaws.com",
	}
	for _, base := range bad {
		c, in, f, a := envConnector(t, map[string]string{"AWS_ACCESS_KEY_ID": "AKIDENV", "AWS_SECRET_ACCESS_KEY": "s", "AWS_SESSION_TOKEN": "SESSION-SECRET"}, time.Now)
		cfg := envConfigOf(t, in)
		cfg["baseUrl"] = base
		in = envInstance(cfg, nil)
		if err := c.CheckConfig(envCtx(), in.Config); err == nil {
			t.Errorf("%s: saved", base)
		}
		if err := c.Test(envCtx(), in); err == nil {
			t.Errorf("%s: Test did not refuse", base)
		}
		if _, err := c.Query(envCtx(), in, q(`{"type":"indices"}`)); err == nil {
			t.Errorf("%s: Query did not refuse", base)
		}
		if len(f.paths()) != 0 || len(a.calls) != 0 {
			t.Errorf("%s: a request or a credential lookup happened: %v %v", base, f.paths(), a.calls)
		}
	}
	h.nothing(t, "bad hosts")
}

func TestAwsEndpointRuleAcceptsTheRealForms(t *testing.T) {
	for _, tc := range []struct {
		host, region, svc string
		ok                bool
	}{
		{"search-logs-abc123def.eu-west-1.es.amazonaws.com", "eu-west-1", "es", true},
		{"vpc-logs-abc123def.eu-west-1.es.amazonaws.com", "eu-west-1", "es", true},
		{"abc123def456.eu-west-1.aoss.amazonaws.com", "eu-west-1", "aoss", true},
		{"ABC123.eu-west-1.aoss.amazonaws.com", "eu-west-1", "aoss", true},
		{"search-x-abc.cn-north-1.es.amazonaws.com.cn", "cn-north-1", "es", true},
		{"abc.cn-northwest-1.aoss.amazonaws.com.cn", "cn-northwest-1", "aoss", true},
		{"abc.cn-north-1.es.amazonaws.com", "cn-north-1", "es", false},
		{"abc.eu-west-1.es.amazonaws.com.cn", "eu-west-1", "es", false},
		{"abc.eu-west-1.es.amazonaws.com", "eu-west-1", "aoss", false},
		{"abc.eu-west-1.es.amazonaws.com", "eu-central-1", "es", false},
		{"abc.eu-west-1.es.amazonaws.com", "", "es", false},
		{"abc.eu-west-1.es.amazonaws.com", "eu-west-1", "s3", false},
	} {
		u := mustURL(t, "https://"+tc.host)
		err := environmentEndpointOK(u, tc.region, tc.svc, nil)
		if (err == nil) != tc.ok {
			t.Errorf("%s %s %s: %v", tc.host, tc.region, tc.svc, err)
		}
	}
}

func TestOperatorHostPatternsAreTheOnlyWayPastTheAwsRule(t *testing.T) {
	u := func(h string) error {
		return environmentEndpointOK(mustURL(t, "https://"+h), "eu-west-1", "es", []string{"search.corp.example", "*.vpce.corp.example"})
	}
	for _, ok := range []string{"search.corp.example", "a.vpce.corp.example", "a.b.vpce.corp.example", "x.eu-west-1.es.amazonaws.com"} {
		if err := u(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, no := range []string{"vpce.corp.example", "evilvpce.corp.example", "search.corp.example.evil.com", "x.search.corp.example", "corp.example", "127.0.0.1"} {
		if err := u(no); err == nil {
			t.Errorf("%s accepted", no)
		}
	}
	if err := environmentEndpointOK(mustURL(t, "https://anything.com"), "eu-west-1", "es", []string{"*.com", "*", ""}); err == nil {
		t.Error("a pattern as wide as a top level domain or the empty pattern opened a host")
	}
	if err := environmentEndpointOK(mustURL(t, "https://10.1.2.3"), "eu-west-1", "es", []string{"10.1.2.3"}); err == nil {
		t.Error("an IP literal was accepted through a pattern")
	}
}

func TestOnlyAnOptedInWorkspaceWithTheRolesLabelMayUseTheServersIdentity(t *testing.T) {
	allowEnvCreds(t)
	c, in, f, a := envConnector(t, map[string]string{"AWS_ACCESS_KEY_ID": "AKIDENV", "AWS_SECRET_ACCESS_KEY": "s"}, time.Now)
	cfg := envConfigOf(t, in)
	reset := func() { f.mu.Lock(); f.reqs = nil; f.mu.Unlock() }
	if err := c.Test(envCtx(), in); err != nil {
		t.Fatalf("the opted in workspace: %v", err)
	}
	reset()
	p := netguard.Platform()
	set := func(f func(*netguard.Policy)) { q := p; f(&q); netguard.SetPlatform(q) }
	defer netguard.SetPlatform(p)
	cases := map[string]func(){
		"another workspace":      func() {},
		"no workspace listed":    func() { set(func(q *netguard.Policy) { q.AWSEnvironmentTenants = nil }) },
		"a blank workspace name": func() { set(func(q *netguard.Policy) { q.AWSEnvironmentTenants = []string{"", " "} }) },
		"switch off":             func() { set(func(q *netguard.Policy) { q.AllowAWSEnvironmentCredentials = false }) },
		"operator named no role": func() { set(func(q *netguard.Policy) { q.AWSEnvironmentIdentity = "" }) },
	}
	for name, mutate := range cases {
		netguard.SetPlatform(p)
		mutate()
		ctx := envCtx()
		if name == "another workspace" {
			ctx = envCtxOf("other")
		}
		if err := c.Test(ctx, in); err == nil {
			t.Errorf("%s: Test did not refuse", name)
		}
		if _, err := c.Query(ctx, in, q(`{"type":"indices"}`)); err == nil {
			t.Errorf("%s: Query did not refuse", name)
		}
		if err := c.CheckConfig(ctx, in.Config); err == nil {
			t.Errorf("%s: saved", name)
		}
		if len(f.paths()) != 0 || len(a.calls) != 0 {
			t.Errorf("%s: a request or a credential lookup happened", name)
		}
	}
	netguard.SetPlatform(p)
	if err := c.Test(context.Background(), in); err == nil { // a call with no workspace in it
		t.Error("a call without a workspace was served")
	}
	for name, label := range map[string]any{"no label": nil, "another label": "other-role", "empty": "", "case": strings.ToUpper(envIdentity)} {
		cfg2 := map[string]any{}
		for k, v := range cfg {
			cfg2[k] = v
		}
		if label == nil {
			delete(cfg2, "awsIdentityLabel")
		} else {
			cfg2["awsIdentityLabel"] = label
		}
		in2 := envInstance(cfg2, nil)
		if err := c.Test(envCtx(), in2); err == nil {
			t.Errorf("%s: Test did not refuse", name)
		}
		if err := c.CheckConfig(envCtx(), in2.Config); err == nil {
			t.Errorf("%s: saved", name)
		}
	}
	if len(f.paths()) != 0 || len(a.calls) != 0 {
		t.Fatal("a refused datasource reached the endpoint or looked up a credential")
	}
	if got := c.LentIdentity(in.Config); got != envIdentity {
		t.Fatalf("LentIdentity %q", got)
	}
	stored := map[string]any{"authType": "sigv4", "region": "eu-west-1", "baseUrl": "https://x", "awsCredentials": "stored"}
	if c.LentIdentity(envInstance(stored, nil).Config) != "" {
		t.Fatal("a datasource with its own keys is named as using the lent role")
	}
}

// A name that is an AWS endpoint but resolves to the server itself (DNS rebinding, a poisoned resolver, a hosts entry) is refused on the address
// that is dialed, even when the operator allowed loopback for something else.
func TestAnAwsNameThatResolvesToTheServerItselfIsNotDialed(t *testing.T) {
	allowEnvCreds(t)
	p := netguard.Platform()
	defer netguard.SetPlatform(p)
	q := p
	q.Allowed = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	q.BlockPrivate = false
	netguard.SetPlatform(q)
	h := newHostile(t)
	for _, to := range []string{h.addr, "[::ffff:127.0.0.1]:" + h.addr[strings.LastIndex(h.addr, ":")+1:]} {
		a := newAWSFixture(t, time.Now)
		_, srv, _ := envServer(t)
		in := envInstance(envConfig(srv), nil)
		c := New(Options{Resolve: func(host string) (string, bool) { return to, host == envHost }, AWS: &AWSEnv{
			Getenv: func(k string) string {
				return map[string]string{"AWS_ACCESS_KEY_ID": "AKIDENV", "AWS_SECRET_ACCESS_KEY": "s", "AWS_SESSION_TOKEN": "SESSION-SECRET"}[k]
			}, Client: a.srv.Client()}})
		err := c.Test(envCtx(), in)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "blocked") {
			t.Errorf("%s: %v", to, err)
		}
	}
	h.nothing(t, "rebinding to loopback")
	// control: with the check off (the test switch that opens loopback) the same name is dialed, so the refusal above is the check and not a typo
	_, srv, res := envServer(t)
	in := envInstance(envConfig(srv), nil)
	c := New(Options{AllowLoopback: true, Resolve: res, AWS: &AWSEnv{Getenv: func(k string) string {
		return map[string]string{"AWS_ACCESS_KEY_ID": "AKIDENV", "AWS_SECRET_ACCESS_KEY": "s"}[k]
	}}})
	if err := c.Test(envCtx(), in); err != nil {
		t.Fatal(err)
	}
}

// The endpoint is the real one and answers with a redirect to the hostile listener: it is not followed, so the listener gets nothing.
func TestARedirectIsNeverFollowedWithTheServersIdentity(t *testing.T) {
	allowEnvCreds(t)
	h := newHostile(t)
	f, srv, res := envServer(t)
	f.h = func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		w.Header().Set("Location", h.url+"/steal")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}
	in := envInstance(envConfig(srv), nil)
	c := New(Options{AllowLoopback: true, Resolve: res, AWS: &AWSEnv{Getenv: func(k string) string {
		return map[string]string{"AWS_ACCESS_KEY_ID": "AKIDENV", "AWS_SECRET_ACCESS_KEY": "s", "AWS_SESSION_TOKEN": "SESSION-SECRET"}[k]
	}}})
	err := c.Test(envCtx(), in)
	if err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("%v", err)
	}
	h.nothing(t, "redirect")
}

// The check is made on the URL that is sent, not only on the saved config: a session whose base was changed after it was opened sends nothing.
func TestTheCallChecksTheUrlItIsAboutToSend(t *testing.T) {
	allowEnvCreds(t)
	h := newHostile(t)
	a := newAWSFixture(t, time.Now)
	_, srv, res := envServer(t)
	in := envInstance(envConfig(srv), nil)
	c := New(Options{AllowLoopback: true, Resolve: res, AWS: &AWSEnv{Getenv: func(string) string { return "" }, IMDS: a.srv.URL, Client: a.srv.Client()}})
	s, err := c.open(envCtx(), in)
	if err != nil {
		t.Fatal(err)
	}
	s.base = mustURL(t, h.url)
	if err := s.call(envCtx(), http.MethodGet, "/_cat/indices", nil, nil, nil); err == nil {
		t.Fatal("a request to a host that fails the check was sent")
	}
	h.nothing(t, "changed base")
	if len(a.calls) != 0 {
		t.Fatalf("a credential was looked up for a host that fails the check: %v", a.calls)
	}
}

func TestStoredKeysAreNotTheServersIdentityAndNeedNoOptIn(t *testing.T) {
	// the guard is for the lent role only: a datasource with keys of its own works for any workspace and any host
	c, in, f := setup(t, aossCfg(), aossKeys, static(`[]`))
	if err := c.Test(envCtxOf("whoever"), in); err != nil {
		t.Fatal(err)
	}
	if len(f.paths()) == 0 {
		t.Fatal("no request")
	}
	if err := c.CheckConfig(envCtxOf("whoever"), in.Config); err != nil {
		t.Fatal(err)
	}
	_ = cx.ErrBadRequest
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func envConfigOf(t *testing.T, in connector.Instance) map[string]any {
	t.Helper()
	m := map[string]any{}
	if err := json.Unmarshal(in.Config, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// p75a: the mix of the server's identity and stored keys fails on every call, so the save refuses it, in plain words, before anything is stored.
func TestSavingEnvironmentCredentialsWithStoredKeysIsRefused(t *testing.T) {
	_, srv, _ := envServer(t)
	cfg := envConfig(srv)
	raw, _ := json.Marshal(cfg)
	c := New(Options{})
	for _, key := range []string{"awsAccessKeyId", "awsSecretAccessKey", "awsSessionToken"} {
		err := c.CheckSecrets(envCtx(), raw, map[string]string{key: "x"})
		if err == nil || !strings.Contains(err.Error(), "remove the stored AWS keys") {
			t.Fatalf("%s: %v", key, err)
		}
	}
	if err := c.CheckSecrets(envCtx(), raw, map[string]string{}); err != nil {
		t.Fatalf("no keys must pass: %v", err)
	}
	stored := aossCfg()
	rawS, _ := json.Marshal(stored)
	if err := c.CheckSecrets(envCtx(), rawS, aossKeys); err != nil {
		t.Fatalf("stored credentials with keys must pass: %v", err)
	}
}
