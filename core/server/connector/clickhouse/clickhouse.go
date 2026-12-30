// Package clickhouse is a read-only ClickHouse connector over the HTTP interface (no driver dependency).
package clickhouse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/netguard"
)

const (
	defaultRows      = 1000
	hardRowCap       = 100000
	defaultExecSecs  = 30
	maxExecSecs      = 300
	maxResponseBytes = 64 << 20
	maxResultBytes   = 64 << 20
)

func init() { connector.Register(New()) }

// Connector implements connector.Connector. A custom HTTP client may be injected for tests.
type Connector struct {
	// client overrides the SSRF-guarded client (tests only).
	client *http.Client
}

func New() *Connector { return &Connector{} }

func (*Connector) Type() string  { return "clickhouse" }
func (*Connector) Title() string { return "ClickHouse" }

// Capabilities and QueryLanguages describe the type to GET /v1/datasource-types and the query router.
func (*Connector) Capabilities() []string   { return []string{"logs", "metrics", "traces"} }
func (*Connector) QueryLanguages() []string { return []string{"sql"} }

func (*Connector) ConfigSchema() json.RawMessage {
	return json.RawMessage(`{
 "$schema":"https://json-schema.org/draft/2020-12/schema",
 "type":"object","additionalProperties":false,"required":["url"],
 "properties":{
  "url":{"type":"string","format":"uri","description":"Base URL of the ClickHouse HTTP interface, e.g. https://ch.example.com:8443. No credentials in the URL."},
  "database":{"type":"string","description":"Default database."},
  "username":{"type":"string","default":"default"},
  "maxExecutionTimeSeconds":{"type":"integer","minimum":1,"maximum":300,"default":30},
  "maxRows":{"type":"integer","minimum":1,"maximum":100000,"default":100000,"description":"Upper bound on rows per query for this datasource."},
  "allowLoopback":{"type":"boolean","default":false,"description":"Deprecated and ignored: what a datasource may reach is set by the operator (connectors.allowed_address_ranges), never by the datasource."}
 }}`)
}

func (*Connector) SecretsSchema() json.RawMessage {
	return json.RawMessage(`{
 "$schema":"https://json-schema.org/draft/2020-12/schema",
 "type":"object","additionalProperties":false,
 "properties":{"password":{"type":"string","description":"Basic-auth password."}}}`)
}

func (*Connector) QuerySchema() json.RawMessage {
	return json.RawMessage(`{
 "$schema":"https://json-schema.org/draft/2020-12/schema",
 "type":"object","additionalProperties":false,
 "oneOf":[{"required":["sql"]},{"required":["discover"]}],
 "properties":{
  "sql":{"type":"string","minLength":1,"description":"One read-only statement: SELECT, WITH, SHOW, DESCRIBE or EXPLAIN. Bind values with {name:Type} placeholders and the params object. {from:DateTime64(3)} and {to:DateTime64(3)} are bound from the request time range. Do not add a FORMAT clause."},
  "params":{"type":"object","additionalProperties":{"type":["string","number","boolean"]},"description":"Values for {name:Type} placeholders."},
  "database":{"type":"string","description":"Database override (also the filter for discover=tables|columns)."},
  "discover":{"enum":["databases","tables","columns"],"description":"Built-in schema discovery instead of sql. tables needs database (or the default); columns also needs table."},
  "table":{"type":"string","description":"Table for discover=columns."}
 }}`)
}

type config struct {
	URL           string `json:"url"`
	Database      string `json:"database"`
	Username      string `json:"username"`
	MaxExecSecs   int    `json:"maxExecutionTimeSeconds"`
	MaxRows       int    `json:"maxRows"`
	AllowLoopback bool   `json:"allowLoopback"`
}

type query struct {
	SQL      string         `json:"sql"`
	Params   map[string]any `json:"params"`
	Database string         `json:"database"`
	Discover string         `json:"discover"`
	Table    string         `json:"table"`
}

var reParamName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

