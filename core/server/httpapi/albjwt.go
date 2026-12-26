package httpapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// HeaderALBData is the signed JWT an AWS Application Load Balancer adds after OIDC login.
const HeaderALBData = "X-Amzn-Oidc-Data"

var (
	kidRe    = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)
	regionRe = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]$`)
)

// ALBIdentity is what a verified load balancer token says about the user.
type ALBIdentity struct {
	Subject string
	Email   string
	Name    string
}

// ALBVerifier checks the ES256 JWT that an ALB signs after authenticating the user. It pins the ALB's ARN
// (the "signer" in the JWT header), so a token from anyone else's load balancer is rejected even though its
// signature is valid. The public key is fetched from the ALB's regional key endpoint and cached by key id.
type ALBVerifier struct {
	signer  string
	keysURL string // base URL for keys; overridable for tests
	client  *http.Client
	now     func() time.Time
	mu      sync.Mutex
	keys    map[string]*ecdsa.PublicKey
}

// SetKeyEndpoint overrides the base URL the signing keys are fetched from (default: the regional AWS endpoint). For
// air gapped installs with a key mirror, and for tests that run a fake key server.
func (v *ALBVerifier) SetKeyEndpoint(baseURL string) { v.keysURL = strings.TrimRight(baseURL, "/") }

// NewALBVerifier pins the ARN of the load balancer, e.g.
// arn:aws:elasticloadbalancing:us-west-2:123456789012:loadbalancer/app/name/50dc6c495c0c9188.
func NewALBVerifier(signerARN string) (*ALBVerifier, error) {
	parts := strings.Split(signerARN, ":")
	if len(parts) < 6 || parts[0] != "arn" || parts[2] != "elasticloadbalancing" || !regionRe.MatchString(parts[3]) {
		return nil, fmt.Errorf("--alb-signer must be the ARN of an Application Load Balancer (arn:aws:elasticloadbalancing:<region>:<account>:loadbalancer/app/...)")
	}
	return &ALBVerifier{
		signer:  signerARN,
		keysURL: "https://public-keys.auth.elb." + parts[3] + ".amazonaws.com",
		client:  &http.Client{Timeout: 5 * time.Second},
		now:     time.Now,
		keys:    map[string]*ecdsa.PublicKey{},
	}, nil
}

func b64(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

var errBadToken = errors.New("invalid load balancer token")

// Verify validates the token and returns the identity. Every failure is an error; nothing is trusted on error.
func (v *ALBVerifier) Verify(ctx context.Context, token string) (ALBIdentity, error) {
	var zero ALBIdentity
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return zero, errBadToken
	}
	hb, err1 := b64(parts[0])
	pb, err2 := b64(parts[1])
	sig, err3 := b64(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return zero, errBadToken
	}
	var h struct {
		Alg    string `json:"alg"`
		Kid    string `json:"kid"`
		Signer string `json:"signer"`
	}
	if json.Unmarshal(hb, &h) != nil || h.Alg != "ES256" { // no "none", no HS256 key-confusion
		return zero, errBadToken
	}
	if h.Signer != v.signer {
		return zero, fmt.Errorf("token was signed by a different load balancer (%q)", h.Signer)
	}
	if !kidRe.MatchString(h.Kid) {
		return zero, errBadToken
	}
	if len(sig) != 64 {
		return zero, errBadToken
	}
	key, err := v.key(ctx, h.Kid)
	if err != nil {
		return zero, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(key, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return zero, errors.New("bad signature")
	}
	var c struct {
		Sub   string  `json:"sub"`
		Email string  `json:"email"`
		Name  string  `json:"name"`
		Exp   float64 `json:"exp"`
		Iat   float64 `json:"iat"`
	}
	if json.Unmarshal(pb, &c) != nil || c.Sub == "" {
		return zero, errBadToken
	}
	now := float64(v.now().Unix())
	if c.Exp == 0 || now > c.Exp {
		return zero, errors.New("token expired")
	}
	if c.Iat > now+60 {
		return zero, errors.New("token issued in the future")
	}
	return ALBIdentity{Subject: c.Sub, Email: c.Email, Name: c.Name}, nil
}

func (v *ALBVerifier) key(ctx context.Context, kid string) (*ecdsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.keysURL+"/"+kid, nil)
	if err != nil {
		return nil, err
	}
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetching load balancer public key: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetching load balancer public key: status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(body)
	if blk == nil {
		return nil, errors.New("load balancer public key is not PEM")
	}
	pub, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	k, ok := pub.(*ecdsa.PublicKey)
	if !ok || k.Curve != elliptic.P256() {
		return nil, errors.New("load balancer public key is not ECDSA P-256")
	}
	if len(v.keys) > 64 {
		v.keys = map[string]*ecdsa.PublicKey{}
	}
	v.keys[kid] = k
	return k, nil
}
