// Package oidctest is a small in-process OpenID Connect provider for tests (Go tests and the Playwright
// harness alike). It speaks discovery, JWKS, the authorization endpoint (auto-approves, no UI) and the token
// endpoint with PKCE. Misbehaviour switches let tests prove that a relying party rejects forged, expired or
// mismatched tokens. It only ever listens on 127.0.0.1.
package oidctest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Misbehave switches make the provider do something a relying party must reject.
type Misbehave struct {
	ForgeSignature   bool                // sign the id_token with a key that is not in the JWKS
	Expired          bool                // exp in the past
	WrongNonce       bool                // nonce differs from the request
	WrongAudience    bool                // aud is another client
	WrongIssuer      bool                // iss is not this provider
	AlgNone          bool                // unsigned token with alg none
	SkipPKCECheck    bool                // accept any code_verifier (to show the RP still sends a correct one)
	ChallengeMutator func(string) string // alters the stored code_challenge (simulates a PKCE mismatch)
	DropNonce        bool                // omit nonce from the token
	StateOverride    string              // return this state instead of the request's
}

// Provider is one running issuer.
type Provider struct {
	URL          string // issuer, e.g. http://127.0.0.1:41233
	ClientID     string
	ClientSecret string

	ln   net.Listener
	srv  *http.Server
	key  *rsa.PrivateKey
	kid  string
	evil *rsa.PrivateKey

	mu     sync.Mutex
	users  map[string]map[string]any // login_hint -> claims (must include sub)
	codes  map[string]*codeRec
	Behave Misbehave
	// Requests records the authorization requests received, newest last.
	Requests []url.Values
	// TokenRequests records the token endpoint forms received.
	TokenRequests []url.Values
	Now           func() time.Time
}

type codeRec struct {
	clientID, redirect, challenge, nonce string
	claims                               map[string]any
	used                                 bool
}

// Start listens on addr ("" means 127.0.0.1:0). Only loopback addresses are accepted.
func Start(addr string) (*Provider, error) {
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return nil, fmt.Errorf("oidctest: refusing to listen on %q, loopback only", addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	evil, _ := rsa.GenerateKey(rand.Reader, 2048)
	p := &Provider{URL: "http://" + ln.Addr().String(), ClientID: "nebula-test", ClientSecret: randStr(16), ln: ln,
		key: key, evil: evil, kid: "k1", users: map[string]map[string]any{}, codes: map[string]*codeRec{}, Now: time.Now}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /jwks", p.jwks)
	mux.HandleFunc("GET /authorize", p.authorize)
	mux.HandleFunc("POST /token", p.token)
	p.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go p.srv.Serve(ln)
	return p, nil
}

func (p *Provider) Close() { _ = p.srv.Close() }

// SetUser registers claims for a login_hint. "sub" is required; email, groups, name and custom claims pass through.
// The authorization endpoint signs in the user named by login_hint, or "default".
func (p *Provider) SetUser(hint string, claims map[string]any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.users[hint] = claims
}

// Set changes the misbehaviour switches.
func (p *Provider) Set(m Misbehave) { p.mu.Lock(); p.Behave = m; p.mu.Unlock() }

func randStr(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (p *Provider) discovery(w http.ResponseWriter, r *http.Request) {
	iss := p.URL
	writeJSON(w, map[string]any{"issuer": iss, "authorization_endpoint": iss + "/authorize", "token_endpoint": iss + "/token",
		"jwks_uri": iss + "/jwks", "response_types_supported": []string{"code"}, "id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported": []string{"S256"}})
}

func (p *Provider) jwks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"keys": []map[string]string{{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": p.kid,
		"n": base64.RawURLEncoding.EncodeToString(p.key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(p.key.E)).Bytes())}}})
}

