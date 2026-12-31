// Package opensearch is the OpenSearch and Elasticsearch connector: search DSL, SQL/PPL, index and
// mapping discovery. It is read-only: only _search, _sql, _ppl, _mapping and _cat reads are issued
// (scroll contexts it opened are cleared with a DELETE).
package opensearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/internal/cx"
	"nebula.dev/nebula/core/server/connector/netguard"
)

const (
	typeID         = "opensearch"
	defaultLimit   = 100
	defaultMaxRows = 10000
	hardMaxRows    = 100000
)

// std is the connector registered in production; other callers that sign for a datasource (the sample data writer) use it, so there is one
// credential cache and one set of rules.
var std = New(Options{})

func init() { connector.Register(std) }

// Default is the connector registered with the server.
func Default() *Connector { return std }

// Options are code-level knobs, not part of the stored config.
type Options struct {
	// AllowLoopback permits 127.0.0.0/8 and ::1 (tests only; production opts in via config.allowedAddressRanges).
	AllowLoopback bool
	Now           func() time.Time
	// AWS replaces the sources of the server's AWS identity (tests only).
	AWS *AWSEnv
	// Resolve answers a host name with the address to dial (tests only), so a test can stand for DNS.
	Resolve func(host string) (string, bool)
}

type Connector struct {
	opt              Options
	creds            *credCache
	cfgS, secS, qryS *cx.Schema
}

func New(o Options) *Connector {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Connector{opt: o, creds: &credCache{}, cfgS: cx.NewSchema(configSchema), secS: cx.NewSchema(secretsSchema), qryS: cx.NewSchema(querySchema)}
}

func (c *Connector) Type() string                   { return typeID }
func (c *Connector) Title() string                  { return "OpenSearch / Elasticsearch" }
func (c *Connector) ConfigSchema() json.RawMessage  { return c.cfgS.Raw }
func (c *Connector) SecretsSchema() json.RawMessage { return c.secS.Raw }
func (c *Connector) QuerySchema() json.RawMessage   { return c.qryS.Raw }

// Capabilities and QueryLanguages describe the type to GET /v1/datasource-types and the query router.
func (c *Connector) Capabilities() []string   { return []string{"logs", "traces"} }
func (c *Connector) QueryLanguages() []string { return []string{"ppl", "sql"} }

type config struct {
	BaseURL               string   `json:"baseUrl"`
	Flavor                string   `json:"flavor"`
	AuthType              string   `json:"authType"`
	Username              string   `json:"username"`
	Region                string   `json:"region"`
	Service               string   `json:"service"`
	AWSCredentials        string   `json:"awsCredentials"`
	AWSIdentityLabel      string   `json:"awsIdentityLabel"`
	TimeoutSeconds        int      `json:"timeoutSeconds"`
	PageSize              int      `json:"pageSize"`
	MaxResponseBytes      int64    `json:"maxResponseBytes"`
	TLSCaPem              string   `json:"tlsCaPem"`
	TLSServerName         string   `json:"tlsServerName"`
	TLSInsecureSkipVerify bool     `json:"tlsInsecureSkipVerify"`
	AllowedAddressRanges  []string `json:"allowedAddressRanges"`
}

type secrets struct {
	Password           string `json:"password"`
	APIKey             string `json:"apiKey"`
	AWSAccessKeyID     string `json:"awsAccessKeyId"`
	AWSSecretAccessKey string `json:"awsSecretAccessKey"`
	AWSSessionToken    string `json:"awsSessionToken"`
	TLSClientCert      string `json:"tlsClientCert"`
	TLSClientKey       string `json:"tlsClientKey"`
}

type query struct {
	Type       string         `json:"type"`
	Index      string         `json:"index"`
	Body       map[string]any `json:"body"`
	Query      string         `json:"query"`
	Pattern    string         `json:"pattern"`
	Limit      *int           `json:"limit"`
	Pagination string         `json:"pagination"`
}

type session struct {
	conn   *Connector
	cfg    config
	sec    secrets
	base   *url.URL
	client *http.Client
	now    func() time.Time
	env    bool // signs with the server's own AWS identity
}

