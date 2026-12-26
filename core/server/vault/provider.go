// Package vault stores per-tenant secrets with envelope encryption.
//
// Every secret has its own random 256-bit data key (DEK). The secret is sealed with AES-256-GCM under it (the
// tenant and name are bound in as additional data, so a ciphertext cannot be moved to another tenant or name).
// The DEK is stored next to the ciphertext only in wrapped form, together with the id of the master key (KEK)
// that wrapped it. A KeyProvider holds the master key: a local key file or a static key from the environment
// for single-node installs, or a KMS (see KMSProvider) for hosted ones. Plaintext secrets and data keys never
// touch disk, logs, audit records or API responses. docs/CREDENTIALS.md describes the operator side.
package vault

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// KeyProvider wraps and unwraps tenant data keys with a master key it controls.
// aad (tenant and secret name, separated by a NUL byte; legacy wraps carry only the tenant id) must be
// authenticated by the implementation: a wrapped key must not unwrap under another aad.
type KeyProvider interface {
	// CurrentKeyID names the master key that new wraps use. It is stored next to every wrapped key.
	CurrentKeyID() string
	Wrap(ctx context.Context, dataKey []byte, aad string) (wrapped []byte, keyID string, err error)
	Unwrap(ctx context.Context, wrapped []byte, keyID, aad string) ([]byte, error)
}

// ---- local file master key ----

// LocalProvider keeps a keyring of master keys in a JSON file (mode 0600), generated on first run.
// Old keys stay in the ring until every data key is re-wrapped, so master key rotation never loses data.
type LocalProvider struct {
	path string // empty for a static (in memory) ring: it cannot rotate itself
	mu   sync.RWMutex
	ring keyring
}

type keyring struct {
	Current string            `json:"current"`
	Keys    map[string]string `json:"keys"` // id -> base64 32 byte key
}

// OpenLocalProvider loads the key file, creating it with a fresh random key if it does not exist.
// A file readable by group or others is refused.
func OpenLocalProvider(path string) (*LocalProvider, error) {
	p := &LocalProvider{path: path}
	st, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		p.ring = keyring{Keys: map[string]string{}}
		if err := p.addKey(); err != nil {
			return nil, err
		}
		return p, nil
	case err != nil:
		return nil, err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("vault key file %s has mode %o: it must not be accessible to group or others (chmod 600)", path, st.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &p.ring); err != nil {
		return nil, fmt.Errorf("vault key file %s is not valid: %w", path, err)
	}
	if p.ring.Keys[p.ring.Current] == "" {
		return nil, fmt.Errorf("vault key file %s names a current key that is not in the ring", path)
	}
	for id, k := range p.ring.Keys {
		if b, err := base64.StdEncoding.DecodeString(k); err != nil || len(b) != 32 {
			return nil, fmt.Errorf("vault key file %s: key %q is not 32 bytes of base64", path, id)
		}
	}
	return p, nil
}

// ErrStaticRing is returned when a master key supplied through configuration is asked to rotate itself.
var ErrStaticRing = errors.New("vault: the master key comes from configuration: set a new vault.master_key, move the old one to vault.previous_master_keys and run `nebula keys rotate`")

// NewStaticProvider builds a provider from base64 master keys given in configuration or the environment: current
// wraps new data keys, previous ones only unwrap (so a rotation can finish). Key ids are fingerprints of the key
// ("env-" and 12 hex digits of its SHA-256), so a changed key is never mistaken for the old one.
func NewStaticProvider(current string, previous []string) (*LocalProvider, error) {
	p := &LocalProvider{ring: keyring{Keys: map[string]string{}}}
	for i, enc := range append([]string{current}, previous...) {
		enc = strings.TrimSpace(enc)
		if enc == "" {
			continue
		}
		k, err := base64.StdEncoding.DecodeString(enc)
		if err != nil || len(k) != 32 {
			which := "vault.master_key"
			if i > 0 {
				which = "vault.previous_master_keys"
			}
			return nil, fmt.Errorf("%s must be 32 random bytes, base64 encoded (generate one with `nebula keys init --print`)", which)
		}
		sum := sha256.Sum256(k)
		id := "env-" + hex.EncodeToString(sum[:])[:12]
		p.ring.Keys[id] = base64.StdEncoding.EncodeToString(k)
		if i == 0 {
			p.ring.Current = id
		}
	}
	if p.ring.Current == "" {
		return nil, errors.New("vault: a master key is required")
	}
	return p, nil
}

// GenerateMasterKey returns a fresh random master key, base64 encoded.
func GenerateMasterKey() (string, error) {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k), nil
}

func (p *LocalProvider) addKey() error {
	if p.path == "" {
		return ErrStaticRing
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return err
	}
	id := fmt.Sprintf("local-%d", len(p.ring.Keys)+1)
	ring := keyring{Current: id, Keys: map[string]string{id: base64.StdEncoding.EncodeToString(k)}}
	for kid, v := range p.ring.Keys {
		ring.Keys[kid] = v
	}
	return p.writeRing(ring)
}

func (p *LocalProvider) writeRing(ring keyring) error {
	raw, _ := json.Marshal(ring)
	tmp := p.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, p.path); err != nil {
		return err
	}
	p.ring = ring
	return nil
}

// RotateMaster adds a new master key and makes it current. Call Vault.RewrapAll afterwards.
func (p *LocalProvider) RotateMaster() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.addKey()
}

