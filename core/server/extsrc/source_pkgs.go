package extsrc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

// ErrConflict is returned when a version already exists with different content (versions are immutable).
var ErrConflict = errors.New("version already exists with different content")

func init() {
	RegisterSourceType(SourceType{
		ID: "localdir", Title: "Local directory of packages", Platform: true,
		Description: "Every *.nebulaext in a server side directory (with an optional .minisig next to it). The directory must be listed in extensions.local_dirs by the operator.",
		Schema:      json.RawMessage(`{"type":"object","additionalProperties":false,"required":["path"],"properties":{"path":{"type":"string","minLength":1,"maxLength":1024}}}`),
		New: func(env Env, name string, settings json.RawMessage) (Source, error) {
			var s struct {
				Path string `json:"path"`
			}
			if err := json.Unmarshal(settings, &s); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
			}
			if env.Scope != ScopePlatform {
				return nil, fmt.Errorf("%w: local directories can only be configured by the operator", ErrInvalid)
			}
			dir, err := AllowedDir(s.Path, env.AllowedDirs)
			if err != nil {
				return nil, err
			}
			return &DirSource{name: name, dir: dir, cache: map[string]dirEntry{}}, nil
		},
	})
	RegisterSourceType(SourceType{
		ID: "builtin", Title: "Built-in catalog", Platform: true,
		Description: "The extensions the operator ships with the server (the runtime catalog). Trusted as operator provided; unsigned is fine.",
		Schema:      json.RawMessage(`{"type":"object","additionalProperties":false}`),
		New: func(env Env, name string, _ json.RawMessage) (Source, error) {
			if env.Scope != ScopePlatform || env.Catalog == nil {
				return nil, fmt.Errorf("%w: the built-in catalog is only available as a platform source", ErrInvalid)
			}
			return &builtinSource{name: name, cat: env.Catalog, cache: map[string]*Package{}}, nil
		},
	})
	RegisterSourceType(SourceType{
		ID: "uploads", Title: "Uploaded packages", Platform: true,
		Description: "Packages an admin uploaded (POST /v1/extensions/upload), kept per tenant in the package store. Versions are immutable.",
		Schema:      json.RawMessage(`{"type":"object","additionalProperties":false}`),
		New: func(env Env, name string, _ json.RawMessage) (Source, error) {
			if env.Uploads == nil {
				return nil, fmt.Errorf("%w: no package store for uploads", ErrInvalid)
			}
			return NewUploads(name, env.Uploads), nil
		},
	})
}

// AllowedDir returns the cleaned absolute dir if it is one of the allowed directories or below one. Symlinks are
// resolved first, so a link inside an allowed directory cannot point outside it.
func AllowedDir(dir string, allowed []string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err == nil {
		abs, err = filepath.EvalSymlinks(abs)
	}
	if err != nil {
		return "", fmt.Errorf("%w: directory %q is not readable", ErrInvalid, dir)
	}
	for _, a := range allowed {
		aa, err := filepath.Abs(a)
		if err == nil {
			aa, err = filepath.EvalSymlinks(aa)
		}
		if err != nil {
			continue
		}
		if rel, err := filepath.Rel(aa, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return abs, nil
		}
	}
	return "", fmt.Errorf("%w: directory %q is not in extensions.local_dirs", ErrInvalid, dir)
}

// metaFromPackage builds the listing entry from a verified package.
func metaFromPackage(p *pkg.Package, size int64, at time.Time) (Meta, VersionMeta) {
	m := p.Manifest
	vm := VersionMeta{Version: m.Version, Permissions: nz(m.Permissions), Digest: p.Digest, Size: size}
	if !at.IsZero() {
		vm.PublishedAt = at.UTC().Format(time.RFC3339)
	}
	return Meta{ID: m.ID, Name: m.Name, Description: m.Description, Publisher: m.Publisher, Categories: m.Categories, Versions: []VersionMeta{vm}}, vm
}