func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Requests = append(p.Requests, q)
	if q.Get("response_type") != "code" || q.Get("client_id") != p.ClientID || q.Get("redirect_uri") == "" {
		http.Error(w, "bad authorization request", 400)
		return
	}
	hint := q.Get("login_hint")
	if hint == "" {
		hint = "default"
	}
	claims, ok := p.users[hint]
	if !ok {
		http.Error(w, "unknown user "+hint, 400)
		return
	}
	ch := q.Get("code_challenge")
	if p.Behave.ChallengeMutator != nil {
		ch = p.Behave.ChallengeMutator(ch)
	}
	code := randStr(18)
	p.codes[code] = &codeRec{clientID: q.Get("client_id"), redirect: q.Get("redirect_uri"), challenge: ch, nonce: q.Get("nonce"), claims: claims}
	state := q.Get("state")
	if p.Behave.StateOverride != "" {
		state = p.Behave.StateOverride
	}
	u, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "bad redirect_uri", 400)
		return
	}
	rq := u.Query()
	rq.Set("code", code)
	rq.Set("state", state)
	u.RawQuery = rq.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.TokenRequests = append(p.TokenRequests, r.PostForm)
	fail := func(msg string) {
		w.WriteHeader(400)
		writeJSON(w, map[string]string{"error": "invalid_grant", "error_description": msg})
	}
	rec := p.codes[r.PostForm.Get("code")]
	if rec == nil || rec.used {
		fail("unknown or used code")
		return
	}
	rec.used = true
	if r.PostForm.Get("client_id") != rec.clientID || r.PostForm.Get("redirect_uri") != rec.redirect {
		fail("client or redirect mismatch")
		return
	}
	if r.PostForm.Get("client_secret") != p.ClientSecret {
		w.WriteHeader(401)
		writeJSON(w, map[string]string{"error": "invalid_client"})
		return
	}
	if !p.Behave.SkipPKCECheck {
		v := r.PostForm.Get("code_verifier")
		h := sha256.Sum256([]byte(v))
		if v == "" || base64.RawURLEncoding.EncodeToString(h[:]) != rec.challenge {
			fail("PKCE verification failed")
			return
		}
	}
	writeJSON(w, map[string]any{"access_token": randStr(16), "token_type": "Bearer", "expires_in": 300, "id_token": p.idToken(rec)})
}

func (p *Provider) idToken(rec *codeRec) string {
	now := p.Now()
	c := map[string]any{}
	for k, v := range rec.claims {
		c[k] = v
	}
	c["iss"], c["aud"] = p.URL, p.ClientID
	c["iat"], c["exp"] = now.Unix(), now.Add(5*time.Minute).Unix()
	if !p.Behave.DropNonce {
		c["nonce"] = rec.nonce
	}
	if p.Behave.WrongNonce {
		c["nonce"] = "not-the-nonce"
	}
	if p.Behave.WrongAudience {
		c["aud"] = "someone-else"
	}
	if p.Behave.WrongIssuer {
		c["iss"] = "http://evil.example"
	}
	if p.Behave.Expired {
		c["iat"], c["exp"] = now.Add(-2*time.Hour).Unix(), now.Add(-time.Hour).Unix()
	}
	key, alg := p.key, "RS256"
	if p.Behave.ForgeSignature {
		key = p.evil
	}
	hdr := map[string]string{"alg": alg, "typ": "JWT", "kid": p.kid}
	if p.Behave.AlgNone {
		hdr["alg"] = "none"
	}
	hb, _ := json.Marshal(hdr)
	cb, _ := json.Marshal(c)
	signing := base64.RawURLEncoding.EncodeToString(hb) + "." + base64.RawURLEncoding.EncodeToString(cb)
	if p.Behave.AlgNone {
		return signing + "."
	}
	d := sha256.Sum256([]byte(signing))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, d[:])
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// AuthRequests returns a copy of the authorization requests seen so far.
func (p *Provider) AuthRequests() []url.Values {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]url.Values(nil), p.Requests...)
}

// TokenForms returns a copy of the token endpoint requests seen so far.
func (p *Provider) TokenForms() []url.Values {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]url.Values(nil), p.TokenRequests...)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
