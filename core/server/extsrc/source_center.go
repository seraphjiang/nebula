package extsrc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/extscan"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

// ErrOutsideNamespaces is returned for an id the subscription was not granted. A center can only ever offer the namespaces the
// subscriber chose, which closes dependency confusion (EXTENSION-CENTER EC10).
var ErrOutsideNamespaces = errors.New("the extension id is outside the namespaces granted to this center subscription")

// ErrNotAttested is returned for a version without a valid center attestation under the pinned key.
var ErrNotAttested = errors.New("the version carries no valid center approval attestation")

func init() {
	RegisterSourceType(SourceType{
		ID: "center", Title: "Extension Center (subscription)",
		Description: "Subscribes to an Extension Center. The center's index key is pinned here (never fetched from the center); only ids in the granted namespaces are visible, and only versions with a valid center approval attestation. Subscribing installs nothing.",
		Schema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["url","indexKey","namespaces"],"properties":{
		  "url":{"type":"string","maxLength":1024,"description":"https URL of the center's read only tree (http only for platform operators)"},
		  "indexKey":{"type":"string","minLength":1,"maxLength":512,"description":"The center's public minisign key. Mandatory; there is no trust on first use."},
		  "namespaces":{"type":"array","minItems":1,"maxItems":32,"items":{"type":"string","pattern":"^[a-z0-9]+(\\.[a-z0-9-]+)*\\.$"},"description":"Id prefixes (such as acme.) this subscription may offer. Never nebula."},
		  "refreshSeconds":{"type":"integer","minimum":0,"maximum":86400},
		  "revokeNamespaces":{"type":"array","maxItems":32,"items":{"type":"string","pattern":"^[a-z0-9]+(\\.[a-z0-9-]+)*\\.$"},"description":"Operator only."}}}`),
		New: newCenterSource,
	})
}

// CenterSource is a RegistrySource that fails closed: pinned key, granted namespaces, attestation per version, signer listed by the center.
type CenterSource struct {
	*RegistrySource
	grants []string
	ring   *sign.Keyring
}

func newCenterSource(env Env, name string, settings json.RawMessage) (Source, error) {
	var s struct {
		URL              string   `json:"url"`
		IndexKey         string   `json:"indexKey"`
		Namespaces       []string `json:"namespaces"`
		RefreshSeconds   *int     `json:"refreshSeconds"`
		RevokeNamespaces []string `json:"revokeNamespaces"`
	}
	dec := json.NewDecoder(strings.NewReader(string(settings)))
	dec.DisallowUnknownFields() // allowUnsignedIndex and friends are errors, not ignored
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if strings.TrimSpace(s.IndexKey) == "" {
		return nil, fmt.Errorf("%w: a center subscription needs the center's indexKey (no trust on first use)", ErrInvalid)
	}
	if env.Scope != ScopePlatform && len(s.RevokeNamespaces) > 0 {
		return nil, fmt.Errorf("%w: revokeNamespaces is an operator setting", ErrInvalid)
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("%w: url must be an http(s) URL", ErrInvalid)
	}
	if u.Scheme == "http" && env.Scope != ScopePlatform && !env.AllowInsecureTenantCenter {
		return nil, fmt.Errorf("%w: a tenant center subscription must use https", ErrInvalid)
	}
	grants := cleanNamespaces(s.Namespaces)
	if len(grants) == 0 || len(grants) != len(s.Namespaces) {
		return nil, fmt.Errorf("%w: namespaces needs at least one id prefix such as acme., and never nebula.", ErrInvalid)
	}
	pk, err := sign.ParsePublicKey(s.IndexKey)
	if err != nil {
		return nil, fmt.Errorf("%w: indexKey is not a minisign public key: %v", ErrInvalid, err)
	}
	ring := sign.NewKeyring(pk)
	ttl := time.Minute
	if s.RefreshSeconds != nil {
		ttl = time.Duration(*s.RefreshSeconds) * time.Second
	}
	c, err := registry.New(name, s.URL, registry.Options{HTTP: env.httpClient(), IndexKeys: ring, State: stateFor(env, name), CacheTTL: ttl, Now: env.Now})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return &CenterSource{RegistrySource: &RegistrySource{c: c, typ: "center", revokeNS: cleanNamespaces(s.RevokeNamespaces)}, grants: grants, ring: ring}, nil
}

// Grants returns the granted id prefixes.
func (c *CenterSource) Grants() []string { return append([]string(nil), c.grants...) }

func (c *CenterSource) granted(id string) bool {
	for _, g := range c.grants {
		if strings.HasPrefix(id, g) && len(id) > len(g) {
			return true
		}
	}
	return false
}

// attested reports whether v of id carries a valid attestation and is not yanked.
func (c *CenterSource) attested(id string, v registry.Version) bool {
	if v.Yanked != nil {
		return false
	}
	for _, a := range v.Attestations {
		if registry.VerifyAttestation(c.ring, id, v, a) == nil {
			return true
		}
	}
	return false
}

// signers returns the key ids the center listed for the longest namespace prefix of id.
func signersOf(idx *registry.Index, id string) []string {
	best := ""
	for p := range idx.Namespaces {
		if strings.HasPrefix(id, p) && len(p) > len(best) {
			best = p
		}
	}
	if best == "" {
		return nil
	}
	return idx.Namespaces[best]
}

func (c *CenterSource) List(ctx context.Context, q Query) ([]Meta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	idx, err := c.c.Index(ctx)
	if err != nil {
		return nil, err
	}
	text := strings.ToLower(strings.TrimSpace(q.Text))
	out := []Meta{}
	for _, e := range idx.Extensions {
		if !c.granted(e.ID) || (q.ID != "" && e.ID != q.ID) || len(signersOf(idx, e.ID)) == 0 {
			continue
		}
		hay := strings.ToLower(e.ID + " " + e.Name + " " + e.Description + " " + e.Publisher + " " + strings.Join(e.Keywords, " "))
		if text != "" && !strings.Contains(hay, text) {
			continue
		}
		if q.Category != "" && !containsStr(e.Categories, q.Category) {
			continue
		}
		var keep []registry.Version
		for _, v := range e.Versions {
			if c.attested(e.ID, v) {
				keep = append(keep, v)
			}
		}
		if len(keep) == 0 {
			continue
		}
		e.Versions = keep
		out = append(out, metaOf(idx, e))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (c *CenterSource) Get(ctx context.Context, id, version string) (Meta, VersionMeta, error) {
	if !c.granted(id) {
		return Meta{}, VersionMeta{}, fmt.Errorf("%w: %s", ErrOutsideNamespaces, id)
	}
	ms, err := c.List(ctx, Query{ID: id})
	if err != nil {
		return Meta{}, VersionMeta{}, err
	}
	if len(ms) == 0 {
		return Meta{}, VersionMeta{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	v, ok := pick(ms[0], version)
	if !ok {
		return Meta{}, VersionMeta{}, fmt.Errorf("%w: %s@%s (not offered, or without a center attestation)", ErrNotFound, id, version)
	}
	return ms[0], v, nil
}

func (c *CenterSource) Fetch(ctx context.Context, id, version string) (*Package, error) {
	_, vm, err := c.Get(ctx, id, version)
	if err != nil {
		return nil, err
	}
	if vm.Revoked {
		return nil, fmt.Errorf("%s@%s is revoked", id, vm.Version)
	}
	p, err := c.RegistrySource.Fetch(ctx, id, vm.Version) // re-reads the index; the digest below must still be the attested one
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(p.Meta.Digest, vm.Digest) || p.Version != vm.Version {
		return nil, fmt.Errorf("%w: %s@%s changed between the attestation check and the download", ErrNotAttested, id, vm.Version)
	}
	return p, nil
}

// Verify requires a signature (the center never offers unsigned packages) by a key the center lists for the id's namespace.
func (c *CenterSource) Verify(ctx context.Context, p *Package, keys *sign.Keyring) (Trust, error) {
	if !c.granted(p.ID) {
		return Trust{}, &TrustError{Code: "untrusted_publisher", Err: fmt.Errorf("%w: %s", ErrOutsideNamespaces, p.ID)}
	}
	t, err := c.RegistrySource.Verify(ctx, p, keys)
	if err != nil {
		return t, err
	}
	if t.Level != TrustSigned {
		return Trust{}, &TrustError{Code: "bad_signature", Err: errors.New("a center package must be signed by its publisher")}
	}
	idx, err := c.c.Index(ctx)
	if err != nil {
		return Trust{}, err
	}
	for _, k := range signersOf(idx, p.ID) {
		if strings.EqualFold(k, t.Signer) {
			return t, nil
		}
	}
	return Trust{}, &TrustError{Code: "untrusted_publisher", Err: fmt.Errorf("the center does not list key %s for the namespace of %s", t.Signer, p.ID)}
}

// ---- review payload for the one install dialog ----

// ReviewDep is one dependency of the reviewed version.
type ReviewDep struct {
	ID       string `json:"id"`
	Range    string `json:"range"`
	Optional bool   `json:"optional,omitempty"`
}

// Review is everything the install dialog shows before the person confirms: permissions in words, who signed, the scan, dependencies.
type Review struct {
	ID                string           `json:"id"`
	Version           string           `json:"version"`
	Digest            string           `json:"digest"`
	Publisher         string           `json:"publisher,omitempty"`
	Verified          bool             `json:"verified"`
	Permissions       []string         `json:"permissions"`
	PermissionWords   []string         `json:"permissionWords"`
	SignerFingerprint string           `json:"signerFingerprint"`
	Attested          bool             `json:"attested"`
	SignerTrusted     bool             `json:"signerTrusted"` // the tenant already trusts the signer key; false means install needs trustSigner
	Scan              *extscan.Summary `json:"scan,omitempty"`
	Dependencies      []ReviewDep      `json:"dependencies"`
	// SafeActions are the ids the manifest lists in contributes.agent.safeActions: agent actions that run without a click once the extension holds
	// agent:contribute. The install review shows them (R116-04).
	SafeActions []string `json:"safeActions"`
}

var permissionPhrases = map[string]string{
	"kv": "keep its own data", "agent:invoke": "run agents", "net": "reach the network",
	"agent:contribute": "add tools to the agent sidebar and run the read only actions it lists without asking you",
}

// PermissionWord turns a permission string into plain words; unknown permissions are shown verbatim so nothing is hidden.
func PermissionWord(p string) string {
	if w, ok := permissionPhrases[p]; ok {
		return w + " (" + p + ")"
	}
	if h, ok := strings.CutPrefix(p, "http:"); ok {
		return "call out to " + h + " (" + p + ")"
	}
	if s, ok := strings.CutPrefix(p, "storage:"); ok {
		return "use storage " + s + " (" + p + ")"
	}
	return p
}

// Review downloads and checks a version exactly as an install would (granted namespace, attestation, signature, signer listed), then
// reads the manifest and scans the package. Nothing is stored or installed. scanner may be nil.
func (c *CenterSource) Review(ctx context.Context, id, version string, keys *sign.Keyring, scanner *extscan.Service) (*Review, error) {
	meta, _, err := c.Get(ctx, id, version)
	if err != nil {
		return nil, err
	}
	p, err := c.Fetch(ctx, id, version)
	if err != nil {
		return nil, err
	}
	t, err := c.Verify(ctx, p, keys)
	if err != nil {
		return nil, err
	}
	pk, err := pkg.Read(p.Archive, pkg.Limits{})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	r := &Review{ID: id, Version: p.Version, Digest: p.Meta.Digest, Publisher: meta.Publisher, Permissions: nz(p.Meta.Permissions),
		SignerFingerprint: t.Signer, Attested: true, Dependencies: []ReviewDep{}, PermissionWords: []string{}, SafeActions: pk.Manifest.SafeActions()}
	for _, perm := range r.Permissions {
		r.PermissionWords = append(r.PermissionWords, PermissionWord(perm))
	}
	for _, d := range pk.Manifest.Dependencies {
		r.Dependencies = append(r.Dependencies, ReviewDep{ID: d.ID, Range: d.Range, Optional: d.Optional})
	}
	if idx, err := c.c.Index(ctx); err == nil {
		for _, e := range idx.Extensions {
			if e.ID == id {
				r.Verified = e.Verified
			}
		}
	}
	if scanner != nil {
		sum := scanner.Scan(extscan.Input{ID: id, Version: p.Version, Digest: pk.Digest, Files: pk.Files})
		r.Scan = &sum
	}
	return r, nil
}

// SignerKey returns the public key of keyID as the center's signed index lists it, when the center lists that key for the namespace of id.
// The caller (the install path) adds it to the tenant's trusted keys only after an administrator named this key id in the install request.
func (c *CenterSource) SignerKey(ctx context.Context, id, keyID string) (sign.PublicKey, error) {
	if !c.granted(id) {
		return sign.PublicKey{}, fmt.Errorf("%w: %s", ErrOutsideNamespaces, id)
	}
	idx, err := c.c.Index(ctx)
	if err != nil {
		return sign.PublicKey{}, err
	}
	listed := false
	for _, k := range signersOf(idx, id) {
		if strings.EqualFold(k, keyID) {
			listed = true
		}
	}
	raw := idx.Keys[strings.ToUpper(keyID)]
	if !listed || raw == "" {
		return sign.PublicKey{}, fmt.Errorf("%w: the center does not list key %s for %s", ErrNotFound, keyID, id)
	}
	pk, err := sign.ParsePublicKey(raw)
	if err != nil || !strings.EqualFold(pk.ID.String(), keyID) {
		return sign.PublicKey{}, fmt.Errorf("%w: the key the center lists for %s is malformed or does not match its id", ErrInvalid, keyID)
	}
	return pk, nil
}

// NamespacesOfKey returns the namespaces (within this source's grants) the center's signed index lists keyID for.
func (c *CenterSource) NamespacesOfKey(ctx context.Context, keyID string) ([]string, error) {
	idx, err := c.c.Index(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for ns, keys := range idx.Namespaces {
		for _, k := range keys {
			if strings.EqualFold(k, keyID) && c.granted(ns+"x") {
				out = append(out, ns)
				break
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// ListedSigners returns the public keys the center lists for the namespace of id (parsed from its signed index; malformed entries are skipped).
func (c *CenterSource) ListedSigners(ctx context.Context, id string) ([]sign.PublicKey, error) {
	if !c.granted(id) {
		return nil, fmt.Errorf("%w: %s", ErrOutsideNamespaces, id)
	}
	idx, err := c.c.Index(ctx)
	if err != nil {
		return nil, err
	}
	var out []sign.PublicKey
	for _, k := range signersOf(idx, id) {
		if pk, err := sign.ParsePublicKey(idx.Keys[strings.ToUpper(k)]); err == nil && strings.EqualFold(pk.ID.String(), k) {
			out = append(out, pk)
		}
	}
	return out, nil
}
