// Package prometheus is the migration source that reads metrics from the Prometheus HTTP API (query_range, chunked)
// and maps them to the OTel metrics data model (docs/MIGRATION.md, section 3.3). It imports only core/migrate.
package prometheus

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/migrate"
)

// ID is the source type id.
const ID = "prometheus"

const maxStepsPerRequest = 10000

// Type is the registry entry.
func Type(owner string) migrate.SourceType {
	return migrate.SourceType{
		Descriptor: migrate.Descriptor{ID: ID, Label: "Prometheus", Owner: owner, QueryLanguage: "promql", Signals: []migrate.Signal{migrate.Metrics},
			ConfigSchema: json.RawMessage(`{"type":"object","required":["baseUrl"],"additionalProperties":false,"properties":{
 "baseUrl":{"type":"string"},
 "username":{"type":"string"},
 "step":{"type":"string","description":"sampling step, default 60s (run.step also works)"},
 "estimateLimit":{"type":"integer","default":200,"description":"how many metrics plan counts series for"}}}`),
			CredentialSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"password":{"type":"string"},"token":{"type":"string"}}}`)},
		New: New,
	}
}

type source struct {
	http  *http.Client
	base  string
	user  string
	pass  string
	token string
	sel   migrate.Selection
	step  time.Duration
	limit int
}

// New builds the source.
func New(_ context.Context, p migrate.Params) (migrate.Source, error) {
	s := &source{http: p.HTTP, sel: p.Selection, step: time.Minute, limit: 200}
	u, _ := p.Config["baseUrl"].(string)
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
		return nil, fmt.Errorf("config.baseUrl must be an http or https URL")
	}
	s.base = strings.TrimRight(u, "/")
	s.user, _ = p.Config["username"].(string)
	s.pass, _ = p.Secret("password")
	s.token, _ = p.Secret("token")
	stepStr, _ := p.Config["step"].(string)
	if v, ok := p.Selection.Options["step"].(string); ok && v != "" {
		stepStr = v
	}
	if stepStr != "" {
		d, err := time.ParseDuration(stepStr)
		if err != nil || d < time.Second {
			return nil, fmt.Errorf("step %q must be a duration of at least 1s", stepStr)
		}
		s.step = d
	}
	if f, ok := p.Config["estimateLimit"].(int); ok && f > 0 {
		s.limit = f
	}
	if f := p.Selection.Filter; strings.ContainsAny(f, "{}") {
		return nil, fmt.Errorf("selection.filter is a list of label matchers without braces, for example job=\"api\",env=~\"prod.*\"")
	}
	return s, nil
}

func (s *source) Close() error { return nil }

func (s *source) call(ctx context.Context, path string, form url.Values) (json.RawMessage, error) {
	var req *http.Request
	var err error
	if form != nil {
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, s.base+path, strings.NewReader(form.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	} else {
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, s.base+path, nil)
	}
	if err != nil {
		return nil, err
	}
	switch {
	case s.token != "":
		req.Header.Set("Authorization", "Bearer "+s.token)
	case s.user != "":
		req.SetBasicAuth(s.user, s.pass)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("prometheus request failed: %s", strings.ReplaceAll(err.Error(), s.pass, "***"))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	var env struct {
		Status    string          `json:"status"`
		Data      json.RawMessage `json:"data"`
		Error     string          `json:"error"`
		ErrorType string          `json:"errorType"`
	}
	if jerr := json.Unmarshal(b, &env); jerr != nil || resp.StatusCode >= 400 || env.Status != "success" {
		if env.Error != "" {
			return nil, fmt.Errorf("prometheus answered %d: %s: %s", resp.StatusCode, env.ErrorType, env.Error)
		}
		return nil, fmt.Errorf("prometheus answered %d", resp.StatusCode)
	}
	return env.Data, nil
}

type meta struct {
	Type string `json:"type"`
	Help string `json:"help"`
	Unit string `json:"unit"`
}

func (s *source) selector(name string) string {
	m := `__name__="` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `"`
	if s.sel.Filter != "" {
		m += "," + s.sel.Filter
	}
	return "{" + m + "}"
}

func (s *source) Discover(ctx context.Context) ([]migrate.Stream, error) {
	raw, err := s.call(ctx, "/api/v1/label/__name__/values", nil)
	if err != nil {
		return nil, err
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		return nil, err
	}
	md := map[string][]meta{}
	if raw, err := s.call(ctx, "/api/v1/metadata", nil); err == nil {
		_ = json.Unmarshal(raw, &md)
	}
	have := map[string]bool{}
	for _, n := range names {
		have[n] = true
	}
	family := map[string]string{} // name -> type
	skip := map[string]bool{}
	for _, n := range names {
		typ := ""
		if m := md[n]; len(m) > 0 {
			typ = m[0].Type
		}
		if base, ok := strings.CutSuffix(n, "_bucket"); ok && have[base+"_count"] && have[base+"_sum"] && !have[base] {
			// a histogram family whose base name carries no series of its own
			family[base] = "histogram"
			skip[n], skip[base+"_sum"], skip[base+"_count"] = true, true, true
			continue
		}
		if typ == "histogram" {
			skip[n+"_bucket"], skip[n+"_sum"], skip[n+"_count"] = true, true, true
		}
		family[n] = typ
	}
	for n := range skip {
		delete(family, n)
	}
	var out []migrate.Stream
	for _, n := range sortedKeys(family) {
		if !s.sel.Selected(n) {
			continue
		}
		typ := family[n]
		switch {
		case typ == "histogram", typ == "gauge", typ == "summary", typ == "counter":
		case strings.HasSuffix(n, "_total") || strings.HasSuffix(n, "_count") || strings.HasSuffix(n, "_sum"):
			typ = "counter"
		default:
			typ = "gauge"
		}
		st := migrate.Stream{ID: "metric:" + n, Signal: migrate.Metrics, Name: n, Meta: map[string]string{"type": typ, "metric": n}}
		if m := md[n]; len(m) > 0 {
			st.Meta["help"], st.Meta["unit"] = m[0].Help, m[0].Unit
		}
		out = append(out, st)
	}
	for i := range out {
		if i >= s.limit {
			break
		}
		q := s.selector(out[i].Name)
		if out[i].Meta["type"] == "histogram" {
			q = s.selector(out[i].Name + "_count")
		}
		span := 24 * time.Hour
		at := time.Now()
		if !s.sel.From.IsZero() && !s.sel.To.IsZero() {
			span, at = s.sel.To.Sub(s.sel.From), s.sel.To
		}
		raw, err := s.call(ctx, "/api/v1/query", url.Values{"query": {fmt.Sprintf("count(last_over_time(%s[%ds]))", q, int(span.Seconds()))}, "time": {fmtT(at)}})
		if err != nil {
			continue
		}
		var r struct {
			Result []struct {
				Value [2]any `json:"value"`
			} `json:"result"`
		}
		if json.Unmarshal(raw, &r) == nil && len(r.Result) == 1 {
			series, _ := strconv.ParseFloat(fmt.Sprint(r.Result[0].Value[1]), 64)
			out[i].Est = int64(series)
			out[i].Meta["series"] = strconv.FormatInt(int64(series), 10)
		}
	}
	// Est is series now; the engine plan multiplies nothing, so scale by the selection range when known.
	if !s.sel.From.IsZero() && !s.sel.To.IsZero() {
		steps := int64(s.sel.To.Sub(s.sel.From) / s.step)
		for i := range out {
			out[i].Est *= max(steps, 1)
		}
	}
	return out, nil
}

func sortedKeys[V any](m map[string]V) []string {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

type seriesData struct {
	Metric map[string]string `json:"metric"`
	Values [][2]any          `json:"values"`
}

// steps returns the aligned step timestamps inside [from, to).
func (s *source) stepRange(w migrate.Window) (first, last time.Time, ok bool) {
	first = w.From.Truncate(s.step)
	if first.Before(w.From) {
		first = first.Add(s.step)
	}
	last = w.To.Add(-time.Nanosecond).Truncate(s.step)
	return first, last, !first.After(last)
}

func (s *source) matrix(ctx context.Context, q string, from, to time.Time) ([]seriesData, error) {
	raw, err := s.call(ctx, "/api/v1/query_range", url.Values{"query": {q}, "start": {fmtT(from)}, "end": {fmtT(to)}, "step": {strconv.FormatFloat(s.step.Seconds(), 'f', -1, 64)}})
	if err != nil {
		return nil, err
	}
	var r struct {
		ResultType string       `json:"resultType"`
		Result     []seriesData `json:"result"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	return r.Result, nil
}

