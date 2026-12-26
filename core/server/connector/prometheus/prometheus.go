// Package prometheus is the Prometheus (and API compatible: Mimir, Thanos, VictoriaMetrics) connector.
package prometheus

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/internal/cx"
)

const (
	typeID          = "prometheus"
	maxPointsPerSer = 11000 // Prometheus' own limit for query_range
	defaultMaxRows  = 10000 // points per series / rows
	hardMaxRows     = 100000
)

func init() { connector.Register(New(Options{})) }

// Options are code-level knobs, not part of the stored config.
type Options struct {
	// AllowLoopback permits connecting to 127.0.0.0/8 and ::1. Meant for tests (httptest listens on loopback);
	// production opts in per datasource through config.allowedAddressRanges.
	AllowLoopback bool
	Now           func() time.Time
}

type Connector struct {
	opt              Options
	cfgS, secS, qryS *cx.Schema
}

func New(o Options) *Connector {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Connector{opt: o, cfgS: cx.NewSchema(configSchema), secS: cx.NewSchema(secretsSchema), qryS: cx.NewSchema(querySchema)}
}

func (c *Connector) Type() string                   { return typeID }
func (c *Connector) Title() string                  { return "Prometheus" }
func (c *Connector) ConfigSchema() json.RawMessage  { return c.cfgS.Raw }
func (c *Connector) SecretsSchema() json.RawMessage { return c.secS.Raw }
func (c *Connector) QuerySchema() json.RawMessage   { return c.qryS.Raw }

// Capabilities and QueryLanguages describe the type to GET /v1/datasource-types and the query router.
func (c *Connector) Capabilities() []string   { return []string{"metrics"} }
func (c *Connector) QueryLanguages() []string { return []string{"promql"} }

type config struct {
	BaseURL               string   `json:"baseUrl"`
	AuthType              string   `json:"authType"`
	Username              string   `json:"username"`
	TimeoutSeconds        int      `json:"timeoutSeconds"`
	MaxSeries             int      `json:"maxSeries"`
	MaxResponseBytes      int64    `json:"maxResponseBytes"`
	TLSCaPem              string   `json:"tlsCaPem"`
	TLSServerName         string   `json:"tlsServerName"`
	TLSInsecureSkipVerify bool     `json:"tlsInsecureSkipVerify"`
	AllowedAddressRanges  []string `json:"allowedAddressRanges"`
}

type secrets struct {
	Password      string `json:"password"`
	BearerToken   string `json:"bearerToken"`
	TLSClientCert string `json:"tlsClientCert"`
	TLSClientKey  string `json:"tlsClientKey"`
}

type query struct {
	Type  string   `json:"type"`
	Expr  string   `json:"expr"`
	Time  string   `json:"time"`
	Start string   `json:"start"`
	End   string   `json:"end"`
	Step  any      `json:"step"`
	Label string   `json:"label"`
	Match []string `json:"match"`
}

// session is a validated, ready-to-use instance.
type session struct {
	cfg    config
	sec    secrets
	base   *url.URL
	client *http.Client
}

func (c *Connector) open(in connector.Instance) (*session, error) {
	var s session
	if err := c.cfgS.Strict("config", in.Config, &s.cfg); err != nil {
		return nil, err
	}
	secMap := in.Secrets
	if secMap == nil {
		secMap = map[string]string{}
	}
	sec, _ := json.Marshal(secMap)
	if err := c.secS.Strict("secrets", sec, &s.sec); err != nil {
		return nil, err
	}
	if s.cfg.MaxSeries == 0 {
		s.cfg.MaxSeries = 500
	}
	if s.cfg.MaxResponseBytes == 0 {
		s.cfg.MaxResponseBytes = 32 << 20
	}
	switch s.cfg.AuthType {
	case "basic":
		if s.sec.Password == "" {
			return nil, cx.Errf(cx.KindBadRequest, "authType basic needs the password secret")
		}
	case "bearer":
		if s.sec.BearerToken == "" {
			return nil, cx.Errf(cx.KindBadRequest, "authType bearer needs the bearerToken secret")
		}
	}
	var err error
	if s.base, err = cx.ParseBaseURL(s.cfg.BaseURL); err != nil {
		return nil, err
	}
	ranges, err := cx.ParseRanges(s.cfg.AllowedAddressRanges)
	if err != nil {
		return nil, err
	}
	s.client, err = cx.NewClient(cx.NetPolicy{AllowedRanges: ranges, AllowLoopback: c.opt.AllowLoopback}, cx.TLSOptions{
		CAPEM: s.cfg.TLSCaPem, ServerName: s.cfg.TLSServerName, InsecureSkip: s.cfg.TLSInsecureSkipVerify,
		CertPEM: s.sec.TLSClientCert, KeyPEM: s.sec.TLSClientKey,
	})
	return &s, err
}

