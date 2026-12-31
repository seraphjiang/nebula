// Package s3 is a read-only Amazon S3 (and MinIO/localstack compatible) connector. Requests are signed
// with an in-package AWS SigV4 implementation, so there is no SDK dependency.
//
// Follow-ups (not implemented): Parquet decoding (needs a pure-Go reader dependency), STS AssumeRole
// credentials, and S3 Select.
package s3

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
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
	defaultRows     = 1000
	hardRowCap      = 100000
	defaultMaxBytes = 32 << 20
	hardMaxBytes    = 256 << 20
	maxXMLBytes     = 16 << 20
	maxListKeys     = 10000
)

func init() { connector.Register(New()) }

type Connector struct {
	client *http.Client // test override
	now    func() time.Time
}

func New() *Connector { return &Connector{now: time.Now} }

func (*Connector) Type() string  { return "s3" }
func (*Connector) Title() string { return "Amazon S3" }

func (*Connector) ConfigSchema() json.RawMessage {
	return json.RawMessage(`{
 "$schema":"https://json-schema.org/draft/2020-12/schema",
 "type":"object","additionalProperties":false,
 "properties":{
  "region":{"type":"string","default":"us-east-1"},
  "endpoint":{"type":"string","format":"uri","description":"Custom S3-compatible endpoint (MinIO, localstack). Path-style addressing is used. Omit for AWS."},
  "allowedBuckets":{"type":"array","items":{"type":"string"},"description":"Restrict the datasource to these buckets."},
  "keyPrefix":{"type":"string","description":"Restrict all reads and listings to keys under this prefix."},
  "maxObjectBytes":{"type":"integer","minimum":1024,"maximum":268435456,"default":33554432,"description":"Maximum bytes read (after decompression) per object."},
  "maxRows":{"type":"integer","minimum":1,"maximum":100000,"default":100000},
  "timeoutSeconds":{"type":"integer","minimum":1,"maximum":300,"default":60},
  "allowLoopback":{"type":"boolean","default":false,"description":"Deprecated and ignored: what a datasource may reach is set by the operator (connectors.allowed_address_ranges), never by the datasource."}
 }}`)
}

func (*Connector) SecretsSchema() json.RawMessage {
	return json.RawMessage(`{
 "$schema":"https://json-schema.org/draft/2020-12/schema",
 "type":"object","additionalProperties":false,
 "properties":{
  "accessKeyId":{"type":"string"},
  "secretAccessKey":{"type":"string"},
  "sessionToken":{"type":"string","description":"For temporary (STS) credentials."}
 },
 "description":"Leave both keys empty for anonymous access to public buckets."}`)
}

func (*Connector) QuerySchema() json.RawMessage {
	return json.RawMessage(`{
 "$schema":"https://json-schema.org/draft/2020-12/schema",
 "type":"object","additionalProperties":false,"required":["op"],
 "properties":{
  "op":{"enum":["listBuckets","list","get"]},
  "bucket":{"type":"string"},
  "prefix":{"type":"string","description":"For op=list."},
  "delimiter":{"type":"string","default":"/","description":"For op=list; empty string lists recursively."},
  "key":{"type":"string","description":"For op=get."},
  "format":{"enum":["auto","csv","tsv","json","ndjson","parquet"],"default":"auto","description":"auto uses the key extension. parquet is not supported yet."},
  "compression":{"enum":["auto","none","gzip"],"default":"auto"},
  "csvHeader":{"type":"boolean","default":true},
  "csvDelimiter":{"type":"string","maxLength":1}
 }}`)
}

type config struct {
	Region         string   `json:"region"`
	Endpoint       string   `json:"endpoint"`
	AllowedBuckets []string `json:"allowedBuckets"`
	KeyPrefix      string   `json:"keyPrefix"`
	MaxObjectBytes int64    `json:"maxObjectBytes"`
	MaxRows        int      `json:"maxRows"`
	TimeoutSeconds int      `json:"timeoutSeconds"`
	AllowLoopback  bool     `json:"allowLoopback"`
}

