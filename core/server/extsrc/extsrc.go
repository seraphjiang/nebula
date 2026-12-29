// Package extsrc defines the two small interfaces extension installation talks to:
//
//   - Source: where extension packages come from (list, version metadata, fetch, trust). Implementations: the
//     built-in catalog, a local directory of packages, admin uploads, a static registry over http/https/file,
//     an S3 bucket registry.
//   - PackageStore: where installed packages are kept (put, get, list versions, delete, integrity).
//     Implementations: a local versioned directory and an S3 bucket.
//
// The installer, update, rollback and Settings code only use these interfaces. Implementations are registered by a
// type id (RegisterSourceType, RegisterStoreType) with a JSON Schema for their settings, so an operator selects them in
// configuration, several instances can run side by side, and a new kind (an HTTP registry, OCI, git) is one new file
// that registers itself, with no change to install logic. Every implementation must pass the suites in
// package extsrc/conformance. See docs/EXTENSION-SOURCES.md and docs/INTERFACES.md.
package extsrc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"

	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

var (
	ErrNotFound  = registry.ErrNotFound
	ErrIntegrity = errors.New("stored package does not match its digest")
	ErrReadOnly  = errors.New("this source is read-only")
	ErrInvalid   = errors.New("invalid argument")
)

// Trust levels reported by Source.Verify. The installer decides what each level may do (policy lives in one place).
const (
	TrustSigned   = "signed"   // a trusted key signed exactly this id and version
	TrustBuiltin  = "builtin"  // shipped with the server by the operator
	TrustUnsigned = "unsigned" // no signature; needs the tenant's allow-unsigned policy
)

// Trust is the outcome of checking a package against a source's rules and the tenant's trusted keys.
type Trust struct {
	Level  string `json:"level"`
	Signer string `json:"signer,omitempty"` // key id when signed
}

// TrustError is a signature failure with a stable code (bad_signature, untrusted_publisher).
type TrustError struct {
	Code string
	Err  error
}

func (e *TrustError) Error() string { return e.Err.Error() }
func (e *TrustError) Unwrap() error { return e.Err }

// VersionMeta describes one published version as the source knows it before downloading.
type VersionMeta struct {
	Version     string   `json:"version"`
	Permissions []string `json:"permissions"`
	Digest      string   `json:"digest"` // sha256 hex of the archive
	Size        int64    `json:"size"`
	PublishedAt string   `json:"publishedAt,omitempty"`
	Revoked     bool     `json:"revoked,omitempty"`
}

// Meta is one extension with its versions.
type Meta struct {
	ID          string        `json:"id"`
	Name        string        `json:"name,omitempty"`
	Description string        `json:"description,omitempty"`
	Publisher   string        `json:"publisher,omitempty"`
	Categories  []string      `json:"categories,omitempty"`
	Versions    []VersionMeta `json:"versions"`
}

// Query filters List. Empty fields match everything.
type Query struct {
	Text     string
	Category string
	ID       string // exact id
}

// Package is fetched content. Archive is bounded by the source and re-verified by the installer (digest, signature,
// pkg.Read) so a source is never trusted to have checked.
type Package struct {
	ID        string
	Version   string
	Archive   []byte
	Signature string // raw .minisig text, "" when unsigned
	Meta      VersionMeta
	// Rotations are key rotation statements the source published for this id (S-004). The installer, not the source, decides whether one
	// applies: it must be signed by the key pinned for the id.
	Rotations []Rotation
}

// Rotation is registry.KeyRotation as the installer sees it.
type Rotation struct {
	From, To, Expires, Signature string
}

// Source is a read-only origin of extension packages.
type Source interface {
	// Name is the configured instance name; Type the registered type id.
	Name() string
	Type() string
	// List returns extensions matching q, sorted by id, versions sorted ascending. Revoked versions stay listed with
	// Revoked set so the UI can show them.
	List(ctx context.Context, q Query) ([]Meta, error)
	// Get returns metadata of one version; version "" means the newest stable one. ErrNotFound when absent.
	Get(ctx context.Context, id, version string) (Meta, VersionMeta, error)
	// Fetch returns the package of one version (version "" as in Get). The bytes match Meta.Digest and Meta.Size.
	Fetch(ctx context.Context, id, version string) (*Package, error)
	// Verify applies the source's trust rules to a fetched package against the tenant's trusted keys. It returns a
	// *TrustError for a bad or untrusted signature, never for a missing one (that is TrustUnsigned).
	Verify(ctx context.Context, p *Package, keys *sign.Keyring) (Trust, error)
}