func parseConfig(in connector.Instance) (config, *url.URL, error) {
	var c config
	if err := json.Unmarshal(in.Config, &c); err != nil {
		return c, nil, apierr.Validation("invalid clickhouse config", "Check the config against the connector's ConfigSchema.")
	}
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return c, nil, apierr.Validation("config.url must be an http(s) URL", "Example: https://ch.example.com:8443")
	}
	if u.User != nil {
		return c, nil, apierr.Validation("config.url must not contain credentials", "Put the user in config.username and the password in secrets.password.")
	}
	if c.MaxExecSecs <= 0 {
		c.MaxExecSecs = defaultExecSecs
	}
	if c.MaxExecSecs > maxExecSecs {
		c.MaxExecSecs = maxExecSecs
	}
	if c.MaxRows <= 0 || c.MaxRows > hardRowCap {
		c.MaxRows = hardRowCap
	}
	if c.Username == "" {
		c.Username = "default"
	}
	return c, u, nil
}

func (c *Connector) httpClient(cfg config) *http.Client {
	if c.client != nil {
		return c.client
	}
	return netguard.NewClient(netguard.Options{
		Timeout: time.Duration(cfg.MaxExecSecs+15) * time.Second,
	})
}

func (c *Connector) Test(ctx context.Context, in connector.Instance) error {
	_, err := c.Query(ctx, in, connector.Request{Query: json.RawMessage(`{"sql":"SELECT 1"}`), MaxRows: 1})
	return err
}

func (c *Connector) Query(ctx context.Context, in connector.Instance, req connector.Request) ([]connector.Frame, error) {
	cfg, base, err := parseConfig(in)
	if err != nil {
		return nil, err
	}
	var q query
	dec := json.NewDecoder(bytes.NewReader(req.Query))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		return nil, apierr.Validation("invalid query: "+err.Error(), "Check the query against the connector's QuerySchema.")
	}
	sql, params, err := resolveStatement(q, cfg)
	if err != nil {
		return nil, err
	}
	stmt, err := validateReadOnly(sql)
	if err != nil {
		return nil, apierr.New(http.StatusUnprocessableEntity, "query_not_read_only", err.Error(),
			"Connectors are read-only: send a single SELECT, WITH, SHOW, DESCRIBE or EXPLAIN statement.")
	}

	limit := req.MaxRows
	if limit <= 0 {
		limit = defaultRows
	}
	if limit > cfg.MaxRows {
		limit = cfg.MaxRows
	}

	vals := url.Values{}
	if db := firstNonEmpty(q.Database, cfg.Database); db != "" {
		vals.Set("database", db)
	}
	ptypes, perr := placeholderTypes(stmt)
	if perr != nil {
		return nil, apierr.Validation(perr.Error(), "Use one type for a parameter name, or two names.")
	}
	for k, v := range params {
		if !reParamName.MatchString(k) {
			return nil, apierr.Validation("invalid parameter name "+strconv.Quote(k), "Use letters, digits and underscore.")
		}
		s, err := paramString(v)
		if err != nil {
			return nil, apierr.Validation("parameter "+k+": "+err.Error(), "Use string, number or boolean values.")
		}
		vals.Set("param_"+k, paramWire(ptypes, k, s))
	}
	if !req.From.IsZero() && strings.Contains(stmt, "{from:") && vals.Get("param_from") == "" {
		vals.Set("param_from", req.From.UTC().Format("2006-01-02 15:04:05.000"))
	}
	if !req.To.IsZero() && strings.Contains(stmt, "{to:") && vals.Get("param_to") == "" {
		vals.Set("param_to", req.To.UTC().Format("2006-01-02 15:04:05.000"))
	}
	// Settings. readonly=1 makes the server reject any write or DDL regardless of the client-side check.
	vals.Set("readonly", "1")
	vals.Set("max_execution_time", strconv.Itoa(cfg.MaxExecSecs))
	vals.Set("max_result_rows", strconv.Itoa(limit+1))
	vals.Set("result_overflow_mode", "break")
	vals.Set("max_result_bytes", strconv.Itoa(maxResultBytes))
	vals.Set("output_format_json_quote_64bit_integers", "0")
	vals.Set("output_format_json_quote_decimals", "0")

	u := *base
	u.RawQuery = vals.Encode()
	body := stmt + "\nFORMAT JSONCompact"

	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.MaxExecSecs+10)*time.Second)
	defer cancel()
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(body))
	if err != nil {
		return nil, apierr.Validation("invalid url", "")
	}
	hreq.Header.Set("Content-Type", "text/plain; charset=utf-8")
	hreq.Header.Set("Accept", "application/json")
	if pw := in.Secrets["password"]; pw != "" || cfg.Username != "default" {
		hreq.SetBasicAuth(cfg.Username, pw)
	}

	start := time.Now()
	resp, err := c.httpClient(cfg).Do(hreq)
	if err != nil {
		return nil, mapTransportError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, mapHTTPError(resp.StatusCode, string(b))
	}

	frame, err := parseJSONCompact(io.LimitReader(resp.Body, maxResponseBytes+1), limit)
	if err != nil {
		var ae *apierr.Error
		if errors.As(err, &ae) {
			return nil, ae
		}
		return nil, apierr.New(http.StatusBadGateway, "datasource_bad_response", "ClickHouse returned an unparsable response: "+err.Error(), "Check the URL points at the ClickHouse HTTP interface.")
	}
	frame.Name = "result"
	frame.Meta.ExecutedQuery = stmt
	frame.Meta.RowLimit = limit
	frame.Meta.DurationMs = time.Since(start).Milliseconds()
	if frame.Meta.Truncated {
		frame.Meta.Warnings = append(frame.Meta.Warnings, fmt.Sprintf("result truncated to %d rows", limit))
	}
	return []connector.Frame{frame}, nil
}

