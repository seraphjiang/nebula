// Package splunk is the migration source that reads Splunk events through the REST search export endpoint and maps
// them to OTel log records (docs/MIGRATION.md, section 3.1). It imports only core/migrate.
//
// Validation status: developed against a fake server built from the documented REST API shapes; not validated against
// a real Splunk instance.
package splunk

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
const ID = "splunk"

var (
	indexRe = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,100}$`)
	levelRe = regexp.MustCompile(`(?i)\b(TRACE|DEBUG|INFO|NOTICE|WARN(?:ING)?|ERROR|ERR|CRITICAL|FATAL)\b`)
	traceRe = regexp.MustCompile(`(?i)trace[_-]?id["']?\s*[=:]\s*["']?([0-9a-f-]{16,36})`)
	spanRe  = regexp.MustCompile(`(?i)span[_-]?id["']?\s*[=:]\s*["']?([0-9a-f]{8,16})`)
)

// Type is the registry entry.
func Type(owner string) migrate.SourceType {
	return migrate.SourceType{
		Descriptor: migrate.Descriptor{ID: ID, Label: "Splunk (REST export)", Owner: owner, QueryLanguage: "spl", Signals: []migrate.Signal{migrate.Logs},
			ConfigSchema: json.RawMessage(`{"type":"object","required":["baseUrl"],"additionalProperties":false,"properties":{
 "baseUrl":{"type":"string","description":"management endpoint, for example https://host:8089"},
 "username":{"type":"string","description":"for basic auth; omit when a token is used"}}}`),
			CredentialSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"token":{"type":"string"},"password":{"type":"string"}}}`)},
		New: New,
	}
}

type source struct {
	http   *http.Client
	base   string
	user   string
	pass   string
	token  string
	sel    migrate.Selection
	svcFld string
	sevFld []string
}

// New builds the source.
func New(_ context.Context, p migrate.Params) (migrate.Source, error) {
	s := &source{http: p.HTTP, sel: p.Selection, svcFld: "sourcetype", sevFld: []string{"level", "log_level", "severity", "loglevel"}}
	u, _ := p.Config["baseUrl"].(string)
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
		return nil, fmt.Errorf("config.baseUrl must be an http or https URL")
	}
	s.base = strings.TrimRight(u, "/")
	s.user, _ = p.Config["username"].(string)
	s.pass, _ = p.Secret("password")
	s.token, _ = p.Secret("token")
	if s.token == "" && (s.user == "" || s.pass == "") {
		return nil, fmt.Errorf("auth needs a token secret, or username with a password secret")
	}
	if m, ok := p.Selection.Options["mapping"].(map[string]any); ok {
		if f, ok := m["serviceField"].(string); ok && f != "" {
			s.svcFld = f
		}
		if f, ok := m["severityField"].(string); ok && f != "" {
			s.sevFld = []string{f}
		}
	}
	if strings.Contains(p.Selection.Filter, "|") {
		return nil, fmt.Errorf("selection.filter must be search terms without pipes; commands after a pipe are not allowed")
	}
	return s, nil
}

func (s *source) Close() error { return nil }

func (s *source) request(ctx context.Context, method, path string, form url.Values) (*http.Response, error) {
	var rd io.Reader
	if form != nil {
		rd = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, rd)
	if err != nil {
		return nil, err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	} else {
		req.SetBasicAuth(s.user, s.pass)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("splunk request failed: %s", strings.NewReplacer(s.pass, "***", s.token, "***").Replace(err.Error()))
	}
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		return nil, fmt.Errorf("splunk answered %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return resp, nil
}

func ptime(v any) time.Time {
	switch x := v.(type) {
	case string:
		if t, err := time.Parse("2006-01-02T15:04:05-0700", x); err == nil {
			return t.UTC()
		}
		if t, err := migrate.ParseTime(x); err == nil {
			return t
		}
		if f, err := strconv.ParseFloat(x, 64); err == nil {
			return migrate.Epoch(f)
		}
	case float64:
		return migrate.Epoch(x)
	}
	return time.Time{}
}

func (s *source) Discover(ctx context.Context) ([]migrate.Stream, error) {
	resp, err := s.request(ctx, "GET", "/services/data/indexes?output_mode=json&count=0", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r struct {
		Entry []struct {
			Name    string         `json:"name"`
			Content map[string]any `json:"content"`
		} `json:"entry"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("indexes response: %w", err)
	}
	var out []migrate.Stream
	for _, e := range r.Entry {
		if !indexRe.MatchString(e.Name) || !s.sel.Selected(e.Name) {
			continue
		}
		explicit := false
		for _, n := range s.sel.Names {
			explicit = explicit || n == e.Name
		}
		if strings.HasPrefix(e.Name, "_") && !explicit {
			continue
		}
		if d, _ := e.Content["disabled"].(bool); d {
			continue
		}
		st := migrate.Stream{ID: "index:" + e.Name, Signal: migrate.Logs, Name: e.Name, Meta: map[string]string{}}
		switch n := e.Content["totalEventCount"].(type) {
		case string:
			st.Est, _ = strconv.ParseInt(n, 10, 64)
		case float64:
			st.Est = int64(n)
		}
		st.Min, st.Max = ptime(e.Content["minTime"]), ptime(e.Content["maxTime"])
		out = append(out, st)
	}
	return out, nil
}

func (s *source) search(st migrate.Stream, w migrate.Window, tail string) url.Values {
	q := `search index="` + st.Name + `"`
	if s.sel.Filter != "" {
		q += " " + s.sel.Filter
	}
	return url.Values{"search": {q + tail}, "earliest_time": {epoch(w.From)}, "latest_time": {epoch(w.To)}, "output_mode": {"json"}, "adhoc_search_level": {"verbose"}}
}

