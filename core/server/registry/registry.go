// Package registry is the client for static extension registries: a directory (or S3 bucket, or any static web
// server) laid out as
//
//	index.json
//	index.json.minisig                      (signature of index.json; required when index keys are configured)
//	<id>/<version>/<id>-<version>.nebulaext
//	<id>/<version>/<id>-<version>.nebulaext.minisig
//
// Registries are read over http, https or from a local path (file:// or a plain path). The client sends
// If-None-Match and keeps the last good index, rejects replays of an older index (serial must never go down,
// and a repeated serial must carry identical bytes), and checks every download against the sha256 and size
// the index promises.
package registry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nebula.dev/nebula/core/server/connector/netguard"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/sign"
)

const (
	MaxIndexSize   = 16 << 20
	MaxPackageSize = 64 << 20
	MaxSigSize     = 8 << 10
)

var (
	ErrReplay   = errors.New("registry index is older than one already seen (replay or rollback)")
	ErrTampered = errors.New("registry index changed without a new serial")
	ErrNotFound = errors.New("not found in registry")
)

type Version struct {
	Version     string   `json:"version"`
	Permissions []string `json:"permissions"`
	URL         string   `json:"url,omitempty"` // relative to the registry base; default layout when empty
	SHA256      string   `json:"sha256"`
	Size        int64    `json:"size"`
	PublishedAt string   `json:"publishedAt,omitempty"`
	// Yanked hides the version from new installs and from latest; it stays downloadable by exact version for installs that pin it. It is not a
	// revocation: nothing is removed from running installs (X45, EC9). Deprecated carries a message such as "use acme.foo2".
	Yanked     *Yank  `json:"yanked,omitempty"`
	Deprecated string `json:"deprecated,omitempty"`
	// Attestations are statements of a center that it approved exactly this digest (X45.2a). A client that requires them for a source
	// refuses a version without a valid one (VerifyAttestation).
	Attestations []Attestation `json:"attestations,omitempty"`
}

// Yank says when and why a version was withdrawn from new installs.
type Yank struct {
	At     string `json:"at"`
	Reason string `json:"reason"`
}

// Attestation is a center's signature over AttestationMessage, made with its attestation key (trusted comment AttestationComment).
type Attestation struct {
	Type     string `json:"type"` // "center-approval"
	KeyID    string `json:"keyId"`
	Approval string `json:"approval"` // id of the approval record
	Sig      string `json:"sig"`
}

// AttestationType and AttestationComment name the one attestation kind of the first release.
const (
	AttestationType    = "center-approval"
	AttestationComment = "center-approval"
)

// AttestationMessage is what an attestation covers: the digest of the archive, the id, the version and the approval record, so it cannot
// be moved to another package, version or approval.
func AttestationMessage(id, version, digest, approval string) []byte {
	return []byte("nebula-center-approval\n" + digest + "\n" + id + "\n" + version + "\n" + approval)
}

// VerifyAttestation checks one attestation of v of id against the keys a subscriber pinned for the center.
func VerifyAttestation(keys *sign.Keyring, id string, v Version, a Attestation) error {
	if a.Type != AttestationType {
		return fmt.Errorf("unknown attestation type %q", a.Type)
	}
	sg, pk, err := keys.Verify(AttestationMessage(id, v.Version, v.SHA256, a.Approval), a.Sig)
	if err != nil {
		return fmt.Errorf("attestation of %s@%s: %w", id, v.Version, err)
	}
	if sg.TrustedComment != AttestationComment || pk.ID.String() != a.KeyID {
		return fmt.Errorf("attestation of %s@%s does not match its key or comment", id, v.Version)
	}
	return nil
}

