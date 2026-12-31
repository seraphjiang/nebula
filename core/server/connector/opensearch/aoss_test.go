package opensearch

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/internal/cx"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/tenant"
)

// X46.1: an OpenSearch Serverless collection (SigV4 service aoss) offers a subset of the API. The responses below are modelled on what a collection
// is documented to answer (no cluster root, a 403 without an OpenSearch error body when the data access policy does not list the caller, _cat/indices
// with its own default columns); they were NOT recorded from a live collection, which this lane could not reach.

const (
	aossCatDefault = `[{"health":"green","status":"open","index":"logs-1","uuid":"u1","pri":"1","rep":"0","docs.count":"12","docs.deleted":"0","store.size":"4.2kb","pri.store.size":"4.2kb"},{"health":"green","status":"open","index":"app-2","uuid":"u2","pri":"1","rep":"0","docs.count":"3","docs.deleted":"0","store.size":"900b","pri.store.size":"900b"}]`
	aossNotOffered = `{"error":{"type":"illegal_argument_exception","reason":"request [/] is not supported"},"status":400}`
	aossDenied     = `{"Message":"User: arn:aws:sts::123456789012:assumed-role/x/y is not authorized to perform: aoss:APIAccessAll"}`
)

var aossCfg = func() map[string]any {
	return map[string]any{"authType": "sigv4", "region": "eu-west-1", "service": "aoss"}
}

var aossKeys = map[string]string{"awsAccessKeyId": "AKIDEXAMPLE", "awsSecretAccessKey": "secret"}

func (f *fake) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.reqs {
		out = append(out, r.Method+" "+r.Path)
	}
	return out
}

func TestCollectionTestNeverCallsTheRootAndSignsForAoss(t *testing.T) {
	c, in, f := setup(t, aossCfg(), aossKeys, func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		if r.URL.Path == "/" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(aossNotOffered))
			return
		}
		_, _ = w.Write([]byte(`[]`)) // an empty collection
	})
	if err := c.Test(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.paths(), ","); got != "GET /_cat/indices" {
		t.Fatalf("calls: %s", got)
	}
	r := f.last()
	if a := r.Header.Get("Authorization"); !strings.Contains(a, "/eu-west-1/aoss/aws4_request") || !strings.Contains(a, "x-amz-content-sha256") || r.Header.Get("X-Amz-Content-Sha256") == "" {
		t.Fatalf("not signed for aoss: %q %v", a, r.Header)
	}
}

func TestCollectionTestFallsBackToMappingsOnlyWhenTheListIsNotOffered(t *testing.T) {
	c, in, f := setup(t, aossCfg(), aossKeys, func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		if strings.HasPrefix(r.URL.Path, "/_cat") {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":{"type":"not_found","reason":"no handler found for uri [/_cat/indices]"},"status":404}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	if err := c.Test(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.paths(), ","); got != "GET /_cat/indices,GET /_mapping" {
		t.Fatalf("calls: %s", got)
	}
	// neither read offered: the error says what a collection is, and keeps the upstream's words
	c, in, _ = setup(t, aossCfg(), aossKeys, func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":{"type":"not_found","reason":"nothing here"},"status":404}`))
	})
	err := c.Test(context.Background(), in)
	if !errors.Is(err, cx.ErrNotFound) || !strings.Contains(err.Error(), "subset of the OpenSearch API") || !strings.Contains(err.Error(), "nothing here") {
		t.Fatalf("%v", err)
	}
}

