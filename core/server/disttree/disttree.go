// Package disttree builds, verifies and installs the extension tree of a distribution (DIST-1, docs/RELEASING.md).
//
// A tree is the static registry layout of docs/EXTENSION-SOURCES.md section 3 plus the center additions of docs/EXTENSION-CENTER.md section 6:
//
//	index.json, index.json.minisig        signed index, one "center-approval" attestation per version
//	<id>/<version>/<id>-<version>.nebulaext (+ .minisig)
//	index.pub                             the public key that signed everything (pin this one)
//	hashes.json, SHA256SUMS               every other file, by sha256 (the tarball verifies without a server)
//
// One key signs the packages, the index and the attestations. The index says in `build.label` which kind of key it was: "release" for the
// project's release key, "ci-ephemeral" for a throwaway key made for one build. Nobody mistakes the second for a release: Verify reports it,
// RequireRelease refuses it and Install logs it.
package disttree

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

// The labels of Index.Build.Label.
const (
	LabelRelease   = "release"
	LabelEphemeral = "ci-ephemeral"
)

const (
	IndexName   = "index.json"
	KeyName     = "index.pub"
	HashesName  = "hashes.json"
	SumsName    = "SHA256SUMS"
	stateName   = ".nebula-tree.json"
	maxTreeFile = registry.MaxPackageSize
)

// BuildOptions describe one tree.
type BuildOptions struct {
	Out      string   // directory to write; must not exist or be empty
	Archives [][]byte // packed .nebulaext archives
	Key      sign.SecretKey
	Label    string // LabelRelease or LabelEphemeral
	Version  string // the distribution version (recorded in the index and in the approval id)
	Serial   int64  // > 0, increases with every build of the same line
	Now      time.Time
	Extra    map[string][]byte // extra files for the tree (a README), covered by hashes.json and SHA256SUMS
}

// Built is what Build wrote.
type Built struct {
	KeyID      string
	PublicKey  string
	Serial     int64
	Extensions []Item
}

// Item is one extension version of a tree.
type Item struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

