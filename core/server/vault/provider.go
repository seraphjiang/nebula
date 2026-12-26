// Package vault stores per-tenant secrets with envelope encryption.
//
// Every tenant has its own random 256-bit data key. Secrets are sealed with AES-256-GCM under that data key
// (the tenant, name and key version are bound in as additional data, so a ciphertext cannot be moved to
// another tenant or name). The data key itself is stored only wrapped by a KeyProvider, which holds the
// master key: a local key file for single-node installs, or a KMS (see KMSProvider) for hosted ones.
// Plaintext secrets and data keys never touch disk, logs or API responses.
package vault

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// KeyProvider wraps and unwraps tenant data keys with a master key it controls.
// aad (the tenant id) must be authenticated by the implementation: a wrapped key must not unwrap under another aad.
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
	path string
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

func (p *LocalProvider) addKey() error {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return err
	}
	id := fmt.Sprintf("local-%d", len(p.ring.Keys)+1)
	ring := keyring{Current: id, Keys: map[string]string{id: base64.StdEncoding.EncodeToString(k)}}
	for kid, v := range p.ring.Keys {
		ring.Keys[kid] = v
	}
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
// wrapped key only decrypts for its own tenant, and the audit log of the KMS shows which tenant used it.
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
	ct, err := k.Client.Encrypt(ctx, k.KeyID, dataKey, map[string]string{"tenant": aad})
	if err != nil {
		return nil, "", fmt.Errorf("vault: kms encrypt: %w", err)
	}
	return ct, k.KeyID, nil
}

func (k *KMSProvider) Unwrap(ctx context.Context, wrapped []byte, keyID, aad string) ([]byte, error) {
	pt, err := k.Client.Decrypt(ctx, keyID, wrapped, map[string]string{"tenant": aad})
	if err != nil {
		return nil, fmt.Errorf("vault: kms decrypt: %w", err)
	}
	return pt, nil
}
