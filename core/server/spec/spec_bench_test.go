package spec

import (
	"testing"

	"nebula.dev/nebula/api"
)

// BenchmarkParse is the cost of parsing and validating the embedded OpenAPI document at startup.
func BenchmarkParse(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := Parse(api.Spec); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkInputSchema derives the MCP input schema of every operation (what tools/list does at startup).
func BenchmarkInputSchema(b *testing.B) {
	s, err := Parse(api.Spec)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, op := range s.Ops {
			if _, err := op.InputSchema(); err != nil {
				b.Fatal(err)
			}
		}
	}
}
