// Package sign implements the minisign signature format (https://jedisct1.github.io/minisign/) in pure Go:
// public keys, signatures (legacy "Ed" and prehashed "ED"), the trusted comment's global signature,
// and a keyring of trusted publisher keys. Secret keys here are plain, unencrypted ed25519 seeds meant for CI
// and tests; they are not minisign's scrypt-protected secret key files.
package sign

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const (
	algLegacy  = "Ed" // signs the file bytes
	algPrehash = "ED" // signs BLAKE2b-512(file)
)

var (
	ErrBadSignature = errors.New("signature does not match")
	ErrUnknownKey   = errors.New("signature was made by a key that is not trusted")
	ErrMalformed    = errors.New("malformed minisign data")
)

type KeyID [8]byte

func (k KeyID) String() string {
	// minisign prints the key id as uppercase hex of the little-endian bytes reversed
	var r [8]byte
	for i := range k {
		r[7-i] = k[i]
	}
	return strings.ToUpper(hex.EncodeToString(r[:]))
}

func ParseKeyID(s string) (KeyID, error) {
	var k KeyID
	b, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != 8 {
		return k, fmt.Errorf("%w: key id must be 16 hex digits", ErrMalformed)
	}
	for i := range k {
		k[i] = b[7-i]
	}
	return k, nil
}

type PublicKey struct {
	ID  KeyID
	Key ed25519.PublicKey
}

// ParsePublicKey accepts a minisign .pub file (comment line plus base64 line) or just the base64 line.
func ParsePublicKey(s string) (PublicKey, error) {
	var pk PublicKey
	line := ""
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "untrusted comment:") {
			continue
		}
		if line != "" {
			return pk, fmt.Errorf("%w: unexpected extra line in public key", ErrMalformed)
		}
		line = l
	}
	raw, err := base64.StdEncoding.DecodeString(line)
	if err != nil || len(raw) != 2+8+32 || string(raw[:2]) != algLegacy {
		return pk, fmt.Errorf("%w: not a minisign public key", ErrMalformed)
	}
	copy(pk.ID[:], raw[2:10])
	pk.Key = ed25519.PublicKey(bytes.Clone(raw[10:]))
	return pk, nil
}

func (pk PublicKey) String() string {
	raw := append([]byte(algLegacy), pk.ID[:]...)
	raw = append(raw, pk.Key...)
	return base64.StdEncoding.EncodeToString(raw)
}

// File renders a minisign-style .pub file.
func (pk PublicKey) File() string {
	return "untrusted comment: minisign public key " + pk.ID.String() + "\n" + pk.String() + "\n"
}

type Signature struct {
	Prehashed      bool
	KeyID          KeyID
	Sig            []byte
	TrustedComment string
	GlobalSig      []byte
}

// ParseSignature parses the four-line .minisig format.
func ParseSignature(s string) (Signature, error) {
	var sg Signature
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(s), "\r", ""), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], "untrusted comment:") || !strings.HasPrefix(lines[2], "trusted comment:") {
		return sg, fmt.Errorf("%w: signature must have four lines", ErrMalformed)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[1]))
	if err != nil || len(raw) != 2+8+64 {
		return sg, fmt.Errorf("%w: bad signature line", ErrMalformed)
	}
	switch string(raw[:2]) {
	case algLegacy:
	case algPrehash:
		sg.Prehashed = true
	default:
		return sg, fmt.Errorf("%w: unknown signature algorithm", ErrMalformed)
	}
	copy(sg.KeyID[:], raw[2:10])
	sg.Sig = bytes.Clone(raw[10:])
	sg.TrustedComment = strings.TrimPrefix(strings.TrimPrefix(lines[2], "trusted comment:"), " ")
	sg.GlobalSig, err = base64.StdEncoding.DecodeString(strings.TrimSpace(lines[3]))
	if err != nil || len(sg.GlobalSig) != 64 {
		return sg, fmt.Errorf("%w: bad global signature line", ErrMalformed)
	}
	return sg, nil
}

func (sg Signature) alg() string {
	if sg.Prehashed {
		return algPrehash
	}
	return algLegacy
}

func (sg Signature) String() string {
	raw := append([]byte(sg.alg()), sg.KeyID[:]...)
	raw = append(raw, sg.Sig...)
	return "untrusted comment: signature from nebula\n" + base64.StdEncoding.EncodeToString(raw) +
		"\ntrusted comment: " + sg.TrustedComment + "\n" + base64.StdEncoding.EncodeToString(sg.GlobalSig) + "\n"
}

