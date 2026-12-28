package sampledata

import (
	"encoding/binary"
	"math"
	"sort"
	"strconv"
)

// Minimal Prometheus remote-write (v1) encoder: protobuf by hand plus an uncompressed snappy block, so the
// tool needs no dependencies. Prometheus accepts literal-only snappy blocks.

// PromSeries is one Prometheus series with its samples.
type PromSeries struct {
	Labels  [][2]string // sorted by name
	TS      []int64
	Samples []float64
}

func pbVarint(b []byte, v uint64) []byte { return binary.AppendUvarint(b, v) }

func pbBytes(b []byte, field int, data []byte) []byte {
	b = pbVarint(b, uint64(field<<3|2))
	b = pbVarint(b, uint64(len(data)))
	return append(b, data...)
}

// EncodeWriteRequest encodes series as a Prometheus remote-write v1 WriteRequest (protobuf).
func EncodeWriteRequest(series []PromSeries) []byte {
	var req []byte
	for _, s := range series {
		var ts []byte
		for _, l := range s.Labels {
			var lb []byte
			lb = pbBytes(lb, 1, []byte(l[0]))
			lb = pbBytes(lb, 2, []byte(l[1]))
			ts = pbBytes(ts, 1, lb)
		}
		for i, v := range s.Samples {
			var sb []byte
			sb = append(sb, 1<<3|1) // field 1, fixed64
			sb = binary.LittleEndian.AppendUint64(sb, math.Float64bits(v))
			sb = pbVarint(sb, 2<<3|0)
			sb = pbVarint(sb, uint64(s.TS[i]))
			ts = pbBytes(ts, 2, sb)
		}
		req = pbBytes(req, 1, ts)
	}
	return req
}

// SnappyLiteral wraps data in a valid snappy block that only contains literals.
func SnappyLiteral(data []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(len(data)))
	for len(data) > 0 {
		n := len(data)
		if n > 65536 {
			n = 65536
		}
		out = append(out, 61<<2, byte((n-1)&0xff), byte((n-1)>>8))
		out = append(out, data[:n]...)
		data = data[n:]
	}
	return out
}

func sortedPromLabels(name string, labels map[string]string, extra ...[2]string) [][2]string {
	ls := [][2]string{{"__name__", name}}
	for k, v := range labels {
		ls = append(ls, [2]string{k, v})
	}
	ls = append(ls, extra...)
	sort.Slice(ls, func(i, j int) bool { return ls[i][0] < ls[j][0] })
	return ls
}

// PromSeriesOf flattens metrics into Prometheus series (histograms become _bucket/_sum/_count). Every series gets
// job=<job>, an instance label, the extra labels, and the name prefix.
func PromSeriesOf(ms []Metric, job, prefix string, extra ...[2]string) []PromSeries {
	var out []PromSeries
	for _, m := range ms {
		name := prefix + m.Name
		inst := m.Labels["service"] + "-1"
		labels := m.Labels
		if v, ok := m.Labels["instance"]; ok { // infrastructure series name the node or pod that exposed them
			inst = v
			labels = make(map[string]string, len(m.Labels))
			for k, lv := range m.Labels {
				if k != "instance" {
					labels[k] = lv
				}
			}
		}
		ex := append([][2]string{{"instance", inst}, {"job", job}}, extra...)
		switch m.Kind {
		case "gauge", "counter":
			out = append(out, PromSeries{Labels: sortedPromLabels(name, labels, ex...), TS: m.TS, Samples: m.Vals})
		case "histogram":
			for j := 0; j <= len(m.Bounds); j++ {
				le := "+Inf"
				if j < len(m.Bounds) {
					le = strconv.FormatFloat(m.Bounds[j], 'g', -1, 64)
				}
				v := make([]float64, len(m.TS))
				for i := range v {
					v[i] = m.Buckets[i][j]
				}
				out = append(out, PromSeries{Labels: sortedPromLabels(name+"_bucket", labels, append([][2]string{{"le", le}}, ex...)...), TS: m.TS, Samples: v})
			}
			out = append(out, PromSeries{Labels: sortedPromLabels(name+"_sum", labels, ex...), TS: m.TS, Samples: m.Sum},
				PromSeries{Labels: sortedPromLabels(name+"_count", labels, ex...), TS: m.TS, Samples: m.Count})
		}
	}
	return out
}