// Revocation names a version a source declares unsafe ("*" for every version).
type Revocation struct {
	ID      string
	Version string
	Reason  string
	// Withdrawn lifts an earlier revocation; Signature is the optional authority signature (registry.RevocationMessage).
	Withdrawn bool
	Signature string
}

// RevocationScoper is implemented by sources whose revocations are limited to id namespaces the operator granted them
// (settings "revokeNamespaces"). A source without a grant can still publish revocations that carry an authority signature.
type RevocationScoper interface {
	RevokeNamespaces() []string
}

// Revoker is implemented by sources that publish revocations (registries).
type Revoker interface {
	Revocations(ctx context.Context) ([]Revocation, error)
}

// Writer is implemented by sources that accept packages (the upload source). Nothing else writes through Source.
type Writer interface {
	Put(ctx context.Context, archive []byte, signature string) (VersionMeta, error)
}

// Ref addresses one stored package. Digest is the sha256 hex of the archive, so a ref is content addressed and
// two registries publishing different bytes under one version never overwrite each other.
type Ref struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Digest  string `json:"digest"`
	Size    int64  `json:"size"`
}

// PackageStore keeps installed packages. Every version is kept until deleted. Implementations never return bytes whose
// digest differs from the Ref (ErrIntegrity instead).
type PackageStore interface {
	Type() string
	// Put stores an archive and its optional signature; it computes the digest. Putting the same bytes again is a no-op.
	Put(ctx context.Context, id, version string, archive []byte, signature string) (Ref, error)
	// Get returns archive and signature, re-hashing the archive against digest (ErrNotFound, ErrIntegrity).
	Get(ctx context.Context, id, version, digest string) (archive []byte, signature string, err error)
	// List returns refs of one extension, or of all when id is "", sorted by id, version, digest.
	List(ctx context.Context, id string) ([]Ref, error)
	// Delete removes one stored package; absent is not an error.
	Delete(ctx context.Context, id, version, digest string) error
}

var (
	reID      = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9-]+)+$`)
	reVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,63}$`)
	reDigest  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reName    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
)

// ValidID, ValidVersion, ValidDigest and ValidName guard every value that becomes part of a path, key or URL.
func ValidID(s string) error {
	if len(s) > 128 || !reID.MatchString(s) {
		return fmt.Errorf("%w: extension id %q", ErrInvalid, s)
	}
	return nil
}
func ValidVersion(s string) error {
	if !reVersion.MatchString(s) || s == "." || s == ".." {
		return fmt.Errorf("%w: version %q", ErrInvalid, s)
	}
	return nil
}
func ValidDigest(s string) error {
	if !reDigest.MatchString(s) {
		return fmt.Errorf("%w: digest must be 64 lowercase hex digits", ErrInvalid)
	}
	return nil
}

// ValidName checks a source or registry instance name.
func ValidName(s string) error {
	if !reName.MatchString(s) {
		return fmt.Errorf("%w: name %q must match %s", ErrInvalid, s, reName)
	}
	return nil
}

func Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// VerifySignature is the shared trust check for sources that carry minisign signatures: no signature is unsigned; a
// signature must verify against a trusted key and be bound to this id and version.
func VerifySignature(p *Package, keys *sign.Keyring, signedComment func(id, version string) string) (Trust, error) {
	if p.Signature == "" {
		return Trust{Level: TrustUnsigned}, nil
	}
	if keys == nil {
		keys = sign.NewKeyring()
	}
	sg, key, err := keys.Verify(p.Archive, p.Signature)
	if err != nil {
		code := "bad_signature"
		if errors.Is(err, sign.ErrUnknownKey) {
			code = "untrusted_publisher"
		}
		return Trust{}, &TrustError{Code: code, Err: err}
	}
	if want := signedComment(p.ID, p.Version); sg.TrustedComment != want {
		return Trust{}, &TrustError{Code: "bad_signature", Err: fmt.Errorf("the signature was made for a different release (%s)", sg.TrustedComment)}
	}
	return Trust{Level: TrustSigned, Signer: key.ID.String()}, nil
}
