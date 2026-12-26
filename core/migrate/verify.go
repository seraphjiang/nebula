package migrate

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"time"
)

// CountCheck compares record counts of one signal (metrics: one metric) between source and sink.
type CountCheck struct {
	Signal Signal `json:"signal"`
	Name   string `json:"name,omitempty"`
	Source int64  `json:"source"`
	Sink   int64  `json:"sink"`
	OK     bool   `json:"ok"`
}

// SampleCheck is the result of the sampled field diff of one stream.
type SampleCheck struct {
	Stream  string   `json:"stream"`
	Checked int      `json:"checked"`
	Missing int      `json:"missing"`
	Diffs   []string `json:"diffs,omitempty"` // at most 10 shown
	NDiffs  int      `json:"nDiffs"`
	Skipped string   `json:"skipped,omitempty"`
}

// VerifyReport is the outcome of Verify.
type VerifyReport struct {
	Counts  []CountCheck  `json:"counts"`
	Samples []SampleCheck `json:"samples"`
	OK      bool          `json:"ok"`
}

// Verify compares counts and a sample of records between the source and the sink over the job's range.
func (s *Session) Verify(ctx context.Context, sample int) (*VerifyReport, error) {
	pl, err := s.Plan(ctx)
	if err != nil {
		return nil, err
	}
	rep := &VerifyReport{OK: true}
	type key struct {
		sig  Signal
		name string
	}
	srcCounts := map[key]int64{}
	var order []key
	var from, to time.Time
	for _, ps := range pl.Streams {
		n, err := s.Source.Count(ctx, ps.Stream, Window{From: ps.From, To: ps.To})
		if err != nil {
			return nil, fmt.Errorf("source count %s: %w", ps.Stream.Name, err)
		}
		k := key{sig: ps.Stream.Signal}
		if k.sig == Metrics {
			k.name = ps.Stream.Meta["metric"] // sources whose stream is one metric set it; otherwise totals are compared
		}
		if _, ok := srcCounts[k]; !ok {
			order = append(order, k)
		}
		srcCounts[k] += n
		if from.IsZero() || ps.From.Before(from) {
			from = ps.From
		}
		if to.IsZero() || ps.To.After(to) {
			to = ps.To
		}
	}
	for _, k := range order {
		n, err := s.Sink.Count(ctx, CountQuery{Signal: k.sig, Name: k.name, Window: Window{From: from, To: to}})
		if err != nil {
			return nil, fmt.Errorf("sink count %s: %w", k.sig, err)
		}
		c := CountCheck{Signal: k.sig, Name: k.name, Source: srcCounts[k], Sink: n, OK: srcCounts[k] == n}
		rep.OK = rep.OK && c.OK
		rep.Counts = append(rep.Counts, c)
	}
	if sample > 0 {
		for _, ps := range pl.Streams {
			sc, err := s.sample(ctx, ps, sample)
			if err != nil {
				return nil, err
			}
			if sc.Missing > 0 || sc.NDiffs > 0 {
				rep.OK = false
			}
			rep.Samples = append(rep.Samples, sc)
		}
	}
	return rep, nil
}