type query struct {
	Op           string  `json:"op"`
	Bucket       string  `json:"bucket"`
	Prefix       string  `json:"prefix"`
	Delimiter    *string `json:"delimiter"`
	Key          string  `json:"key"`
	Format       string  `json:"format"`
	Compression  string  `json:"compression"`
	CSVHeader    *bool   `json:"csvHeader"`
	CSVDelimiter string  `json:"csvDelimiter"`
}

var reRegion = regexp.MustCompile(`^[a-z0-9-]{2,32}$`)

type target struct {
	cfg   config
	base  *url.URL // custom endpoint, nil for AWS
	creds Credentials
}

func parseInstance(in connector.Instance) (*target, error) {
	var c config
	if len(in.Config) > 0 {
		if err := json.Unmarshal(in.Config, &c); err != nil {
			return nil, apierr.Validation("invalid s3 config", "Check the config against the connector's ConfigSchema.")
		}
	}
	if c.Region == "" {
		c.Region = "us-east-1"
	}
	if !reRegion.MatchString(c.Region) {
		return nil, apierr.Validation("invalid region", "Example: us-east-1")
	}
	if c.MaxObjectBytes <= 0 {
		c.MaxObjectBytes = defaultMaxBytes
	}
	if c.MaxObjectBytes > hardMaxBytes {
		c.MaxObjectBytes = hardMaxBytes
	}
	if c.MaxRows <= 0 || c.MaxRows > hardRowCap {
		c.MaxRows = hardRowCap
	}
	if c.TimeoutSeconds <= 0 || c.TimeoutSeconds > 300 {
		c.TimeoutSeconds = 60
	}
	if err := validateKey(c.KeyPrefix, true); err != nil {
		return nil, apierr.Validation("config.keyPrefix: "+err.Error(), "")
	}
	for _, b := range c.AllowedBuckets {
		if err := validateBucket(b); err != nil {
			return nil, apierr.Validation("config.allowedBuckets: "+err.Error(), "")
		}
	}
	t := &target{cfg: c, creds: Credentials{in.Secrets["accessKeyId"], in.Secrets["secretAccessKey"], in.Secrets["sessionToken"]}}
	if (t.creds.AccessKeyID == "") != (t.creds.SecretAccessKey == "") {
		return nil, apierr.Validation("secrets.accessKeyId and secrets.secretAccessKey must be set together", "")
	}
	if c.Endpoint != "" {
		u, err := url.Parse(c.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return nil, apierr.Validation("config.endpoint must be an http(s) URL without credentials", "Example: http://minio.internal:9000")
		}
		u.Path, u.RawQuery, u.Fragment = strings.TrimRight(u.Path, "/"), "", ""
		t.base = u
	}
	return t, nil
}

func (t *target) bucketAllowed(b string) error {
	if err := validateBucket(b); err != nil {
		return apierr.Validation(err.Error(), "Use the bucket name only, not an ARN or URL.")
	}
	if len(t.cfg.AllowedBuckets) == 0 {
		return nil
	}
	for _, a := range t.cfg.AllowedBuckets {
		if a == b {
			return nil
		}
	}
	return apierr.Forbidden("datasource_bucket_not_allowed", "bucket "+b+" is not allowed for this datasource", "Add it to config.allowedBuckets.")
}

func (t *target) prefixAllowed(p string) error {
	if err := validateKey(p, true); err != nil {
		return apierr.Validation(err.Error(), "")
	}
	if !strings.HasPrefix(p, t.cfg.KeyPrefix) {
		return apierr.Forbidden("datasource_prefix_not_allowed", "key is outside the datasource key prefix "+strconv.Quote(t.cfg.KeyPrefix), "Use a key that starts with the configured prefix.")
	}
	return nil
}

// buildURL addresses a bucket/key. AWS uses virtual-hosted style (path style when the bucket has a dot,
// which would break the wildcard certificate); custom endpoints use path style.
func (t *target) buildURL(bucket, key string, q url.Values) *url.URL {
	u := &url.URL{}
	var path string
	switch {
	case t.base != nil:
		*u = *t.base
		path = u.Path + "/"
		if bucket != "" {
			path += bucket + "/" + key
		}
	case bucket != "" && !strings.Contains(bucket, "."):
		u.Scheme, u.Host = "https", bucket+"."+t.awsHost()
		path = "/" + key
	default:
		u.Scheme, u.Host = "https", t.awsHost()
		path = "/"
		if bucket != "" {
			path += bucket + "/" + key
		}
	}
	u.Path = path
	u.RawPath = uriEncode(path, false)
	u.RawQuery = encodeQuery(q)
	return u
}

