package sampledata

import (
	"bytes"
	"encoding/binary"
	"reflect"
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 2, 12, 0, 7, 0, time.UTC)

func TestGenerateIsDeterministicAndLinked(t *testing.T) {
	a := Generate(t0, 6*time.Hour, 300, 42)
	b := Generate(t0, 6*time.Hour, 300, 42)
	if !reflect.DeepEqual(a.Spans, b.Spans) || !reflect.DeepEqual(a.Logs, b.Logs) {
		t.Fatal("same seed and time must give the same data")
	}
	spans := map[string]Span{}
	for _, s := range a.Spans {
		spans[s.SpanID] = s
		if s.Start.Before(a.From) || s.Start.After(a.To) {
			t.Fatalf("span outside window: %v", s.Start)
		}
	}
	roots := 0
	for _, s := range a.Spans {
		if s.ParentID == "" {
			roots++
			continue
		}
		p, ok := spans[s.ParentID]
		if !ok || p.TraceID != s.TraceID {
			t.Fatalf("span %s has a missing or foreign parent", s.SpanID)
		}
		if s.Start.Before(p.Start) || s.Start.Add(s.Dur).After(p.Start.Add(p.Dur+time.Millisecond)) {
			t.Fatalf("child %s is not inside parent %s", s.Name, p.Name)
		}
	}
	if roots != 300 {
		t.Fatalf("roots = %d, want one per trace", roots)
	}
	linked, errs := 0, 0
	for _, l := range a.Logs {
		if l.TraceID == "" {
			continue
		}
		linked++
		s, ok := spans[l.SpanID]
		if !ok || s.TraceID != l.TraceID || s.Service != l.Service {
			t.Fatalf("log points at a span that does not match: %+v", l)
		}
		if l.Level == "ERROR" {
			errs++
		}
	}
	if linked == 0 || errs == 0 {
		t.Fatalf("expected linked logs and some errors, got %d and %d", linked, errs)
	}
}

func TestCountersAreMonotonicAndHistogramsConsistent(t *testing.T) {
	d := Generate(t0, 3*time.Hour, 200, 7)
	for _, m := range d.Metrics {
		switch m.Kind {
		case "counter":
			for i := 1; i < len(m.Vals); i++ {
				if m.Vals[i] < m.Vals[i-1] {
					t.Fatalf("%s decreases", m.Name)
				}
			}
		case "histogram":
			last := len(m.TS) - 1
			if m.Buckets[last][len(m.Bounds)] != m.Count[last] {
				t.Fatalf("+Inf bucket %v != count %v", m.Buckets[last][len(m.Bounds)], m.Count[last])
			}
		}
	}
	var total float64
	for _, m := range d.Metrics {
		if m.Name == "http_server_requests_total" {
			total += m.Vals[len(m.Vals)-1]
		}
	}
	server := 0
	for _, s := range d.Spans {
		if s.Kind == "SERVER" {
			server++
		}
	}
	if int(total) != server {
		t.Fatalf("counters sum to %v but there are %d server spans", total, server)
	}
}

func TestRemoteWriteEncoding(t *testing.T) {
	raw := EncodeWriteRequest([]PromSeries{{Labels: [][2]string{{"__name__", "m"}}, TS: []int64{1000}, Samples: []float64{2}}})
	// field 1 (timeseries), length-delimited, then a label (field 1) and a sample (field 2)
	if raw[0] != 0x0a || !bytes.Contains(raw, []byte("__name__")) || !bytes.HasSuffix(raw, []byte{0x09, 0, 0, 0, 0, 0, 0, 0x00, 0x40, 0x10, 0xe8, 0x07}) {
		t.Fatalf("unexpected protobuf: %x", raw)
	}
	big := bytes.Repeat([]byte("x"), 70000)
	sn := SnappyLiteral(big)
	n, k := binary.Uvarint(sn)
	if int(n) != len(big) || sn[k] != 61<<2 {
		t.Fatalf("bad snappy header: len %d, tag %x", n, sn[k])
	}
	// two literal chunks: 65536 + 4464
	if len(sn) != k+3+65536+3+4464 {
		t.Fatalf("snappy size %d", len(sn))
	}
}
