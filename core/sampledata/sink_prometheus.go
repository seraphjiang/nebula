package sampledata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

func init() { Register("prometheus", func(c Conn) (Sink, error) { return &promSink{c: c}, nil }) }

// PromJob is the job label of every sample series.
const PromJob = "nebula-sample"

type promSink struct{ c Conn }

const promPrefixPattern = `^[a-z0-9_]*sample[a-z0-9_]*_$`

func (*promSink) Kind() string      { return "prometheus" }
func (*promSink) Signals() []Signal { return []Signal{Metrics} }
func (*promSink) Options() []OptionDef {
	return []OptionDef{{Name: "prefix", Label: "Metric name prefix", Default: "sample_", Pattern: promPrefixPattern,
		Description: "Prepended to every metric name (sample_http_server_requests_total). Series also carry job=\"nebula-sample\" and nebula_sample=\"true\". The prefix must contain the word sample and end with an underscore."}}
}

func (s *promSink) Targets(signals []Signal, opts map[string]string) ([]Target, error) {
	o, err := ResolveOptions(s.Options(), opts)
	if err != nil {
		return nil, err
	}
	for _, sg := range signals {
		if sg == Metrics {
			return []Target{{Signal: Metrics, Kind: "series", Name: `{job="` + PromJob + `",nebula_sample="true"}`, Part: o["prefix"]}}, nil
		}
	}
	return nil, nil
}

func (s *promSink) selectorAll() string { return `{job="` + PromJob + `"}` }

type promSeriesList struct {
	Status string
	Data   []map[string]string
}

func (s *promSink) series(ctx context.Context) ([]map[string]string, error) {
	now := time.Now()
	q := url.Values{"match[]": {s.selectorAll()}, "start": {strconv.FormatInt(now.Add(-30*24*time.Hour).Unix(), 10)}, "end": {strconv.FormatInt(now.Add(2*time.Hour).Unix(), 10)}, "limit": {"20000"}}
	r, err := s.c.Do(ctx, "GET", "/api/v1/series", q, nil, nil)
	if err != nil {
		return nil, err
	}
	if err := r.OK("series lookup", s.c); err != nil {
		return nil, err
	}
	var v promSeriesList
	if err := json.Unmarshal(r.Body, &v); err != nil {
		return nil, errors.New("series lookup: unexpected response")
	}
	return v.Data, nil
}

func (s *promSink) Inspect(ctx context.Context, t Target) (State, error) {
	ser, err := s.series(ctx)
	if err != nil {
		return "", err
	}
	if len(ser) == 0 {
		return Absent, nil
	}
	for _, l := range ser {
		if l["nebula_sample"] != "true" {
			return Foreign, nil
		}
	}
	return Ours, nil
}

// Probe checks that the remote write receiver is enabled, by sending an empty write request (204 when accepted).
func (s *promSink) Probe(ctx context.Context) error {
	r, err := s.c.Do(ctx, "POST", "/api/v1/write", nil, SnappyLiteral(nil), writeHeaders)
	if err != nil {
		return err
	}
	switch {
	case r.Status/100 == 2:
		return nil
	case r.Status == 404 || r.Status == 405 || r.Status == 501:
		return fmt.Errorf("%w: this Prometheus does not accept remote write (start it with --web.enable-remote-write-receiver); download the series file instead", ErrUnsupported)
	}
	return r.OK("remote write probe", s.c)
}

var writeHeaders = map[string]string{"Content-Type": "application/x-protobuf", "Content-Encoding": "snappy", "X-Prometheus-Remote-Write-Version": "0.1.0"}

func (s *promSink) Prepare(ctx context.Context, t Target) error {
	st, err := s.Inspect(ctx, t)
	if err != nil {
		return err
	}
	if st == Foreign {
		return fmt.Errorf("%w: series with job=%q exist that are not sample series", ErrCollision, PromJob)
	}
	return s.Probe(ctx)
}

// The metric name prefix travels in Target.Part.
func (s *promSink) Write(ctx context.Context, t Target, b Batch) error {
	series := PromSeriesOf(b.Metrics, PromJob, t.Part, [2]string{"nebula_sample", "true"})
	for off := 0; off < len(series); off += 40 {
		raw := EncodeWriteRequest(series[off:min(off+40, len(series))])
		r, err := s.c.Do(ctx, "POST", "/api/v1/write", nil, SnappyLiteral(raw), writeHeaders)
		if err != nil {
			return err
		}
		if err := r.OK("remote write", s.c); err != nil {
			return err
		}
	}
	return nil
}

func (s *promSink) Count(ctx context.Context, t Target) (int64, error) {
	ser, err := s.series(ctx)
	return int64(len(ser)), err
}

func (s *promSink) Remove(ctx context.Context, t Target) error {
	st, err := s.Inspect(ctx, t)
	if err != nil {
		return err
	}
	switch st {
	case Absent:
		return nil
	case Foreign:
		return fmt.Errorf("%w: refusing to delete series that are not sample series", ErrCollision)
	}
	q := url.Values{"match[]": {`{job="` + PromJob + `",nebula_sample="true"}`}}
	r, err := s.c.Do(ctx, "POST", "/api/v1/admin/tsdb/delete_series", q, nil, nil)
	if err != nil {
		return err
	}
	if r.Status == 404 || r.Status == 405 || r.Status == 403 {
		return fmt.Errorf("%w: the Prometheus admin API is disabled (--web.enable-admin-api), so the sample series cannot be deleted; they carry job=%q and expire with the retention", ErrUnsupported, PromJob)
	}
	return r.OK("delete series", s.c)
}