func (t *target) awsHost() string {
	if t.cfg.Region == "us-east-1" {
		return "s3.amazonaws.com"
	}
	return "s3." + t.cfg.Region + ".amazonaws.com"
}

func encodeQuery(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	parts := make([]string, 0, len(q))
	for k, vs := range q {
		for _, v := range vs {
			parts = append(parts, uriEncode(k, true)+"="+uriEncode(v, true))
		}
	}
	return strings.Join(parts, "&")
}

func (c *Connector) do(ctx context.Context, t *target, u *url.URL) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, apierr.Validation("invalid request url", "")
	}
	req.Header.Set("User-Agent", "nebula-s3-connector")
	if t.creds.AccessKeyID != "" {
		now := time.Now
		if c.now != nil {
			now = c.now
		}
		signer{Creds: t.creds, Region: t.cfg.Region, Service: "s3", S3: true, ContentSHA256Header: true}.Sign(req, emptySHA256, now())
	}
	client := c.client
	if client == nil {
		client = netguard.NewClient(netguard.Options{Timeout: time.Duration(t.cfg.TimeoutSeconds) * time.Second})
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, mapTransportError(ctx, err)
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return nil, mapS3Error(resp.StatusCode, b)
	}
	return resp, nil
}

// MeteredBackend: requests are billed by the provider, so the health probe skips this type unless opted in.
func (*Connector) MeteredBackend() bool { return true }

func (c *Connector) Test(ctx context.Context, in connector.Instance) error {
	t, err := parseInstance(in)
	if err != nil {
		return err
	}
	if len(t.cfg.AllowedBuckets) > 0 {
		q := url.Values{"list-type": {"2"}, "max-keys": {"1"}}
		if t.cfg.KeyPrefix != "" {
			q.Set("prefix", t.cfg.KeyPrefix)
		}
		resp, err := c.do(ctx, t, t.buildURL(t.cfg.AllowedBuckets[0], "", q))
		if err != nil {
			return err
		}
		resp.Body.Close()
		return nil
	}
	resp, err := c.do(ctx, t, t.buildURL("", "", nil))
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func (c *Connector) Query(ctx context.Context, in connector.Instance, req connector.Request) ([]connector.Frame, error) {
	t, err := parseInstance(in)
	if err != nil {
		return nil, err
	}
	var q query
	dec := json.NewDecoder(bytes.NewReader(req.Query))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		return nil, apierr.Validation("invalid query: "+err.Error(), "Check the query against the connector's QuerySchema.")
	}
	limit := req.MaxRows
	if limit <= 0 {
		limit = defaultRows
	}
	if limit > t.cfg.MaxRows {
		limit = t.cfg.MaxRows
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(t.cfg.TimeoutSeconds)*time.Second)
	defer cancel()
	start := time.Now()
	var f connector.Frame
	switch q.Op {
	case "listBuckets":
		f, err = c.listBuckets(ctx, t, limit)
	case "list":
		f, err = c.list(ctx, t, q, limit)
	case "get":
		f, err = c.get(ctx, t, q, limit)
	default:
		err = apierr.Validation("query.op must be listBuckets, list or get", "")
	}
	if err != nil {
		return nil, err
	}
	f.Meta.RowLimit = limit
	f.Meta.DurationMs = time.Since(start).Milliseconds()
	if f.Meta.Truncated {
		f.Meta.Warnings = append(f.Meta.Warnings, fmt.Sprintf("result truncated to %d rows or the byte cap", limit))
	}
	return []connector.Frame{f}, nil
}

type listBucketsResult struct {
	Buckets []struct {
		Name         string `xml:"Name"`
		CreationDate string `xml:"CreationDate"`
	} `xml:"Buckets>Bucket"`
}

