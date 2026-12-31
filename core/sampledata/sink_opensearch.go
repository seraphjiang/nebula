package sampledata

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
)

func init() { Register("opensearch", func(c Conn) (Sink, error) { return &osSink{c: c}, nil }) }

type osSink struct{ c Conn }

const osNSPattern = `^([a-z0-9][a-z0-9-]{0,30}-)?sample(-[a-z0-9-]{1,30})?$`

func (*osSink) Kind() string      { return "opensearch" }
func (*osSink) Signals() []Signal { return AllSignals }
func (*osSink) Options() []OptionDef {
	return []OptionDef{{Name: "namespace", Label: "Index namespace", Default: "nebula-sample", Pattern: osNSPattern,
		Description: "Indices are named otel-logs-<namespace>, otel-traces-<namespace>, otel-metrics-<namespace>. The namespace must contain the word sample."}}
}

func (s *osSink) Targets(signals []Signal, opts map[string]string) ([]Target, error) {
	o, err := ResolveOptions(s.Options(), opts)
	if err != nil {
		return nil, err
	}
	var out []Target
	for _, sg := range signals {
		out = append(out, Target{Signal: sg, Kind: "index", Name: "otel-" + string(sg) + "-" + o["namespace"]})
	}
	return out, nil
}

// checkName is the last line of defence: only plain sample index names ever reach a request path.
func (s *osSink) checkName(t Target) error {
	if !regexpMatch(`^otel-(logs|traces|metrics)-`+osNSPattern[1:len(osNSPattern)-1]+`$`, t.Name) {
		return fmt.Errorf("refusing index name %q: not a sample index", t.Name)
	}
	return nil
}

func (s *osSink) Inspect(ctx context.Context, t Target) (State, error) {
	if err := s.checkName(t); err != nil {
		return "", err
	}
	r, err := s.c.Do(ctx, "GET", "/"+t.Name+"/_mapping", nil, nil, nil)
	if err != nil {
		return "", err
	}
	if r.Status == 404 {
		return Absent, nil
	}
	if err := r.OK("inspect "+t.Name, s.c); err != nil {
		return "", err
	}
	var m map[string]struct {
		Mappings struct {
			Meta map[string]json.RawMessage `json:"_meta"`
		} `json:"mappings"`
	}
	if err := json.Unmarshal(r.Body, &m); err != nil || len(m) == 0 {
		return "", fmt.Errorf("inspect %s: unexpected mapping response", t.Name)
	}
	for _, v := range m {
		if _, ok := v.Mappings.Meta[MarkerName]; !ok {
			return Foreign, nil
		}
	}
	return Ours, nil
}

func (s *osSink) Prepare(ctx context.Context, t Target) error {
	st, err := s.Inspect(ctx, t)
	if err != nil {
		return err
	}
	switch st {
	case Foreign:
		return fmt.Errorf("%w: index %s", ErrCollision, t.Name)
	case Ours:
		r, err := s.c.Do(ctx, "DELETE", "/"+t.Name, nil, nil, nil)
		if err != nil {
			return err
		}
		if err := r.OK("reset "+t.Name, s.c); err != nil {
			return err
		}
	}
	meta := `{"` + MarkerName + `":{"extension":"` + ExtensionID + `","signal":"` + string(t.Signal) + `"}}`
	var mapping string
	switch t.Signal {
	case Logs:
		mapping = OSLogMapping(meta)
	case Traces:
		mapping = OSSpanMapping(meta)
	default:
		mapping = OSMetricMapping(meta)
	}
	var body map[string]any
	json.Unmarshal([]byte(mapping), &body)
	if !s.c.Aoss { // a Serverless collection manages shards itself and refuses index settings
		body["settings"] = map[string]any{"index": map[string]any{"number_of_shards": 1}}
	}
	b, _ := json.Marshal(body)
	r, err := s.c.Do(ctx, "PUT", "/"+t.Name, nil, b, map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return err
	}
	return r.OK("create "+t.Name, s.c)
}

const osBulk = 2000

func (s *osSink) Write(ctx context.Context, t Target, b Batch) error {
	var buf bytes.Buffer
	n := 0
	flush := func() error {
		if n == 0 {
			return nil
		}
		var q url.Values
		if !s.c.Aoss { // a collection does not accept the refresh parameter; its documents become searchable within seconds
			q = url.Values{"refresh": {"true"}}
		}
		r, err := s.c.Do(ctx, "POST", "/_bulk", q, buf.Bytes(), map[string]string{"Content-Type": "application/x-ndjson"})
		if err != nil {
			return err
		}
		if err := r.OK("bulk "+t.Name, s.c); err != nil {
			return err
		}
		if bytes.Contains(r.Body, []byte(`"errors":true`)) {
			return fmt.Errorf("bulk %s: the store reported item errors: %s", t.Name, excerpt(r.Body))
		}
		buf.Reset()
		n = 0
		return nil
	}
	add := func(id string, doc any) error {
		if s.c.Aoss { // time series collections assign document ids themselves; the index is reset before every install, so no id is needed
			fmt.Fprintf(&buf, `{"index":{"_index":%q}}`+"\n", t.Name)
		} else {
			fmt.Fprintf(&buf, `{"index":{"_index":%q,"_id":%q}}`+"\n", t.Name, id)
		}
		j, _ := json.Marshal(doc)
		buf.Write(j)
		buf.WriteByte('\n')
		n++
		if n >= osBulk {
			return flush()
		}
		return nil
	}
	switch t.Signal {
	case Logs:
		for i, l := range b.Logs {
			if err := add(fmt.Sprintf("log-%07d", b.LogOffset+i), OSLogDoc(l, true)); err != nil {
				return err
			}
		}
	case Traces:
		for _, sp := range b.Spans {
			if err := add(sp.SpanID, OSSpanDoc(sp, true)); err != nil {
				return err
			}
		}
	case Metrics:
		for i, m := range b.Metrics {
			if m.Infra {
				continue
			}
			if err := OSMetricDocs(m, b.MetricOffset+i, true, func(id string, d map[string]any) error { return add(id, d) }); err != nil {
				return err
			}
		}
	}
	return flush()
}

func (s *osSink) Count(ctx context.Context, t Target) (int64, error) {
	if err := s.checkName(t); err != nil {
		return 0, err
	}
	r, err := s.c.Do(ctx, "GET", "/"+t.Name+"/_count", nil, nil, nil)
	if err != nil {
		return 0, err
	}
	if r.Status == 404 {
		return 0, nil
	}
	if err := r.OK("count "+t.Name, s.c); err != nil {
		return 0, err
	}
	var v struct{ Count int64 }
	json.Unmarshal(r.Body, &v)
	return v.Count, nil
}

func (s *osSink) Remove(ctx context.Context, t Target) error {
	st, err := s.Inspect(ctx, t)
	if err != nil {
		return err
	}
	switch st {
	case Absent:
		return nil
	case Foreign:
		return fmt.Errorf("%w: index %s has no %s marker, not deleting it", ErrCollision, t.Name, MarkerName)
	}
	r, err := s.c.Do(ctx, "DELETE", "/"+t.Name, nil, nil, nil)
	if err != nil {
		return err
	}
	return r.OK("delete "+t.Name, s.c)
}