func TestCollectionRefusalPointsAtTheDataAccessPolicyAndIsNotRetried(t *testing.T) {
	c, in, f := setup(t, aossCfg(), aossKeys, func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(aossDenied))
	})
	err := c.Test(context.Background(), in)
	if !errors.Is(err, cx.ErrForbidden) || !strings.Contains(err.Error(), "data access policy") || strings.Contains(err.Error(), "AKID") {
		t.Fatalf("%v", err)
	}
	if len(f.paths()) != 1 {
		t.Fatalf("a refusal of the identity must be the answer, not a reason to try another call: %v", f.paths())
	}
	// a domain keeps its own wording (no policy advice for the es service)
	c, in, _ = setup(t, map[string]any{"authType": "sigv4", "region": "eu-west-1", "service": "es"}, aossKeys, func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"error":"forbidden"}`))
	})
	if err := c.Test(context.Background(), in); err == nil || strings.Contains(err.Error(), "data access policy") {
		t.Fatalf("%v", err)
	}
}

func TestCollectionIndexListUsesTheDefaultColumnsThenTheMappings(t *testing.T) {
	// step 1: a collection that rejects the column and unit options
	c, in, f := setup(t, aossCfg(), aossKeys, func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		if r.URL.Query().Get("h") != "" || r.URL.Query().Get("bytes") != "" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"type":"illegal_argument_exception","reason":"request does not support [h]"},"status":400}`))
			return
		}
		_, _ = w.Write([]byte(aossCatDefault))
	})
	frames, err := c.Query(context.Background(), in, q(`{"type":"indices"}`))
	if err != nil {
		t.Fatal(err)
	}
	fr := frames[0]
	if len(f.paths()) != 2 || len(fr.Meta.Warnings) != 0 || fr.Values[0][0] != "app-2" || fr.Values[0][1] != "logs-1" || fr.Values[5][1] != 12.0 || fr.Values[6][1] != nil {
		t.Fatalf("%v %+v %v", f.paths(), fr.Meta, fr.Values)
	}
	// step 2: no _cat/indices at all
	c, in, f = setup(t, aossCfg(), aossKeys, func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		if strings.HasPrefix(r.URL.Path, "/_cat") {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":{"type":"not_found","reason":"no handler"},"status":404}`))
			return
		}
		_, _ = w.Write([]byte(`{"logs-b":{"mappings":{}},"logs-a":{"mappings":{}}}`))
	})
	frames, err = c.Query(context.Background(), in, q(`{"type":"indices","pattern":"logs-*"}`))
	if err != nil {
		t.Fatal(err)
	}
	fr = frames[0]
	if fr.Values[0][0] != "logs-a" || fr.Values[0][1] != "logs-b" || fr.Values[3][0] != nil || len(fr.Meta.Warnings) != 1 || !strings.Contains(fr.Meta.Warnings[0], "does not offer _cat/indices") {
		t.Fatalf("%+v %v", fr.Meta, fr.Values)
	}
	if got := f.paths()[len(f.paths())-1]; got != "GET /logs-*/_mapping" {
		t.Fatalf("last call %s", got)
	}
	// a domain does not take the fallback: its error stays an error
	c, in, _ = setup(t, map[string]any{}, nil, func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":"no such"}`))
	})
	if _, err := c.Query(context.Background(), in, q(`{"type":"indices"}`)); err == nil {
		t.Fatal("a domain fell back")
	}
}

// ---- credentials from the server's own AWS identity ----

const (
	envTenant   = "acme"
	envIdentity = "search-reader-prod"
	envHost     = "tenant1.eu-west-1.aoss.amazonaws.com"
)

// envCtx is a call of the workspace the operator opted in.
func envCtx() context.Context { return envCtxOf(envTenant) }

func envCtxOf(tn string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: "u", AuthMethod: tenant.AuthSession})
}

// allowEnvCreds is an operator who turned the switch on, named the role, and opted in one workspace.
func allowEnvCreds(t *testing.T) {
	t.Helper()
	p := netguard.Platform()
	t.Cleanup(func() { netguard.SetPlatform(p) })
	q := p
	q.AllowAWSEnvironmentCredentials = true
	q.AWSEnvironmentTenants = []string{envTenant}
	q.AWSEnvironmentIdentity = envIdentity
	netguard.SetPlatform(q)
}

// envServer is a TLS endpoint standing for the AWS host envHost: the connector dials it through Options.Resolve, so the URL, the host check and the
// certificate check are the real ones.
func envServer(t *testing.T) (*fake, *httptest.Server, func(string) (string, bool)) {
	t.Helper()
	f := &fake{h: static(`[]`)}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	return f, srv, func(h string) (string, bool) {
		if h == envHost {
			return srv.Listener.Addr().String(), true
		}
		return "", false
	}
}

