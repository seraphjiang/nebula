package httpapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testSigner = "arn:aws:elasticloadbalancing:us-west-2:123456789012:loadbalancer/app/test/50dc6c495c0c9188"
	testKid    = "aaaaaaaa-1111-2222-3333-bbbbbbbbbbbb"
	// the fake key endpoint also serves these two kinds of bad key
	testKidP384 = "p384p384-1111-2222-3333-bbbbbbbbbbbb"
	testKidJunk = "junkjunk-1111-2222-3333-bbbbbbbbbbbb"
)

type albEnv struct {
	t     *testing.T
	key   *ecdsa.PrivateKey
	v     *ALBVerifier
	fetch atomic.Int32
	now   time.Time
}

func newALB(t *testing.T) *albEnv {
	t.Helper()
	e := &albEnv{t: t, now: time.Unix(1_800_000_000, 0)}
	e.key, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKIXPublicKey(&e.key.PublicKey)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	der384, _ := x509.MarshalPKIXPublicKey(&p384.PublicKey)
	pem384 := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der384})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.fetch.Add(1)
		switch r.URL.Path {
		case "/" + testKid:
			_, _ = w.Write(pemBytes)
		case "/" + testKidP384:
			_, _ = w.Write(pem384)
		case "/" + testKidJunk:
			_, _ = w.Write([]byte("this is not a pem"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	v, err := NewALBVerifier(testSigner)
	if err != nil {
		t.Fatal(err)
	}
	v.keysURL = srv.URL
	v.now = func() time.Time { return e.now }
	e.v = v
	return e
}

func enc(v any, pad bool) string {
	b, _ := json.Marshal(v)
	s := base64.RawURLEncoding.EncodeToString(b)
	if pad {
		for len(s)%4 != 0 {
			s += "=" // the ALB pads its base64url segments
		}
	}
	return s
}

func (e *albEnv) token(hdr, claims map[string]any, key *ecdsa.PrivateKey, pad bool) string {
	e.t.Helper()
	h := map[string]any{"alg": "ES256", "kid": testKid, "signer": testSigner}
	for k, v := range hdr {
		h[k] = v
	}
	c := map[string]any{"sub": "user-1", "email": "user@example.com", "exp": e.now.Unix() + 60, "iat": e.now.Unix()}
	for k, v := range claims {
		c[k] = v
	}
	signing := enc(h, pad) + "." + enc(c, pad)
	d := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, key, d[:])
	if err != nil {
		e.t.Fatal(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (e *albEnv) good() string { return e.token(nil, nil, e.key, true) }

func TestALBAcceptsValidToken(t *testing.T) {
	e := newALB(t)
	for _, pad := range []bool{true, false} {
		id, err := e.v.Verify(context.Background(), e.token(nil, nil, e.key, pad))
		if err != nil || id.Subject != "user-1" || id.Email != "user@example.com" {
			t.Fatalf("pad=%v: %+v %v", pad, id, err)
		}
	}
	if n := e.fetch.Load(); n != 1 {
		t.Errorf("public key fetched %d times, want 1 (cached by kid)", n)
	}
}

func TestALBRejectsAttacks(t *testing.T) {
	e := newALB(t)
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	good := e.good()
	parts := strings.Split(good, ".")
	tamperedClaims := enc(map[string]any{"sub": "admin", "exp": e.now.Unix() + 60}, true)

	cases := map[string]string{
		"another load balancer (valid signature, other signer)": e.token(map[string]any{"signer": strings.Replace(testSigner, "test", "evil", 1)}, nil, e.key, true),
		"alg none":                       e.token(map[string]any{"alg": "none"}, nil, e.key, true),
		"alg HS256 (key confusion)":      e.token(map[string]any{"alg": "HS256"}, nil, e.key, true),
		"alg RS256":                      e.token(map[string]any{"alg": "RS256"}, nil, e.key, true),
		"signed by a different key":      e.token(nil, nil, other, true),
		"tampered payload":               parts[0] + "." + tamperedClaims + "." + parts[2],
		"expired":                        e.token(nil, map[string]any{"exp": e.now.Unix() - 1}, e.key, true),
		"no exp":                         e.token(nil, map[string]any{"exp": 0}, e.key, true),
		"issued in the future":           e.token(nil, map[string]any{"iat": e.now.Unix() + 3600}, e.key, true),
		"no subject":                     e.token(nil, map[string]any{"sub": ""}, e.key, true),
		"kid path traversal":             e.token(map[string]any{"kid": "../../etc/passwd"}, nil, e.key, true),
		"kid with a url":                 e.token(map[string]any{"kid": "http://evil.example/key"}, nil, e.key, true),
		"unknown kid":                    e.token(map[string]any{"kid": "zzzzzzzz-0000-0000-0000-000000000000"}, nil, e.key, true),
		"endpoint serves a P-384 key":    e.token(map[string]any{"kid": testKidP384}, nil, e.key, true),
		"endpoint serves a non-PEM body": e.token(map[string]any{"kid": testKidJunk}, nil, e.key, true),
		"two segments":                   parts[0] + "." + parts[1],
		"empty":                          "",
		"garbage":                        "a.b.c",
		"signature truncated":            parts[0] + "." + parts[1] + "." + parts[2][:20],
		"empty signature":                parts[0] + "." + parts[1] + ".",
	}
	for name, tok := range cases {
		if id, err := e.v.Verify(context.Background(), tok); err == nil {
			t.Errorf("%s: ACCEPTED %+v", name, id)
		}
	}
	// the control still passes, so the rejections above are for the right reasons
	if _, err := e.v.Verify(context.Background(), good); err != nil {
		t.Fatalf("control token rejected: %v", err)
	}
}

func TestALBWrongCurveIsRejectedForTheRightReason(t *testing.T) {
	e := newALB(t)
	_, err := e.v.Verify(context.Background(), e.token(map[string]any{"kid": testKidP384}, nil, e.key, true))
	if err == nil || !strings.Contains(err.Error(), "P-256") {
		t.Errorf("want a curve error, got %v", err)
	}
	_, err = e.v.Verify(context.Background(), e.token(map[string]any{"kid": testKidJunk}, nil, e.key, true))
	if err == nil || !strings.Contains(err.Error(), "PEM") {
		t.Errorf("want a PEM error, got %v", err)
	}
}

func TestALBKeyEndpointFailureRejects(t *testing.T) {
	e := newALB(t)
	e.v.keysURL = "http://127.0.0.1:1" // nothing listens
	if _, err := e.v.Verify(context.Background(), e.good()); err == nil {
		t.Error("accepted a token when the key could not be fetched")
	}
}

func TestNewALBVerifierValidatesARN(t *testing.T) {
	for _, bad := range []string{"", "not-an-arn", "arn:aws:s3:::bucket", "arn:aws:elasticloadbalancing:../evil:1:loadbalancer/app/x/y", "arn:aws:elasticloadbalancing:us-west-2"} {
		if _, err := NewALBVerifier(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	v, err := NewALBVerifier(testSigner)
	if err != nil || v.keysURL != "https://public-keys.auth.elb.us-west-2.amazonaws.com" {
		t.Errorf("%v %v", v, err)
	}
}

func albReq(e *albEnv, user, token string) *http.Request {
	r := req(testSecret, user)
	if token != "" {
		r.Header.Set(HeaderALBData, token)
	}
	return r
}

func TestProxyAuthWithALB(t *testing.T) {
	e := newALB(t)
	pa, _ := NewProxyAuth(testSecret, "demo", []string{"user@example.com"})
	pa.WithALB(e.v, nil)

	// the situation H7 exists for: the secret is right (request came through the proxy) but the identity is forged
	if _, ok := pa.Authenticate(albReq(e, "user-1", "")); ok {
		t.Error("accepted a forwarded identity without a signed token")
	}
	if _, ok := pa.Authenticate(albReq(e, "admin", e.good())); ok {
		t.Error("accepted a forwarded user that differs from the signed subject")
	}
	if _, ok := pa.Authenticate(albReq(e, "user-1", e.token(nil, nil, func() *ecdsa.PrivateKey { k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader); return k }(), true))); ok {
		t.Error("accepted a token signed by an unknown key")
	}
	r := albReq(e, "user-1", e.good())
	r.Header.Set(HeaderProxySecret, "wrong-wrong-wrong-wrong-wrong-wrong-wrong")
	if _, ok := pa.Authenticate(r); ok {
		t.Error("accepted a valid token without the proxy secret")
	}

	// allowlisted by the email in the signed token
	p, ok := pa.Authenticate(albReq(e, "user-1", e.good()))
	if !ok || !p.HasScope("admin") || p.UserID != "user-1" || p.Name != "user@example.com" {
		t.Errorf("admin by email: %+v %v", p, ok)
	}
	// someone else who is signed in but not on the list is a plain user
	other := e.token(nil, map[string]any{"sub": "user-2", "email": "someone@else.com"}, e.key, true)
	p, ok = pa.Authenticate(albReq(e, "user-2", other))
	if !ok || p.HasScope("admin") || p.HasScope("write") || !p.HasScope("read") {
		t.Errorf("non-admin: %+v %v", p, ok)
	}
	// an unverified header cannot claim an allowlisted email
	spoof := e.token(nil, map[string]any{"sub": "user-3", "email": "attacker@evil.com"}, e.key, true)
	r = albReq(e, "user-3", spoof)
	r.Header.Set("X-Forwarded-Email", "user@example.com")
	if p, ok := pa.Authenticate(r); !ok || p.HasScope("admin") {
		t.Errorf("header spoof granted admin: %+v", p)
	}
}
