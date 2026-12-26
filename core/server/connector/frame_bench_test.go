package connector

import (
	"encoding/json"
	"testing"
	"time"
)

func benchFrame(rows int) Frame {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ts, vs := make([]any, rows), make([]any, rows)
	for i := range ts {
		ts[i] = base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		vs[i] = float64((i*7)%50) + 10
	}
	return Frame{Name: "series", Fields: []Field{{Name: "time", Type: TypeTime}, {Name: "value", Type: TypeNumber}}, Values: [][]any{ts, vs}}
}

// BenchmarkFrameEncode is the JSON encoding of a 1000-row, two-column time series frame.
func BenchmarkFrameEncode1000Rows(b *testing.B) {
	f := benchFrame(1000)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := json.Marshal(f); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFrameEncode10Rows(b *testing.B) {
	f := benchFrame(10)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := json.Marshal(f); err != nil {
			b.Fatal(err)
		}
	}
}
