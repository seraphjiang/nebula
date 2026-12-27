// Package exttest builds packages, signing keys and registry layouts for tests of the extension sources and stores.
package exttest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

func Manifest(id, version string, perms []string) string {
	if perms == nil {
		perms = []string{}
	}
	p, _ := json.Marshal(perms)
	return fmt.Sprintf(`{"id":%q,"name":"Test %s","version":%q,"publisher":"acme","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"permissions":%s,"web":{"entry":"web/index.js"}}`, id, id, version, p)
}

// Dir writes an extension source tree.
func Dir(t testing.TB, id, version string, perms []string) string {
	t.Helper()
	d := t.TempDir()
	if err := os.MkdirAll(filepath.Join(d, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	must(t, os.WriteFile(filepath.Join(d, "nebula.json"), []byte(Manifest(id, version, perms)), 0o644))
	must(t, os.WriteFile(filepath.Join(d, "web", "index.js"), []byte("export default {v:'"+version+"'}"), 0o644))
	return d
}

// Package builds a deterministic archive.
func Package(t testing.TB, id, version string, perms []string) []byte {
	t.Helper()
	b, err := pkg.Pack(Dir(t, id, version, perms), pkg.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Key makes a publisher key pair.
func Key(t testing.TB) (sign.SecretKey, sign.PublicKey) {
	t.Helper()
	sk, pk, err := sign.GenerateKey()
	must(t, err)
	return sk, pk
}

// Sign signs an archive for id@version the way `nebula ext pack --key` does.
func Sign(sk sign.SecretKey, archive []byte, id, version string) string {
	return sk.Sign(archive, pkg.SignedComment(id, version)).String()
}

// Publisher lays out a static registry through a put function (a directory writer or an S3 PUT).
type Publisher struct {
	t        testing.TB
	Put      func(rel string, b []byte)
	serial   int64
	exts     map[string]*registry.Extension
	order    []string
	revoked  []registry.Revocation
	IndexKey *sign.SecretKey
}

func NewPublisher(t testing.TB, put func(rel string, b []byte)) *Publisher {
	return &Publisher{t: t, Put: put, exts: map[string]*registry.Extension{}}
}

// DirPut writes registry files below dir.
func DirPut(t testing.TB, dir string) func(string, []byte) {
	return func(rel string, b []byte) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		must(t, os.MkdirAll(filepath.Dir(p), 0o755))
		must(t, os.WriteFile(p, b, 0o644))
	}
}

// Release publishes id@version. sk nil leaves it unsigned. It returns the archive and its signature.
func (p *Publisher) Release(id, version string, perms []string, sk *sign.SecretKey) ([]byte, string) {
	p.t.Helper()
	archive := Package(p.t, id, version, perms)
	return archive, p.Publish(id, version, perms, archive, sk)
}

// Publish publishes given bytes (a test may publish something that does not match its manifest).
func (p *Publisher) Publish(id, version string, perms []string, archive []byte, sk *sign.SecretKey) string {
	p.t.Helper()
	sig := ""
	if sk != nil {
		sig = Sign(*sk, archive, id, version)
	}
	p.PublishSigned(id, version, perms, archive, sig)
	return sig
}

// PublishSigned publishes with a ready made signature text ("" for none).
func (p *Publisher) PublishSigned(id, version string, perms []string, archive []byte, sig string) {
	p.t.Helper()
	rel := fmt.Sprintf("%s/%s/%s-%s.nebulaext", id, version, id, version)
	p.Put(rel, archive)
	if sig != "" {
		p.Put(rel+".minisig", []byte(sig))
	}
	e := p.exts[id]
	if e == nil {
		e = &registry.Extension{ID: id, Name: "Test " + id, Publisher: "acme"}
		p.exts[id] = e
		p.order = append(p.order, id)
	}
	e.Versions = append(e.Versions, registry.Version{Version: version, Permissions: perms, SHA256: sum(archive), Size: int64(len(archive))})
	p.WriteIndex()
}

func (p *Publisher) Revoke(id, version, reason string) {
	p.revoked = append(p.revoked, registry.Revocation{ID: id, Version: version, Reason: reason})
	p.WriteIndex()
}

// RevokeEntry publishes a revocation exactly as given (signature, withdrawn flag).
func (p *Publisher) RevokeEntry(r registry.Revocation) {
	p.revoked = append(p.revoked, r)
	p.WriteIndex()
}

// DropRevocations removes every revocation from the next index (a registry that stops listing them).
func (p *Publisher) DropRevocations() {
	p.revoked = nil
	p.WriteIndex()
}

// WriteIndex bumps the serial and writes index.json (and its signature when IndexKey is set).
func (p *Publisher) WriteIndex() []byte {
	p.serial++
	idx := registry.Index{Schema: 1, Serial: p.serial, Revoked: p.revoked}
	for _, id := range p.order {
		idx.Extensions = append(idx.Extensions, *p.exts[id])
	}
	b, err := json.Marshal(idx)
	must(p.t, err)
	p.Put("index.json", b)
	if p.IndexKey != nil {
		p.Put("index.json.minisig", []byte(p.IndexKey.Sign(b, "index").String()))
	}
	return b
}

func sum(b []byte) string {
	return pkgDigest(b)
}

func pkgDigest(b []byte) string {
	p, err := pkg.Read(b, pkg.Limits{})
	if err != nil {
		// a hostile archive: hash the bytes anyway, as a registry would
		return hashBytes(b)
	}
	return p.Digest
}

func hashBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