func (c *Connector) listBuckets(ctx context.Context, t *target, limit int) (connector.Frame, error) {
	f := connector.Frame{Name: "buckets", Meta: connector.Meta{ExecutedQuery: "ListBuckets"}, Fields: []connector.Field{
		{Name: "name", Type: connector.TypeString}, {Name: "creationDate", Type: connector.TypeTime}}}
	f.Values = [][]any{{}, {}}
	if len(t.cfg.AllowedBuckets) > 0 { // never reveal other buckets
		for _, b := range t.cfg.AllowedBuckets {
			f.Values[0] = append(f.Values[0], b)
			f.Values[1] = append(f.Values[1], nil)
		}
		return f, nil
	}
	resp, err := c.do(ctx, t, t.buildURL("", "", nil))
	if err != nil {
		return f, err
	}
	defer resp.Body.Close()
	var r listBucketsResult
	if err := xml.NewDecoder(io.LimitReader(resp.Body, maxXMLBytes)).Decode(&r); err != nil {
		return f, badResponse(err)
	}
	for i, b := range r.Buckets {
		if i >= limit {
			f.Meta.Truncated = true
			break
		}
		f.Values[0] = append(f.Values[0], b.Name)
		f.Values[1] = append(f.Values[1], b.CreationDate)
	}
	return f, nil
}

type listResult struct {
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
	Contents              []struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
		ETag         string `xml:"ETag"`
		Size         int64  `xml:"Size"`
		StorageClass string `xml:"StorageClass"`
	} `xml:"Contents"`
	CommonPrefixes []struct {
		Prefix string `xml:"Prefix"`
	} `xml:"CommonPrefixes"`
}

func (c *Connector) list(ctx context.Context, t *target, q query, limit int) (connector.Frame, error) {
	f := connector.Frame{Name: "objects", Fields: []connector.Field{
		{Name: "kind", Type: connector.TypeString}, {Name: "key", Type: connector.TypeString},
		{Name: "size", Type: connector.TypeNumber}, {Name: "lastModified", Type: connector.TypeTime},
		{Name: "etag", Type: connector.TypeString}, {Name: "storageClass", Type: connector.TypeString}}}
	f.Values = make([][]any, len(f.Fields))
	if err := t.bucketAllowed(q.Bucket); err != nil {
		return f, err
	}
	prefix := q.Prefix
	if prefix == "" {
		prefix = t.cfg.KeyPrefix
	}
	if err := t.prefixAllowed(prefix); err != nil {
		return f, err
	}
	delim := "/"
	if q.Delimiter != nil {
		delim = *q.Delimiter
	}
	f.Meta.ExecutedQuery = fmt.Sprintf("ListObjectsV2 s3://%s/%s", q.Bucket, prefix)
	if limit > maxListKeys {
		limit = maxListKeys
	}
	add := func(vals ...any) {
		for i, v := range vals {
			f.Values[i] = append(f.Values[i], v)
		}
	}
	token := ""
	for rows := 0; ; {
		qv := url.Values{"list-type": {"2"}, "encoding-type": {"url"}, "max-keys": {strconv.Itoa(min(1000, limit-rows+1))}}
		if prefix != "" {
			qv.Set("prefix", prefix)
		}
		if delim != "" {
			qv.Set("delimiter", delim)
		}
		if token != "" {
			qv.Set("continuation-token", token)
		}
		resp, err := c.do(ctx, t, t.buildURL(q.Bucket, "", qv))
		if err != nil {
			return f, err
		}
		var r listResult
		err = xml.NewDecoder(io.LimitReader(resp.Body, maxXMLBytes)).Decode(&r)
		resp.Body.Close()
		if err != nil {
			return f, badResponse(err)
		}
		for _, p := range r.CommonPrefixes {
			if rows >= limit {
				f.Meta.Truncated = true
				return f, nil
			}
			add("prefix", unescapeKey(p.Prefix), nil, nil, nil, nil)
			rows++
		}
		for _, o := range r.Contents {
			if rows >= limit {
				f.Meta.Truncated = true
				return f, nil
			}
			add("object", unescapeKey(o.Key), float64(o.Size), o.LastModified, strings.Trim(o.ETag, `"`), o.StorageClass)
			rows++
		}
		if !r.IsTruncated || r.NextContinuationToken == "" {
			return f, nil
		}
		token = r.NextContinuationToken
	}
}

func unescapeKey(s string) string {
	if u, err := url.QueryUnescape(s); err == nil {
		return u
	}
	return s
}

// ---- errors ----