// Build writes a signed tree. Everything is checked before the first byte is written.
func Build(o BuildOptions) (*Built, error) {
	if o.Label != LabelRelease && o.Label != LabelEphemeral {
		return nil, fmt.Errorf("label must be %q or %q", LabelRelease, LabelEphemeral)
	}
	if o.Serial <= 0 {
		return nil, errors.New("serial must be positive")
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if ents, err := os.ReadDir(o.Out); err == nil && len(ents) > 0 {
		return nil, fmt.Errorf("%s is not empty", o.Out)
	}
	type entry struct {
		p   *pkg.Package
		raw []byte
	}
	var all []entry
	seen := map[string]bool{}
	for _, raw := range o.Archives {
		p, err := pkg.Read(raw, pkg.Limits{})
		if err != nil {
			return nil, fmt.Errorf("package: %w", err)
		}
		k := p.Manifest.ID + "@" + p.Manifest.Version
		if seen[k] {
			return nil, fmt.Errorf("%s is given twice", k)
		}
		seen[k] = true
		all = append(all, entry{p, raw})
	}
	if len(all) == 0 {
		return nil, errors.New("no packages")
	}
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i].p.Manifest, all[j].p.Manifest
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return registry.CompareVersions(a.Version, b.Version) < 0
	})
	files := map[string][]byte{}
	idx := registry.Index{Schema: 1, Serial: o.Serial, GeneratedAt: o.Now.UTC().Format(time.RFC3339),
		Build: &registry.BuildInfo{Label: o.Label, Version: o.Version, KeyID: o.Key.ID.String()}}
	var items []Item
	byID := map[string]*registry.Extension{}
	for _, e := range all {
		m := e.p.Manifest
		rel := fmt.Sprintf("%s/%s/%s-%s%s", m.ID, m.Version, m.ID, m.Version, pkg.Ext)
		files[rel] = e.raw
		files[rel+".minisig"] = []byte(o.Key.Sign(e.raw, pkg.SignedComment(m.ID, m.Version)).String())
		x := byID[m.ID]
		if x == nil {
			idx.Extensions = append(idx.Extensions, registry.Extension{ID: m.ID, Name: m.Name, Description: m.Description, Publisher: m.Publisher,
				Categories: m.Categories, Keywords: m.Keywords})
			x = &idx.Extensions[len(idx.Extensions)-1]
			byID[m.ID] = x
		}
		// a later version describes the extension: the entry carries the newest name and description
		x.Name, x.Description = m.Name, m.Description
		approval := "release-" + o.Version
		att := registry.Attestation{Type: registry.AttestationType, KeyID: o.Key.ID.String(), Approval: approval,
			Sig: o.Key.Sign(registry.AttestationMessage(m.ID, m.Version, e.p.Digest, approval), registry.AttestationComment).String()}
		perms := m.Permissions
		if perms == nil {
			perms = []string{}
		}
		x.Versions = append(x.Versions, registry.Version{Version: m.Version, Permissions: perms, SHA256: e.p.Digest, Size: int64(len(e.raw)),
			PublishedAt: o.Now.UTC().Format(time.RFC3339), Attestations: []registry.Attestation{att}})
		items = append(items, Item{ID: m.ID, Version: m.Version, SHA256: e.p.Digest, Size: int64(len(e.raw))})
	}
	ib, err := json.MarshalIndent(idx, "", " ")
	if err != nil {
		return nil, err
	}
	ib = append(ib, '\n')
	files[IndexName] = ib
	files[IndexName+".minisig"] = []byte(o.Key.Sign(ib, fmt.Sprintf("nebula-center-index serial=%d", o.Serial)).String())
	files[KeyName] = []byte(o.Key.Public().File())
	for n, b := range o.Extra {
		if _, dup := files[n]; dup || pkg.ValidName(n, 240) != nil {
			return nil, fmt.Errorf("extra file %q is not allowed", n)
		}
		files[n] = b
	}
	hs := pkg.Hashes{Format: pkg.FormatV1, Files: map[string]pkg.FileHash{}}
	for n, b := range files {
		sum := sha256.Sum256(b)
		hs.Files[n] = pkg.FileHash{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b))}
	}
	hb, _ := json.MarshalIndent(hs, "", " ")
	files[HashesName] = append(hb, '\n')
	files[SumsName] = sums(files)
	if err := os.MkdirAll(o.Out, 0o755); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		dst := filepath.Join(o.Out, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(dst, files[n], 0o644); err != nil {
			return nil, err
		}
	}
	return &Built{KeyID: o.Key.ID.String(), PublicKey: o.Key.Public().File(), Serial: o.Serial, Extensions: items}, nil
}

// sums is the sha256sum(1) listing of files (every file but SHA256SUMS itself).
func sums(files map[string][]byte) []byte {
	names := make([]string, 0, len(files))
	for n := range files {
		if n != SumsName {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var b bytes.Buffer
	for _, n := range names {
		sum := sha256.Sum256(files[n])
		fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(sum[:]), n)
	}
	return b.Bytes()
}

// FSFetcher reads a registry from a file system (a directory, or a tree embedded in the binary).
type FSFetcher struct{ FS fs.FS }

// Fetch implements registry.Fetcher.
func (f FSFetcher) Fetch(_ context.Context, rel string, limit int64, _ string) ([]byte, string, bool, error) {
	if !fs.ValidPath(rel) {
		return nil, "", false, fmt.Errorf("bad path %q", rel)
	}
	fh, err := f.FS.Open(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", false, fmt.Errorf("%w: %s", registry.ErrNotFound, rel)
		}
		return nil, "", false, err
	}
	defer fh.Close()
	b, err := io.ReadAll(io.LimitReader(fh, limit+1))
	if err != nil {
		return nil, "", false, err
	}
	if int64(len(b)) > limit {
		return nil, "", false, fmt.Errorf("%s is larger than %d bytes", rel, limit)
	}
	return b, "", false, nil
}

// VerifyOptions say what a tree must satisfy.
type VerifyOptions struct {
	Keys           *sign.Keyring  // the keys the caller pinned (index.pub of the tree is NOT used unless the caller passes it)
	State          registry.State // replay protection; nil: none beyond this call
	RequireRelease bool           // refuse a tree whose key is not labelled release
	Files          bool           // also check hashes.json and SHA256SUMS against every file of the tree (the pack tarball)
}

// Verified is one package that passed every check; Package keeps the read archive.
type Verified struct {
	Item
	Package *pkg.Package
}

