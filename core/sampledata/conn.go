package sampledata

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/connector/opensearch"
)

// MarkerName is the marker every sample object carries (index _meta key, table comment prefix, series label).
const MarkerName = "nebula-sample"

// ExtensionID names the owner stored in the markers. It is deliberately not an extension id: core must not name one.
const ExtensionID = "sample-data"

func regexpMatch(pattern, v string) bool {
	if pattern == "" {
		return true
	}
	return regexp.MustCompile(pattern).MatchString(v)
}

// Conn is the connection to one datastore. It is built from one datasource (and, for writes, optionally from a
// second datasource that holds the write credentials, see docs/SAMPLE-DATA.md). Secrets live here only in memory
// and are never printed: Conn has no String method and errors never include request headers.
type Conn struct {
	BaseURL     string // no credentials, no query; a path prefix is allowed
	Username    string
	Password    string
	BearerToken string
	APIKey      string
	CAPEM       string
	Narrow      []netip.Prefix // the datasource's allowedAddressRanges (can only narrow the operator policy)
	Timeout     time.Duration
	// Sign, when set, signs each request (SigV4 for an OpenSearch domain or Serverless collection; the code is the connector's, not a copy).
	// Precheck runs the operator gates of the server's own AWS identity before any request. Aoss marks a Serverless collection (it offers a
	// subset of the API); NoLocal refuses local addresses whatever the operator allowed.
	Sign     func(ctx context.Context, req *http.Request, body []byte) error
	Precheck func(ctx context.Context) error
	Aoss     bool
	NoLocal  bool
	// HTTP replaces the SSRF guarded client. Tests only.
	HTTP *http.Client
}

// Redacted is a log safe description.
func (c Conn) Redacted() string { return c.BaseURL }

func (c Conn) client() (*http.Client, error) {
	if c.HTTP != nil {
		return c.HTTP, nil
	}
	cl := netguard.NewClient(netguard.Options{Narrow: c.Narrow, Timeout: c.Timeout, NoLocal: c.NoLocal})
	if c.CAPEM != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(c.CAPEM)) {
			return nil, errors.New("tlsCaPem contains no valid certificate")
		}
		if tr, ok := cl.Transport.(*http.Transport); ok {
			tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
		}
	}
	return cl, nil
}

// Response of Do.
type Response struct {
	Status int
	Body   []byte
}

const maxResponse = 16 << 20

// Do sends one request through the SSRF guard. path is appended to BaseURL.
func (c Conn) Do(ctx context.Context, method, path string, query url.Values, body []byte, hdr map[string]string) (*Response, error) {
	cl, err := c.client()
	if err != nil {
		return nil, err
	}
	u := strings.TrimRight(c.BaseURL, "/") + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	switch {
	case c.Sign != nil:
		if err := c.Sign(ctx, req, body); err != nil {
			return nil, err
		}
	case c.APIKey != "":
		req.Header.Set("Authorization", "ApiKey "+c.APIKey)
	case c.BearerToken != "":
		req.Header.Set("Authorization", "Bearer "+c.BearerToken)
	case c.Username != "" && c.Password != "":
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(c.Username+":"+c.Password)))
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, scrub(netguard.PlainErr(err), c))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return nil, fmt.Errorf("%s %s: reading response: %w", method, path, scrub(err, c))
	}
	return &Response{Status: resp.StatusCode, Body: b}, nil
}

// OK fails unless the response is 2xx; the message carries a short, secret free excerpt of the body.
func (r *Response) OK(what string, c Conn) error {
	if r.Status/100 == 2 {
		return nil
	}
	return &HTTPError{What: what, Status: r.Status, Excerpt: scrubStr(excerpt(r.Body), c), Aoss: c.Aoss}
}

// HTTPError is an upstream refusal.
type HTTPError struct {
	What    string
	Status  int
	Excerpt string
	Aoss    bool
}

func (e *HTTPError) Error() string {
	hint := ""
	if e.Aoss && (e.Status == 401 || e.Status == 403) {
		hint = " (OpenSearch Serverless allows a request only when a data access policy lists the signing identity for this collection and index with write permission, and a network policy lets this server in; set writeDatasourceId to a datasource that signs with a role that can write)"
	} else if e.Status == 401 || e.Status == 403 {
		hint = " (the credentials may lack write permission: set writeDatasourceId to a datasource with a write capable credential)"
	}
	return fmt.Sprintf("%s: HTTP %d: %s%s", e.What, e.Status, e.Excerpt, hint)
}