func (s *session) call(ctx context.Context, method, path string, form url.Values) (*promResp, error) {
	u := *s.base
	u.Path = strings.TrimRight(u.Path, "/") + path
	var body *strings.Reader
	if method == http.MethodPost {
		body = strings.NewReader(form.Encode())
	} else {
		u.RawQuery = form.Encode()
		body = strings.NewReader("")
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, cx.Errf(cx.KindBadRequest, "bad request: %v", err)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "nebula-prometheus-connector")
	switch s.cfg.AuthType {
	case "basic":
		req.SetBasicAuth(s.cfg.Username, s.sec.Password)
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+s.sec.BearerToken)
	}
	resp, err := cx.Do(s.client, req, s.cfg.MaxResponseBytes)
	if err != nil {
		return nil, err
	}
	var pr promResp
	decErr := cx.DecodeJSON(resp.Body, &pr)
	if resp.Status < 200 || resp.Status >= 300 {
		detail := ""
		if decErr == nil && pr.Error != "" {
			detail = pr.ErrorType + ": " + pr.Error
		}
		return nil, cx.StatusError(resp, detail)
	}
	if decErr != nil {
		return nil, decErr
	}
	if pr.Status != "success" {
		return nil, cx.Errf(cx.KindBadRequest, "%s: %s", pr.ErrorType, pr.Error)
	}
	return &pr, nil
}

type promResp struct {
	Status    string          `json:"status"`
	Data      json.RawMessage `json:"data"`
	ErrorType string          `json:"errorType"`
	Error     string          `json:"error"`
	Warnings  []string        `json:"warnings"`
}

func (c *Connector) Test(ctx context.Context, in connector.Instance) error {
	s, err := c.open(in)
	if err != nil {
		return err
	}
	ctx, cancel := cx.Timeout(ctx, s.cfg.TimeoutSeconds, 30, 300)
	defer cancel()
	_, err = s.call(ctx, http.MethodGet, "/api/v1/query", url.Values{"query": {"vector(1)"}})
	return err
}

func (c *Connector) Query(ctx context.Context, in connector.Instance, req connector.Request) ([]connector.Frame, error) {
	started := time.Now()
	s, err := c.open(in)
	if err != nil {
		return nil, err
	}
	var q query
	if err := c.qryS.Strict("query", req.Query, &q); err != nil {
		return nil, err
	}
	ctx, cancel := cx.Timeout(ctx, s.cfg.TimeoutSeconds, 30, 300)
	defer cancel()
	maxRows := cx.Clamp(req.MaxRows, defaultMaxRows, hardMaxRows)
	var frames []connector.Frame
	switch q.Type {
	case "instant", "range":
		frames, err = c.runExpr(ctx, s, q, req, maxRows)
	default:
		frames, err = c.runMeta(ctx, s, q, req, maxRows)
	}
	if err != nil {
		return nil, err
	}
	ms := time.Since(started).Milliseconds()
	for i := range frames {
		frames[i].Meta.DurationMs = ms
	}
	return frames, nil
}

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return t, cx.Errf(cx.KindBadRequest, "invalid time %q, want RFC 3339", s)
	}
	return t, nil
}

func ts(t time.Time) string { return strconv.FormatFloat(float64(t.UnixNano())/1e9, 'f', 3, 64) }

func (c *Connector) runExpr(ctx context.Context, s *session, q query, req connector.Request, maxRows int) ([]connector.Frame, error) {
	form := url.Values{"query": {q.Expr}}
	var warns []string
	path := "/api/v1/query"
	var step time.Duration
	if q.Type == "instant" {
		at := req.To
		if q.Time != "" {
			t, err := parseTime(q.Time)
			if err != nil {
				return nil, err
			}
			at = t
		}
		if !at.IsZero() {
			form.Set("time", ts(at))
		}
	} else {
		path = "/api/v1/query_range"
		from, to := req.From, req.To
		var err error
		if from.IsZero() && q.Start != "" {
			if from, err = parseTime(q.Start); err != nil {
				return nil, err
			}
		}
		if to.IsZero() && q.End != "" {
			if to, err = parseTime(q.End); err != nil {
				return nil, err
			}
		}
		if to.IsZero() {
			to = c.opt.Now()
		}
		if from.IsZero() {
			from = to.Add(-time.Hour)
		}
		if !to.After(from) {
			return nil, cx.Errf(cx.KindBadRequest, "range end must be after start")
		}
		limit := maxPointsPerSer
		if maxRows < limit {
			limit = maxRows
		}
		var w string
		if step, w, err = chooseStep(q.Step, to.Sub(from), limit); err != nil {
			return nil, err
		}
		if w != "" {
			warns = append(warns, w)
		}
		form.Set("start", ts(from))
		form.Set("end", ts(to))
		form.Set("step", strconv.FormatFloat(step.Seconds(), 'f', -1, 64))
	}
	pr, err := s.call(ctx, http.MethodPost, path, form)
	if err != nil {
		return nil, err
	}
	frames, truncated, err := toFrames(pr.Data, s.cfg.MaxSeries, maxRows)
	if err != nil {
		return nil, err
	}
	warns = append(warns, pr.Warnings...)
	if truncated {
		warns = append(warns, fmt.Sprintf("result truncated: at most %d series and %d points per series are returned", s.cfg.MaxSeries, maxRows))
	}
	if len(frames) == 0 {
		frames = []connector.Frame{emptyFrame()}
	}
	for i := range frames {
		frames[i].Meta = connector.Meta{ExecutedQuery: q.Expr, Truncated: truncated, RowLimit: maxRows, Warnings: warns}
	}
	return frames, nil
}