// KeyIDs lists the master key ids in the ring, current first. No key material.
func (p *LocalProvider) KeyIDs() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	ids := make([]string, 0, len(p.ring.Keys))
	for id := range p.ring.Keys {
		if id != p.ring.Current {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return append([]string{p.ring.Current}, ids...)
}

// Prune removes master keys that wrap nothing (not in inUse) and are not current, from the key file. Only call it
// with the ids Vault.KeyUsage reports, after RewrapAll: a pruned key can never be recovered.
func (p *LocalProvider) Prune(inUse map[string]int) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.path == "" {
		return nil, ErrStaticRing
	}
	ring := keyring{Current: p.ring.Current, Keys: map[string]string{}}
	var gone []string
	for id, k := range p.ring.Keys {
		if id == p.ring.Current || inUse[id] > 0 {
			ring.Keys[id] = k
		} else {
			gone = append(gone, id)
		}
	}
	sort.Strings(gone)
	if len(gone) == 0 {
		return nil, nil
	}
	if err := p.writeRing(ring); err != nil {
		return nil, err
	}
	return gone, nil
}

func (p *LocalProvider) CurrentKeyID() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.ring.Current
}

func (p *LocalProvider) aead(id string) (cipher.AEAD, error) {
	k, err := base64.StdEncoding.DecodeString(p.ring.Keys[id])
	if err != nil || len(k) != 32 {
		return nil, fmt.Errorf("vault: master key %q is not available", id)
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func (p *LocalProvider) Wrap(_ context.Context, dataKey []byte, aad string) ([]byte, string, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	g, err := p.aead(p.ring.Current)
	if err != nil {
		return nil, "", err
	}
	n := make([]byte, g.NonceSize())
	if _, err := rand.Read(n); err != nil {
		return nil, "", err
	}
	return g.Seal(n, n, dataKey, []byte(aad)), p.ring.Current, nil
}

func (p *LocalProvider) Unwrap(_ context.Context, wrapped []byte, keyID, aad string) ([]byte, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	g, err := p.aead(keyID)
	if err != nil {
		return nil, err
	}
	if len(wrapped) < g.NonceSize() {
		return nil, errors.New("vault: wrapped key is truncated")
	}
	k, err := g.Open(nil, wrapped[:g.NonceSize()], wrapped[g.NonceSize():], []byte(aad))
	if err != nil {
		return nil, errors.New("vault: cannot unwrap the data key (wrong master key or wrong tenant)")
	}
	return k, nil
}

// ---- KMS ----

// KMSClient is the small slice of a cloud KMS the vault needs. It is deliberately not tied to the AWS SDK
// (this module does not depend on it). To plug in AWS KMS, write a 20 line adapter around
// kms.Client.Encrypt / Decrypt:
//
//	Encrypt: kms.Encrypt{KeyId: keyID, Plaintext: plaintext, EncryptionContext: encCtx} -> CiphertextBlob
//	Decrypt: kms.Decrypt{KeyId: keyID, CiphertextBlob: ct, EncryptionContext: encCtx} -> Plaintext
//
// and pass it to NewKMSProvider with the key ARN or alias. A GCP or Azure client fits the same shape.
type KMSClient interface {
	Encrypt(ctx context.Context, keyID string, plaintext []byte, encCtx map[string]string) ([]byte, error)
	Decrypt(ctx context.Context, keyID string, ciphertext []byte, encCtx map[string]string) ([]byte, error)
}

// KMSProvider wraps data keys with a KMS key. The tenant id is sent as the KMS encryption context, so a
// wrapped key only decrypts for its own tenant and secret, and the audit log of the KMS shows which tenant used it.
// To rotate, point KeyID at a new key (or rely on the KMS's automatic rotation, which needs nothing here).
type KMSProvider struct {
	Client KMSClient
	KeyID  string
}

func NewKMSProvider(c KMSClient, keyID string) (*KMSProvider, error) {
	if c == nil || keyID == "" {
		return nil, errors.New("vault: a KMS client and key id are required")
	}
	return &KMSProvider{Client: c, KeyID: keyID}, nil
}

func (k *KMSProvider) CurrentKeyID() string { return k.KeyID }

func (k *KMSProvider) Wrap(ctx context.Context, dataKey []byte, aad string) ([]byte, string, error) {
	ct, err := k.Client.Encrypt(ctx, k.KeyID, dataKey, kmsContext(aad))
	if err != nil {
		return nil, "", fmt.Errorf("vault: kms encrypt: %w", err)
	}
	return ct, k.KeyID, nil
}

func (k *KMSProvider) Unwrap(ctx context.Context, wrapped []byte, keyID, aad string) ([]byte, error) {
	pt, err := k.Client.Decrypt(ctx, keyID, wrapped, kmsContext(aad))
	if err != nil {
		return nil, fmt.Errorf("vault: kms decrypt: %w", err)
	}
	return pt, nil
}

// kmsContext maps the vault's aad (tenant, then NUL, then secret name) to a KMS encryption context. Context
// values are logged in clear (CloudTrail) and size limited, and secret names are user chosen, so the name is sent
// as a SHA-256 hash prefix; the tenant id is sent as is when short and printable, else hashed too. A wrapped key
// still only decrypts for its own tenant and secret.
func kmsContext(aad string) map[string]string {
	tn, name, ok := strings.Cut(aad, "\x00")
	ctx := map[string]string{"tenant": safeCtx(tn)}
	if ok {
		h := sha256.Sum256([]byte(name))
		ctx["secret"] = hex.EncodeToString(h[:16])
	}
	return ctx
}

func safeCtx(v string) string {
	if v != "" && len(v) <= 128 {
		clean := true
		for _, r := range v {
			if r < 0x21 || r > 0x7e {
				clean = false
				break
			}
		}
		if clean {
			return v
		}
	}
	h := sha256.Sum256([]byte(v))
	return "h:" + hex.EncodeToString(h[:16])
}