func envConfig(srv *httptest.Server) map[string]any {
	pemb := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	return map[string]any{"authType": "sigv4", "region": "eu-west-1", "service": "aoss", "awsCredentials": "environment", "awsIdentityLabel": envIdentity,
		"baseUrl": "https://" + envHost, "tlsCaPem": string(pemb), "tlsServerName": "example.com"}
}

func envInstance(cfg map[string]any, sec map[string]string) connector.Instance {
	raw, _ := json.Marshal(cfg)
	return connector.Instance{ID: "x", Config: raw, Secrets: sec}
}

type awsFixture struct {
	mu    sync.Mutex
	calls []string
	exp   time.Time
	srv   *httptest.Server
}

func (a *awsFixture) count(prefix string) (n int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, c := range a.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return
}

// newAWSFixture serves the metadata service, the container endpoint and STS the way AWS documents them.
func newAWSFixture(t *testing.T, now func() time.Time) *awsFixture {
	a := &awsFixture{}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.calls = append(a.calls, r.Method+" "+r.URL.Path)
		exp := a.exp
		if exp.IsZero() {
			exp = now().Add(time.Hour)
		}
		a.mu.Unlock()
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/latest/api/token":
			if r.Header.Get("X-aws-ec2-metadata-token-ttl-seconds") == "" {
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write([]byte("imds-token"))
		case r.URL.Path == "/latest/meta-data/iam/security-credentials/":
			if r.Header.Get("X-aws-ec2-metadata-token") != "imds-token" { // IMDSv1 is refused, like a host that enforces v2
				w.WriteHeader(401)
				return
			}
			_, _ = w.Write([]byte("nebula-role\n"))
		case r.URL.Path == "/latest/meta-data/iam/security-credentials/nebula-role":
			_, _ = w.Write([]byte(`{"Code":"Success","AccessKeyId":"ASIAIMDS","SecretAccessKey":"imds-secret","Token":"imds-token-x","Expiration":"` + exp.UTC().Format(time.RFC3339) + `"}`))
		case r.URL.Path == "/v2/credentials/abc":
			_, _ = w.Write([]byte(`{"AccessKeyId":"ASIAECS","SecretAccessKey":"ecs-secret","Token":"ecs-token","Expiration":"` + exp.UTC().Format(time.RFC3339) + `"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/sts":
			_ = r.ParseForm()
			if r.Form.Get("Action") != "AssumeRoleWithWebIdentity" || r.Form.Get("WebIdentityToken") != "jwt-from-file" || r.Form.Get("RoleArn") == "" {
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write([]byte(`<AssumeRoleWithWebIdentityResponse><AssumeRoleWithWebIdentityResult><Credentials><AccessKeyId>ASIAWEB</AccessKeyId><SecretAccessKey>web-secret</SecretAccessKey><SessionToken>web-token</SessionToken><Expiration>` + exp.UTC().Format(time.RFC3339) + `</Expiration></Credentials></AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func envConnector(t *testing.T, env map[string]string, now func() time.Time) (*Connector, connector.Instance, *fake, *awsFixture) {
	t.Helper()
	a := newAWSFixture(t, now)
	f, srv, res := envServer(t)
	in := envInstance(envConfig(srv), nil)
	c := New(Options{AllowLoopback: true, Resolve: res, AWS: &AWSEnv{
		Getenv:   func(k string) string { return env[k] },
		ReadFile: func(p string) ([]byte, error) { return []byte("jwt-from-file\n"), nil },
		IMDS:     a.srv.URL, ECS: a.srv.URL, STS: func(string) string { return a.srv.URL + "/sts" }, Client: a.srv.Client(), Now: now,
	}})
	return c, in, f, a
}

func keyIDOf(r recorded) string {
	a := r.Header.Get("Authorization")
	i := strings.Index(a, "Credential=")
	if i < 0 {
		return ""
	}
	return strings.SplitN(a[i+len("Credential="):], "/", 2)[0]
}

func TestEnvironmentCredentialsAreOffUnlessTheOperatorAllowsThem(t *testing.T) {
	c, in, f, a := envConnector(t, map[string]string{"AWS_ACCESS_KEY_ID": "AKIDENV", "AWS_SECRET_ACCESS_KEY": "s"}, time.Now)
	err := c.Test(envCtx(), in)
	if !errors.Is(err, cx.ErrBadRequest) || !strings.Contains(err.Error(), "connectors.allow_aws_environment_credentials") {
		t.Fatalf("%v", err)
	}
	if len(f.paths()) != 0 || len(a.calls) != 0 {
		t.Fatal("a refused datasource reached out")
	}
	allowEnvCreds(t)
	// and stored keys together with the environment are refused, not silently preferred
	_, srv2, _ := envServer(t)
	in2 := envInstance(envConfig(srv2), aossKeys)
	if err := c.Test(envCtx(), in2); !errors.Is(err, cx.ErrBadRequest) || !strings.Contains(err.Error(), "remove the stored AWS keys") {
		t.Fatalf("%v", err)
	}
}

func TestEnvironmentCredentialChain(t *testing.T) {
	allowEnvCreds(t)
	now := func() time.Time { return time.Now() }
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
		hits string // the call prefix the source must have made
	}{
		"environment variables": {map[string]string{"AWS_ACCESS_KEY_ID": "AKIDENV", "AWS_SECRET_ACCESS_KEY": "s", "AWS_SESSION_TOKEN": "t"}, "AKIDENV", ""},
		"web identity":          {map[string]string{"AWS_WEB_IDENTITY_TOKEN_FILE": "/var/run/token", "AWS_ROLE_ARN": "arn:aws:iam::123456789012:role/nebula"}, "ASIAWEB", "POST /sts"},
		"container":             {map[string]string{"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": "/v2/credentials/abc"}, "ASIAECS", "GET /v2/credentials/abc"},
		"instance profile":      {map[string]string{}, "ASIAIMDS", "GET /latest/meta-data/iam/security-credentials/nebula-role"},
	} {
		c, in, f, a := envConnector(t, tc.env, now)
		if err := c.Test(envCtx(), in); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := keyIDOf(f.last()); got != tc.want {
			t.Errorf("%s: signed with %q, want %q", name, got, tc.want)
		}
		if tc.hits != "" && a.count(tc.hits) != 1 {
			t.Errorf("%s: calls %v", name, a.calls)
		}
		if tok := f.last().Header.Get("X-Amz-Security-Token"); name != "environment variables" && tok == "" {
			t.Errorf("%s: no session token on the request", name)
		}
	}
}

func TestEnvironmentCredentialsAreCachedUntilTheyAreAboutToExpire(t *testing.T) {
	allowEnvCreds(t)
	clk := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	now := func() time.Time { return clk }
	c, in, f, a := envConnector(t, map[string]string{"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": "/v2/credentials/abc"}, now)
	a.exp = clk.Add(time.Hour)
	for i := 0; i < 3; i++ {
		if err := c.Test(envCtx(), in); err != nil {
			t.Fatal(err)
		}
	}
	if a.count("GET /v2/credentials") != 1 {
		t.Fatalf("not cached: %v", a.calls)
	}
	clk = clk.Add(56 * time.Minute) // inside the five minutes before expiry
	a.mu.Lock()
	a.exp = clk.Add(time.Hour)
	a.mu.Unlock()
	if err := c.Test(envCtx(), in); err != nil || a.count("GET /v2/credentials") != 2 {
		t.Fatalf("not refreshed: %v %v", err, a.calls)
	}
	_ = f
}

func TestEnvironmentCredentialFailureIsPlainHeldAndNeverFallsBackToV1(t *testing.T) {
	allowEnvCreds(t)
	clk := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	now := func() time.Time { return clk }
	// an instance that answers the token request with an error: no IMDSv1 retry, a plain message, nothing secret in it
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			w.WriteHeader(403)
			return
		}
		t.Errorf("an unauthenticated (IMDSv1) call: %s %s", r.Method, r.URL.Path)
	}))
	defer bad.Close()
	f, srv, res := envServer(t)
	in := envInstance(envConfig(srv), nil)
	c := New(Options{AllowLoopback: true, Resolve: res, AWS: &AWSEnv{Getenv: func(string) string { return "" }, IMDS: bad.URL, Client: bad.Client(), Now: now}})
	err := c.Test(envCtx(), in)
	if !errors.Is(err, cx.ErrUnauthorized) || !strings.Contains(err.Error(), "could not find AWS credentials in its own environment") || strings.Contains(err.Error(), "instance") || len(f.paths()) != 0 {
		t.Fatalf("%v %v", err, f.paths())
	}
	// the failure is held, not repeated on every query
	n := 0
	bad.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n++; w.WriteHeader(403) })
	if err := c.Test(envCtx(), in); err == nil || n != 0 {
		t.Fatalf("asked again inside the hold: %d %v", n, err)
	}
	clk = clk.Add(time.Minute)
	if err := c.Test(envCtx(), in); err == nil || n != 1 {
		t.Fatalf("not asked again after the hold: %d %v", n, err)
	}
}