func badResponse(err error) error {
	return apierr.New(http.StatusBadGateway, "datasource_bad_response", "S3 returned an unparsable response: "+err.Error(), "Check config.endpoint points at an S3-compatible service.")
}

func mapTransportError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, netguard.ErrBlocked):
		return apierr.Forbidden("datasource_address_blocked", "the datasource address is not allowed",
			"Link-local and metadata addresses are always blocked; an operator can allow a range with connectors.allowed_address_ranges.")
	case errors.Is(err, context.DeadlineExceeded), ctx.Err() == context.DeadlineExceeded:
		return apierr.New(http.StatusGatewayTimeout, "datasource_timeout", "S3 did not answer in time", "Use a smaller object or raise timeoutSeconds.")
	case errors.Is(err, context.Canceled):
		return apierr.New(499, "canceled", "request canceled", "")
	}
	var ue *url.Error
	if errors.As(err, &ue) && ue.Timeout() {
		return apierr.New(http.StatusGatewayTimeout, "datasource_timeout", "S3 did not answer in time", "")
	}
	plain, class := netguard.PlainDialError(err)
	slog.Warn("datasource transport error", "class", string(class), "detail", err.Error())
	return apierr.New(http.StatusBadGateway, "datasource_unreachable", plain, "Check config.endpoint, region and network access.")
}

type s3Error struct {
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
	Region  string `xml:"Region"`
}

// mapS3Error maps an S3 XML error body (<Error><Code>..) and HTTP status to apierr.
func mapS3Error(status int, body []byte) error {
	var e s3Error
	_ = xml.Unmarshal(body, &e)
	msg := e.Message
	if len(msg) > 300 {
		msg = msg[:300] + "..."
	}
	label := e.Code
	if label == "" {
		label = "HTTP " + strconv.Itoa(status)
	}
	detail := label
	if msg != "" {
		detail += ": " + msg
	}
	switch e.Code {
	case "InvalidAccessKeyId", "SignatureDoesNotMatch", "ExpiredToken", "InvalidToken", "AccessDenied", "AllAccessDisabled", "AccountProblem", "InvalidSecurity", "TokenRefreshRequired":
		return apierr.New(http.StatusBadGateway, "datasource_auth_failed", "S3 rejected the credentials or permissions ("+detail+")", "Check the access key, secret, session token and the IAM policy (s3:GetObject, s3:ListBucket).")
	case "NoSuchBucket", "NoSuchKey":
		return apierr.NotFound("S3 "+detail, "Check the bucket and key; use op=list to browse.")
	case "PermanentRedirect", "AuthorizationHeaderMalformed", "IllegalLocationConstraintException", "AuthorizationQueryParametersError":
		return apierr.New(http.StatusUnprocessableEntity, "datasource_region_mismatch", "S3 region mismatch ("+detail+")", "Set config.region to the bucket's region"+regionHint(e.Region)+".")
	case "SlowDown", "ServiceUnavailable", "InternalError", "RequestTimeout":
		return apierr.New(http.StatusServiceUnavailable, "datasource_busy", "S3 is busy ("+detail+")", "Retry later.")
	case "InvalidBucketName", "InvalidArgument", "InvalidRequest", "KeyTooLongError":
		return apierr.New(http.StatusUnprocessableEntity, "query_invalid", "S3 rejected the request ("+detail+")", "")
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return apierr.New(http.StatusBadGateway, "datasource_auth_failed", "S3 rejected the credentials or permissions ("+detail+")", "Check the credentials and IAM policy.")
	case http.StatusNotFound:
		return apierr.NotFound("S3 "+detail, "Check the bucket and key.")
	case http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect:
		return apierr.New(http.StatusUnprocessableEntity, "datasource_region_mismatch", "S3 redirected the request: wrong region or endpoint", "Set config.region to the bucket's region.")
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return apierr.New(http.StatusServiceUnavailable, "datasource_busy", "S3 is busy ("+detail+")", "Retry later.")
	}
	return apierr.New(http.StatusBadGateway, "datasource_error", "S3 error ("+detail+")", "")
}

func regionHint(r string) string {
	if r == "" || !reRegion.MatchString(r) {
		return ""
	}
	return " (" + r + ")"
}