type Extension struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Publisher   string `json:"publisher,omitempty"`
	// PublisherName, Verified and Namespace are center additions (EXTENSION-CENTER 6); old clients ignore them.
	PublisherName string    `json:"publisherName,omitempty"`
	Verified      bool      `json:"verified,omitempty"`
	Namespace     string    `json:"namespace,omitempty"`
	Categories    []string  `json:"categories,omitempty"`
	Keywords      []string  `json:"keywords,omitempty"`
	Versions      []Version `json:"versions"`
	// Rotations are key rotation statements (S-004): the key that signed this id so far (From) names the key that signs from now on (To).
	// A statement carries the old key's minisign signature over KeyRotationMessage and an end of validity, so an old one cannot be replayed
	// later. The index is signed as a whole, but a client checks the statement against the key it pinned for the id, not against the index.
	Rotations []KeyRotation `json:"rotations,omitempty"`
}

// KeyRotation is a statement by the pinned key that another key takes over an extension id.
type KeyRotation struct {
	From      string `json:"from"`      // key id (16 hex digits) of the key being replaced
	To        string `json:"to"`        // key id of the key that signs from now on
	Expires   string `json:"expires"`   // RFC 3339, at most MaxRotationValidity after the statement was made (checked when it is used)
	Signature string `json:"signature"` // minisign signature (trusted comment "key-rotation") of the old key over KeyRotationMessage
}

// MaxRotationValidity bounds how far in the future a rotation statement may expire.
const MaxRotationValidity = 365 * 24 * time.Hour

// MaxRotationsPerExtension bounds the statements one index entry may carry.
const MaxRotationsPerExtension = 8

// KeyRotationMessage is what a rotation signature covers. It names the extension, both keys and the end of validity.
func KeyRotationMessage(id, from, to, expires string) []byte {
	return []byte("nebula-key-rotation\n" + id + "\n" + from + "\n" + to + "\n" + expires)
}

type Revocation struct {
	ID      string `json:"id"`
	Version string `json:"version"` // "*" revokes every version
	Reason  string `json:"reason,omitempty"`
	// Withdrawn lifts a revocation. It is the only way to: a revocation that is merely absent from a later index stays
	// in force (S-005 gap 2), and a withdrawal needs the same authority as the revocation it lifts.
	Withdrawn bool `json:"withdrawn,omitempty"`
	// Signature is an optional minisign signature (trusted comment "revocation") over RevocationMessage(id, version, withdrawn).
	// A revocation that carries a valid signature from the operator advisory key, from the key pinned for the extension, or (for
	// first-party ids) from the first-party key is honoured wherever it was published; see extstore authorizeRevocation.
	Signature string `json:"signature,omitempty"`
}

// RevocationMessage is what a revocation signature covers.
func RevocationMessage(id, version string, withdrawn bool) []byte {
	if withdrawn {
		return []byte("nebula-revocation-withdrawn\n" + id + "@" + version)
	}
	return []byte("nebula-revocation\n" + id + "@" + version)
}

// BuildInfo says how a distribution tree was made (DIST-1): the key label ("release" for the project's release key, "ci-ephemeral" for a throwaway
// key made for one build), the version and the id of the key that signed the index. It is informational and covered by the index signature.
type BuildInfo struct {
	Label   string `json:"label"`
	Version string `json:"version,omitempty"`
	KeyID   string `json:"keyId,omitempty"`
}

type Index struct {
	Schema      int          `json:"schema"`
	Build       *BuildInfo   `json:"build,omitempty"`
	Serial      int64        `json:"serial"` // strictly increases with every publish; part of the signed bytes
	GeneratedAt string       `json:"generatedAt,omitempty"`
	Extensions  []Extension  `json:"extensions"`
	Revoked     []Revocation `json:"revoked,omitempty"`
	// Namespaces maps an id prefix (acme.) to the ids of the publisher keys that may sign it at this center.
	Namespaces map[string][]string `json:"namespaces,omitempty"`
	// Keys maps a publisher key id to its public key (minisign .pub text), for the keys listed in Namespaces. A subscriber may offer an
	// administrator to trust one of them after an explicit confirmation; the index is signed, so the text is as authentic as the namespace map.
	Keys map[string]string `json:"keys,omitempty"`
}

