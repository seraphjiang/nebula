// Package pkg is the .nebulaext package format: a deterministic tar.gz holding nebula.json, the extension files
// and a hash list (.nebulaext/hashes.json) that covers every other file. Reading is hostile-input safe:
// only regular files, clean relative paths, no duplicates, hard limits on count, size and expansion ratio.
package pkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/manifest"
)

const (
	Ext        = ".nebulaext"
	HashesName = ".nebulaext/hashes.json"
	FormatV1   = 1
)

// Limits bound what a package may expand to. Zero fields take the defaults.
type Limits struct {
	MaxArchive   int64 // compressed bytes
	MaxFiles     int
	MaxFileSize  int64 // uncompressed bytes per file
	MaxTotalSize int64 // uncompressed bytes in all
	MaxRatio     int64 // uncompressed / compressed; zip-bomb guard, only enforced once total passes 1 MiB
	MaxPathLen   int
}

func (l Limits) withDefaults() Limits {
	def := func(v *int64, d int64) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&l.MaxArchive, 64<<20)
	def(&l.MaxFileSize, 32<<20)
	def(&l.MaxTotalSize, 128<<20)
	def(&l.MaxRatio, 100)
	if l.MaxFiles <= 0 {
		l.MaxFiles = 2000
	}
	if l.MaxPathLen <= 0 {
		l.MaxPathLen = 240
	}
	return l
}

type FileHash struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type Hashes struct {
	Format int                 `json:"format"`
	Files  map[string]FileHash `json:"files"`
}

// Package is a fully read and verified archive.
type Package struct {
	Manifest *manifest.Manifest
	Files    map[string][]byte // every file except the hash list
	Mode     map[string]fs.FileMode
	Hashes   Hashes
	Digest   string // sha256 of the archive bytes, what registries publish
}

func ValidName(name string, maxLen int) error {
	switch {
	case name == "" || len(name) > maxLen:
		return errors.New("empty or too long path")
	case !utf8.ValidString(name) || strings.ContainsAny(name, "\x00\\:") || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }):
		return errors.New("path has forbidden characters")
	case strings.HasPrefix(name, "/") || path.Clean(name) != name || name == "." || strings.HasPrefix(name, "../"):
		return errors.New("path is absolute, not clean, or escapes the package")
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == ".." || seg == "." || seg == "" {
			return errors.New("path has a dot segment")
		}
	}
	return nil
}

