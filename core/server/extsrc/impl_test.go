package extsrc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/extsrc/conformance"
	"nebula.dev/nebula/core/server/extsrc/exttest"
	"nebula.dev/nebula/core/server/extsrc/s3fake"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/sign"
)

func testEnv() extsrc.Env {
	return extsrc.Env{HTTP: func() *http.Client { return http.DefaultClient }, Scope: extsrc.ScopePlatform}
}

func ring(pk sign.PublicKey) *sign.Keyring { return sign.NewKeyring(pk) }

func settings(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

// ---- stores ----

func TestLocalStoreConformance(t *testing.T) {
	conformance.RunStore(t, func(t *testing.T) conformance.StoreFixture {
		root := t.TempDir()
		st, err := extsrc.NewLocalStore(root)
		if err != nil {
			t.Fatal(err)
		}
		return conformance.StoreFixture{Store: st, Corrupt: func(t *testing.T, r extsrc.Ref) {
			p := filepath.Join(root, r.ID, r.Version+"-"+r.Digest+".nebulaext")
			b, _ := os.ReadFile(p)
			b[len(b)/2] ^= 0xff
			if err := os.WriteFile(p, b, 0o644); err != nil {
				t.Fatal(err)
			}
		}}
	})
}

func s3Settings(srv *s3fake.Server, prefix string) map[string]any {
	return map[string]any{"bucket": "nebula-ext", "prefix": prefix, "endpoint": srv.URL, "credentialsRef": "env:TEST_CREDS"}
}

func s3Env(srv *s3fake.Server) extsrc.Env {
	e := testEnv()
	e.Secret = func(_ context.Context, _ extsrc.Scope, ref string) (map[string]string, error) {
		return map[string]string{"accessKeyId": srv.Access, "secretAccessKey": srv.Secret}, nil
	}
	return e
}

func newFake() *s3fake.Server {
	s := s3fake.New()
	s.Access, s.Secret, s.PageSize = "AKIATESTKEY", "test-secret-value", 2 // small pages exercise continuation
	return s
}

func TestS3StoreConformance(t *testing.T) {
	srv := newFake()
	defer srv.Close()
	conformance.RunStore(t, func(t *testing.T) conformance.StoreFixture {
		st, err := extsrc.NewStore(s3Env(srv), "s3", settings(s3Settings(srv, "pkgs/")))
		if err != nil {
			t.Fatal(err)
		}
		return conformance.StoreFixture{Store: st, Corrupt: func(t *testing.T, r extsrc.Ref) {
			key := "pkgs/" + r.ID + "/" + r.Version + "-" + r.Digest + ".nebulaext"
			b, ok := srv.Object("nebula-ext", key)
			if !ok {
				t.Fatalf("object %s missing, have %v", key, srv.Keys("nebula-ext"))
			}
			b[len(b)/2] ^= 0xff
			srv.Seed("nebula-ext", key, b)
		}}
	})
}

func TestS3StoreWrongCredentialsAreRefused(t *testing.T) {
	srv := newFake()
	defer srv.Close()
	env := s3Env(srv)
	env.Secret = func(context.Context, extsrc.Scope, string) (map[string]string, error) {
		return map[string]string{"accessKeyId": srv.Access, "secretAccessKey": "wrong"}, nil
	}
	st, err := extsrc.NewStore(env, "s3", settings(s3Settings(srv, "")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Put(context.Background(), "acme.x", "1.0.0", exttest.Package(t, "acme.x", "1.0.0", nil), ""); err == nil {
		t.Fatal("a bad secret must not be able to write")
	}
	if len(srv.Keys("nebula-ext")) != 0 {
		t.Fatal("nothing may be stored")
	}
}

func TestStoreRegistryRejectsBadSettings(t *testing.T) {
	for name, s := range map[string]string{
		"unknown field":      `{"bucket":"nebula-ext","accessKey":"AKIA"}`,
		"bad bucket":         `{"bucket":"A_B"}`,
		"secret in settings": `{"bucket":"nebula-ext","secretAccessKey":"x"}`,
		"bad ref":            `{"bucket":"nebula-ext","credentialsRef":"plain-secret"}`,
	} {
		if _, err := extsrc.NewStore(testEnv(), "s3", json.RawMessage(s)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := extsrc.NewStore(testEnv(), "nope", nil); err == nil {
		t.Error("unknown type accepted")
	}
}

// ---- sources ----

func TestRegistryDirSourceConformance(t *testing.T) {
	conformance.RunSource(t, func(t *testing.T, seeds []conformance.Seed, pk sign.PublicKey) conformance.Fixture {
		dir := t.TempDir()
		pub := exttest.NewPublisher(t, exttest.DirPut(t, dir))
		for _, s := range seeds {
			pub.PublishSigned(s.ID, s.Version, s.Perms, s.Archive, s.Signature)
		}
		src, err := extsrc.NewSource(testEnv(), "registry", "reg", settings(map[string]any{"url": dir, "refreshSeconds": 0}))
		if err != nil {
			t.Fatal(err)
		}
		return conformance.Fixture{Source: src, Keys: ring(pk),
			Revoke: func(t *testing.T, id, v, why string) { pub.Revoke(id, v, why) },
			Tamper: func(t *testing.T, s conformance.Seed) {
				p := filepath.Join(dir, s.ID, s.Version, s.ID+"-"+s.Version+".nebulaext")
				b, _ := os.ReadFile(p)
				b[len(b)/3] ^= 0x55
				os.WriteFile(p, b, 0o644)
			}}
	})
}

func TestS3RegistrySourceConformance(t *testing.T) {
	srv := newFake()
	defer srv.Close()
	conformance.RunSource(t, func(t *testing.T, seeds []conformance.Seed, pk sign.PublicKey) conformance.Fixture {
		pub := exttest.NewPublisher(t, func(rel string, b []byte) { srv.Seed("nebula-ext", "registry/"+rel, b) })
		for _, s := range seeds {
			pub.PublishSigned(s.ID, s.Version, s.Perms, s.Archive, s.Signature)
		}
		st := s3Settings(srv, "registry/")
		st["refreshSeconds"] = 0
		st["allowUnsignedIndex"] = true // the conformance fixture serves an unsigned index
		src, err := extsrc.NewSource(s3Env(srv), "s3", "bucket", settings(st))
		if err != nil {
			t.Fatal(err)
		}
		return conformance.Fixture{Source: src, Keys: ring(pk),
			Revoke: func(t *testing.T, id, v, why string) { pub.Revoke(id, v, why) },
			Tamper: func(t *testing.T, s conformance.Seed) {
				key := "registry/" + s.ID + "/" + s.Version + "/" + s.ID + "-" + s.Version + ".nebulaext"
				b, _ := srv.Object("nebula-ext", key)
				b[len(b)/3] ^= 0x55
				srv.Seed("nebula-ext", key, b)
			}}
	})
}

func TestLocalDirSourceConformance(t *testing.T) {
	conformance.RunSource(t, func(t *testing.T, seeds []conformance.Seed, pk sign.PublicKey) conformance.Fixture {
		dir := t.TempDir()
		for _, s := range seeds {
			name := filepath.Join(dir, s.ID+"-"+s.Version+".nebulaext")
			os.WriteFile(name, s.Archive, 0o644)
			if s.Signature != "" {
				os.WriteFile(name+".minisig", []byte(s.Signature), 0o644)
			}
		}
		env := testEnv()
		env.AllowedDirs = []string{dir}
		src, err := extsrc.NewSource(env, "localdir", "dir", settings(map[string]any{"path": dir}))
		if err != nil {
			t.Fatal(err)
		}
		return conformance.Fixture{Source: src, Keys: ring(pk), Tamper: func(t *testing.T, s conformance.Seed) {
			// same size and mtime would hide a change from a cache keyed on them: change the bytes only
			name := filepath.Join(dir, s.ID+"-"+s.Version+".nebulaext")
			fi, _ := os.Stat(name)
			b, _ := os.ReadFile(name)
			b[len(b)/3] ^= 0x55
			os.WriteFile(name, b, 0o644)
			os.Chtimes(name, fi.ModTime(), fi.ModTime())
		}}
	})
}

func TestUploadSourceConformance(t *testing.T) {
	conformance.RunSource(t, func(t *testing.T, seeds []conformance.Seed, pk sign.PublicKey) conformance.Fixture {
		root := t.TempDir()
		st, _ := extsrc.NewLocalStore(root)
		src := extsrc.NewUploads("upload", st)
		for _, s := range seeds {
			if _, err := src.Put(context.Background(), s.Archive, s.Signature); err != nil {
				t.Fatal(err)
			}
		}
		return conformance.Fixture{Source: src, Keys: ring(pk), Tamper: func(t *testing.T, s conformance.Seed) {
			p := filepath.Join(root, s.ID, s.Version+"-"+extsrc.Digest(s.Archive)+".nebulaext")
			b, _ := os.ReadFile(p)
			b[len(b)/3] ^= 0x55
			os.WriteFile(p, b, 0o644)
		}}
	})
}

func TestBuiltinSource(t *testing.T) {
	parent := t.TempDir()
	if err := os.Rename(exttest.Dir(t, "acme.alpha", "1.0.0", []string{"kv"}), filepath.Join(parent, "alpha")); err != nil {
		t.Fatal(err)
	}
	cat, errs := manifest.Scan(parent)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	env := testEnv()
	env.Catalog = cat
	src, err := extsrc.NewSource(env, "builtin", "builtin", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ms, err := src.List(ctx, extsrc.Query{})
	if err != nil || len(ms) != 1 || ms[0].ID != "acme.alpha" || ms[0].Versions[0].Permissions[0] != "kv" {
		t.Fatalf("%v %+v", err, ms)
	}
	p, err := src.Fetch(ctx, "acme.alpha", "")
	if err != nil {
		t.Fatal(err)
	}
	pk, err := pkg.Read(p.Archive, pkg.Limits{})
	if err != nil || pk.Manifest.ID != "acme.alpha" {
		t.Fatalf("packed archive must be valid: %v", err)
	}
	if tr, err := src.Verify(ctx, p, nil); err != nil || tr.Level != extsrc.TrustBuiltin {
		t.Fatalf("%+v %v", tr, err)
	}
	if _, err := src.Fetch(ctx, "acme.alpha", "9.9.9"); err == nil {
		t.Fatal("unknown version")
	}
	// tenants cannot configure it
	tenantEnv := env
	tenantEnv.Scope = extsrc.ScopeTenant
	if _, err := extsrc.NewSource(tenantEnv, "builtin", "b2", nil); err == nil {
		t.Fatal("tenant scoped builtin source accepted")
	}
}
