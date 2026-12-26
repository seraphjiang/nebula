package extsrc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	archiveSuffix = ".nebulaext"
	sigSuffix     = ".minisig"
	// MaxStoredPackage bounds what a store reads back: no stored object can exhaust memory.
	MaxStoredPackage = 128 << 20
)

func init() {
	RegisterStoreType(StoreType{
		ID: "local", Title: "Local versioned directory",
		Description: "Every version is kept as <root>/<id>/<version>-<sha256>.nebulaext (plus .minisig). Content addressed, integrity checked on every read.",
		Schema:      json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"path":{"type":"string","minLength":1,"description":"Directory; relative paths are under the server data directory. Default: <home>/packages"}}}`),
		New: func(env Env, settings json.RawMessage) (PackageStore, error) {
			var s struct {
				Path string `json:"path"`
			}
			if len(settings) > 0 {
				if err := json.Unmarshal(settings, &s); err != nil {
					return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
				}
			}
			root := s.Path
			switch {
			case root == "" && env.Home == "":
				return nil, fmt.Errorf("%w: local store needs settings.path", ErrInvalid)
			case root == "":
				root = filepath.Join(env.Home, "packages")
			case !filepath.IsAbs(root) && env.Home != "":
				root = filepath.Join(env.Home, root)
			}
			return NewLocalStore(root)
		},
	})
}

// LocalStore is the local versioned directory PackageStore.
type LocalStore struct{ root string }

func NewLocalStore(root string) (*LocalStore, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	return &LocalStore{root: root}, nil
}

func (s *LocalStore) Type() string { return "local" }

func (s *LocalStore) path(id, version, digest string) (string, error) {
	if err := ValidID(id); err != nil {
		return "", err
	}
	if err := ValidVersion(version); err != nil {
		return "", err
	}
	if err := ValidDigest(digest); err != nil {
		return "", err
	}
	return filepath.Join(s.root, id, version+"-"+digest+archiveSuffix), nil
}

func (s *LocalStore) Put(ctx context.Context, id, version string, archive []byte, signature string) (Ref, error) {
	if err := ctx.Err(); err != nil {
		return Ref{}, err
	}
	ref := Ref{ID: id, Version: version, Digest: Digest(archive), Size: int64(len(archive))}
	p, err := s.path(id, version, ref.Digest)
	if err != nil {
		return Ref{}, err
	}
	if int64(len(archive)) > MaxStoredPackage {
		return Ref{}, fmt.Errorf("%w: package is larger than %d bytes", ErrInvalid, MaxStoredPackage)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return Ref{}, err
	}
	// Signature first: a visible archive always has its signature next to it.
	if signature != "" {
		if err := writeAtomic(p+sigSuffix, []byte(signature)); err != nil {
			return Ref{}, err
		}
	}
	if err := writeAtomic(p, archive); err != nil {
		return Ref{}, err
	}
	return ref, nil
}

func writeAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".put-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(name, 0o644)
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		os.Remove(name)
	}
	return err
}

func readRegular(path string, limit int64) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if !fi.Mode().IsRegular() { // a symlink planted in the store directory is not followed
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrIntegrity, filepath.Base(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%w: %s is larger than %d bytes", ErrIntegrity, filepath.Base(path), limit)
	}
	return b, nil
}

func (s *LocalStore) Get(ctx context.Context, id, version, digest string) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	p, err := s.path(id, version, digest)
	if err != nil {
		return nil, "", err
	}
	b, err := readRegular(p, MaxStoredPackage)
	if err != nil {
		return nil, "", err
	}
	if Digest(b) != digest {
		return nil, "", fmt.Errorf("%w: %s@%s", ErrIntegrity, id, version)
	}
	sig, err := readRegular(p+sigSuffix, 1<<16)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, "", err
	}
	return b, string(sig), nil
}

func (s *LocalStore) List(ctx context.Context, id string) ([]Ref, error) {
	var dirs []string
	if id != "" {
		if err := ValidID(id); err != nil {
			return nil, err
		}
		dirs = []string{id}
	} else {
		es, err := os.ReadDir(s.root)
		if err != nil {
			return nil, err
		}
		for _, e := range es {
			if e.IsDir() && ValidID(e.Name()) == nil {
				dirs = append(dirs, e.Name())
			}
		}
	}
	out := []Ref{}
	for _, d := range dirs {
		es, err := os.ReadDir(filepath.Join(s.root, d))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		for _, e := range es {
			name, ok := strings.CutSuffix(e.Name(), archiveSuffix)
			if !ok || !e.Type().IsRegular() {
				continue
			}
			i := strings.LastIndexByte(name, '-')
			if i < 0 || ValidVersion(name[:i]) != nil || ValidDigest(name[i+1:]) != nil {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				continue
			}
			out = append(out, Ref{ID: d, Version: name[:i], Digest: name[i+1:], Size: fi.Size()})
		}
	}
	sortRefs(out)
	return out, ctx.Err()
}

func sortRefs(r []Ref) {
	sort.Slice(r, func(i, j int) bool {
		a, b := r[i], r[j]
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		if a.Version != b.Version {
			return a.Version < b.Version
		}
		return a.Digest < b.Digest
	})
}

func (s *LocalStore) Delete(ctx context.Context, id, version, digest string) error {
	p, err := s.path(id, version, digest)
	if err != nil {
		return err
	}
	for _, f := range []string{p, p + sigSuffix} {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return ctx.Err()
}

// Namespace returns an isolated store below this one (per tenant uploads). The directory name starts with an
// underscore, which is not a valid extension id, so listing the parent never sees it.
func (s *LocalStore) Namespace(name string) (PackageStore, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	return NewLocalStore(filepath.Join(s.root, "_ns", name))
}
