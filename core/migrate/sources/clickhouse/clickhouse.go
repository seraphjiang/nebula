// Package clickhouse is the migration source that reads OTel-style (or arbitrary, with a mapping) ClickHouse tables
// over the HTTP interface and normalises them to OTel records (docs/MIGRATION.md, section 3.2). It imports only
// core/migrate.
package clickhouse

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/migrate"
)

// ID is the source type id.
const ID = "clickhouse"

var ident = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// Type is the registry entry.
func Type(owner string) migrate.SourceType {
	return migrate.SourceType{
		Descriptor: migrate.Descriptor{ID: ID, Label: "ClickHouse", Owner: owner, QueryLanguage: "clickhouse-sql",
			Signals: []migrate.Signal{migrate.Logs, migrate.Traces, migrate.Metrics},
			ConfigSchema: json.RawMessage(`{"type":"object","required":["url"],"additionalProperties":false,"properties":{
 "url":{"type":"string","description":"HTTP endpoint, for example http://host:8123"},
 "database":{"type":"string","default":"default"},
 "username":{"type":"string"}}}`),
			CredentialSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"password":{"type":"string"}}}`)},
		New: New,
	}
}

// tableMap is mapping.tables.<name> of the job.
type tableMap struct {
	Signal           string            `json:"signal"`
	Kind             string            `json:"kind"` // metrics: gauge, sum, histogram
	Columns          map[string]string `json:"columns"`
	AttributeColumns []string          `json:"attributeColumns"`
	RestAsAttributes bool              `json:"restAsAttributes"`
}

type source struct {
	http   *http.Client
	base   string
	db     string
	user   string
	pass   string
	sel    migrate.Selection
	tables map[string]tableMap
}

// New builds the source.
func New(_ context.Context, p migrate.Params) (migrate.Source, error) {
	s := &source{http: p.HTTP, db: "default", sel: p.Selection, tables: map[string]tableMap{}}
	u, _ := p.Config["url"].(string)
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
		return nil, fmt.Errorf("config.url must be an http or https URL")
	}
	s.base = strings.TrimRight(u, "/")
	if d, ok := p.Config["database"].(string); ok && d != "" {
		s.db = d
	}
	if !ident.MatchString(s.db) {
		return nil, fmt.Errorf("config.database %q is not a valid identifier", s.db)
	}
	s.user, _ = p.Config["username"].(string)
	s.pass, _ = p.Secret("password")
	if m, ok := p.Selection.Options["mapping"]; ok {
		b, _ := json.Marshal(m)
		var mm struct {
			Tables map[string]tableMap `json:"tables"`
		}
		if err := json.Unmarshal(b, &mm); err != nil {
			return nil, fmt.Errorf("source mapping: %w", err)
		}
		s.tables = mm.Tables
	}
	if f := p.Selection.Filter; strings.ContainsAny(f, ";") || strings.Contains(f, "--") || strings.Contains(f, "/*") {
		return nil, fmt.Errorf("selection.filter must be a single SQL condition (no ';' or comments)")
	}
	return s, nil
}

func (s *source) Close() error { return nil }

func (s *source) query(ctx context.Context, q string) (io.ReadCloser, error) {
	v := url.Values{"database": {s.db}, "readonly": {"2"}, "output_format_json_quote_64bit_integers": {"0"}, "max_execution_time": {"900"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+"/?"+v.Encode(), strings.NewReader(q))
	if err != nil {
		return nil, err
	}
	if s.user != "" {
		req.SetBasicAuth(s.user, s.pass)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("clickhouse request failed: %s", strings.ReplaceAll(err.Error(), s.pass+"@", "***@"))
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		return nil, fmt.Errorf("clickhouse answered %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return resp.Body, nil
}

func (s *source) rows(ctx context.Context, q string) ([]map[string]any, error) {
	rc, err := s.query(ctx, q+" FORMAT JSONEachRow")
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	var out []map[string]any
	dec := json.NewDecoder(rc)
	for dec.More() {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func lit(s string) string { return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'" }

func timeLit(t time.Time) string {
	return "parseDateTime64BestEffort(" + lit(t.UTC().Format(time.RFC3339Nano)) + ", 9, 'UTC')"
}

// kind of a table from its mapping or name.
func (s *source) classify(name string) (migrate.Signal, string, bool) {
	if m, ok := s.tables[name]; ok && m.Signal != "" {
		sig := migrate.Signal(m.Signal)
		return sig, m.Kind, sig.Valid()
	}
	l := strings.ToLower(name)
	switch {
	case strings.Contains(l, "metrics_gauge"):
		return migrate.Metrics, "gauge", true
	case strings.Contains(l, "metrics_sum"):
		return migrate.Metrics, "sum", true
	case strings.Contains(l, "metrics_histogram"):
		return migrate.Metrics, "histogram", true
	case strings.HasSuffix(l, "_traces") || l == "traces":
		return migrate.Traces, "", true
	case strings.HasSuffix(l, "_logs") || l == "logs":
		return migrate.Logs, "", true
	}
	return "", "", false
}

// defaults of logical fields per signal (lower case column names, first existing wins).
var defaults = map[string][]string{
	"time": {"timestamp", "timeunix", "time", "@timestamp"}, "traceId": {"traceid"}, "spanId": {"spanid"}, "parentSpanId": {"parentspanid"},
	"severityText": {"severitytext"}, "severityNumber": {"severitynumber"}, "body": {"body"}, "scope": {"scopename"},
	"service": {"servicename"}, "resource": {"resourceattributes"}, "name": {"spanname", "metricname"}, "kind": {"spankind"},
	"status": {"statuscode"}, "statusMessage": {"statusmessage"}, "duration": {"duration"}, "description": {"metricdescription"},
	"unit": {"metricunit"}, "value": {"value"}, "start": {"starttimeunix"}, "monotonic": {"ismonotonic"}, "temporality": {"aggregationtemporality"},
	"count": {"count"}, "sum": {"sum"}, "bucketCounts": {"bucketcounts"}, "bounds": {"explicitbounds"},
}

func (s *source) timeColumn(table string, sig migrate.Signal, cols map[string]string) (string, error) {
	if c := s.tables[table].Columns["time"]; c != "" {
		if !ident.MatchString(c) {
			return "", fmt.Errorf("table %s: mapping column %q is not a valid identifier", table, c)
		}
		return c, nil
	}
	for _, d := range defaults["time"] {
		if real, ok := cols[d]; ok {
			return real, nil
		}
	}
	return "", fmt.Errorf("table %s has no time column; set mapping.tables.%s.columns.time", table, table)
}

func (s *source) Discover(ctx context.Context) ([]migrate.Stream, error) {
	trows, err := s.rows(ctx, fmt.Sprintf("SELECT name, total_rows FROM system.tables WHERE database = %s AND engine NOT LIKE '%%View' ORDER BY name", lit(s.db)))
	if err != nil {
		return nil, err
	}
	var out []migrate.Stream
	for _, r := range trows {
		name, _ := r["name"].(string)
		if !s.sel.Selected(name) {
			continue
		}
		sig, kind, ok := s.classify(name)
		if !ok {
			continue
		}
		crow, err := s.rows(ctx, fmt.Sprintf("SELECT name FROM system.columns WHERE database = %s AND table = %s", lit(s.db), lit(name)))
		if err != nil {
			return nil, err
		}
		cols := map[string]string{}
		for _, c := range crow {
			n, _ := c["name"].(string)
			cols[strings.ToLower(n)] = n
		}
		tc, err := s.timeColumn(name, sig, cols)
		if err != nil {
			return nil, err
		}
		st := migrate.Stream{ID: "table:" + name, Signal: sig, Name: name, Meta: map[string]string{"timeColumn": tc, "kind": kind}}
		st.Est = toInt(r["total_rows"])
		mm, err := s.rows(ctx, fmt.Sprintf("SELECT toString(min(%[1]s)) AS lo, toString(max(%[1]s)) AS hi FROM %[2]s.%[3]s%[4]s", tc, s.db, name, s.where(tc, migrate.Window{})))
		if err == nil && len(mm) == 1 {
			st.Min, st.Max = parseTime(mm[0]["lo"]), parseTime(mm[0]["hi"])
		}
		out = append(out, st)
	}
	return out, nil
}

func (s *source) where(col string, w migrate.Window) string {
	var c []string
	if !w.From.IsZero() {
		c = append(c, fmt.Sprintf("%s >= %s", col, timeLit(w.From)))
	}
	if !w.To.IsZero() {
		c = append(c, fmt.Sprintf("%s < %s", col, timeLit(w.To)))
	}
	if s.sel.Filter != "" {
		c = append(c, "("+s.sel.Filter+")")
	}
	if len(c) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(c, " AND ")
}

func (s *source) tableOf(st migrate.Stream) (string, error) {
	if !ident.MatchString(st.Name) {
		return "", fmt.Errorf("table name %q is not a valid identifier", st.Name)
	}
	return s.db + "." + st.Name, nil
}

func (s *source) Count(ctx context.Context, st migrate.Stream, w migrate.Window) (int64, error) {
	t, err := s.tableOf(st)
	if err != nil {
		return 0, err
	}
	r, err := s.rows(ctx, fmt.Sprintf("SELECT count() AS n FROM %s%s", t, s.where(st.Meta["timeColumn"], w)))
	if err != nil || len(r) != 1 {
		return 0, fmt.Errorf("count: %v", err)
	}
	return toInt(r[0]["n"]), nil
}

func (s *source) Read(ctx context.Context, st migrate.Stream, w migrate.Window, emit func(migrate.Batch) error) error {
	t, err := s.tableOf(st)
	if err != nil {
		return err
	}
	tc := st.Meta["timeColumn"]
	rc, err := s.query(ctx, fmt.Sprintf("SELECT * FROM %s%s ORDER BY %s FORMAT JSONEachRow", t, s.where(tc, w), tc))
	if err != nil {
		return err
	}
	defer rc.Close()
	br := bufio.NewReaderSize(rc, 1<<20)
	tm := s.tables[st.Name]
	var batch migrate.Batch
	flush := func() error {
		if batch.Len() == 0 {
			return nil
		}
		b := batch
		batch = migrate.Batch{}
		if err := emit(b); err != nil {
			return err
		}
		return nil
	}
	for {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var row map[string]any
			dec := json.NewDecoder(bytes.NewReader(line))
			dec.UseNumber()
			if derr := dec.Decode(&row); derr != nil {
				return fmt.Errorf("table %s: unreadable row: %w", st.Name, derr)
			}
			id := migrate.ID("clickhouse", s.db, st.Name, string(bytes.TrimSpace(line)))
			if cerr := s.convert(&batch, st, tm, id, row); cerr != nil {
				return cerr
			}
			if batch.Len() >= 1000 {
				if ferr := flush(); ferr != nil {
					if ferr == migrate.ErrStop {
						return nil
					}
					return ferr
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if err := flush(); err != nil && err != migrate.ErrStop {
		return err
	}
	return nil
}

type row struct {
	m        map[string]any
	lc       map[string]string // lower case column -> real
	used     map[string]bool
	override map[string]string
}

func newRow(m map[string]any, tm tableMap) *row {
	r := &row{m: m, lc: map[string]string{}, used: map[string]bool{}, override: tm.Columns}
	for k := range m {
		r.lc[strings.ToLower(k)] = k
	}
	return r
}

// get returns the value of a logical field and marks its column used.
func (r *row) get(field string) (any, bool) {
	var names []string
	if c := r.override[field]; c != "" {
		names = []string{strings.ToLower(c)}
	} else {
		names = defaults[field]
	}
	for _, n := range names {
		if real, ok := r.lc[n]; ok {
			r.used[real] = true
			return r.m[real], true
		}
	}
	return nil, false
}

func (r *row) str(field string) string {
	v, _ := r.get(field)
	return asString(v)
}

func asString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	case map[string]any, []any:
		b, _ := json.Marshal(x)
		return string(b)
	}
	return fmt.Sprint(v)
}

func toInt(v any) int64 {
	switch x := v.(type) {
	case json.Number:
		i, err := x.Int64()
		if err != nil {
			f, _ := x.Float64()
			return int64(f)
		}
		return i
	case float64:
		return int64(x)
	case string:
		i, _ := strconv.ParseInt(x, 10, 64)
		return i
	}
	return 0
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case json.Number:
		f, _ := x.Float64()
		return f
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	}
	return 0
}

func parseTime(v any) time.Time {
	switch x := v.(type) {
	case string:
		t, err := migrate.ParseTime(x)
		if err != nil {
			return time.Time{}
		}
		return t
	case json.Number:
		return epoch(x.String())
	case float64:
		return epoch(strconv.FormatFloat(x, 'f', -1, 64))
	}
	return time.Time{}
}

// epoch guesses the unit from the magnitude: seconds, milliseconds, microseconds or nanoseconds.
func epoch(s string) time.Time {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return time.Time{}
	}
	switch {
	case f < 1e11:
		return migrate.Epoch(f)
	case f < 1e14:
		return time.UnixMilli(int64(f)).UTC()
	case f < 1e17:
		return time.UnixMicro(int64(f)).UTC()
	}
	return time.Unix(0, int64(f)).UTC()
}

func toMap(v any) map[string]string {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, x := range m {
		out[k] = asString(x)
	}
	return out
}

// common extracts resource and attributes shared by all signals.
func (r *row) common(attrField string, tm tableMap) (res, attr map[string]string) {
	v, _ := r.get("resource")
	res = toMap(v)
	if svc := r.str("service"); svc != "" {
		if res == nil {
			res = map[string]string{}
		}
		if res["service.name"] == "" {
			res["service.name"] = svc
		}
	}
	for _, name := range []string{attrField, "Attributes"} {
		if real, ok := r.lc[strings.ToLower(name)]; ok && !r.used[real] {
			r.used[real] = true
			attr = toMap(r.m[real])
			break
		}
	}
	for _, c := range tm.AttributeColumns {
		if real, ok := r.lc[strings.ToLower(c)]; ok {
			r.used[real] = true
			if attr == nil {
				attr = map[string]string{}
			}
			attr[c] = asString(r.m[real])
		}
	}
	if tm.RestAsAttributes {
		for k, v := range r.m {
			if r.used[k] {
				continue
			}
			if attr == nil {
				attr = map[string]string{}
			}
			if m := toMap(v); m != nil {
				for mk, mv := range m {
					attr[mk] = mv
				}
			} else {
				attr[k] = asString(v)
			}
		}
	}
	return
}

func (s *source) convert(b *migrate.Batch, st migrate.Stream, tm tableMap, id string, m map[string]any) error {
	r := newRow(m, tm)
	tv, _ := r.get("time")
	t := parseTime(tv)
	if t.IsZero() {
		return fmt.Errorf("table %s: row has no parsable time in column %q", st.Name, st.Meta["timeColumn"])
	}
	switch st.Signal {
	case migrate.Logs:
		sevText, sevNum := r.str("severityText"), int(toInt(func() any { v, _ := r.get("severityNumber"); return v }()))
		txt, num := migrate.NormSeverity(sevText)
		if sevNum >= 1 && sevNum <= 24 {
			num = sevNum
			if txt == "" {
				txt = migrate.SeverityFromNumber(num)
			}
		}
		// logical fields first: they mark their columns used, so restAsAttributes does not repeat them
		lr := migrate.LogRecord{ID: id, Time: t, TraceID: migrate.NormTraceID(r.str("traceId")), SpanID: migrate.NormSpanID(r.str("spanId")),
			SeverityText: txt, SeverityNumber: num, Body: r.str("body"), ScopeName: r.str("scope")}
		lr.Resource, lr.Attributes = r.common("LogAttributes", tm)
		b.Logs = append(b.Logs, lr)
	case migrate.Traces:
		dv, _ := r.get("duration")
		sp := migrate.Span{ID: id, TraceID: migrate.NormTraceID(r.str("traceId")), SpanID: migrate.NormSpanID(r.str("spanId")),
			ParentSpanID: migrate.NormSpanID(r.str("parentSpanId")), Name: r.str("name"), Kind: migrate.NormKind(r.str("kind")), Start: t,
			End: t.Add(time.Duration(toInt(dv))), StatusCode: migrate.NormStatus(r.str("status")), StatusMessage: r.str("statusMessage")}
		sp.Resource, sp.Attributes = r.common("SpanAttributes", tm)
		b.Spans = append(b.Spans, sp)
	default:
		p := migrate.MetricPoint{ID: id, Name: r.str("name"), Description: r.str("description"), Unit: r.str("unit"), Type: st.Meta["kind"], Time: t}
		if sv, ok := r.get("start"); ok {
			p.StartTime = parseTime(sv)
		}
		switch p.Type {
		case migrate.MetricHistogram:
			cv, _ := r.get("count")
			sv, _ := r.get("sum")
			p.Count, p.Sum = uint64(toInt(cv)), toFloat(sv)
			bc, _ := r.get("bucketCounts")
			if a, ok := bc.([]any); ok {
				for _, x := range a {
					p.BucketCounts = append(p.BucketCounts, uint64(toInt(x)))
				}
			}
			eb, _ := r.get("bounds")
			if a, ok := eb.([]any); ok {
				for _, x := range a {
					p.Bounds = append(p.Bounds, toFloat(x))
				}
			}
		default:
			vv, _ := r.get("value")
			p.Value = toFloat(vv)
			if p.Type == migrate.MetricSum {
				mv, _ := r.get("monotonic")
				p.Monotonic = asString(mv) == "true" || asString(mv) == "1"
				tv, _ := r.get("temporality")
				if a := strings.ToLower(asString(tv)); a == "1" || strings.Contains(a, "delta") {
					p.Temporality = "delta"
				} else {
					p.Temporality = "cumulative"
				}
			}
		}
		if p.Name == "" {
			p.Name = st.Name
		}
		p.Resource, p.Attributes = r.common("Attributes", tm)
		b.Points = append(b.Points, p)
	}
	return nil
}