// Report is the result of a successful Verify.
type Report struct {
	Serial   int64
	Digest   string // sha256 of index.json
	Label    string
	KeyID    string
	Version  string
	Verified []Verified
}

// Verify checks a whole tree as a client would, and more: the index signature against the pinned keys, the serial against State, every
// listed version (size, sha256, package signature bound to id and version, attestation, package structure, manifest equals the index entry),
// and with Files the hashes and sums of every file. A package that is in the tree but not in the index is not looked at: the index decides.
func Verify(ctx context.Context, fsys fs.FS, o VerifyOptions) (*Report, error) {
	if o.Keys == nil || o.Keys.Len() == 0 {
		return nil, errors.New("no key to verify against")
	}
	c := registry.NewFetched("tree", FSFetcher{FS: fsys}, registry.Options{IndexKeys: o.Keys, State: o.State})
	idx, err := c.Index(ctx)
	if err != nil {
		return nil, err
	}
	rep := &Report{Serial: idx.Serial}
	if raw, err := fs.ReadFile(fsys, IndexName); err == nil {
		sum := sha256.Sum256(raw)
		rep.Digest = hex.EncodeToString(sum[:])
	}
	if idx.Build == nil {
		return nil, errors.New("the index does not say how it was built (no build label)")
	}
	rep.Label, rep.KeyID, rep.Version = idx.Build.Label, idx.Build.KeyID, idx.Build.Version
	if idx.Build.Label != LabelRelease && idx.Build.Label != LabelEphemeral {
		return nil, fmt.Errorf("unknown build label %q", idx.Build.Label)
	}
	if o.RequireRelease && idx.Build.Label != LabelRelease {
		return nil, fmt.Errorf("the tree is signed with a %s key, not a release key", idx.Build.Label)
	}
	if len(idx.Extensions) == 0 {
		return nil, errors.New("the index lists no extension")
	}
	for _, e := range idx.Extensions {
		for _, v := range e.Versions {
			d, err := c.Fetch(ctx, e.ID, v.Version)
			if err != nil {
				return nil, err
			}
			if d.Signature == "" {
				return nil, fmt.Errorf("%s@%s has no signature", e.ID, v.Version)
			}
			sg, _, err := o.Keys.Verify(d.Archive, d.Signature)
			if err != nil {
				return nil, fmt.Errorf("%s@%s: signature: %w", e.ID, v.Version, err)
			}
			if want := pkg.SignedComment(e.ID, v.Version); sg.TrustedComment != want {
				return nil, fmt.Errorf("%s@%s: the signature is bound to %q", e.ID, v.Version, strings.TrimSpace(sg.TrustedComment))
			}
			if len(v.Attestations) == 0 {
				return nil, fmt.Errorf("%s@%s has no attestation", e.ID, v.Version)
			}
			okAtt := false
			var lastErr error
			for _, a := range v.Attestations {
				if lastErr = registry.VerifyAttestation(o.Keys, e.ID, v, a); lastErr == nil {
					okAtt = true
					break
				}
			}
			if !okAtt {
				return nil, lastErr
			}
			p, err := pkg.Read(d.Archive, pkg.Limits{})
			if err != nil {
				return nil, fmt.Errorf("%s@%s: %w", e.ID, v.Version, err)
			}
			if p.Manifest.ID != e.ID || p.Manifest.Version != v.Version {
				return nil, fmt.Errorf("%s@%s: the package holds %s@%s", e.ID, v.Version, p.Manifest.ID, p.Manifest.Version)
			}
			rep.Verified = append(rep.Verified, Verified{Item: Item{ID: e.ID, Version: v.Version, SHA256: v.SHA256, Size: v.Size}, Package: p})
		}
	}
	if o.Files {
		if err := verifyFiles(fsys); err != nil {
			return nil, err
		}
	}
	return rep, nil
}

