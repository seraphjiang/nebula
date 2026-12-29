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

	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

func init() {
	RegisterSourceType(SourceType{
		ID: "registry", Title: "Static registry (http, https or file)",
		Description: "A registry laid out as index.json plus <id>/<version>/<id>-<version>.nebulaext, served over http(s) or read from a directory. Operator configured only for file paths.",
		Schema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["url"],"properties":{
		  "url":{"type":"string","maxLength":1024,"description":"http(s) URL, file:// URL or directory"},
		  "refreshSeconds":{"type":"integer","minimum":0,"maximum":86400,"description":"Reuse a fetched index for this long (default 60)"},
		  "revokeNamespaces":{"type":"array","maxItems":32,"items":{"type":"string","pattern":"^[a-z0-9]+(\\.[a-z0-9-]+)*\\.$"},"description":"Id prefixes (such as acme.) whose revocations this registry may publish unsigned. Never nebula."},
		  "indexKey":{"type":"string","maxLength":512,"description":"Public minisign key (the .pub file content) that signs this registry's index.json. Required for http(s) registries unless the operator configured registry.index_key_file."},
		  "allowUnsignedIndex":{"type":"boolean","description":"Development only: accept an index without a signature from a network registry (logged loudly)"}}}`),
		New: func(env Env, name string, settings json.RawMessage) (Source, error) {
			var s struct {
				URL                string   `json:"url"`
				RefreshSeconds     *int     `json:"refreshSeconds"`
				RevokeNamespaces   []string `json:"revokeNamespaces"`
				AllowUnsignedIndex bool     `json:"allowUnsignedIndex"`
				IndexKey           string   `json:"indexKey"`
			}
			if err := json.Unmarshal(settings, &s); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
			}
			if env.Scope != ScopePlatform && (len(s.RevokeNamespaces) > 0 || s.AllowUnsignedIndex) {
				return nil, fmt.Errorf("%w: revokeNamespaces and allowUnsignedIndex are operator settings", ErrInvalid)
			}
			if u, err := url.Parse(s.URL); err == nil && u.Scheme != "http" && u.Scheme != "https" && env.Scope != ScopePlatform {
				return nil, fmt.Errorf("%w: only platform operators may use file registries; use an http(s) URL or an s3 source", ErrInvalid)
			}
			ttl := time.Minute
			if s.RefreshSeconds != nil {
				ttl = time.Duration(*s.RefreshSeconds) * time.Second
			}
			keys, err := indexKeyring(env, s.IndexKey)
			if err != nil {
				return nil, err
			}
			c, err := registry.New(name, s.URL, registry.Options{HTTP: env.httpClient(), IndexKeys: keys, AllowUnsignedIndex: s.AllowUnsignedIndex, State: stateFor(env, name), CacheTTL: ttl, Now: env.Now})
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
			}
			return &RegistrySource{c: c, typ: "registry", revokeNS: cleanNamespaces(s.RevokeNamespaces)}, nil
		},
	})
	RegisterSourceType(SourceType{
		ID: "s3", Title: "S3 registry",
		Description: "A registry (index.json, packages, signatures) stored under a bucket prefix. Read only; credentials by secretRef; requests go through the operator's network policy.",
		Schema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["bucket"],"properties":{
		  "bucket":{"type":"string","pattern":"^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$"},
		  "prefix":{"type":"string","maxLength":512},
		  "region":{"type":"string","pattern":"^[a-z0-9-]{2,32}$"},
		  "endpoint":{"type":"string","maxLength":512},
		  "credentialsRef":{"type":"string","maxLength":256,"pattern":"^(vault|env|file):.+$"},
		  "refreshSeconds":{"type":"integer","minimum":0,"maximum":86400},
		  "revokeNamespaces":{"type":"array","maxItems":32,"items":{"type":"string","pattern":"^[a-z0-9]+(\\.[a-z0-9-]+)*\\.$"}},
		  "indexKey":{"type":"string","maxLength":512,"description":"Public minisign key that signs this registry's index.json. Required unless the operator configured registry.index_key_file."},
		  "allowUnsignedIndex":{"type":"boolean"}}}`),
		New: func(env Env, name string, settings json.RawMessage) (Source, error) {
			cl, err := s3ClientFromSettings(env, settings)
			if err != nil {
				return nil, err
			}
			var s struct {
				RefreshSeconds     *int     `json:"refreshSeconds"`
				RevokeNamespaces   []string `json:"revokeNamespaces"`
				AllowUnsignedIndex bool     `json:"allowUnsignedIndex"`
				IndexKey           string   `json:"indexKey"`
			}
			_ = json.Unmarshal(settings, &s)
			if env.Scope != ScopePlatform && (len(s.RevokeNamespaces) > 0 || s.AllowUnsignedIndex) {
				return nil, fmt.Errorf("%w: revokeNamespaces and allowUnsignedIndex are operator settings", ErrInvalid)
			}
			ttl := time.Minute
			if s.RefreshSeconds != nil {
				ttl = time.Duration(*s.RefreshSeconds) * time.Second
			}
			keys, err := indexKeyring(env, s.IndexKey)
			if err != nil {
				return nil, err
			}
			rc := registry.NewFetched(name, s3Fetcher{cl}, registry.Options{IndexKeys: keys, AllowUnsignedIndex: s.AllowUnsignedIndex, State: stateFor(env, name), CacheTTL: ttl, Now: env.Now})
			return &RegistrySource{c: rc, typ: "s3", revokeNS: cleanNamespaces(s.RevokeNamespaces)}, nil
		},
	})
}