func emptyFrame() connector.Frame {
	return connector.Frame{Fields: []connector.Field{{Name: "time", Type: connector.TypeTime}, {Name: "value", Type: connector.TypeNumber}}, Values: [][]any{{}, {}}}
}

// chooseStep returns the resolution. An omitted step is derived; a too small one is raised so that
// at most maxPoints points per series come back (and a warning says so).
func chooseStep(raw any, span time.Duration, maxPoints int) (time.Duration, string, error) {
	var step time.Duration
	switch v := raw.(type) {
	case nil:
	case float64:
		step = time.Duration(v * float64(time.Second))
	case string:
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			step = time.Duration(f * float64(time.Second))
		} else if d, err := time.ParseDuration(v); err == nil {
			step = d
		} else {
			return 0, "", cx.Errf(cx.KindBadRequest, "invalid step %q", v)
		}
	}
	if raw != nil && step <= 0 {
		return 0, "", cx.Errf(cx.KindBadRequest, "step must be positive")
	}
	minStep := time.Duration(math.Ceil(span.Seconds()/float64(maxPoints-1)*1000)) * time.Millisecond
	if minStep < time.Millisecond {
		minStep = time.Millisecond
	}
	if step == 0 {
		// target ~ 250 points but never below one second unless the span is tiny
		step = span / 250
		if step < time.Second && span >= time.Second {
			step = time.Second
		}
		if step < minStep {
			step = minStep
		}
		return step, "", nil
	}
	if step < minStep {
		return minStep, fmt.Sprintf("step raised from %s to %s to stay within %d points per series", step, minStep, maxPoints), nil
	}
	return step, "", nil
}

// ---- result conversion ----

type sample [2]json.RawMessage // [unix seconds (number), "value"]

type vecItem struct {
	Metric map[string]string `json:"metric"`
	Value  *sample           `json:"value"`
	Values []sample          `json:"values"`
}

func parseSample(sm sample) (time.Time, any, error) {
	var sec float64
	var val string
	if err := json.Unmarshal(sm[0], &sec); err != nil {
		return time.Time{}, nil, cx.Errf(cx.KindUpstream, "malformed sample timestamp")
	}
	if err := json.Unmarshal(sm[1], &val); err != nil {
		return time.Time{}, nil, cx.Errf(cx.KindUpstream, "malformed sample value")
	}
	f, err := strconv.ParseFloat(val, 64)
	if err != nil {
		return time.Time{}, nil, cx.Errf(cx.KindUpstream, "malformed sample value %q", val)
	}
	t := time.Unix(0, int64(math.Round(sec*1000))*int64(time.Millisecond))
	return t, cx.FiniteOrNil(f), nil
}