// verifyFiles checks hashes.json and SHA256SUMS against the files of the tree, in both directions.
func verifyFiles(fsys fs.FS) error {
	hb, err := fs.ReadFile(fsys, HashesName)
	if err != nil {
		return fmt.Errorf("%s: %w", HashesName, err)
	}
	var hs pkg.Hashes
	if err := json.Unmarshal(hb, &hs); err != nil || hs.Format != pkg.FormatV1 {
		return fmt.Errorf("%s is not a hash list", HashesName)
	}
	sb, err := fs.ReadFile(fsys, SumsName)
	if err != nil {
		return fmt.Errorf("%s: %w", SumsName, err)
	}
	sumOf := map[string]string{}
	for _, ln := range strings.Split(strings.TrimSpace(string(sb)), "\n") {
		h, n, ok := strings.Cut(ln, "  ")
		if !ok || len(h) != 64 {
			return fmt.Errorf("%s: bad line %q", SumsName, ln)
		}
		sumOf[n] = h
	}
	seen := 0
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s: not a regular file", p)
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		got := hex.EncodeToString(sum[:])
		if p != SumsName {
			if want, ok := sumOf[p]; !ok || want != got {
				return fmt.Errorf("%s: does not match %s", p, SumsName)
			}
			seen++
		}
		if p != HashesName && p != SumsName {
			if h, ok := hs.Files[p]; !ok || h.SHA256 != got || h.Size != int64(len(b)) {
				return fmt.Errorf("%s: does not match %s", p, HashesName)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if seen != len(sumOf) {
		return fmt.Errorf("%s lists a file that is not in the tree", SumsName)
	}
	for n := range hs.Files {
		if _, err := fs.Stat(fsys, n); err != nil {
			return fmt.Errorf("%s lists %s which is not in the tree", HashesName, n)
		}
	}
	return nil
}

// ---- install into the extension directory (the offline bootstrap of the all-in-one distribution) ----

type stateFile struct {
	Serial int64                `json:"serial"`
	Digest string               `json:"digest"`
	Label  string               `json:"label"`
	KeyID  string               `json:"keyId"`
	Items  map[string]stateItem `json:"items"`
}
type stateItem struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

type fileState struct{ s *stateFile }

func (f fileState) Seen(_ context.Context, _ string) (int64, string, bool, error) {
	if f.s == nil || f.s.Serial == 0 {
		return 0, "", false, nil
	}
	return f.s.Serial, f.s.Digest, true, nil
}
func (fileState) Record(context.Context, string, int64, string) error { return nil } // written once everything is in place

// InstallOptions say where a verified tree goes.
type InstallOptions struct {
	Keys   *sign.Keyring
	ExtDir string // the server's extension directory (server.extensions_dir)
	// FloorFile, when set, is a second small file (serial and digest of the newest tree installed) kept outside the extension
	// directory, in the data directory. Deleting ExtDir/.nebula-tree.json then does not reset replay protection (R161-02).
	FloorFile string
	Log       *slog.Logger
}

// InstallResult lists what happened to each extension.
type InstallResult struct {
	Label     string
	KeyID     string
	Serial    int64
	Installed []string // id@version written
	Kept      []string // id@version already in place
	Skipped   []string // id: reason
}

// Install verifies the tree against the pinned keys and puts the newest version of every extension into ExtDir/<id>. Rules:
//   - an index older than the one this directory has seen (a downgrade or replay), or the same serial with other bytes, is refused and nothing is touched;
//   - a directory the tree did not put there (the operator's own) is never touched;
//   - a version older than the one in place is not installed (downgrade refused); the same version is checked byte for byte and restored when edited;
//   - one failing extension does not stop the others, but the state is written only when every step worked.
func Install(ctx context.Context, fsys fs.FS, o InstallOptions) (*InstallResult, error) {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if err := os.MkdirAll(o.ExtDir, 0o755); err != nil {
		return nil, err
	}
	st := loadState(filepath.Join(o.ExtDir, stateName))
	seen := &stateFile{Serial: st.Serial, Digest: st.Digest}
	if fl := loadFloor(o.FloorFile); fl.Serial > seen.Serial {
		seen = fl
	}
	rep, err := Verify(ctx, fsys, VerifyOptions{Keys: o.Keys, State: fileState{seen}})
	if err != nil {
		return nil, err
	}
	res := &InstallResult{Label: rep.Label, KeyID: rep.KeyID, Serial: rep.Serial}
	if rep.Label != LabelRelease {
		o.Log.Warn("the extension tree is signed with a throwaway key (ci-ephemeral), not the release key: this is a build for tests, not a release", "keyId", rep.KeyID)
	}
	newest := map[string]Verified{}
	for _, v := range rep.Verified {
		if cur, ok := newest[v.ID]; !ok || registry.CompareVersions(v.Version, cur.Version) > 0 {
			newest[v.ID] = v
		}
	}
	ids := make([]string, 0, len(newest))
	for id := range newest {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	next := &stateFile{Serial: rep.Serial, Digest: rep.Digest, Label: rep.Label, KeyID: rep.KeyID, Items: map[string]stateItem{}}
	for id, it := range st.Items {
		next.Items[id] = it
	}
	var firstErr error
	for _, id := range ids {
		v := newest[id]
		if pkg.ValidName(id, 200) != nil || strings.Contains(id, "/") {
			return nil, fmt.Errorf("extension id %q cannot be a directory name", id)
		}
		dest := filepath.Join(o.ExtDir, id)
		label := id + "@" + v.Version
		prev, managed := st.Items[id]
		_, statErr := os.Lstat(dest)
		exists := statErr == nil
		switch {
		case exists && !managed:
			res.Skipped = append(res.Skipped, id+": a directory of the operator is already there, left alone")
			o.Log.Warn("extension directory exists and was not installed from a tree, left alone", "id", id)
			continue
		case exists && registry.CompareVersions(prev.Version, v.Version) > 0:
			res.Skipped = append(res.Skipped, id+": version "+prev.Version+" is in place, the older "+v.Version+" is a downgrade and was refused")
			o.Log.Warn("a tree offers an older version than the one in place; downgrade refused", "id", id, "inPlace", prev.Version, "offered", v.Version)
			continue
		case exists && prev.Version == v.Version && prev.SHA256 == v.SHA256 && v.Package.VerifyDir(dest) == nil:
			res.Kept = append(res.Kept, label)
			continue
		}
		if err := replaceDir(v.Package, dest); err != nil {
			o.Log.Error("extension could not be installed from the tree", "id", id, "err", err.Error())
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", label, err)
			}
			continue
		}
		next.Items[id] = stateItem{Version: v.Version, SHA256: v.SHA256}
		res.Installed = append(res.Installed, label)
	}
	if firstErr != nil {
		return res, firstErr
	}
	if o.FloorFile != "" {
		if err := saveFloor(o.FloorFile, rep.Serial, rep.Digest); err != nil {
			return res, fmt.Errorf("the replay floor was not written: %w", err)
		}
	}
	if err := saveState(filepath.Join(o.ExtDir, stateName), next); err != nil {
		return res, err
	}
	return res, nil
}

// replaceDir puts the package at dest: extract next to it, swap, remove the old directory.
func replaceDir(p *pkg.Package, dest string) error {
	parent := filepath.Dir(dest)
	tmp, err := os.MkdirTemp(parent, ".incoming-")
	if err != nil {
		return err
	}
	staged := filepath.Join(tmp, "x")
	defer os.RemoveAll(tmp)
	if err := p.Extract(staged); err != nil {
		return err
	}
	if _, err := os.Lstat(dest); err == nil {
		if err := os.Rename(dest, filepath.Join(tmp, "old")); err != nil {
			return err
		}
	}
	if err := os.Rename(staged, dest); err != nil {
		_ = os.Rename(filepath.Join(tmp, "old"), dest)
		return err
	}
	return nil
}

func loadState(p string) *stateFile {
	s := &stateFile{}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, s)
	}
	if s.Items == nil {
		s.Items = map[string]stateItem{}
	}
	return s
}

func loadFloor(p string) *stateFile {
	s := &stateFile{}
	if p == "" {
		return s
	}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, s)
	}
	return s
}

func saveFloor(p string, serial int64, digest string) error {
	if cur := loadFloor(p); cur.Serial > serial {
		return nil // never lowers
	}
	b, _ := json.Marshal(&stateFile{Serial: serial, Digest: digest})
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func saveState(p string, s *stateFile) error {
	b, _ := json.MarshalIndent(s, "", " ")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// KeyringFromPublicFile parses the text of an index.pub.
func KeyringFromPublicFile(text []byte) (*sign.Keyring, error) {
	pk, err := sign.ParsePublicKey(string(text))
	if err != nil {
		return nil, err
	}
	return sign.NewKeyring(pk), nil
}

// Dir opens a tree directory as a file system. Callers verify content, not layout.
func Dir(dir string) fs.FS { return os.DirFS(dir) }
