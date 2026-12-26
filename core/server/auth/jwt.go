package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// jwks caches the issuer's signing keys. An unknown kid triggers one refetch, at most every 30 seconds, so a
// key rotation works but a flood of forged kids cannot hammer the issuer.
type jwks struct {
	url    string
	client *http.Client
	now    func() time.Time
	mu     sync.Mutex
	keys   map[string]crypto.PublicKey
	loaded time.Time
	tried  time.Time
}

func (j *jwks) key(ctx context.Context, kid string) (crypto.PublicKey, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	fresh := j.now().Sub(j.loaded) < 10*time.Minute
	if k, ok := j.keys[kid]; ok && fresh {
		return k, nil
	}
	if kid == "" && len(j.keys) == 1 && fresh {
		for _, k := range j.keys {
			return k, nil
		}
	}
	if j.now().Sub(j.tried) < 30*time.Second && j.keys != nil {
		return nil, errors.New("unknown signing key")
	}
	j.tried = j.now()
	if err := j.fetch(ctx); err != nil {
		return nil, err
	}
	if k, ok := j.keys[kid]; ok {
		return k, nil
	}
	if kid == "" && len(j.keys) == 1 {
		for _, k := range j.keys {
			return k, nil
		}
	}
	return nil, errors.New("unknown signing key")
}

func (j *jwks) fetch(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, j.url, nil)
	if err != nil {
		return err
	}
	resp, err := j.client.Do(req)
	if err != nil {
		return fmt.Errorf("fetching JWKS: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("fetching JWKS: status %d", resp.StatusCode)
	}
	var doc struct {
		Keys []struct {
			Kty, Kid, Use, Crv, N, E, X, Y string
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return fmt.Errorf("JWKS is not valid JSON: %w", err)
	}
	keys := map[string]crypto.PublicKey{}
	for _, k := range doc.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		switch k.Kty {
		case "RSA":
			n, e := bigB64(k.N), bigB64(k.E)
			if n == nil || e == nil || n.BitLen() < 2048 || !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31 {
				continue
			}
			keys[k.Kid] = &rsa.PublicKey{N: n, E: int(e.Int64())}
		case "EC":
			if k.Crv != "P-256" {
				continue
			}
			x, y := bigB64(k.X), bigB64(k.Y)
			if x == nil || y == nil || !elliptic.P256().IsOnCurve(x, y) {
				continue
			}
			keys[k.Kid] = &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}
		}
	}
	if len(keys) == 0 {
		return errors.New("JWKS holds no usable keys (RSA >= 2048 bits or EC P-256)")
	}
	j.keys, j.loaded = keys, j.now()
	return nil
}

func bigB64(s string) *big.Int {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	if err != nil || len(b) == 0 {
		return nil
	}
	return new(big.Int).SetBytes(b)
}

// idClaims are the ID token claims Nebula looks at. Extra claims (groups, tenant) are read from Raw.
type idClaims struct {
	Issuer string
	Sub    string
	Aud    []string
	Azp    string
	Exp    float64
	Iat    float64
	Nbf    float64
	Nonce  string
	Raw    map[string]any
}

// verifyJWT checks signature and header only (RS256 or ES256; "none" and HMAC are refused, which closes the
// algorithm-confusion attacks) and returns the claims. Semantic checks happen in checkClaims.
func (j *jwks) verifyJWT(ctx context.Context, tok string) (*idClaims, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || len(tok) > 16384 {
		return nil, errors.New("malformed token")
	}
	dec := func(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }
	hb, e1 := dec(parts[0])
	pb, e2 := dec(parts[1])
	sig, e3 := dec(parts[2])
	if e1 != nil || e2 != nil || e3 != nil {
		return nil, errors.New("malformed token")
	}
	var h struct{ Alg, Kid string }
	if json.Unmarshal(hb, &h) != nil {
		return nil, errors.New("malformed token header")
	}
	if h.Alg != "RS256" && h.Alg != "ES256" {
		return nil, fmt.Errorf("unsupported signature algorithm %q", h.Alg)
	}
	key, err := j.key(ctx, h.Kid)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	switch k := key.(type) {
	case *rsa.PublicKey:
		if h.Alg != "RS256" || rsa.VerifyPKCS1v15(k, crypto.SHA256, digest[:], sig) != nil {
			return nil, errors.New("bad signature")
		}
	case *ecdsa.PublicKey:
		if h.Alg != "ES256" || len(sig) != 64 || !ecdsa.Verify(k, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
			return nil, errors.New("bad signature")
		}
	default:
		return nil, errors.New("bad signature")
	}
	var raw map[string]any
	if json.Unmarshal(pb, &raw) != nil {
		return nil, errors.New("malformed claims")
	}
	c := &idClaims{Raw: raw}
	c.Issuer, _ = raw["iss"].(string)
	c.Sub, _ = raw["sub"].(string)
	c.Azp, _ = raw["azp"].(string)
	c.Nonce, _ = raw["nonce"].(string)
	c.Exp, _ = raw["exp"].(float64)
	c.Iat, _ = raw["iat"].(float64)
	c.Nbf, _ = raw["nbf"].(float64)
	switch a := raw["aud"].(type) {
	case string:
		c.Aud = []string{a}
	case []any:
		for _, x := range a {
			if s, ok := x.(string); ok {
				c.Aud = append(c.Aud, s)
			}
		}
	}
	return c, nil
}

func isLoopbackURL(u *url.URL) bool {
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}