func signedBytes(sg Signature, msg []byte) []byte {
	if sg.Prehashed {
		h := blake2b512(msg)
		return h[:]
	}
	return msg
}

// Verify checks sg over msg with pk, including the trusted comment's global signature.
func Verify(pk PublicKey, msg []byte, sg Signature) error {
	if sg.KeyID != pk.ID {
		return ErrUnknownKey
	}
	if len(pk.Key) != ed25519.PublicKeySize {
		return ErrMalformed
	}
	if !ed25519.Verify(pk.Key, signedBytes(sg, msg), sg.Sig) {
		return ErrBadSignature
	}
	if !ed25519.Verify(pk.Key, append(bytes.Clone(sg.Sig), sg.TrustedComment...), sg.GlobalSig) {
		return fmt.Errorf("%w (trusted comment was altered)", ErrBadSignature)
	}
	return nil
}

// SecretKey is an unencrypted signing key.
type SecretKey struct {
	ID   KeyID
	Priv ed25519.PrivateKey
}

func GenerateKey() (SecretKey, PublicKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return SecretKey{}, PublicKey{}, err
	}
	var id KeyID
	if _, err := rand.Read(id[:]); err != nil {
		return SecretKey{}, PublicKey{}, err
	}
	return SecretKey{ID: id, Priv: priv}, PublicKey{ID: id, Key: pub}, nil
}

func (sk SecretKey) Public() PublicKey {
	return PublicKey{ID: sk.ID, Key: sk.Priv.Public().(ed25519.PublicKey)}
}

// String serializes the secret key as base64(keyid || seed). Keep the file mode 0600.
func (sk SecretKey) String() string {
	return base64.StdEncoding.EncodeToString(append(bytes.Clone(sk.ID[:]), sk.Priv.Seed()...))
}

func ParseSecretKey(s string) (SecretKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(raw) != 8+ed25519.SeedSize {
		return SecretKey{}, fmt.Errorf("%w: not a nebula secret key", ErrMalformed)
	}
	var sk SecretKey
	copy(sk.ID[:], raw[:8])
	sk.Priv = ed25519.NewKeyFromSeed(raw[8:])
	return sk, nil
}

// Sign produces a prehashed ("ED") minisign signature, the format minisign itself writes by default.
func (sk SecretKey) Sign(msg []byte, trustedComment string) Signature {
	return sk.sign(msg, trustedComment, true)
}

// SignLegacy produces an "Ed" signature (the file itself is signed). Only for interop tests.
func (sk SecretKey) SignLegacy(msg []byte, trustedComment string) Signature {
	return sk.sign(msg, trustedComment, false)
}

func (sk SecretKey) sign(msg []byte, tc string, pre bool) Signature {
	sg := Signature{Prehashed: pre, KeyID: sk.ID, TrustedComment: tc}
	sg.Sig = ed25519.Sign(sk.Priv, signedBytes(sg, msg))
	sg.GlobalSig = ed25519.Sign(sk.Priv, append(bytes.Clone(sg.Sig), tc...))
	return sg
}

// Keyring is a set of trusted publisher keys.
type Keyring struct{ keys map[KeyID]PublicKey }

func NewKeyring(keys ...PublicKey) *Keyring {
	k := &Keyring{keys: map[KeyID]PublicKey{}}
	for _, pk := range keys {
		k.keys[pk.ID] = pk
	}
	return k
}

// All returns every key of the ring.
func (k *Keyring) All() []PublicKey {
	out := make([]PublicKey, 0, len(k.keys))
	for _, pk := range k.keys {
		out = append(out, pk)
	}
	return out
}

func (k *Keyring) Len() int { return len(k.keys) }

// Has reports whether the ring holds the key with this id.
func (k *Keyring) Has(id KeyID) bool { _, ok := k.keys[id]; return ok }

// Get returns the key with this id.
func (k *Keyring) Get(id KeyID) (PublicKey, bool) { pk, ok := k.keys[id]; return pk, ok }

// Verify parses sigText, finds the signing key in the ring and verifies msg. It returns the signature
// (with its authenticated trusted comment) and key.
func (k *Keyring) Verify(msg []byte, sigText string) (Signature, PublicKey, error) {
	sg, err := ParseSignature(sigText)
	if err != nil {
		return sg, PublicKey{}, err
	}
	pk, ok := k.keys[sg.KeyID]
	if !ok {
		return sg, PublicKey{}, fmt.Errorf("%w: key %s", ErrUnknownKey, sg.KeyID)
	}
	return sg, pk, Verify(pk, msg, sg)
}
