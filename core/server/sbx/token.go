// Package sbx is the server side of the sandboxed extension runtime (X32.2, ADR 0002 section 15, S-002, S-003, S-034):
// the core owned sandbox document the shell puts in an iframe, and extension-bound capability tokens.
package sbx

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/tenant"
)

// TokenPrefix starts every extension-bound token. The version is part of it so the format can change.
const TokenPrefix = "nbx1."

// TokenTTL is how long a token lives. The shell asks for a new one before it ends; a short life is the revocation story (the extension
// is also re-checked against the tenant's install and approval on every storage call, extkv).
const TokenTTL = 10 * time.Minute

// MaxTokenBytes bounds what Verify parses.
const MaxTokenBytes = 1024

// AllowedScopes are the only scopes a token can carry. Never admin, never an approve or agent scope.
var AllowedScopes = []string{"read", "write"}

// MaxPerms bounds the permissions one token carries.
const MaxPerms = 16

// permPattern is the shape of an extension permission (the manifest vocabulary, simple form): lowercase words joined by ":" or "-".
var permPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*(:[a-z0-9*.-]+)*$`)

var extIDPattern = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9-]+)+$`)

// Claims is what a token binds: tenant, person, extension and the scopes asked for. Nothing else is in a token.
type Claims struct {
	Tenant string   `json:"t"`
	User   string   `json:"u"`
	Name   string   `json:"n,omitempty"`
	Ext    string   `json:"e"`
	Scopes []string `json:"s"`
	// Perms are the extension permissions the token holds (X32.2c): the tenant's grants, narrowed to what the shell asked for. The server lets
	// the token call only operations whose x-nebula-ext-permission is one of them.
	Perms []string `json:"p"`
	Iat    int64    `json:"i"`
	Exp    int64    `json:"x"`
	ID     string   `json:"j"`
}

var (
	ErrToken   = errors.New("sbx: invalid token")
	ErrExpired = errors.New("sbx: token expired")
)

// Minter mints and verifies tokens with one HMAC-SHA256 key. The key stays in the server process.
type Minter struct {
	key []byte
	Now func() time.Time
}

// NewMinter returns a minter. A key shorter than 32 bytes is replaced by a random one (tokens then do not survive a restart or reach
// another node: a multi node deployment sets the key, docs/CONFIG.md ext.token_key).
// ValidateKey refuses a configured ext.token_key that is not empty and shorter than 32 bytes (R49-09): NewMinter would replace it with a random
// key without a word, and a multi node site would then see tokens fail on the other nodes. Call it at start.
func ValidateKey(key []byte) error {
	if len(key) > 0 && len(key) < 32 {
		return errors.New("ext.token_key is shorter than 32 characters; use a longer key or leave it empty for a random per process key")
	}
	return nil
}

func NewMinter(key []byte) *Minter {
	if len(key) < 32 {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			panic("sbx: no randomness: " + err.Error())
		}
	} else {
		sum := sha256.Sum256(append([]byte("nebula/ext-token/v1\x00"), key...))
		key = sum[:]
	}
	return &Minter{key: key, Now: time.Now}
}

func (m *Minter) mac(payload string) []byte {
	h := hmac.New(sha256.New, m.key)
	h.Write([]byte(payload))
	return h.Sum(nil)
}