// mergeMetas folds per-package entries into one Meta per extension. The same id and version with different content
// is an error: a source must not offer two meanings for one release.
func mergeMetas(list []Meta) ([]Meta, error) {
	by := map[string]*Meta{}
	for _, m := range list {
		cur, ok := by[m.ID]
		if !ok {
			c := m
			c.Versions = nil
			cur = &c
			by[m.ID] = cur
		}
		for _, v := range m.Versions {
			dup := false
			for _, x := range cur.Versions {
				if x.Version == v.Version {
					if x.Digest != v.Digest {
						return nil, fmt.Errorf("%w: %s@%s appears with two different contents", ErrConflict, m.ID, v.Version)
					}
					dup = true
				}
			}
			if !dup {
				cur.Versions = append(cur.Versions, v)
			}
		}
	}
	out := make([]Meta, 0, len(by))
	for _, m := range by {
		sort.Slice(m.Versions, func(i, j int) bool { return registry.CompareVersions(m.Versions[i].Version, m.Versions[j].Version) < 0 })
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func filterMetas(in []Meta, q Query) []Meta {
	text := strings.ToLower(strings.TrimSpace(q.Text))
	out := []Meta{}
	for _, m := range in {
		if q.ID != "" && m.ID != q.ID {
			continue
		}
		if text != "" && !strings.Contains(strings.ToLower(m.ID+" "+m.Name+" "+m.Description+" "+m.Publisher), text) {
			continue
		}
		if q.Category != "" && !containsStr(m.Categories, q.Category) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// ---- localdir ----

type dirEntry struct {
	size int64
	mod  time.Time
	meta Meta
	vm   VersionMeta
}

// DirSource lists the packages in one directory. Only regular files are read (a symlink in the directory is skipped),
// and every package is fully parsed with the same limits as an install.
type DirSource struct {
	name  string
	dir   string
	mu    sync.Mutex
	cache map[string]dirEntry
}

func (d *DirSource) Name() string { return d.name }
func (d *DirSource) Type() string { return "localdir" }

func (d *DirSource) scan() ([]Meta, map[string]string, error) {
	es, err := os.ReadDir(d.dir)
	if err != nil {
		return nil, nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var metas []Meta
	files := map[string]string{} // id@version -> file name
	seen := map[string]bool{}
	for _, e := range es {
		if !strings.HasSuffix(e.Name(), pkg.Ext) || !e.Type().IsRegular() {
			continue
		}
		fi, err := e.Info()
		if err != nil || fi.Size() > registry.MaxPackageSize {
			continue
		}
		seen[e.Name()] = true
		c, ok := d.cache[e.Name()]
		if !ok || c.size != fi.Size() || !c.mod.Equal(fi.ModTime()) {
			b, err := readRegular(filepath.Join(d.dir, e.Name()), registry.MaxPackageSize)
			if err != nil {
				continue
			}
			p, err := pkg.Read(b, pkg.Limits{})
			if err != nil { // a malformed file is not offered; listing must not fail because of one bad file
				continue
			}
			m, vm := metaFromPackage(p, fi.Size(), fi.ModTime())
			c = dirEntry{size: fi.Size(), mod: fi.ModTime(), meta: m, vm: vm}
			d.cache[e.Name()] = c
		}
		metas = append(metas, c.meta)
		files[c.meta.ID+"@"+c.vm.Version+"@"+c.vm.Digest] = e.Name()
	}
	for k := range d.cache {
		if !seen[k] {
			delete(d.cache, k)
		}
	}
	return metas, files, nil
}

func (d *DirSource) List(ctx context.Context, q Query) ([]Meta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	metas, _, err := d.scan()
	if err != nil {
		return nil, err
	}
	all, err := mergeMetas(metas)
	if err != nil {
		return nil, err
	}
	return filterMetas(all, q), ctx.Err()
}

func (d *DirSource) Get(ctx context.Context, id, version string) (Meta, VersionMeta, error) {
	return getFromList(ctx, d, id, version)
}

func getFromList(ctx context.Context, s Source, id, version string) (Meta, VersionMeta, error) {
	if err := ValidID(id); err != nil {
		return Meta{}, VersionMeta{}, err
	}
	ms, err := s.List(ctx, Query{ID: id})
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

func (d *DirSource) Fetch(ctx context.Context, id, version string) (*Package, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_, vm, err := d.Get(ctx, id, version)
	if err != nil {
		return nil, err
	}
	_, files, err := d.scan()
	if err != nil {
		return nil, err
	}
	name, ok := files[id+"@"+vm.Version+"@"+vm.Digest]
	if !ok {
		return nil, fmt.Errorf("%w: %s@%s", ErrNotFound, id, vm.Version)
	}
	b, err := readRegular(filepath.Join(d.dir, name), registry.MaxPackageSize)
	if err != nil {
		return nil, err
	}
	if Digest(b) != vm.Digest { // changed between listing and reading
		return nil, fmt.Errorf("%w: %s changed while being read", ErrIntegrity, name)
	}
	sig, err := readRegular(filepath.Join(d.dir, name+sigSuffix), 1<<16)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return &Package{ID: id, Version: vm.Version, Archive: b, Signature: string(sig), Meta: vm}, nil
}

func (d *DirSource) Verify(_ context.Context, p *Package, keys *sign.Keyring) (Trust, error) {
	return VerifySignature(p, keys, pkg.SignedComment)
}

// ---- built-in catalog ----

type builtinSource struct {
	name  string
	cat   *manifest.Catalog
	mu    sync.Mutex
	cache map[string]*Package // by rev
}

func (b *builtinSource) Name() string { return b.name }
func (b *builtinSource) Type() string { return "builtin" }

func (b *builtinSource) List(ctx context.Context, q Query) ([]Meta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var list []Meta
	for _, e := range b.cat.All() {
		m := e.Manifest
		list = append(list, Meta{ID: m.ID, Name: m.Name, Description: m.Description, Publisher: m.Publisher, Categories: m.Categories,
			Versions: []VersionMeta{{Version: m.Version, Permissions: nz(m.Permissions)}}})
	}
	all, err := mergeMetas(list)
	if err != nil {
		return nil, err
	}
	return filterMetas(all, q), ctx.Err()
}

func (b *builtinSource) Get(ctx context.Context, id, version string) (Meta, VersionMeta, error) {
	return getFromList(ctx, b, id, version)
}

func (b *builtinSource) Fetch(ctx context.Context, id, version string) (*Package, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ValidID(id); err != nil {
		return nil, err
	}
	e, ok := b.cat.Get(id)
	if !ok || (version != "" && version != e.Manifest.Version) {
		return nil, fmt.Errorf("%w: %s@%s", ErrNotFound, id, version)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if p, ok := b.cache[e.Rev]; ok && e.Rev != "" {
		return p, nil
	}
	archive, err := pkg.Pack(e.Dir, pkg.Limits{}) // deterministic: the same files give the same digest
	if err != nil {
		return nil, fmt.Errorf("built-in %s cannot be packaged: %w", id, err)
	}
	pk, err := pkg.Read(archive, pkg.Limits{})
	if err != nil {
		return nil, err
	}
	_, vm := metaFromPackage(pk, int64(len(archive)), time.Time{})
	p := &Package{ID: id, Version: pk.Manifest.Version, Archive: archive, Meta: vm}
	if e.Rev != "" {
		b.cache[e.Rev] = p
	}
	return p, nil
}

func (b *builtinSource) Verify(_ context.Context, p *Package, _ *sign.Keyring) (Trust, error) {
	return Trust{Level: TrustBuiltin}, nil
}

// ---- uploads ----

// Namespacer is implemented by package stores that can hand out an isolated sub-store (per tenant uploads).
type Namespacer interface {
	Namespace(name string) (PackageStore, error)
}

// UploadSource lists and serves the packages an admin uploaded. It is also the Writer.
type UploadSource struct {
	name  string
	store PackageStore
	mu    sync.Mutex
	meta  map[string]dirEntry // by digest
}

func NewUploads(name string, store PackageStore) *UploadSource {
	return &UploadSource{name: name, store: store, meta: map[string]dirEntry{}}
}

func (u *UploadSource) Name() string { return u.name }
func (u *UploadSource) Type() string { return "uploads" }

func (u *UploadSource) List(ctx context.Context, q Query) ([]Meta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	refs, err := u.store.List(ctx, q.ID)
	if err != nil {
		return nil, err
	}
	var list []Meta
	for _, r := range refs {
		u.mu.Lock()
		c, ok := u.meta[r.Digest]
		u.mu.Unlock()
		if !ok {
			b, _, err := u.store.Get(ctx, r.ID, r.Version, r.Digest)
			if err != nil {
				continue
			}
			p, err := pkg.Read(b, pkg.Limits{})
			if err != nil {
				continue
			}
			m, vm := metaFromPackage(p, r.Size, time.Time{})
			c = dirEntry{meta: m, vm: vm}
			u.mu.Lock()
			u.meta[r.Digest] = c
			u.mu.Unlock()
		}
		list = append(list, c.meta)
	}
	all, err := mergeMetas(list)
	if err != nil {
		return nil, err
	}
	return filterMetas(all, q), nil
}

func (u *UploadSource) Get(ctx context.Context, id, version string) (Meta, VersionMeta, error) {
	return getFromList(ctx, u, id, version)
}

func (u *UploadSource) Fetch(ctx context.Context, id, version string) (*Package, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_, vm, err := u.Get(ctx, id, version)
	if err != nil {
		return nil, err
	}
	b, sig, err := u.store.Get(ctx, id, vm.Version, vm.Digest)
	if err != nil {
		return nil, err
	}
	return &Package{ID: id, Version: vm.Version, Archive: b, Signature: sig, Meta: vm}, nil
}

func (u *UploadSource) Verify(_ context.Context, p *Package, keys *sign.Keyring) (Trust, error) {
	return VerifySignature(p, keys, pkg.SignedComment)
}

// Put stores an already validated archive. A version can be uploaded again only with identical bytes.
func (u *UploadSource) Put(ctx context.Context, archive []byte, signature string) (VersionMeta, error) {
	p, err := pkg.Read(archive, pkg.Limits{})
	if err != nil {
		return VersionMeta{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	id, ver := p.Manifest.ID, p.Manifest.Version
	if err := ValidID(id); err != nil {
		return VersionMeta{}, err
	}
	if err := ValidVersion(ver); err != nil {
		return VersionMeta{}, err
	}
	refs, err := u.store.List(ctx, id)
	if err != nil {
		return VersionMeta{}, err
	}
	for _, r := range refs {
		if r.Version == ver && r.Digest != p.Digest {
			return VersionMeta{}, fmt.Errorf("%w: %s@%s was uploaded before with other content; bump the version", ErrConflict, id, ver)
		}
	}
	ref, err := u.store.Put(ctx, id, ver, archive, signature)
	if err != nil {
		return VersionMeta{}, err
	}
	_, vm := metaFromPackage(p, ref.Size, time.Time{})
	return vm, nil
}

// Refs lists every stored upload.
func (u *UploadSource) Refs(ctx context.Context) ([]Ref, error) { return u.store.List(ctx, "") }

// Remove deletes one stored upload.
func (u *UploadSource) Remove(ctx context.Context, r Ref) error {
	u.mu.Lock()
	delete(u.meta, r.Digest)
	u.mu.Unlock()
	return u.store.Delete(ctx, r.ID, r.Version, r.Digest)
}

var _ Writer = (*UploadSource)(nil)