func excerpt(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

func scrubStr(s string, c Conn) string {
	for _, v := range []string{c.Password, c.BearerToken, c.APIKey} {
		if len(v) >= 3 {
			s = strings.ReplaceAll(s, v, "[redacted]")
		}
	}
	return s
}

func scrub(err error, c Conn) error { return errors.New(scrubStr(err.Error(), c)) }

// ConnFromDatasource builds the connection from a datasource's stored config and decrypted secrets (the shapes of
// the opensearch, prometheus and clickhouse connectors). Auth modes a sink cannot use are refused with a clear
// message instead of being ignored.
func ConnFromDatasource(typ string, cfg json.RawMessage, sec map[string]string) (Conn, error) {
	var c struct {
		BaseURL, URL, AuthType, Username, TLSCaPem string
		TLSInsecureSkipVerify                      bool
		AllowedAddressRanges                       []string
		TimeoutSeconds                             int
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(cfg, &raw); err != nil {
		return Conn{}, errors.New("datasource config is not a JSON object")
	}
	str := func(k string) string {
		var s string
		json.Unmarshal(raw[k], &s)
		return s
	}
	c.BaseURL, c.URL, c.AuthType, c.Username, c.TLSCaPem = str("baseUrl"), str("url"), str("authType"), str("username"), str("tlsCaPem")
	json.Unmarshal(raw["tlsInsecureSkipVerify"], &c.TLSInsecureSkipVerify)
	json.Unmarshal(raw["allowedAddressRanges"], &c.AllowedAddressRanges)
	json.Unmarshal(raw["timeoutSeconds"], &c.TimeoutSeconds)
	out := Conn{BaseURL: c.BaseURL, CAPEM: c.TLSCaPem, Timeout: 60 * time.Second}
	if typ == "clickhouse" {
		out.BaseURL = c.URL
		if c.Username == "" {
			c.Username = "default"
		}
	}
	u, err := url.Parse(out.BaseURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" {
		return Conn{}, errors.New("datasource has no usable http(s) base URL")
	}
	if c.TLSInsecureSkipVerify {
		return Conn{}, errors.New("datasources with tlsInsecureSkipVerify are not supported by sample data: install the CA in tlsCaPem")
	}
	if len(c.AllowedAddressRanges) > 0 {
		if out.Narrow, err = netguard.ParseRanges(c.AllowedAddressRanges); err != nil {
			return Conn{}, fmt.Errorf("allowedAddressRanges: %w", err)
		}
	}
	switch typ {
	case "opensearch":
		switch c.AuthType {
		case "", "none":
		case "basic":
			out.Username, out.Password = c.Username, sec["password"]
		case "apiKey":
			out.APIKey = sec["apiKey"]
		case "sigv4":
			wa, err := opensearch.Default().WriteAuth(cfg, sec)
			if err != nil {
				return Conn{}, err
			}
			out.Sign, out.Precheck, out.Aoss, out.NoLocal = wa.Sign, wa.Check, wa.Aoss(), wa.NoLocal()
		default:
			return Conn{}, fmt.Errorf("authType %q is not supported for writing sample data (use none, basic, apiKey or sigv4)", c.AuthType)
		}
	case "prometheus":
		switch c.AuthType {
		case "", "none":
		case "basic":
			out.Username, out.Password = c.Username, sec["password"]
		case "bearer":
			out.BearerToken = sec["bearerToken"]
		default:
			return Conn{}, fmt.Errorf("authType %q is not supported for writing sample data", c.AuthType)
		}
	case "clickhouse":
		out.Username, out.Password = c.Username, sec["password"]
	default:
		return Conn{}, fmt.Errorf("datasource type %q has no sample data sink", typ)
	}
	if c.TimeoutSeconds > 0 {
		out.Timeout = time.Duration(c.TimeoutSeconds) * time.Second
	}
	return out, nil
}

// SameEndpoint reports whether two connections point at the same server (scheme, host, port and path), which is what a
// separate write credential must match: it may only change who writes, never where. The port counts: two sources on one host with
// different ports are different servers. A default port written out (https://h:443) equals the one left out (https://h).
func SameEndpoint(a, b Conn) bool {
	ua, e1 := url.Parse(a.BaseURL)
	ub, e2 := url.Parse(b.BaseURL)
	if e1 != nil || e2 != nil {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Hostname(), ub.Hostname()) && portOf(ua) == portOf(ub) && strings.TrimRight(ua.Path, "/") == strings.TrimRight(ub.Path, "/")
}

// portOf is the port of a URL, the scheme's default when it is not written.
func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}