// Mint signs claims for the (tenant, user, extension) triple. Scopes are narrowed to AllowedScopes; an unknown extension id or an empty
// tenant, user or extension is refused. iat, exp and the id are set here, never taken from the caller.
func (m *Minter) Mint(c Claims) (string, Claims, error) {
	if c.Tenant == "" || c.User == "" || !extIDPattern.MatchString(c.Ext) || len(c.Ext) > 128 {
		return "", Claims{}, ErrToken
	}
	var sc []string
	for _, s := range c.Scopes {
		if slices.Contains(AllowedScopes, s) && !slices.Contains(sc, s) {
			sc = append(sc, s)
		}
	}
	if len(sc) == 0 {
		return "", Claims{}, errors.New("sbx: no scope left to grant")
	}
	slices.Sort(sc)
	c.Scopes = sc
	var pm []string
	for _, p := range c.Perms {
		if !permPattern.MatchString(p) {
			return "", Claims{}, errors.New("sbx: bad permission " + p)
		}
		if !slices.Contains(pm, p) {
			pm = append(pm, p)
		}
	}
	if len(pm) == 0 || len(pm) > MaxPerms {
		return "", Claims{}, errors.New("sbx: a token holds between one and 16 permissions")
	}
	slices.Sort(pm)
	c.Perms = pm
	now := m.Now()
	c.Iat, c.Exp = now.Unix(), now.Add(TokenTTL).Unix()
	id := make([]byte, 9)
	_, _ = rand.Read(id)
	c.ID = base64.RawURLEncoding.EncodeToString(id)
	b, _ := json.Marshal(c)
	p := base64.RawURLEncoding.EncodeToString(b)
	return TokenPrefix + p + "." + base64.RawURLEncoding.EncodeToString(m.mac(p)), c, nil
}

// Verify checks the signature in constant time, then expiry, then the claim shape. The extension id it returns is the only source of
// the caller's extension on the server (S-003, S-034).
func (m *Minter) Verify(tok string) (Claims, error) {
	var c Claims
	rest, ok := strings.CutPrefix(tok, TokenPrefix)
	if !ok || len(tok) > MaxTokenBytes {
		return c, ErrToken
	}
	p, sig, ok := strings.Cut(rest, ".")
	if !ok || strings.Contains(sig, ".") {
		return c, ErrToken
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || subtle.ConstantTimeCompare(got, m.mac(p)) != 1 {
		return c, ErrToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(p)
	if err != nil {
		return c, ErrToken
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil || c.Tenant == "" || c.User == "" || !extIDPattern.MatchString(c.Ext) || len(c.Scopes) == 0 || len(c.Perms) == 0 || len(c.Perms) > MaxPerms {
		return Claims{}, ErrToken
	}
	for _, p := range c.Perms {
		if !permPattern.MatchString(p) {
			return Claims{}, ErrToken
		}
	}
	for _, s := range c.Scopes {
		if !slices.Contains(AllowedScopes, s) {
			return Claims{}, ErrToken
		}
	}
	if m.Now().Unix() >= c.Exp || c.Iat > m.Now().Unix()+60 {
		return Claims{}, ErrExpired
	}
	return c, nil
}

// PrincipalOf turns verified claims into the principal a request runs as: the person, the extension, the token's scopes and no roles
// (a role like admin never rides along, so a sandboxed extension cannot write tenant scope storage), an empty data source allowlist.
func PrincipalOf(c Claims) tenant.Principal {
	return tenant.Principal{AuthMethod: tenant.AuthExtBound, TenantID: c.Tenant, UserID: c.User, Name: c.Name, Roles: []string{}, Scopes: slices.Clone(c.Scopes), Datasources: []string{}, ExtID: c.Ext, ExtPerms: slices.Clone(c.Perms), TokenID: "ext:" + c.ID}
}

// Authenticate makes Minter an httpapi.Authenticator. It answers only to a bearer token in the Authorization header with the
// extension-bound prefix; a cookie never carries one.
func (m *Minter) Authenticate(r *http.Request) (tenant.Principal, bool) {
	h := r.Header.Get("Authorization")
	if len(h) < 7 || !strings.EqualFold(h[:7], "bearer ") {
		return tenant.Principal{}, false
	}
	tok := strings.TrimSpace(h[7:])
	if !strings.HasPrefix(tok, TokenPrefix) {
		return tenant.Principal{}, false
	}
	c, err := m.Verify(tok)
	if err != nil {
		return tenant.Principal{}, false
	}
	return PrincipalOf(c), true
}
