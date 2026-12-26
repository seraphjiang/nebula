package vault

import (
	"bytes"
	"context"
	"nebula.dev/nebula/core/server/tenant"
	"path/filepath"
	"testing"
	"time"
)

// BenchmarkSealOpen is one AES-256-GCM seal plus open of a typical small secret document.
func BenchmarkSealOpen(b *testing.B) {
	key := bytes.Repeat([]byte{7}, 32)
	plain := []byte(`{"token":"synthetic-secret-value-0123456789"}`)
	aad := secretAAD("tenant", "name", 1)
	b.ReportAllocs()
	b.SetBytes(int64(len(plain)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s, err := seal(key, plain, aad)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := open(key, s, aad); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkGetCached and BenchmarkGetUncached show what the data key cache saves per credential read. The
// provider is a local key (microseconds); with a KMS each uncached Get adds a network round trip on top.
func benchGet(b *testing.B, ttl time.Duration) {
	p, err := OpenLocalProvider(filepath.Join(b.TempDir(), "k"))
	if err != nil {
		b.Fatal(err)
	}
	v, err := Open(b.TempDir(), p)
	if err != nil {
		b.Fatal(err)
	}
	defer v.Close()
	v.SetDEKCache(ttl, 0)
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "t", UserID: "u"})
	if err := v.Put(ctx, "ds/1", map[string]string{"token": "synthetic-secret-value-0123456789"}); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := v.Get(ctx, "ds/1"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkGetCached(b *testing.B)   { benchGet(b, time.Minute) }
func BenchmarkGetUncached(b *testing.B) { benchGet(b, 0) }

// BenchmarkPut is one credential write: a fresh data key wrapped by the provider, the document sealed and stored.
func BenchmarkPut(b *testing.B) {
	p, err := OpenLocalProvider(filepath.Join(b.TempDir(), "k"))
	if err != nil {
		b.Fatal(err)
	}
	v, err := Open(b.TempDir(), p)
	if err != nil {
		b.Fatal(err)
	}
	defer v.Close()
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "t", UserID: "u"})
	doc := map[string]string{"token": "synthetic-secret-value-0123456789"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := v.Put(ctx, "ds/1", doc); err != nil {
			b.Fatal(err)
		}
	}
}