func epoch(t time.Time) string { return strconv.FormatFloat(float64(t.UnixNano())/1e9, 'f', 3, 64) }

type exportLine struct {
	Result   map[string]any `json:"result"`
	Preview  bool           `json:"preview"`
	Messages []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"messages"`
}

// export runs the search and calls fn for every final result row.
func (s *source) export(ctx context.Context, form url.Values, fn func(raw []byte, row map[string]any) error) error {
	resp, err := s.request(ctx, "POST", "/services/search/jobs/export", form)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	br := bufio.NewReaderSize(resp.Body, 1<<20)
	for {
		line, rerr := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var l exportLine
			if err := json.Unmarshal(line, &l); err != nil {
				return fmt.Errorf("splunk export: unreadable line")
			}
			for _, m := range l.Messages {
				if m.Type == "FATAL" || m.Type == "ERROR" {
					return fmt.Errorf("splunk search failed: %s", m.Text)
				}
			}
			if l.Result != nil && !l.Preview {
				if err := fn(line, l.Result); err != nil {
					return err
				}
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

func checkIndex(st migrate.Stream) error {
	if !indexRe.MatchString(st.Name) {
		return fmt.Errorf("index name %q is not allowed", st.Name)
	}
	return nil
}

func (s *source) Count(ctx context.Context, st migrate.Stream, w migrate.Window) (int64, error) {
	if err := checkIndex(st); err != nil {
		return 0, err
	}
	var n int64
	err := s.export(ctx, s.search(st, w, " | stats count"), func(_ []byte, row map[string]any) error {
		n, _ = strconv.ParseInt(fmt.Sprint(row["count"]), 10, 64)
		return nil
	})
	return n, err
}

var skip = map[string]bool{"punct": true, "linecount": true, "timestartpos": true, "timeendpos": true, "splunk_server": true, "splunk_server_group": true,
	"eventtype": true, "tag": true, "index": true, "host": true, "source": true, "sourcetype": true, "date_second": true, "date_minute": true,
	"date_hour": true, "date_mday": true, "date_wday": true, "date_month": true, "date_year": true, "date_zone": true, "tag::eventtype": true}

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, fmt.Sprint(e))
		}
		return strings.Join(parts, ",")
	}
	return fmt.Sprint(v)
}

func (s *source) Read(ctx context.Context, st migrate.Stream, w migrate.Window, emit func(migrate.Batch) error) error {
	if err := checkIndex(st); err != nil {
		return err
	}
	var batch migrate.Batch
	flush := func() error {
		if batch.Len() == 0 {
			return nil
		}
		b := batch
		batch = migrate.Batch{}
		return emit(b)
	}
	err := s.export(ctx, s.search(st, w, ""), func(raw []byte, row map[string]any) error {
		batch.Logs = append(batch.Logs, s.convert(st, raw, row))
		if batch.Len() >= 1000 {
			return flush()
		}
		return nil
	})
	if err == nil {
		err = flush()
	}
	if err == migrate.ErrStop {
		return nil
	}
	return err
}

func (s *source) convert(st migrate.Stream, raw []byte, row map[string]any) migrate.LogRecord {
	body := str(row["_raw"])
	idx := str(row["index"])
	if idx == "" {
		idx = st.Name
	}
	cd := str(row["_cd"])
	id := migrate.ID("splunk", idx, cd)
	if cd == "" {
		id = migrate.ID("splunk", idx, str(row["_time"]), body, str(row["host"]), str(row["source"]))
	}
	rec := migrate.LogRecord{ID: id, Time: ptime(row["_time"]), Body: body, Resource: map[string]string{}, Attributes: map[string]string{}}
	if h := str(row["host"]); h != "" {
		rec.Resource["host.name"] = h
	}
	if v := str(row[s.svcFld]); v != "" {
		rec.Resource["service.name"] = v
	}
	if v := str(row["sourcetype"]); v != "" {
		rec.Attributes["splunk.sourcetype"] = v
	}
	rec.Attributes["splunk.index"] = idx
	if v := str(row["source"]); v != "" {
		rec.Attributes["splunk.source"] = v
		rec.Attributes["log.file.path"] = v
	}
	if v := str(row["_indextime"]); v != "" {
		rec.Attributes["splunk.indextime"] = v
	}
	level := ""
	for _, f := range s.sevFld {
		if v := str(row[f]); v != "" {
			level = v
			break
		}
	}
	if level == "" {
		if m := levelRe.FindStringSubmatch(body); m != nil {
			level = m[1]
		}
	}
	rec.SeverityText, rec.SeverityNumber = migrate.NormSeverity(level)
	tid, sid := str(row["trace_id"]), str(row["span_id"])
	if tid == "" {
		tid = str(row["traceId"])
	}
	if sid == "" {
		sid = str(row["spanId"])
	}
	if tid == "" {
		if m := traceRe.FindStringSubmatch(body); m != nil {
			tid = m[1]
		}
	}
	if sid == "" {
		if m := spanRe.FindStringSubmatch(body); m != nil {
			sid = m[1]
		}
	}
	rec.TraceID, rec.SpanID = migrate.NormTraceID(tid), migrate.NormSpanID(sid)
	used := map[string]bool{"trace_id": true, "span_id": true, "traceId": true, "spanId": true, s.svcFld: true}
	for _, f := range s.sevFld {
		used[f] = true
	}
	for k, v := range row {
		if strings.HasPrefix(k, "_") || skip[k] || used[k] {
			continue
		}
		if sv := str(v); sv != "" {
			rec.Attributes[k] = sv
		}
	}
	return rec
}