func (c *Connector) open(ctx context.Context, in connector.Instance) (*session, error) {
	s := session{now: c.opt.Now, conn: c}
	if err := c.cfgS.Strict("config", in.Config, &s.cfg); err != nil {
		return nil, err
	}
	secMap := in.Secrets
	if secMap == nil {
		secMap = map[string]string{}
	}
	raw, _ := json.Marshal(secMap)
	if err := c.secS.Strict("secrets", raw, &s.sec); err != nil {
		return nil, err
	}
	if s.cfg.Flavor == "" {
		s.cfg.Flavor = "opensearch"
	}
	if s.cfg.Service == "" {
		s.cfg.Service = "es"
	}
	s.cfg.PageSize = cx.Clamp(s.cfg.PageSize, 1000, 10000)
	if s.cfg.MaxResponseBytes == 0 {
		s.cfg.MaxResponseBytes = 32 << 20
	}
	switch s.cfg.AuthType {
	case "basic":
		if s.sec.Password == "" {
			return nil, cx.Errf(cx.KindBadRequest, "authType basic needs the password secret")
		}
	case "apiKey":
		if s.sec.APIKey == "" {
			return nil, cx.Errf(cx.KindBadRequest, "authType apiKey needs the apiKey secret")
		}
	case "sigv4":
		if s.cfg.AWSCredentials == "environment" {
			if err := checkEnvironmentUse(ctx, s.cfg); err != nil { // the operator switch, the workspace, the role's label and the host (p73a)
				return nil, err
			}
			if s.sec.AWSAccessKeyID != "" || s.sec.AWSSecretAccessKey != "" || s.sec.AWSSessionToken != "" {
				return nil, cx.Errf(cx.KindBadRequest, "awsCredentials environment uses the server's own AWS identity: remove the stored AWS keys from this datasource")
			}
		} else if s.sec.AWSAccessKeyID == "" || s.sec.AWSSecretAccessKey == "" {
			return nil, cx.Errf(cx.KindBadRequest, "authType sigv4 needs awsAccessKeyId and awsSecretAccessKey secrets (or awsCredentials environment, when the operator allows it)")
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
	s.env = s.cfg.AuthType == "sigv4" && s.cfg.AWSCredentials == "environment"
	s.client, err = cx.NewClient(cx.NetPolicy{Narrow: ranges, AllowLoopback: c.opt.AllowLoopback, NoLocal: s.env, Resolve: c.opt.Resolve}, cx.TLSOptions{
		CAPEM: s.cfg.TLSCaPem, ServerName: s.cfg.TLSServerName, InsecureSkip: s.cfg.TLSInsecureSkipVerify,
		CertPEM: s.sec.TLSClientCert, KeyPEM: s.sec.TLSClientKey,
	})
	return &s, err
}

// call sends one request (body, when non-nil, is JSON) and returns the decoded successful response.
func (s *session) call(ctx context.Context, method, path string, params url.Values, body any, out any) error {
	u := *s.base
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawQuery = params.Encode()
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return cx.Errf(cx.KindBadRequest, "request body is not serialisable: %v", err)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(payload))
	if err != nil {
		return cx.Errf(cx.KindBadRequest, "bad request: %v", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "nebula-opensearch-connector")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch s.cfg.AuthType {
	case "basic":
		req.SetBasicAuth(s.cfg.Username, s.sec.Password)
	case "apiKey":
		req.Header.Set("Authorization", "ApiKey "+s.sec.APIKey)
	case "sigv4":
		if err := s.sign(ctx, req, payload); err != nil {
			return err
		}
	}
	resp, err := cx.Do(s.client, req, s.cfg.MaxResponseBytes)
	if err != nil {
		return err
	}
	if resp.Status < 200 || resp.Status >= 300 {
		return s.serverlessHint(cx.StatusError(resp, errorDetail(resp.Body)))
	}
	if out == nil {
		return nil
	}
	return cx.DecodeJSON(resp.Body, out)
}

// sign adds the SigV4 signature, after the gates for the server's own identity (the operator switch, the workspace, the role's label and the host
// of the URL that is really sent) have been applied again and before any credential is read.
func (s *session) sign(ctx context.Context, req *http.Request, payload []byte) error {
	cr := awsCreds{s.sec.AWSAccessKeyID, s.sec.AWSSecretAccessKey, s.sec.AWSSessionToken}
	if s.env {
		if err := checkEnvironmentUse(ctx, s.cfg); err != nil {
			return err
		}
		if err := environmentEndpointOK(req.URL, s.cfg.Region, s.cfg.Service, netguard.Platform().AWSEnvironmentHosts); err != nil {
			return err
		}
		var err error
		if cr, err = s.conn.creds.get(ctx, s.conn.opt.AWS, s.cfg.Region); err != nil {
			return err
		}
	}
	signV4(req, payload, s.cfg.Service, s.cfg.Region, cr, s.now())
	return nil
}

// aoss is true for an OpenSearch Serverless collection (SigV4 service aoss).
func (s *session) aoss() bool { return s.cfg.AuthType == "sigv4" && s.cfg.Service == "aoss" }

// unsupportedHere is an upstream answer that, on a collection, usually means "this API is not offered" rather than "your request is wrong".
func unsupportedHere(err error) bool {
	var e *cx.Error
	return errors.As(err, &e) && (e.Status == 400 || e.Status == 404 || e.Status == 405 || e.Status == 501)
}

// serverlessHint adds the plain next step to a refusal from a collection. A collection offers a subset of the OpenSearch API and grants access only
// through a data access policy, so the same 403 or 404 means something different than on a domain. The upstream's own text stays in the message.
func (s *session) serverlessHint(err error) error {
	var e *cx.Error
	if !s.aoss() || !errors.As(err, &e) {
		return err
	}
	switch {
	case e.Status == 401 || e.Status == 403:
		e.Msg += ". OpenSearch Serverless allows a request only when a data access policy lists the signing identity for this collection and index (and a network policy lets this server in); check both in the AWS console"
	case unsupportedHere(err):
		e.Msg += ". OpenSearch Serverless supports a subset of the OpenSearch API; this call may not be available on a collection"
	}
	return e
}

// errorDetail extracts the reason from {"error":{"type","reason","details"}} or {"error":"text"}.
func errorDetail(body []byte) string {
	var e struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil || len(e.Error) == 0 {
		return ""
	}
	var str string
	if json.Unmarshal(e.Error, &str) == nil {
		return str
	}
	var obj struct {
		Type    string `json:"type"`
		Reason  string `json:"reason"`
		Details string `json:"details"`
	}
	if json.Unmarshal(e.Error, &obj) != nil {
		return ""
	}
	out := obj.Type
	if obj.Reason != "" {
		out += ": " + obj.Reason
	}
	if obj.Details != "" && obj.Details != obj.Reason {
		out += " (" + obj.Details + ")"
	}
	return out
}

func (c *Connector) Test(ctx context.Context, in connector.Instance) error {
	s, err := c.open(ctx, in)
	if err != nil {
		return err
	}
	ctx, cancel := cx.Timeout(ctx, s.cfg.TimeoutSeconds, 30, 300)
	defer cancel()
	if s.aoss() {
		return s.testCollection(ctx)
	}
	var info struct {
		Version struct {
			Number string `json:"number"`
		} `json:"version"`
	}
	if err := s.call(ctx, http.MethodGet, "/", nil, nil, &info); err != nil {
		return err
	}
	if info.Version.Number == "" {
		return cx.Errf(cx.KindUpstream, "endpoint answered but does not look like OpenSearch or Elasticsearch")
	}
	return nil
}

// testCollection checks an OpenSearch Serverless collection. A collection has no cluster root (GET / is not offered), so the check is a signed read
// the collection does offer: the index list, then the mappings. Any 2xx proves the endpoint, the signature and the access policy; an empty collection
// answers with an empty list. When neither read is offered the error says so in plain words.
func (s *session) testCollection(ctx context.Context) error {
	var first error
	for _, path := range []string{"/_cat/indices", "/_mapping"} {
		params := url.Values{}
		if path == "/_cat/indices" {
			params.Set("format", "json")
		}
		err := s.call(ctx, http.MethodGet, path, params, nil, nil)
		if err == nil {
			return nil
		}
		if first == nil {
			first = err
		}
		if !unsupportedHere(err) { // a refusal of the credentials or a network error is the answer; only "not offered" tries the next read
			return err
		}
	}
	return first
}

func (c *Connector) Query(ctx context.Context, in connector.Instance, req connector.Request) ([]connector.Frame, error) {
	started := time.Now()
	s, err := c.open(ctx, in)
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
	limit := defaultLimit
	if q.Limit != nil {
		limit = *q.Limit
	}
	if limit > maxRows {
		limit = maxRows
	}
	var frames []connector.Frame
	switch q.Type {
	case "dsl":
		frames, err = s.runDSL(ctx, q, limit, maxRows, req)
	case "sql", "ppl":
		frames, err = s.runSQL(ctx, q, limit, maxRows)
	case "indices":
		frames, err = s.runIndices(ctx, q, maxRows)
	case "mapping":
		frames, err = s.runMapping(ctx, q, maxRows)
	}
	if err != nil {
		return nil, err
	}
	ms := time.Since(started).Milliseconds()
	for i := range frames {
		frames[i].Meta.DurationMs = ms
		frames[i].Meta.RowLimit = maxRows
	}
	return frames, nil
}
