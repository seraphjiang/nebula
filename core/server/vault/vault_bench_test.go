package vault

import (
	"bytes"
	"testing"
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