func (s *Session) sample(ctx context.Context, ps PlannedStream, n int) (SampleCheck, error) {
	sc := SampleCheck{Stream: ps.Stream.Name}
	chunks := Chunk(ps.From, ps.To, s.Job.Run.Window.D())
	var got Batch
	for i, w := range chunks {
		if i >= 500 { // do not scan an endless empty range
			break
		}
		err := s.Source.Read(ctx, ps.Stream, w, func(b Batch) error {
			s.Job.Mapping.Apply(&b)
			got.Logs = append(got.Logs, b.Logs...)
			got.Spans = append(got.Spans, b.Spans...)
			got.Points = append(got.Points, b.Points...)
			if got.Len() >= n {
				return ErrStop
			}
			return nil
		})
		if err != nil && !errors.Is(err, ErrStop) {
			return sc, fmt.Errorf("sample read %s: %w", ps.Stream.Name, err)
		}
		if got.Len() > 0 {
			break
		}
	}
	got = cut(&got, n)
	var ids []string
	switch ps.Stream.Signal {
	case Logs:
		for _, r := range got.Logs {
			ids = append(ids, r.ID)
		}
	case Traces:
		for _, r := range got.Spans {
			ids = append(ids, r.ID)
		}
	default:
		for _, r := range got.Points {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		sc.Skipped = "no records found to sample"
		return sc, nil
	}
	have, err := s.Sink.Fetch(ctx, ps.Stream.Signal, ids)
	if err != nil {
		sc.Skipped = "sink cannot fetch by id: " + err.Error()
		return sc, nil
	}
	add := func(id string, d []string) {
		for _, x := range d {
			sc.NDiffs++
			if len(sc.Diffs) < 10 {
				sc.Diffs = append(sc.Diffs, id+": "+x)
			}
		}
	}
	sc.Checked = len(ids)
	switch ps.Stream.Signal {
	case Logs:
		m := map[string]LogRecord{}
		for _, r := range have.Logs {
			m[r.ID] = r
		}
		for _, r := range got.Logs {
			h, ok := m[r.ID]
			if !ok {
				sc.Missing++
				continue
			}
			add(r.ID, diffLog(r, h))
		}
	case Traces:
		m := map[string]Span{}
		for _, r := range have.Spans {
			m[r.ID] = r
		}
		for _, r := range got.Spans {
			h, ok := m[r.ID]
			if !ok {
				sc.Missing++
				continue
			}
			add(r.ID, diffSpan(r, h))
		}
	default:
		m := map[string]MetricPoint{}
		for _, r := range have.Points {
			m[r.ID] = r
		}
		for _, r := range got.Points {
			h, ok := m[r.ID]
			if !ok {
				sc.Missing++
				continue
			}
			add(r.ID, diffPoint(r, h))
		}
	}
	return sc, nil
}

func eqTime(a, b time.Time) bool {
	return a.UTC().Truncate(time.Millisecond).Equal(b.UTC().Truncate(time.Millisecond))
}

func eqMap(a, b map[string]string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

func diffLog(a, b LogRecord) (d []string) {
	if !eqTime(a.Time, b.Time) {
		d = append(d, fmt.Sprintf("time %s != %s", a.Time.Format(time.RFC3339Nano), b.Time.Format(time.RFC3339Nano)))
	}
	if a.TraceID != b.TraceID || a.SpanID != b.SpanID {
		d = append(d, "trace/span id differ")
	}
	if a.SeverityText != b.SeverityText || a.SeverityNumber != b.SeverityNumber {
		d = append(d, fmt.Sprintf("severity %s/%d != %s/%d", a.SeverityText, a.SeverityNumber, b.SeverityText, b.SeverityNumber))
	}
	if a.Body != b.Body {
		d = append(d, "body differs")
	}
	if !eqMap(a.Resource, b.Resource) {
		d = append(d, fmt.Sprintf("resource %v != %v", a.Resource, b.Resource))
	}
	if !eqMap(a.Attributes, b.Attributes) {
		d = append(d, fmt.Sprintf("attributes %v != %v", a.Attributes, b.Attributes))
	}
	return
}

func diffSpan(a, b Span) (d []string) {
	if !eqTime(a.Start, b.Start) {
		d = append(d, "start differs")
	}
	end := func(s Span) time.Time {
		if s.End.IsZero() {
			return s.Start
		}
		return s.End
	}
	if end(a).Sub(end(b)).Abs() > time.Millisecond {
		d = append(d, "end differs")
	}
	if a.TraceID != b.TraceID || a.SpanID != b.SpanID || a.ParentSpanID != b.ParentSpanID {
		d = append(d, "ids differ")
	}
	if a.Name != b.Name || a.Kind != b.Kind || a.StatusCode != b.StatusCode {
		d = append(d, fmt.Sprintf("name/kind/status %s/%s/%s != %s/%s/%s", a.Name, a.Kind, a.StatusCode, b.Name, b.Kind, b.StatusCode))
	}
	if !eqMap(a.Resource, b.Resource) {
		d = append(d, "resource differs")
	}
	if !eqMap(a.Attributes, b.Attributes) {
		d = append(d, "attributes differ")
	}
	return
}

func diffPoint(a, b MetricPoint) (d []string) {
	if !eqTime(a.Time, b.Time) {
		d = append(d, "time differs")
	}
	if a.Name != b.Name || a.Type != b.Type {
		d = append(d, "name/type differs")
	}
	if math.Abs(a.Value-b.Value) > 1e-9*math.Max(1, math.Abs(a.Value)) {
		d = append(d, fmt.Sprintf("value %v != %v", a.Value, b.Value))
	}
	if a.Type == MetricHistogram {
		if a.Count != b.Count || math.Abs(a.Sum-b.Sum) > 1e-9*math.Max(1, math.Abs(a.Sum)) || !reflect.DeepEqual(a.BucketCounts, b.BucketCounts) {
			d = append(d, "histogram differs")
		}
	}
	if !eqMap(a.Attributes, b.Attributes) {
		d = append(d, fmt.Sprintf("attributes %v != %v", a.Attributes, b.Attributes))
	}
	return
}