// indexKeyring picks the keys that must have signed a registry's index: the source's own indexKey when set (a tenant can
// pin its registry's key without the operator), else the operator's registry.index_key_file. With neither, a network
// registry is refused at refresh (registry.ErrUnsignedIndex) unless an operator allowed unsigned indexes.
func indexKeyring(env Env, key string) (*sign.Keyring, error) {
	if strings.TrimSpace(key) == "" {
		return env.IndexKeys, nil
	}
	pk, err := sign.ParsePublicKey(key)
	if err != nil {
		return nil, fmt.Errorf("%w: indexKey is not a minisign public key: %v", ErrInvalid, err)
	}
	return sign.NewKeyring(pk), nil
}

// NeedsIndexKey reports whether a source configured with these settings would read a network registry without any key
// to verify its index (and without the operator allowing that). Start-up uses it to refuse such platform sources.
func NeedsIndexKey(typ string, settings json.RawMessage, operatorRing bool, allowUnsigned bool) bool {
	if typ == "center" { // a center subscription pins its own key; neither the operator ring nor allow_unsigned_index stands in for it
		var c struct {
			IndexKey string `json:"indexKey"`
		}
		_ = json.Unmarshal(settings, &c)
		return strings.TrimSpace(c.IndexKey) == ""
	}
	if operatorRing || allowUnsigned {
		return false
	}
	var s struct {
		URL                string `json:"url"`
		IndexKey           string `json:"indexKey"`
		AllowUnsignedIndex bool   `json:"allowUnsignedIndex"`
	}
	_ = json.Unmarshal(settings, &s)
	if s.IndexKey != "" || s.AllowUnsignedIndex {
		return false
	}
	switch typ {
	case "s3":
		return true
	case "registry":
		return strings.HasPrefix(s.URL, "http://") || strings.HasPrefix(s.URL, "https://")
	}
	return false
}

func stateFor(env Env, name string) registry.State {
	if env.RegistryState == nil {
		return registry.NewMemState()
	}
	if env.Scope != ScopeTenant {
		return env.RegistryState // platform registries keep their stored replay state under the bare name
	}
	return scopedState{inner: env.RegistryState, prefix: string(env.Scope) + "/" + env.Tenant + "/"}
}

// scopedState keeps replay state of tenant registries apart from every other registry that happens to share a name.
type scopedState struct {
	inner  registry.State
	prefix string
}

func (s scopedState) Seen(ctx context.Context, r string) (int64, string, bool, error) {
	return s.inner.Seen(ctx, s.prefix+r)
}
func (s scopedState) Record(ctx context.Context, r string, serial int64, digest string) error {
	return s.inner.Record(ctx, s.prefix+r, serial, digest)
}

type s3Fetcher struct{ c *S3Client }

func (f s3Fetcher) Fetch(ctx context.Context, rel string, limit int64, etag string) ([]byte, string, bool, error) {
	b, et, nm, err := f.c.Get(ctx, rel, limit, etag)
	if errors.Is(err, ErrForbidden) && strings.HasSuffix(rel, sigSuffix) {
		err = fmt.Errorf("%w: %s", ErrNotFound, rel) // S3 says 403 for a missing key when the caller cannot list
	}
	return b, et, nm, err
}

// RegistrySource adapts registry.Client (index replay protection, ETag caching, sha256 and size checks) to Source.
type RegistrySource struct {
	c        *registry.Client
	typ      string
	revokeNS []string // operator granted: id prefixes whose unsigned revocations from this registry count
}

// RevokeNamespaces implements RevocationScoper.
func (r *RegistrySource) RevokeNamespaces() []string { return r.revokeNS }

// cleanNamespaces drops anything that would let a registry reach first-party ids or everything.
func cleanNamespaces(in []string) []string {
	var out []string
	for _, n := range in {
		if n == "" || n == "." || !strings.HasSuffix(n, ".") || strings.HasPrefix(n, "nebula.") || n == "nebula." {
			continue
		}
		out = append(out, n)
	}
	return out
}