// Latest returns the highest non-prerelease version (or the highest overall if all are prereleases).
func (e Extension) Latest() (Version, bool) {
	var best Version
	found := false
	for _, v := range e.Versions {
		if v.Yanked != nil {
			continue
		}
		if !found || (isStable(v.Version) && !isStable(best.Version)) ||
			(isStable(v.Version) == isStable(best.Version) && CompareVersions(v.Version, best.Version) > 0) {
			best, found = v, true
		}
	}
	return best, found
}

func isStable(v string) bool { return !strings.Contains(v, "-") }

func (e Extension) Find(version string) (Version, bool) {
	for _, v := range e.Versions {
		if v.Version == version {
			return v, true
		}
	}
	return Version{}, false
}

// State remembers the newest index a registry has shown us, across restarts.
type State interface {
	Seen(ctx context.Context, registry string) (serial int64, digest string, ok bool, err error)
	Record(ctx context.Context, registry string, serial int64, digest string) error
}

type memState struct {
	mu sync.Mutex
	m  map[string]struct {
		serial int64
		digest string
	}
}

func NewMemState() State {
	return &memState{m: map[string]struct {
		serial int64
		digest string
	}{}}
}
func (s *memState) Seen(_ context.Context, r string) (int64, string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[r]
	return v.serial, v.digest, ok, nil
}
func (s *memState) Record(_ context.Context, r string, serial int64, digest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[r] = struct {
		serial int64
		digest string
	}{serial, digest}
	return nil
}

// Fetcher lets a registry live somewhere other than http(s) or a directory (an S3 bucket): it returns the bytes of a
// registry-relative path, at most limit of them. With a non-empty etag it may answer notModified. A missing object
// must return an error wrapping ErrNotFound. When set, Options.HTTP is unused.
type Fetcher interface {
	Fetch(ctx context.Context, rel string, limit int64, etag string) (body []byte, newETag string, notModified bool, err error)
}

type Options struct {
	Fetcher   Fetcher
	HTTP      *http.Client
	IndexKeys *sign.Keyring // when non-nil and non-empty, index.json must carry a valid signature from one of them
	State     State
	// AllowUnsignedIndex lets a registry that is not a local file or directory serve an index without a signature
	// (S-005 gap 3). Off by default: without operator index keys such a registry is refused, because anyone on the path
	// (a mirror, a proxy, a compromised host) could drop revocations or add versions. Only for development.
	AllowUnsignedIndex bool
	CacheTTL           time.Duration // how long an index is reused without asking the server; 0 means always revalidate
	Now                func() time.Time
}

type Client struct {
	name string
	base *url.URL // scheme http, https or file
	opt  Options

	mu     sync.Mutex
	idx    *Index
	etag   string
	digest string
	at     time.Time
}

// NewFetched opens a registry whose objects come from a Fetcher.
func NewFetched(name string, f Fetcher, opt Options) *Client {
	opt.Fetcher = f
	c, _ := New(name, "file:///fetcher/", opt)
	c.base = &url.URL{Scheme: "fetcher", Path: "/"}
	return c
}

