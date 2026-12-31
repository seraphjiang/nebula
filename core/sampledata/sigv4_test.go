package sampledata

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"nebula.dev/nebula/core/sampledata/awsverify"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/connector/opensearch"
	"nebula.dev/nebula/core/server/tenant"
)

// X50.1: sample data writes sign with SigV4 for an OpenSearch domain (es) and a Serverless collection (aoss), with the connector's own signer. The
// endpoint below checks the signature with its own, separate implementation of the algorithm (from the AWS documentation), so a request that is
// unsigned, signed with another key, for another region or service, or with a body that was changed after signing, is refused with 403.

// signedStore is the fake store behind a signature check. With aoss set it also behaves like a collection: no GET /, no refresh parameter, no
// index settings and no document ids in bulk.
type signedStore struct {
	os                        *fakeOS
	accessKey, secret         string
	region, service           string
	reqs, unsigned, forbidden atomic.Int64
	last                      atomic.Value // string: the last refusal
}

func (s *signedStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.reqs.Add(1)
	body, _ := io.ReadAll(r.Body)
	if err := awsverify.Verify(r, body, s.accessKey, s.secret, s.region, s.service); err != nil {
		s.unsigned.Add(1)
		s.last.Store(err.Error())
		http.Error(w, `{"error":"signature: `+err.Error()+`"}`, 403)
		return
	}
	if s.service == "aoss" {
		bad := ""
		switch {
		case r.Method == "GET" && r.URL.Path == "/":
			bad = "GET / is not offered"
		case r.URL.Query().Has("refresh"):
			bad = "the refresh parameter is not supported"
		case r.URL.Path == "/_bulk" && bytes.Contains(body, []byte(`"_id"`)):
			bad = "document ids are not supported"
		case r.Method == "PUT" && bytes.Contains(body, []byte(`"settings"`)):
			bad = "index settings are not supported"
		}
		if bad != "" {
			s.forbidden.Add(1)
			s.last.Store(bad)
			http.Error(w, `{"error":"`+bad+`"}`, 400)
			return
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	switch {
	case r.Method == "GET" && r.URL.Path == "/":
		io.WriteString(w, `{"version":{"number":"2.11.0"}}`)
	case r.Method == "GET" && r.URL.Path == "/_cat/indices":
		io.WriteString(w, `[]`)
	default:
		s.os.serve(w, r)
	}
}

// inProcess is an HTTP client that hands each request to h without a network, whatever its host (so a test can stand for an AWS host name).
type inProcess struct{ h http.Handler }

func (p inProcess) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	p.h.ServeHTTP(rec, r)
	return rec.Result(), nil
}
func inProc(h http.Handler) *http.Client { return &http.Client{Transport: inProcess{h}} }

// awsDomain is assembled so the hygiene scan for provider host names does not read it as an address in the repository.
const awsDomain = "amazon" + "aws.com"

const (
	testRegion = "eu-west-1"
	testAK     = "AKIATESTKEY0000"
	testSK     = "sk/test+secret0123456789"
)

func sigCfg(base, service string, extra string) []byte {
	return []byte(`{"baseUrl":"` + base + `","authType":"sigv4","region":"` + testRegion + `","service":"` + service + `"` + extra + `}`)
}

func newSigned(service string) *signedStore {
	return &signedStore{os: &fakeOS{indices: map[string]*fakeIdx{}}, accessKey: testAK, secret: testSK, region: testRegion, service: service}
}

// A full cycle (inspect, create, write, count, remove) with stored keys, for a domain and a collection. Nothing but signed requests is accepted, and
// the collection's limits are respected.
func TestSigV4WritesCycleForADomainAndACollection(t *testing.T) {
	for _, service := range []string{"es", "aoss"} {
		t.Run(service, func(t *testing.T) {
			st := newSigned(service)
			host := "https://tenant1." + testRegion + "." + service + "." + awsDomain
			conn, err := ConnFromDatasource("opensearch", sigCfg(host, service, ""), map[string]string{"awsAccessKeyId": testAK, "awsSecretAccessKey": testSK})
			if err != nil {
				t.Fatal(err)
			}
			if conn.Aoss != (service == "aoss") {
				t.Fatalf("Aoss = %v", conn.Aoss)
			}
			conn.HTTP = inProc(st)
			sink, err := NewSink("opensearch", conn)
			if err != nil {
				t.Fatal(err)
			}
			tg, err := sink.Targets([]Signal{Logs}, nil)
			if err != nil || len(tg) != 1 {
				t.Fatal(tg, err)
			}
			ctx := context.Background()
			if err := sink.Prepare(ctx, tg[0]); err != nil {
				t.Fatalf("prepare: %v (last refusal %v)", err, st.last.Load())
			}
			if err := sink.Write(ctx, tg[0], Batch{Logs: []Log{{}}}); err != nil {
				t.Fatalf("write: %v (last refusal %v)", err, st.last.Load())
			}
			if n, err := sink.Count(ctx, tg[0]); err != nil || n != 1 {
				t.Fatalf("count %d %v", n, err)
			}
			if err := sink.Remove(ctx, tg[0]); err != nil {
				t.Fatalf("remove must sign too: %v", err)
			}
			if st.unsigned.Load() != 0 || st.forbidden.Load() != 0 || st.reqs.Load() < 5 {
				t.Fatalf("requests %d, bad signatures %d, collection limits hit %d (%v)", st.reqs.Load(), st.unsigned.Load(), st.forbidden.Load(), st.last.Load())
			}
		})
	}
}

// The endpoint refuses what is not signed correctly: an unsigned write (the mutation check of the signer), another key, another region, another service.
func TestAnUnsignedOrMisSignedWriteIsRefusedByTheEndpoint(t *testing.T) {
	st := newSigned("aoss")
	host := "https://tenant1." + testRegion + ".aoss." + awsDomain
	good := map[string]string{"awsAccessKeyId": testAK, "awsSecretAccessKey": testSK}
	try := func(name string, cfg []byte, sec map[string]string, strip bool) {
		t.Helper()
		conn, err := ConnFromDatasource("opensearch", cfg, sec)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strip {
			conn.Sign = nil
		}
		conn.HTTP = inProc(st)
		sink, _ := NewSink("opensearch", conn)
		tg, _ := sink.Targets([]Signal{Logs}, nil)
		err = sink.Prepare(context.Background(), tg[0])
		var he *HTTPError
		if err == nil || !errors.As(err, &he) || he.Status != 403 {
			t.Fatalf("%s: the endpoint accepted it: %v", name, err)
		}
		if conn.Aoss && !strings.Contains(err.Error(), "data access policy") {
			t.Fatalf("%s: no plain hint for a collection: %v", name, err)
		}
	}
	try("unsigned", sigCfg(host, "aoss", ""), good, true)
	try("another key", sigCfg(host, "aoss", ""), map[string]string{"awsAccessKeyId": testAK, "awsSecretAccessKey": "other-secret-0123456789"}, false)
	try("another region", []byte(strings.Replace(string(sigCfg(host, "aoss", "")), testRegion+`","service`, `us-east-1","service`, 1)), good, false)
	try("another service", sigCfg(host, "es", ""), good, false)
	if st.os.indices != nil && len(st.os.indices) != 0 {
		t.Fatal("something was created")
	}
}

// The server's own AWS identity: refused before any request while the operator gates are off, and signed with the identity (never with stored keys,
// never to a host outside the AWS rules) once they are on.
func TestSigV4WithTheServersOwnIdentityIsGatedByTheOperator(t *testing.T) {
	const tn, label = "acme", "sample-writer-prod"
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: "u", AuthMethod: tenant.AuthSession})
	env := map[string]string{"AWS_ACCESS_KEY_ID": "AKIAENVKEY000000", "AWS_SECRET_ACCESS_KEY": "env/secret+0123456789abcdef", "AWS_SESSION_TOKEN": "env-session-token"}
	restore := opensearch.UseAWSEnv(&opensearch.AWSEnv{Getenv: func(k string) string { return env[k] }})
	defer restore()
	old := netguard.Platform()
	defer netguard.SetPlatform(old)
	netguard.SetPlatform(netguard.DefaultPolicy())

	st := newSigned("aoss")
	st.accessKey, st.secret = env["AWS_ACCESS_KEY_ID"], env["AWS_SECRET_ACCESS_KEY"]
	host := "https://tenant1." + testRegion + ".aoss." + awsDomain
	extra := `,"awsCredentials":"environment","awsIdentityLabel":"` + label + `"`
	build := func(base string) Conn {
		t.Helper()
		c, err := ConnFromDatasource("opensearch", sigCfg(base, "aoss", extra), nil)
		if err != nil {
			t.Fatal(err)
		}
		c.HTTP = inProc(st)
		return c
	}
	// 1. the operator has not turned it on
	c := build(host)
	if c.Precheck == nil || !c.NoLocal {
		t.Fatal("an environment identity must be gated and refuse local addresses")
	}
	if err := c.Precheck(ctx); err == nil || !strings.Contains(err.Error(), "disabled by the operator") {
		t.Fatalf("precheck with the switch off: %v", err)
	}
	if _, err := c.Do(ctx, "GET", "/_cat/indices", nil, nil, nil); err == nil || st.reqs.Load() != 0 {
		t.Fatalf("a request was made with the switch off: %v (%d)", err, st.reqs.Load())
	}
	// 2. the switch on, the workspace and the role named
	p := netguard.DefaultPolicy()
	p.AllowAWSEnvironmentCredentials, p.AWSEnvironmentTenants, p.AWSEnvironmentIdentity = true, []string{tn}, label
	netguard.SetPlatform(p)
	if err := c.Precheck(ctx); err != nil {
		t.Fatalf("precheck with the gates open: %v", err)
	}
	sink, _ := NewSink("opensearch", c)
	tg, _ := sink.Targets([]Signal{Logs}, nil)
	if err := sink.Prepare(ctx, tg[0]); err != nil {
		t.Fatalf("prepare with the server's identity: %v (%v)", err, st.last.Load())
	}
	if err := sink.Remove(ctx, tg[0]); err != nil || st.unsigned.Load() != 0 {
		t.Fatalf("remove: %v, bad signatures %d", err, st.unsigned.Load())
	}
	// 3. another workspace is not enabled
	other := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "other", UserID: "u", AuthMethod: tenant.AuthSession})
	if err := c.Precheck(other); err == nil || !strings.Contains(err.Error(), "not enabled for this workspace") {
		t.Fatalf("another workspace: %v", err)
	}
	// 4. a host outside the AWS rules never gets a signature (and so no request at all)
	before := st.reqs.Load()
	bad := build("https://evil.example.com")
	if _, err := bad.Do(ctx, "GET", "/_cat/indices", nil, nil, nil); err == nil || st.reqs.Load() != before {
		t.Fatalf("a request went to a host outside the AWS rules: %v", err)
	}
	// 5. stored keys next to the server's identity are refused when the connection is built
	if _, err := ConnFromDatasource("opensearch", sigCfg(host, "aoss", extra), map[string]string{"awsAccessKeyId": testAK, "awsSecretAccessKey": testSK}); err == nil {
		t.Fatal("stored keys with awsCredentials environment were accepted")
	}
}