// WithRevokeNamespaces returns the source with an operator grant (used for registries configured outside settings).
func (r *RegistrySource) WithRevokeNamespaces(ns []string) *RegistrySource {
	c := *r
	c.revokeNS = cleanNamespaces(ns)
	return &c
}

// FromRegistry wraps an existing registry client as a Source.
func FromRegistry(c *registry.Client) *RegistrySource { return &RegistrySource{c: c, typ: "registry"} }

func (r *RegistrySource) Name() string { return r.c.Name() }
func (r *RegistrySource) Type() string { return r.typ }

func metaOf(idx *registry.Index, e registry.Extension) Meta {
	m := Meta{ID: e.ID, Name: e.Name, Description: e.Description, Publisher: e.Publisher, Categories: e.Categories}
	for _, v := range e.Versions {
		_, rev := idx.IsRevoked(e.ID, v.Version)
		m.Versions = append(m.Versions, VersionMeta{Version: v.Version, Permissions: nz(v.Permissions), Digest: strings.ToLower(v.SHA256), Size: v.Size, PublishedAt: v.PublishedAt, Revoked: rev})
	}
	sort.Slice(m.Versions, func(i, j int) bool { return registry.CompareVersions(m.Versions[i].Version, m.Versions[j].Version) < 0 })
	return m
}

func nz(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (r *RegistrySource) List(ctx context.Context, q Query) ([]Meta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	idx, err := r.c.Index(ctx)
	if err != nil {
		return nil, err
	}
	text := strings.ToLower(strings.TrimSpace(q.Text))
	out := []Meta{}
	for _, e := range idx.Extensions {
		if q.ID != "" && e.ID != q.ID {
			continue
		}
		hay := strings.ToLower(e.ID + " " + e.Name + " " + e.Description + " " + e.Publisher + " " + strings.Join(e.Keywords, " "))
		if text != "" && !strings.Contains(hay, text) {
			continue
		}
		if q.Category != "" && !containsStr(e.Categories, q.Category) {
			continue
		}
		out = append(out, metaOf(idx, e))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// pick selects a version; "" means the newest stable (or newest overall if all are prereleases), never a revoked one
// unless it is the only choice asked for by name.
func pick(m Meta, version string) (VersionMeta, bool) {
	if version != "" {
		for _, v := range m.Versions {
			if v.Version == version {
				return v, true
			}
		}
		return VersionMeta{}, false
	}
	var best VersionMeta
	found := false
	for _, v := range m.Versions {
		if v.Revoked {
			continue
		}
		stable := !strings.Contains(v.Version, "-")
		bestStable := !strings.Contains(best.Version, "-")
		if !found || (stable && !bestStable) || (stable == bestStable && registry.CompareVersions(v.Version, best.Version) > 0) {
			best, found = v, true
		}
	}
	return best, found
}

func (r *RegistrySource) Get(ctx context.Context, id, version string) (Meta, VersionMeta, error) {
	ms, err := r.List(ctx, Query{ID: id})
	if err != nil {
		return Meta{}, VersionMeta{}, err
	}
	if len(ms) == 0 {
		return Meta{}, VersionMeta{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	v, ok := pick(ms[0], version)
	if !ok {
		return Meta{}, VersionMeta{}, fmt.Errorf("%w: %s@%s", ErrNotFound, id, version)
	}
	return ms[0], v, nil
}

func (r *RegistrySource) Fetch(ctx context.Context, id, version string) (*Package, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ValidID(id); err != nil {
		return nil, err
	}
	if version != "" {
		if err := ValidVersion(version); err != nil {
			return nil, err
		}
	}
	dl, err := r.c.Fetch(ctx, id, version)
	if err != nil {
		return nil, err
	}
	pk := &Package{ID: id, Version: dl.Version.Version, Archive: dl.Archive, Signature: dl.Signature,
		Meta: VersionMeta{Version: dl.Version.Version, Permissions: nz(dl.Version.Permissions), Digest: strings.ToLower(dl.Version.SHA256), Size: dl.Version.Size, PublishedAt: dl.Version.PublishedAt}}
	for _, rt := range dl.Ext.Rotations {
		pk.Rotations = append(pk.Rotations, Rotation{From: rt.From, To: rt.To, Expires: rt.Expires, Signature: rt.Signature})
	}
	return pk, nil
}

func (r *RegistrySource) Verify(_ context.Context, p *Package, keys *sign.Keyring) (Trust, error) {
	return VerifySignature(p, keys, pkg.SignedComment)
}

func (r *RegistrySource) Revocations(ctx context.Context) ([]Revocation, error) {
	idx, err := r.c.Index(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Revocation, 0, len(idx.Revoked))
	for _, rv := range idx.Revoked {
		out = append(out, Revocation{ID: rv.ID, Version: rv.Version, Reason: rv.Reason, Withdrawn: rv.Withdrawn, Signature: rv.Signature})
	}
	return out, nil
}