// Pack builds a deterministic archive from a directory: same input, same bytes. Symlinks and special files
// in the source tree are an error rather than silently skipped.
func Pack(dir string, lim Limits) ([]byte, error) {
	lim = lim.withDefaults()
	if _, err := manifest.Load(dir); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	files := map[string][]byte{}
	modes := map[string]fs.FileMode{}
	var total int64
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dir && (d.Name() == ".git" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s: only regular files can be packaged (no symlinks or special files)", p)
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if err := ValidName(rel, lim.MaxPathLen); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		if err := manifest.CheckWebFile(rel); err != nil {
			return err
		}
		if strings.HasPrefix(rel, ".nebulaext/") {
			return fmt.Errorf("%s: the .nebulaext/ directory is reserved", rel)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.Size() > lim.MaxFileSize {
			return fmt.Errorf("%s: %d bytes exceeds the %d byte file limit", rel, fi.Size(), lim.MaxFileSize)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if total += int64(len(b)); total > lim.MaxTotalSize || len(files) >= lim.MaxFiles {
			return errors.New("package exceeds the total size or file count limit")
		}
		files[rel] = b
		modes[rel] = fi.Mode().Perm()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return build(files, modes)
}

func build(files map[string][]byte, modes map[string]fs.FileMode) ([]byte, error) {
	h := Hashes{Format: FormatV1, Files: map[string]FileHash{}}
	names := make([]string, 0, len(files)+1)
	for n, b := range files {
		sum := sha256.Sum256(b)
		h.Files[n] = FileHash{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b))}
		names = append(names, n)
	}
	hb, err := json.Marshal(h) // map keys are sorted by encoding/json: deterministic
	if err != nil {
		return nil, err
	}
	all := map[string][]byte{HashesName: hb}
	for n, b := range files {
		all[n] = b
	}
	names = append(names, HashesName)
	sort.Strings(names)
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression) // header carries no name or mtime
	tw := tar.NewWriter(gz)
	for _, n := range names {
		mode := int64(0o644)
		if modes[n]&0o111 != 0 {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: mode, Size: int64(len(all[n])), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(all[n]); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Read parses and fully verifies an archive: structure, limits, hash list, manifest.
func Read(archive []byte, lim Limits) (*Package, error) { return read(archive, lim, false) }

// ReadInstalled is Read for a package the store already holds as installed: the manifest is read the way a restart reads it (manifest.ParseLenient, no
// name-authority check, R172-01), because the name was valid when it was installed. Everything else is checked as in Read.
func ReadInstalled(archive []byte, lim Limits) (*Package, error) { return read(archive, lim, true) }

func read(archive []byte, lim Limits, installed bool) (*Package, error) {
	lim = lim.withDefaults()
	if int64(len(archive)) > lim.MaxArchive {
		return nil, fmt.Errorf("archive is %d bytes, over the %d byte limit", len(archive), lim.MaxArchive)
	}
	br := bytes.NewReader(archive)
	gz, err := gzip.NewReader(br)
	if err != nil {
		return nil, fmt.Errorf("not a gzip archive: %w", err)
	}
	gz.Multistream(false) // trailing members could hide extra data from the hash list
	// Cap what we will ever decompress, whatever the headers claim.
	tr := tar.NewReader(io.LimitReader(gz, lim.MaxTotalSize+int64(lim.MaxFiles)*1024+1<<20))
	p := &Package{Files: map[string][]byte{}, Mode: map[string]fs.FileMode{}}
	seen := map[string]bool{}
	var total int64
	var hashRaw []byte
	for {
		hd, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("corrupt archive: %w", err)
		}
		if hd.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%s: entry type %q is not allowed (only regular files; no links, devices or directories)", hd.Name, string(hd.Typeflag))
		}
		if err := ValidName(hd.Name, lim.MaxPathLen); err != nil {
			return nil, fmt.Errorf("%q: %w", hd.Name, err)
		}
		if err := manifest.CheckWebFile(hd.Name); err != nil {
			return nil, err
		}
		lower := strings.ToLower(hd.Name)
		if seen[lower] {
			return nil, fmt.Errorf("%s: duplicate entry (paths are compared case-insensitively)", hd.Name)
		}
		seen[lower] = true
		if len(seen) > lim.MaxFiles+1 {
			return nil, fmt.Errorf("more than %d files", lim.MaxFiles)
		}
		if hd.Size < 0 || hd.Size > lim.MaxFileSize {
			return nil, fmt.Errorf("%s: size %d exceeds the %d byte file limit", hd.Name, hd.Size, lim.MaxFileSize)
		}
		if total += hd.Size; total > lim.MaxTotalSize {
			return nil, fmt.Errorf("package expands beyond %d bytes", lim.MaxTotalSize)
		}
		b, err := io.ReadAll(io.LimitReader(tr, hd.Size+1))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", hd.Name, err)
		}
		// Ratio of everything expanded so far to the compressed bytes consumed so far (the byte reader is read one
		// byte at a time by the decompressor, so the position is exact). Checked after every entry, so one early huge
		// entry in a tiny archive is caught, not averaged away over the whole file.
		if consumed := int64(len(archive) - br.Len()); total > 256<<10 && total/max(consumed, 1) > lim.MaxRatio {
			return nil, fmt.Errorf("compression ratio over %d:1, refusing (possible zip bomb)", lim.MaxRatio)
		}
		if int64(len(b)) != hd.Size {
			return nil, fmt.Errorf("%s: truncated", hd.Name)
		}
		if hd.Name == HashesName {
			hashRaw = b
			continue
		}
		if strings.HasPrefix(hd.Name, ".nebulaext/") {
			return nil, fmt.Errorf("%s: the .nebulaext/ directory is reserved", hd.Name)
		}
		p.Files[hd.Name] = b
		p.Mode[hd.Name] = fs.FileMode(hd.Mode & 0o755)
	}
	// Drain the member (tar padding is fine, within reason), then insist nothing follows it.
	tail, err := io.ReadAll(io.LimitReader(gz, 1<<20))
	if err != nil || len(tail) >= 1<<20 || bytes.Count(tail, []byte{0}) != len(tail) {
		return nil, errors.New("data after the end of the tar stream")
	}
	if br.Len() != 0 {
		return nil, errors.New("data after the end of the gzip stream")
	}
	if hashRaw == nil {
		return nil, errors.New("missing " + HashesName)
	}
	dec := json.NewDecoder(bytes.NewReader(hashRaw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p.Hashes); err != nil || p.Hashes.Format != FormatV1 {
		return nil, errors.New("hash list is unreadable or has an unsupported format")
	}
	if len(p.Hashes.Files) != len(p.Files) {
		return nil, errors.New("hash list does not cover exactly the files in the package")
	}
	for n, b := range p.Files {
		want, ok := p.Hashes.Files[n]
		sum := sha256.Sum256(b)
		if !ok || want.Size != int64(len(b)) || !strings.EqualFold(want.SHA256, hex.EncodeToString(sum[:])) {
			return nil, fmt.Errorf("%s: content does not match the hash list", n)
		}
	}
	raw, ok := p.Files[manifest.FileName]
	if !ok {
		return nil, errors.New("missing " + manifest.FileName)
	}
	parseManifest := manifest.Parse
	if installed {
		parseManifest = manifest.ParseLenient
	}
	if p.Manifest, err = parseManifest(raw); err != nil {
		return nil, err
	}
	if w := p.Manifest.Web; w != nil {
		if _, ok := p.Files[path.Clean(w.Entry)]; !ok {
			return nil, fmt.Errorf("web entry %s is not in the package", w.Entry)
		}
	}
	sum := sha256.Sum256(archive)
	p.Digest = hex.EncodeToString(sum[:])
	return p, nil
}

// Extract writes the package files under dest (which must not exist yet). It re-checks every path and
// refuses to write through symlinks, so a hostile destination tree cannot redirect writes.
func (p *Package) Extract(dest string) error {
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("%s already exists", dest)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".extract-*")
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(tmp)
		}
	}()
	names := make([]string, 0, len(p.Files))
	for n := range p.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if err := ValidName(n, 1<<12); err != nil {
			return err
		}
		target := filepath.Join(tmp, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if p.Mode[n]&0o111 != 0 {
			mode = 0o755
		}
		f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return err
		}
		if _, err := f.Write(p.Files[n]); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	ok = true
	return nil
}

// SignedComment is the trusted comment a publisher must put in a package signature. Binding the id and version
// into the signed data stops a valid signature for one release being replayed on another (downgrade or swap).
func SignedComment(id, version string) string { return "nebula id=" + id + " version=" + version }

// VerifyDir checks that dir holds exactly the files of the package, byte for byte: no file missing, changed, added,
// replaced by a symlink or special file. The installer runs it before a stored version is loaded, so an extracted
// tree edited on disk after install is detected and restored from the package store.
func (p *Package) VerifyDir(dir string) error {
	seen := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		rel = filepath.ToSlash(rel)
		want, ok := p.Hashes.Files[rel]
		if !ok {
			return fmt.Errorf("%s: unexpected file", rel)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s: not a regular file", rel)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		if int64(len(b)) != want.Size || !strings.EqualFold(want.SHA256, hex.EncodeToString(sum[:])) {
			return fmt.Errorf("%s: content differs from the package", rel)
		}
		seen++
		return nil
	})
	if err != nil {
		return err
	}
	if seen != len(p.Hashes.Files) {
		return fmt.Errorf("%d files are missing from %s", len(p.Hashes.Files)-seen, dir)
	}
	return nil
}
