package extsrc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func init() {
	RegisterStoreType(StoreType{
		ID: "s3", Title: "S3 bucket",
		Description: "Packages kept as <prefix><id>/<version>-<sha256>.nebulaext in a bucket (Amazon S3 or an S3 compatible store). Credentials come from a secretRef, never from settings.",
		Schema:      s3SettingsSchema,
		New: func(env Env, settings json.RawMessage) (PackageStore, error) {
			cl, err := s3ClientFromSettings(env, settings)
			if err != nil {
				return nil, err
			}
			return NewS3Store(cl), nil
		},
	})
}

// S3Store is the S3 PackageStore. Integrity is checked on every read, so a bucket that was edited behind the
// server's back (or a bit flip) is detected, never installed.
type S3Store struct{ c *S3Client }

func NewS3Store(c *S3Client) *S3Store { return &S3Store{c: c} }

func (s *S3Store) Type() string { return "s3" }

func s3rel(id, version, digest string) (string, error) {
	if err := ValidID(id); err != nil {
		return "", err
	}
	if err := ValidVersion(version); err != nil {
		return "", err
	}
	if err := ValidDigest(digest); err != nil {
		return "", err
	}
	return id + "/" + version + "-" + digest + archiveSuffix, nil
}

func (s *S3Store) Put(ctx context.Context, id, version string, archive []byte, signature string) (Ref, error) {
	ref := Ref{ID: id, Version: version, Digest: Digest(archive), Size: int64(len(archive))}
	rel, err := s3rel(id, version, ref.Digest)
	if err != nil {
		return Ref{}, err
	}
	if int64(len(archive)) > MaxStoredPackage {
		return Ref{}, fmt.Errorf("%w: package is larger than %d bytes", ErrInvalid, MaxStoredPackage)
	}
	if signature != "" {
		if err := s.c.Put(ctx, rel+sigSuffix, []byte(signature)); err != nil {
			return Ref{}, err
		}
	}
	if err := s.c.Put(ctx, rel, archive); err != nil {
		return Ref{}, err
	}
	return ref, nil
}

func (s *S3Store) Get(ctx context.Context, id, version, digest string) ([]byte, string, error) {
	rel, err := s3rel(id, version, digest)
	if err != nil {
		return nil, "", err
	}
	b, _, _, err := s.c.Get(ctx, rel, MaxStoredPackage, "")
	if err != nil {
		if errors.Is(err, ErrForbidden) {
			return nil, "", fmt.Errorf("%w: %v", ErrNotFound, err)
		}
		return nil, "", err
	}
	if Digest(b) != digest {
		return nil, "", fmt.Errorf("%w: %s@%s", ErrIntegrity, id, version)
	}
	sig, _, _, err := s.c.Get(ctx, rel+sigSuffix, 1<<16, "")
	if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrForbidden) {
		return nil, "", err
	}
	return b, string(sig), nil
}

func (s *S3Store) List(ctx context.Context, id string) ([]Ref, error) {
	pfx := ""
	if id != "" {
		if err := ValidID(id); err != nil {
			return nil, err
		}
		pfx = id + "/"
	}
	objs, err := s.c.List(ctx, pfx)
	if err != nil {
		return nil, err
	}
	out := []Ref{}
	for _, o := range objs {
		dir, file, ok := strings.Cut(o.Key, "/")
		name, ok2 := strings.CutSuffix(file, archiveSuffix)
		if !ok || !ok2 || ValidID(dir) != nil {
			continue
		}
		i := strings.LastIndexByte(name, '-')
		if i < 0 || ValidVersion(name[:i]) != nil || ValidDigest(name[i+1:]) != nil {
			continue
		}
		out = append(out, Ref{ID: dir, Version: name[:i], Digest: name[i+1:], Size: o.Size})
	}
	sortRefs(out)
	return out, nil
}

func (s *S3Store) Delete(ctx context.Context, id, version, digest string) error {
	rel, err := s3rel(id, version, digest)
	if err != nil {
		return err
	}
	if err := s.c.Delete(ctx, rel); err != nil {
		return err
	}
	return s.c.Delete(ctx, rel+sigSuffix)
}

// Namespace returns an isolated store under <prefix>_ns/<name>/. "_ns" is not a valid extension id, so listing the
// parent skips it.
func (s *S3Store) Namespace(name string) (PackageStore, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	c := *s.c
	c.cfg.Prefix += "_ns/" + name + "/"
	return NewS3Store(&c), nil
}