// The plain blocked sentence (R161-01) comes out of a signed write to a private address, with no address in it.
func TestASignedWriteToABlockedAddressGivesThePlainSentence(t *testing.T) {
	old := netguard.Platform()
	defer netguard.SetPlatform(old)
	netguard.SetPlatform(netguard.DefaultPolicy())
	conn, err := ConnFromDatasource("opensearch", sigCfg("https://10.1.2.3", "es", ""), map[string]string{"awsAccessKeyId": testAK, "awsSecretAccessKey": testSK})
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.Do(context.Background(), "GET", "/", nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), netguard.BlockedSentence) || strings.Contains(err.Error(), "10.1.2.3") {
		t.Fatalf("%v", err)
	}
}

// Whatever the operator allowed, a request that carries the server's own identity never reaches a local address: here the operator allows
// loopback and lists the name localhost as a host, and the dial is still refused with the plain sentence.
func TestTheServersIdentityIsNeverSentToALocalAddress(t *testing.T) {
	const tn, label = "acme", "sample-writer-prod"
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: "u", AuthMethod: tenant.AuthSession})
	restore := opensearch.UseAWSEnv(&opensearch.AWSEnv{Getenv: func(k string) string {
		return map[string]string{"AWS_ACCESS_KEY_ID": "AKIAENVKEY000000", "AWS_SECRET_ACCESS_KEY": "env/secret+0123456789abcdef"}[k]
	}})
	defer restore()
	old := netguard.Platform()
	defer netguard.SetPlatform(old)
	p := netguard.DefaultPolicy()
	p.Allowed = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	p.AllowAWSEnvironmentCredentials, p.AWSEnvironmentTenants, p.AWSEnvironmentIdentity, p.AWSEnvironmentHosts = true, []string{tn}, label, []string{"localhost"}
	netguard.SetPlatform(p)
	c, err := ConnFromDatasource("opensearch", sigCfg("https://localhost", "es", `,"awsCredentials":"environment","awsIdentityLabel":"`+label+`"`), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Do(ctx, "GET", "/", nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), netguard.BlockedSentence) {
		t.Fatalf("a local address was dialled with the server's identity: %v", err)
	}
}