func resolveStatement(q query, cfg config) (string, map[string]any, error) {
	switch q.Discover {
	case "":
		if strings.TrimSpace(q.SQL) == "" {
			return "", nil, apierr.Validation("query.sql or query.discover is required", "")
		}
		return q.SQL, q.Params, nil
	case "databases":
		return "SELECT name FROM system.databases ORDER BY name", nil, nil
	case "tables":
		db := firstNonEmpty(q.Database, cfg.Database)
		if db == "" {
			return "", nil, apierr.Validation("discover=tables needs query.database or config.database", "")
		}
		return "SELECT name, engine, total_rows, total_bytes FROM system.tables WHERE database = {db:String} ORDER BY name",
			map[string]any{"db": db}, nil
	case "columns":
		db := firstNonEmpty(q.Database, cfg.Database)
		if db == "" || q.Table == "" {
			return "", nil, apierr.Validation("discover=columns needs database and table", "")
		}
		return "SELECT name, type, default_kind, comment FROM system.columns WHERE database = {db:String} AND table = {tbl:String} ORDER BY position",
			map[string]any{"db": db, "tbl": q.Table}, nil
	}
	return "", nil, apierr.Validation("unknown discover kind "+strconv.Quote(q.Discover), "Use databases, tables or columns.")
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

// paramWire is the text of a query parameter as it travels in the HTTP query string. ClickHouse reads the value of a scalar
// parameter in the escaped (TabSeparated) text form of its type, so a backslash starts an escape sequence ("a\\b" arrives as
// a, backspace) and a raw tab or line break ends the value. The value is escaped here, once, so the string the caller gave is
// the string the database binds (M8.11, pass 132). An Array, Tuple, Map or Nested parameter holds a literal the caller already wrote
// with its own escapes (the language layer's multi value variables), so it is sent as it is. types comes from placeholderTypes: the
// type is taken only from a placeholder that is outside quotes and comments (R133-03).
func paramWire(types map[string]string, name, v string) string {
	if !strings.ContainsAny(v, "\\\t\n\r\x00") {
		return v
	}
	t := types[name]
	if strings.HasPrefix(t, "Array(") || strings.HasPrefix(t, "Tuple(") || strings.HasPrefix(t, "Map(") || strings.HasPrefix(t, "Nested(") {
		return v
	}
	return strings.NewReplacer("\\", "\\\\", "\t", "\\t", "\n", "\\n", "\r", "\\r", "\x00", "\\0").Replace(v)
}

func paramString(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return x, nil
	case bool:
		return strconv.FormatBool(x), nil
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), nil
	case json.Number:
		return x.String(), nil
	}
	return "", errors.New("unsupported value type")
}