func toFrames(data json.RawMessage, maxSeries, maxPoints int) ([]connector.Frame, bool, error) {
	var d struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, false, cx.Errf(cx.KindUpstream, "unexpected data shape")
	}
	truncated := false
	switch d.ResultType {
	case "scalar", "string":
		var sm sample
		if err := json.Unmarshal(d.Result, &sm); err != nil {
			return nil, false, cx.Errf(cx.KindUpstream, "malformed %s result", d.ResultType)
		}
		if d.ResultType == "string" {
			var sec float64
			var str string
			_ = json.Unmarshal(sm[0], &sec)
			_ = json.Unmarshal(sm[1], &str)
			return []connector.Frame{{Fields: []connector.Field{{Name: "time", Type: connector.TypeTime}, {Name: "value", Type: connector.TypeString}},
				Values: [][]any{{cx.RFC3339(time.Unix(int64(sec), 0))}, {str}}}}, false, nil
		}
		t, v, err := parseSample(sm)
		if err != nil {
			return nil, false, err
		}
		return []connector.Frame{{Fields: []connector.Field{{Name: "time", Type: connector.TypeTime}, {Name: "value", Type: connector.TypeNumber}},
			Values: [][]any{{cx.RFC3339(t)}, {v}}}}, false, nil
	case "vector", "matrix":
		var items []vecItem
		if err := json.Unmarshal(d.Result, &items); err != nil {
			return nil, false, cx.Errf(cx.KindUpstream, "malformed %s result", d.ResultType)
		}
		if len(items) > maxSeries {
			items, truncated = items[:maxSeries], true
		}
		frames := make([]connector.Frame, 0, len(items))
		for _, it := range items {
			samples := it.Values
			if it.Value != nil {
				samples = []sample{*it.Value}
			}
			if len(samples) > maxPoints {
				samples, truncated = samples[:maxPoints], true
			}
			times, vals := make([]any, len(samples)), make([]any, len(samples))
			for i, sm := range samples {
				t, v, err := parseSample(sm)
				if err != nil {
					return nil, false, err
				}
				times[i], vals[i] = cx.RFC3339(t), v
			}
			labels := map[string]string{}
			for k, v := range it.Metric {
				labels[k] = v
			}
			frames = append(frames, connector.Frame{
				Name: seriesName(it.Metric),
				Fields: []connector.Field{{Name: "time", Type: connector.TypeTime},
					{Name: "value", Type: connector.TypeNumber, Labels: labels}},
				Values: [][]any{times, vals},
			})
		}
		return frames, truncated, nil
	}
	return nil, false, cx.Errf(cx.KindUpstream, "unsupported resultType %q", d.ResultType)
}

// seriesName renders name{k="v",...} like Prometheus does.
func seriesName(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		if k != "__name__" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + strconv.Quote(m[k])
	}
	if len(parts) == 0 {
		return m["__name__"]
	}
	return m["__name__"] + "{" + strings.Join(parts, ",") + "}"
}

// ---- metadata queries ----

func (c *Connector) runMeta(ctx context.Context, s *session, q query, req connector.Request, maxRows int) ([]connector.Frame, error) {
	form := url.Values{}
	for _, m := range q.Match {
		form.Add("match[]", m)
	}
	from, to := req.From, req.To
	if from.IsZero() && q.Start != "" {
		t, err := parseTime(q.Start)
		if err != nil {
			return nil, err
		}
		from = t
	}
	if to.IsZero() && q.End != "" {
		t, err := parseTime(q.End)
		if err != nil {
			return nil, err
		}
		to = t
	}
	if !from.IsZero() {
		form.Set("start", ts(from))
	}
	if !to.IsZero() {
		form.Set("end", ts(to))
	}
	var pr *promResp
	var err error
	switch q.Type {
	case "labels":
		pr, err = s.call(ctx, http.MethodPost, "/api/v1/labels", form)
	case "labelValues":
		pr, err = s.call(ctx, http.MethodGet, "/api/v1/label/"+url.PathEscape(q.Label)+"/values", form)
	case "series":
		pr, err = s.call(ctx, http.MethodPost, "/api/v1/series", form)
	}
	if err != nil {
		return nil, err
	}
	meta := connector.Meta{ExecutedQuery: q.Type, RowLimit: maxRows, Warnings: pr.Warnings}
	if q.Type == "series" {
		var sets []map[string]string
		if err := json.Unmarshal(pr.Data, &sets); err != nil {
			return nil, cx.Errf(cx.KindUpstream, "unexpected series shape")
		}
		if len(sets) > maxRows {
			sets, meta.Truncated = sets[:maxRows], true
		}
		seen := map[string]bool{}
		var names []string
		for _, st := range sets {
			for k := range st {
				if !seen[k] {
					seen[k] = true
					names = append(names, k)
				}
			}
		}
		sort.Strings(names)
		f := connector.Frame{Meta: meta}
		for _, n := range names {
			col := make([]any, len(sets))
			for i, st := range sets {
				if v, ok := st[n]; ok {
					col[i] = v
				}
			}
			f.Fields = append(f.Fields, connector.Field{Name: n, Type: connector.TypeString})
			f.Values = append(f.Values, col)
		}
		if f.Fields == nil {
			f.Fields, f.Values = []connector.Field{}, [][]any{}
		}
		return []connector.Frame{f}, nil
	}
	var names []string
	if err := json.Unmarshal(pr.Data, &names); err != nil {
		return nil, cx.Errf(cx.KindUpstream, "unexpected %s shape", q.Type)
	}
	if len(names) > maxRows {
		names, meta.Truncated = names[:maxRows], true
	}
	col := make([]any, len(names))
	for i, n := range names {
		col[i] = n
	}
	name := "label"
	if q.Type == "labelValues" {
		name = "value"
	}
	return []connector.Frame{{Name: q.Type, Fields: []connector.Field{{Name: name, Type: connector.TypeString}}, Values: [][]any{col}, Meta: meta}}, nil
}