// New opens a registry. name is the identifier used in state and audit; base is a URL or a directory.
func New(name, base string, opt Options) (*Client, error) {
	if opt.State == nil {
		opt.State = NewMemState()
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || len(u.Scheme) == 1 {
		abs, aerr := filepath.Abs(base)
		if aerr != nil {
			return nil, aerr
		}
		u = &url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	}
	switch u.Scheme {
	case "http", "https", "file":
	default:
		return nil, fmt.Errorf("registry %s: unsupported scheme %q (use http, https, file or a directory)", name, u.Scheme)
	}
	if u.Scheme != "file" && u.Host == "" {
		return nil, fmt.Errorf("registry %s: URL has no host", name)
	}
	if u.Scheme != "file" && opt.HTTP == nil {
		// No default client: a plain http.Client follows redirects and has no dial guard, so every
		// network registry must be given a guarded one (netguard.NewClient).
		return nil, fmt.Errorf("registry %s: a network registry needs an explicit guarded HTTP client", name)
	}
	if !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	return &Client{name: name, base: u, opt: opt}, nil
}

func (c *Client) Name() string { return c.name }

// resolve turns a registry-relative reference into a URL and refuses anything that leaves the registry base.
func (c *Client) resolve(rel string) (*url.URL, error) {
	if rel == "" || strings.ContainsAny(rel, "\\\x00") || strings.Contains(rel, "://") || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "//") {
		return nil, fmt.Errorf("registry reference %q must be a relative path inside the registry", rel)
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." || seg == "." || seg == "" {
			return nil, fmt.Errorf("registry reference %q escapes the registry", rel)
		}
	}
	u := *c.base
	u.Path = c.base.Path + rel
	u.RawQuery = ""
	return &u, nil
}

type fetched struct {
	body        []byte
	etag        string
	notModified bool
}