// parseJSONCompact streams a JSONCompact document, keeping at most limit rows.
func parseJSONCompact(r io.Reader, limit int) (connector.Frame, error) {
	var f connector.Frame
	dec := json.NewDecoder(r)
	dec.UseNumber()
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return f, errors.New("expected JSON object")
	}
	var types []string
	var rows [][]any
	truncated := false
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return f, tooLarge(err)
		}
		key, _ := kt.(string)
		switch key {
		case "meta":
			var meta []struct{ Name, Type string }
			if err := dec.Decode(&meta); err != nil {
				return f, tooLarge(err)
			}
			for _, m := range meta {
				types = append(types, m.Type)
				f.Fields = append(f.Fields, connector.Field{Name: m.Name, Type: mapType(m.Type)})
			}
		case "data":
			if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
				return f, errors.New("data is not an array")
			}
			for dec.More() {
				var row []any
				if err := dec.Decode(&row); err != nil {
					return f, tooLarge(err)
				}
				if len(rows) >= limit {
					truncated = true
					// keep draining so the connection can be reused, but stop storing
					continue
				}
				rows = append(rows, row)
			}
			if _, err := dec.Token(); err != nil {
				return f, tooLarge(err)
			}
		default:
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return f, tooLarge(err)
			}
		}
	}
	if len(f.Fields) == 0 {
		return f, errors.New("response has no meta")
	}
	f.Values = make([][]any, len(f.Fields))
	for i := range f.Values {
		f.Values[i] = make([]any, 0, len(rows))
	}
	for _, row := range rows {
		if len(row) != len(f.Fields) {
			return f, errors.New("row width does not match meta")
		}
		for i, v := range row {
			f.Values[i] = append(f.Values[i], convert(types[i], f.Fields[i].Type, v))
		}
	}
	f.Meta.Truncated = truncated
	return f, nil
}

func tooLarge(err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return apierr.New(http.StatusUnprocessableEntity, "result_too_large",
			"the result exceeds the response size cap or was cut off", "Select fewer columns, aggregate, or add a LIMIT.")
	}
	return err
}

func mapTransportError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, netguard.ErrBlocked):
		return apierr.Forbidden("datasource_address_blocked", "the datasource address is not allowed",
			"Link-local and metadata addresses are always blocked; an operator can allow a range with connectors.allowed_address_ranges.")
	case errors.Is(err, context.DeadlineExceeded), ctx.Err() == context.DeadlineExceeded:
		return apierr.New(http.StatusGatewayTimeout, "datasource_timeout", "ClickHouse did not answer in time", "Narrow the query or raise maxExecutionTimeSeconds.")
	case errors.Is(err, context.Canceled):
		return apierr.New(499, "canceled", "request canceled", "")
	}
	var ue *url.Error
	if errors.As(err, &ue) && ue.Timeout() {
		return apierr.New(http.StatusGatewayTimeout, "datasource_timeout", "ClickHouse did not answer in time", "")
	}
	return apierr.New(http.StatusBadGateway, "datasource_unreachable", "cannot reach ClickHouse", "Check config.url, network access and TLS settings.")
}

var reCode = regexp.MustCompile(`Code: (\d+)\.`)

// mapHTTPError maps a ClickHouse error response (HTTP status plus "Code: N. DB::Exception: ...") to apierr.
func mapHTTPError(status int, body string) error {
	msg := strings.TrimSpace(body)
	if i := strings.IndexByte(msg, '\n'); i > 0 {
		msg = msg[:i]
	}
	if len(msg) > 300 {
		msg = msg[:300] + "..."
	}
	code := 0
	if m := reCode.FindStringSubmatch(body); m != nil {
		code, _ = strconv.Atoi(m[1])
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden || code == 516 || code == 497:
		return apierr.New(http.StatusBadGateway, "datasource_auth_failed", "ClickHouse rejected the credentials or permissions: "+msg,
			"Check config.username and secrets.password, and that the user may read the table.")
	case code == 159: // TIMEOUT_EXCEEDED
		return apierr.New(http.StatusGatewayTimeout, "datasource_timeout", msg, "Narrow the query or raise maxExecutionTimeSeconds.")
	case code == 164: // READONLY
		return apierr.New(http.StatusUnprocessableEntity, "query_not_read_only", msg, "Only read statements are allowed.")
	case code == 241 || code == 396 || code == 158: // memory, result limits
		return apierr.New(http.StatusUnprocessableEntity, "query_resource_limit", msg, "Aggregate or filter more, or add a LIMIT.")
	case code == 60 || code == 81 || code == 47 || code == 62 || code == 46 || code == 43 || code == 36 || code == 53 || status == http.StatusBadRequest || status == http.StatusNotFound:
		return apierr.New(http.StatusUnprocessableEntity, "query_invalid", msg, "Fix the statement (use discover=tables|columns to see the schema).")
	case status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable:
		return apierr.New(http.StatusServiceUnavailable, "datasource_busy", "ClickHouse is overloaded: "+msg, "Retry later.")
	}
	return apierr.New(http.StatusBadGateway, "datasource_error", fmt.Sprintf("ClickHouse returned HTTP %d: %s", status, msg), "")
}