func TestEnvironmentCredentialInputsAreChecked(t *testing.T) {
	allowEnvCreds(t)
	for name, env := range map[string]map[string]string{
		"role arn":  {"AWS_WEB_IDENTITY_TOKEN_FILE": "/t", "AWS_ROLE_ARN": "not-an-arn", "AWS_EC2_METADATA_DISABLED": "true"},
		"region":    {"AWS_WEB_IDENTITY_TOKEN_FILE": "/t", "AWS_ROLE_ARN": "arn:aws:iam::123456789012:role/r", "AWS_REGION": "evil.example/x#", "AWS_EC2_METADATA_DISABLED": "true"},
		"uri path":  {"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": "/../../admin", "AWS_EC2_METADATA_DISABLED": "true"},
		"uri host":  {"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI": "//evil.example/x", "AWS_EC2_METADATA_DISABLED": "true"},
		"all gone":  {"AWS_EC2_METADATA_DISABLED": "true"},
		"empty key": {"AWS_ACCESS_KEY_ID": "AKID", "AWS_EC2_METADATA_DISABLED": "true"},
	} {
		c, in, f, a := envConnector(t, env, time.Now)
		if name == "region" { // the STS host is built from the region, so a region that is not one must never reach a request
			env["AWS_REGION"] = "evil.example/x#"
		}
		if err := c.Test(envCtx(), in); !errors.Is(err, cx.ErrUnauthorized) {
			t.Errorf("%s: %v", name, err)
		}
		if len(a.calls) != 0 || len(f.paths()) != 0 {
			t.Errorf("%s: a request was made: %v %v", name, a.calls, f.paths())
		}
	}
}