func (c *Client) get(ctx context.Context, u *url.URL, limit int64, etag string) (fetched, error) {
	if c.opt.Fetcher != nil {
		b, et, nm, err := c.opt.Fetcher.Fetch(ctx, strings.TrimPrefix(u.Path, "/"), limit, etag)
		if err != nil {
			return fetched{}, err
		}
		return fetched{body: b, etag: et, notModified: nm}, nil
	}
	if u.Scheme == "file" {
		f, err := os.Open(filepath.FromSlash(u.Path))
		if err != nil {
			if os.IsNotExist(err) {
				return fetched{}, ErrNotFound
			}
			return fetched{}, err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil {
			return fetched{}, err
		}
		if int64(len(b)) > limit {
			return fetched{}, fmt.Errorf("%s is larger than %d bytes", path.Base(u.Path), limit)
		}
		return fetched{body: b}, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fetched{}, err
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := c.opt.HTTP.Do(req)
	if err != nil {
		return fetched{}, netguard.PlainErr(err) // a blocked dial's text carries the address it tried
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotModified && etag != "":
		return fetched{notModified: true, etag: etag}, nil
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden && u.Scheme == "https" && strings.Contains(u.Host, "s3"):
		return fetched{}, ErrNotFound // S3 answers 403 for missing keys without list permission
	case resp.StatusCode != http.StatusOK:
		return fetched{}, fmt.Errorf("registry %s: %s answered %s", c.name, path.Base(u.Path), resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fetched{}, err
	}
	if int64(len(b)) > limit {
		return fetched{}, fmt.Errorf("%s is larger than %d bytes", path.Base(u.Path), limit)
	}
	return fetched{body: b, etag: resp.Header.Get("ETag")}, nil
}

// Index returns the registry index, revalidating with ETag. It enforces signature and replay rules.
func (c *Client) Index(ctx context.Context) (*Index, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.idx != nil && c.opt.CacheTTL > 0 && c.opt.Now().Sub(c.at) < c.opt.CacheTTL {
		return c.idx, nil
	}
	u, _ := c.resolve("index.json")
	f, err := c.get(ctx, u, MaxIndexSize, c.etag)
	if err != nil {
		if c.idx != nil && !errors.Is(err, ErrNotFound) {
			return c.idx, nil // serve the last good index when the registry is unreachable
		}
		return nil, fmt.Errorf("registry %s: index: %w", c.name, err)
	}
	if f.notModified {
		c.at = c.opt.Now()
		return c.idx, nil
	}
	idx, digest, err := c.accept(ctx, f.body)
	if err != nil {
		return nil, fmt.Errorf("registry %s: %w", c.name, err)
	}
	c.idx, c.etag, c.digest, c.at = idx, f.etag, digest, c.opt.Now()
	return idx, nil
}

// ErrUnsignedIndex is returned for a network registry that has no index keys and has not been explicitly allowed to go without.
var ErrUnsignedIndex = errors.New("index signature keys are required for a registry that is not a local directory")

func (c *Client) accept(ctx context.Context, body []byte) (*Index, string, error) {
	if (c.opt.IndexKeys == nil || c.opt.IndexKeys.Len() == 0) && c.base.Scheme != "file" && !c.opt.AllowUnsignedIndex {
		return nil, "", fmt.Errorf("%w: registry %s needs an index signature key: the source setting indexKey, or the operator registry.index_key_file (allow_unsigned_index is development only)", ErrUnsignedIndex, c.name)
	}
	if c.opt.IndexKeys != nil && c.opt.IndexKeys.Len() > 0 {
		su, _ := c.resolve("index.json.minisig")
		sf, err := c.get(ctx, su, MaxSigSize, "")
		if err != nil {
			return nil, "", fmt.Errorf("index signature: %w", err)
		}
		if _, _, err := c.opt.IndexKeys.Verify(body, string(sf.body)); err != nil {
			return nil, "", fmt.Errorf("index signature: %w", err)
		}
	}
	var idx Index
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&idx); err != nil {
		return nil, "", fmt.Errorf("index is not valid JSON: %w", err)
	}
	if idx.Schema != 1 {
		return nil, "", fmt.Errorf("index schema %d is not supported", idx.Schema)
	}
	if idx.Serial <= 0 {
		return nil, "", errors.New("index has no serial")
	}
	if err := validateIndex(&idx); err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	serial, prev, ok, err := c.opt.State.Seen(ctx, c.name)
	if err != nil {
		return nil, "", err
	}
	if ok {
		switch {
		case idx.Serial < serial:
			return nil, "", fmt.Errorf("%w: serial %d < %d", ErrReplay, idx.Serial, serial)
		case idx.Serial == serial && digest != prev:
			return nil, "", fmt.Errorf("%w: serial %d", ErrTampered, serial)
		}
	}
	if !ok || idx.Serial > serial {
		if err := c.opt.State.Record(ctx, c.name, idx.Serial, digest); err != nil {
			return nil, "", err
		}
	}
	return &idx, digest, nil
}

func validateIndex(idx *Index) error {
	seen := map[string]bool{}
	for _, e := range idx.Extensions {
		if e.ID == "" || strings.ContainsAny(e.ID, "/\\ ") || e.ID == ".." || seen[e.ID] {
			return fmt.Errorf("index has a bad or duplicate extension id %q", e.ID)
		}
		seen[e.ID] = true
		if len(e.Rotations) > MaxRotationsPerExtension {
			return fmt.Errorf("%s: more than %d key rotation statements", e.ID, MaxRotationsPerExtension)
		}
		for _, r := range e.Rotations {
			if _, err := sign.ParseKeyID(r.From); err != nil {
				return fmt.Errorf("%s: rotation from %q is not a key id", e.ID, r.From)
			}
			if _, err := sign.ParseKeyID(r.To); err != nil || r.To == r.From {
				return fmt.Errorf("%s: rotation to %q is not another key id", e.ID, r.To)
			}
			if _, err := time.Parse(time.RFC3339, r.Expires); err != nil {
				return fmt.Errorf("%s: rotation expiry %q is not a time", e.ID, r.Expires)
			}
			if len(r.Signature) == 0 || len(r.Signature) > 2048 {
				return fmt.Errorf("%s: rotation signature is missing or too long", e.ID)
			}
		}
		vs := map[string]bool{}
		for _, v := range e.Versions {
			if v.Version == "" || strings.ContainsAny(v.Version, "/\\ ") || v.Version == ".." || vs[v.Version] {
				return fmt.Errorf("%s: bad or duplicate version %q", e.ID, v.Version)
			}
			vs[v.Version] = true
			if len(v.SHA256) != 64 || v.Size <= 0 || v.Size > MaxPackageSize {
				return fmt.Errorf("%s@%s: needs a sha256 and a size within %d bytes", e.ID, v.Version, MaxPackageSize)
			}
		}
	}
	return nil
}

// IsRevoked reports whether the index revokes id@version.
func (idx *Index) IsRevoked(id, version string) (Revocation, bool) {
	for _, r := range idx.Revoked {
		if r.ID == id && (r.Version == version || r.Version == "*") {
			return r, true
		}
	}
	return Revocation{}, false
}

type Hit struct {
	Extension
	Latest Version
}

// Search returns extensions matching q (case-insensitive over id, name, description, publisher, keywords)
// and category, sorted by id. Fully revoked extensions are left out.
func (c *Client) Search(ctx context.Context, q, category string) ([]Hit, error) {
	idx, err := c.Index(ctx)
	if err != nil {
		return nil, err
	}
	q = strings.ToLower(strings.TrimSpace(q))
	var out []Hit
	for _, e := range idx.Extensions {
		hay := strings.ToLower(e.ID + " " + e.Name + " " + e.Description + " " + e.Publisher + " " + strings.Join(e.Keywords, " "))
		if q != "" && !strings.Contains(hay, q) {
			continue
		}
		if category != "" && !contains(e.Categories, category) {
			continue
		}
		var live []Version
		for _, v := range e.Versions {
			if _, rev := idx.IsRevoked(e.ID, v.Version); !rev {
				live = append(live, v)
			}
		}
		e.Versions = live
		if l, ok := e.Latest(); ok {
			out = append(out, Hit{Extension: e, Latest: l})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// Download is a verified fetch: bytes match the index's sha256 and size. Signature is the raw .minisig text
// ("" when the registry has none).
type Download struct {
	Archive   []byte
	Signature string
	Version   Version
	Ext       Extension
}

func (c *Client) Fetch(ctx context.Context, id, version string) (*Download, error) {
	idx, err := c.Index(ctx)
	if err != nil {
		return nil, err
	}
	var ext Extension
	found := false
	for _, e := range idx.Extensions {
		if e.ID == id {
			ext, found = e, true
		}
	}
	if !found {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if version == "" {
		var live []Version
		for _, v := range ext.Versions {
			if _, rev := idx.IsRevoked(id, v.Version); !rev {
				live = append(live, v)
			}
		}
		ext.Versions = live
		v, ok := ext.Latest()
		if !ok {
			return nil, fmt.Errorf("%w: %s has no version that can be installed", ErrNotFound, id)
		}
		version = v.Version
	}
	v, ok := ext.Find(version)
	if !ok {
		return nil, fmt.Errorf("%w: %s@%s", ErrNotFound, id, version)
	}
	if r, rev := idx.IsRevoked(id, version); rev {
		return nil, fmt.Errorf("%s@%s is revoked: %s", id, version, r.Reason)
	}
	rel := v.URL
	if rel == "" {
		rel = fmt.Sprintf("%s/%s/%s-%s.nebulaext", id, version, id, version)
	}
	u, err := c.resolve(rel)
	if err != nil {
		return nil, err
	}
	f, err := c.get(ctx, u, min(v.Size, MaxPackageSize), "")
	if err != nil {
		return nil, fmt.Errorf("download %s@%s: %w", id, version, err)
	}
	sum := sha256.Sum256(f.body)
	if int64(len(f.body)) != v.Size || !strings.EqualFold(hex.EncodeToString(sum[:]), v.SHA256) {
		return nil, fmt.Errorf("download %s@%s does not match the index (size or sha256)", id, version)
	}
	d := &Download{Archive: f.body, Version: v, Ext: ext}
	su, _ := c.resolve(rel + ".minisig")
	if sf, err := c.get(ctx, su, MaxSigSize, ""); err == nil {
		d.Signature = string(sf.body)
	} else if !errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("signature for %s@%s: %w", id, version, err)
	}
	return d, nil
}
