package report

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"sync"
)

// Secrets is the part of the vault the default cipher needs: one master secret, created on first use.
type Secrets interface {
	Put(ctx context.Context, name string, values map[string]string) error
	Get(ctx context.Context, name string) (map[string]string, error)
}

const masterName = "reports-artifact-key"

// VaultCipher seals artifacts with AES-256-GCM under a key derived per tenant from a master secret that lives in the vault (so it is wrapped
// by the key provider like every secret). The tenant and the row (aad) are bound into the sealed blob: one tenant's blob does not open as another's.
type VaultCipher struct {
	S    Secrets
	mu   sync.Mutex
	root []byte
}

func (c *VaultCipher) master(ctx context.Context) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.root != nil {
		return c.root, nil
	}
	if c.S == nil {
		return nil, errors.New("report: no vault to hold the artifact key")
	}
	if v, err := c.S.Get(ctx, masterName); err == nil && v["key"] != "" {
		b, err := base64.StdEncoding.DecodeString(v["key"])
		if err == nil && len(b) == 32 {
			c.root = b
			return b, nil
		}
		return nil, errors.New("report: the artifact key is not readable")
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	if err := c.S.Put(ctx, masterName, map[string]string{"key": base64.StdEncoding.EncodeToString(b)}); err != nil {
		return nil, err
	}
	c.root = b
	return b, nil
}

func (c *VaultCipher) aead(ctx context.Context, tenantID string) (cipher.AEAD, error) {
	root, err := c.master(ctx)
	if err != nil {
		return nil, err
	}
	m := hmac.New(sha256.New, root)
	m.Write([]byte("report-artifact\x00" + tenantID))
	blk, err := aes.NewCipher(m.Sum(nil))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

func (c *VaultCipher) Seal(ctx context.Context, tenantID, aad string, plain []byte) ([]byte, error) {
	a, err := c.aead(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return a.Seal(nonce, nonce, plain, []byte(tenantID+"\x00"+aad)), nil
}

func (c *VaultCipher) Open(ctx context.Context, tenantID, aad string, sealed []byte) ([]byte, error) {
	a, err := c.aead(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if len(sealed) < a.NonceSize() {
		return nil, errors.New("report: sealed data too short")
	}
	return a.Open(nil, sealed[:a.NonceSize()], sealed[a.NonceSize():], []byte(tenantID+"\x00"+aad))
}