// The metadata clients dial one address only: a fixture on loopback is refused, so a value of the environment can never turn this into a way to reach
// another host.
func TestMetadataClientsDialOnlyTheirOwnAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("x")) }))
	defer srv.Close()
	e := &AWSEnv{}
	for _, addr := range []netguard.MetadataService{netguard.InstanceMetadata, netguard.ContainerMetadata} {
		cl := e.restrictedClient(addr)
		resp, err := cl.Get(srv.URL)
		if err == nil {
			resp.Body.Close()
			t.Fatalf("%s client reached %s", addr, srv.URL)
		}
		if !strings.Contains(err.Error(), "blocked") {
			t.Errorf("%v", err)
		}
	}
}

func TestSchemaDocumentsDomainAndCollection(t *testing.T) {
	var cfg struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(New(Options{}).ConfigSchema(), &cfg); err != nil {
		t.Fatal(err)
	}
	d := cfg.Properties["service"].Description
	for _, want := range []string{"domain", "Serverless", "data access policy", "aoss", "es"} {
		if !strings.Contains(d, want) {
			t.Errorf("service help lacks %q: %s", want, d)
		}
	}
	if !strings.Contains(cfg.Properties["awsCredentials"].Description, "connectors.allow_aws_environment_credentials") {
		t.Error("awsCredentials help does not name the operator switch")
	}
}