func fmtT(t time.Time) string { return strconv.FormatFloat(float64(t.UnixNano())/1e9, 'f', 3, 64) }

func parseVal(v any) (float64, bool) {
	f, err := strconv.ParseFloat(fmt.Sprint(v), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func tsOf(v any) time.Time {
	f, _ := v.(float64)
	return time.Unix(0, int64(math.Round(f*1000))*int64(time.Millisecond)).UTC()
}

func labelKey(m map[string]string, drop ...string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		skip := false
		for _, d := range drop {
			if k == d {
				skip = true
			}
		}
		if !skip {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + m[k] + "\xff")
	}
	return b.String()
}

func resAttr(m map[string]string, drop ...string) (map[string]string, map[string]string) {
	res := map[string]string{}
	attr := map[string]string{}
	for k, v := range m {
		switch k {
		case "__name__":
			continue
		case "job":
			res["service.name"] = v
		case "instance":
			res["service.instance.id"] = v
		default:
			skip := false
			for _, d := range drop {
				if k == d {
					skip = true
				}
			}
			if !skip {
				attr[k] = v
			}
		}
	}
	return res, attr
}

func (s *source) Count(ctx context.Context, st migrate.Stream, w migrate.Window) (int64, error) {
	var n int64
	err := s.Read(ctx, st, w, func(b migrate.Batch) error { n += int64(len(b.Points)); return nil })
	return n, err
}

func (s *source) Read(ctx context.Context, st migrate.Stream, w migrate.Window, emit func(migrate.Batch) error) error {
	first, last, ok := s.stepRange(w)
	if !ok {
		return nil
	}
	for cs := first; !cs.After(last); {
		ce := cs.Add(time.Duration(maxStepsPerRequest-1) * s.step)
		if ce.After(last) {
			ce = last
		}
		var err error
		if st.Meta["type"] == "histogram" {
			err = s.readHistogram(ctx, st, cs, ce, emit)
		} else {
			err = s.readSimple(ctx, st, cs, ce, emit)
		}
		if err != nil {
			if err == migrate.ErrStop {
				return nil
			}
			return err
		}
		cs = ce.Add(s.step)
	}
	return nil
}

func (s *source) readSimple(ctx context.Context, st migrate.Stream, from, to time.Time, emit func(migrate.Batch) error) error {
	ms, err := s.matrix(ctx, s.selector(st.Name), from, to)
	if err != nil {
		return err
	}
	typ, mono := migrate.MetricGauge, false
	if st.Meta["type"] == "counter" {
		typ, mono = migrate.MetricSum, true
	}
	for _, sr := range ms {
		res, attr := resAttr(sr.Metric)
		lk := labelKey(sr.Metric)
		var b migrate.Batch
		for _, v := range sr.Values {
			f, ok := parseVal(v[1])
			if !ok {
				continue
			}
			t := tsOf(v[0])
			p := migrate.MetricPoint{ID: migrate.ID("prometheus", st.Name, lk, strconv.FormatInt(t.UnixNano(), 10)), Name: st.Name, Description: st.Meta["help"],
				Unit: st.Meta["unit"], Type: typ, Time: t, Value: f, Resource: res, Attributes: attr}
			if typ == migrate.MetricSum {
				p.Monotonic, p.Temporality = mono, "cumulative"
			}
			b.Points = append(b.Points, p)
		}
		if b.Len() > 0 {
			if err := emit(b); err != nil {
				return err
			}
		}
	}
	return nil
}

type hist struct {
	labels  map[string]string
	buckets map[float64]map[int64]float64 // le -> ts -> cumulative count
	sum     map[int64]float64
	count   map[int64]float64
}

func (s *source) readHistogram(ctx context.Context, st migrate.Stream, from, to time.Time, emit func(migrate.Batch) error) error {
	hs := map[string]*hist{}
	get := func(m map[string]string) *hist {
		k := labelKey(m, "le", "__name__")
		h := hs[k]
		if h == nil {
			h = &hist{labels: m, buckets: map[float64]map[int64]float64{}, sum: map[int64]float64{}, count: map[int64]float64{}}
			hs[k] = h
		}
		return h
	}
	for _, part := range []string{"_bucket", "_sum", "_count"} {
		ms, err := s.matrix(ctx, s.selector(st.Name+part), from, to)
		if err != nil {
			return err
		}
		for _, sr := range ms {
			h := get(sr.Metric)
			var le float64
			if part == "_bucket" {
				if sr.Metric["le"] == "+Inf" {
					le = math.Inf(1)
				} else if le, err = strconv.ParseFloat(sr.Metric["le"], 64); err != nil {
					continue
				}
				h.buckets[le] = map[int64]float64{}
			}
			for _, v := range sr.Values {
				f, ok := parseVal(v[1])
				if !ok {
					continue
				}
				ts := tsOf(v[0]).UnixNano()
				switch part {
				case "_bucket":
					h.buckets[le][ts] = f
				case "_sum":
					h.sum[ts] = f
				default:
					h.count[ts] = f
				}
			}
		}
	}
	for _, k := range sortedKeys(hs) {
		h := hs[k]
		var les []float64
		for le := range h.buckets {
			les = append(les, le)
		}
		sort.Float64s(les)
		var bounds []float64
		for _, le := range les {
			if !math.IsInf(le, 1) {
				bounds = append(bounds, le)
			}
		}
		res, attr := resAttr(h.labels, "le")
		var tss []int64
		for ts := range h.count {
			tss = append(tss, ts)
		}
		sort.Slice(tss, func(i, j int) bool { return tss[i] < tss[j] })
		var b migrate.Batch
		for _, ts := range tss {
			sum, ok := h.sum[ts]
			if !ok {
				continue
			}
			counts := make([]uint64, 0, len(les))
			prev, complete := 0.0, true
			for _, le := range les {
				c, ok := h.buckets[le][ts]
				if !ok {
					complete = false
					break
				}
				counts = append(counts, uint64(math.Max(c-prev, 0)))
				prev = c
			}
			if !complete || len(les) == 0 {
				continue
			}
			if !math.IsInf(les[len(les)-1], 1) { // no +Inf series: the remainder is count minus last bucket
				counts = append(counts, uint64(math.Max(h.count[ts]-prev, 0)))
			}
			t := time.Unix(0, ts).UTC()
			b.Points = append(b.Points, migrate.MetricPoint{ID: migrate.ID("prometheus", st.Name, labelKey(h.labels, "le", "__name__"), strconv.FormatInt(ts, 10)),
				Name: st.Name, Description: st.Meta["help"], Unit: st.Meta["unit"], Type: migrate.MetricHistogram, Time: t, Temporality: "cumulative",
				Count: uint64(h.count[ts]), Sum: sum, Bounds: bounds, BucketCounts: counts, Resource: res, Attributes: attr})
		}
		if b.Len() > 0 {
			if err := emit(b); err != nil {
				return err
			}
		}
	}
	return nil
}
