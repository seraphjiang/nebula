package s3

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Credentials are static AWS credentials. SessionToken is optional (STS temporary credentials).
type Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

const (
	sigAlgo      = "AWS4-HMAC-SHA256"
	timeFormat   = "20060102T150405Z"
	emptySHA256  = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	unsignedBody = "UNSIGNED-PAYLOAD"
)

// signer implements AWS Signature Version 4 with the standard library only.
type signer struct {
	Creds   Credentials
	Region  string
	Service string
	// S3 selects S3 canonicalisation: the path is encoded once and not normalised.
	S3 bool
	// ContentSHA256Header adds the x-amz-content-sha256 header (required by S3).
	ContentSHA256Header bool
}

// headers never included in the signature (they are added or rewritten by proxies and transports).
var unsignedHeaders = map[string]bool{
	"authorization": true, "user-agent": true, "accept-encoding": true, "connection": true,
	"expect": true, "content-length": true, "transfer-encoding": true, "x-amzn-trace-id": true,
}

// Sign sets X-Amz-Date, X-Amz-Security-Token, optionally X-Amz-Content-Sha256, and Authorization on req.
// payloadHash is the lowercase hex SHA-256 of the body.
func (s signer) Sign(req *http.Request, payloadHash string, now time.Time) {
	now = now.UTC()
	amzDate := now.Format(timeFormat)
	req.Header.Set("X-Amz-Date", amzDate)
	if s.Creds.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", s.Creds.SessionToken)
	}
	if s.ContentSHA256Header {
		req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	}
	canonReq, signedHeaders := s.canonicalRequest(req, payloadHash)
	scope := strings.Join([]string{amzDate[:8], s.Region, s.Service, "aws4_request"}, "/")
	sts := strings.Join([]string{sigAlgo, amzDate, scope, hexSHA256([]byte(canonReq))}, "\n")
	sig := hex.EncodeToString(hmacSHA256(s.signingKey(amzDate[:8]), sts))
	req.Header.Set("Authorization", sigAlgo+" Credential="+s.Creds.AccessKeyID+"/"+scope+
		", SignedHeaders="+signedHeaders+", Signature="+sig)
}

func (s signer) signingKey(date string) []byte {
	k := hmacSHA256([]byte("AWS4"+s.Creds.SecretAccessKey), date)
	k = hmacSHA256(k, s.Region)
	k = hmacSHA256(k, s.Service)
	return hmacSHA256(k, "aws4_request")
}

func (s signer) canonicalRequest(req *http.Request, payloadHash string) (canon, signedHeaders string) {
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	hdr := map[string][]string{"host": {host}}
	for k, v := range req.Header {
		lk := strings.ToLower(k)
		if unsignedHeaders[lk] {
			continue
		}
		hdr[lk] = v
	}
	names := make([]string, 0, len(hdr))
	for k := range hdr {
		names = append(names, k)
	}
	sort.Strings(names)
	var ch strings.Builder
	for _, k := range names {
		vals := make([]string, len(hdr[k]))
		for i, v := range hdr[k] {
			vals[i] = strings.Join(strings.Fields(v), " ") // trim and collapse sequential spaces
		}
		ch.WriteString(k + ":" + strings.Join(vals, ",") + "\n")
	}
	signedHeaders = strings.Join(names, ";")
	canon = strings.Join([]string{
		req.Method,
		s.canonicalPath(req.URL),
		canonicalQuery(req.URL.RawQuery),
		ch.String(),
		signedHeaders,
		payloadHash,
	}, "\n")
	return canon, signedHeaders
}

func (s signer) canonicalPath(u *url.URL) string {
	p := u.Path
	if p == "" {
		return "/"
	}
	if s.S3 {
		return uriEncode(p, false)
	}
	// Other services: normalise segments, then encode twice.
	var out []string
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "", ".":
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, seg)
		}
	}
	np := "/" + strings.Join(out, "/")
	if strings.HasSuffix(p, "/") && np != "/" {
		np += "/"
	}
	return uriEncode(uriEncode(np, false), false)
}

func canonicalQuery(raw string) string {
	if raw == "" {
		return ""
	}
	type kv struct{ k, v string }
	var pairs []kv
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		uk, err1 := url.QueryUnescape(k)
		uv, err2 := url.QueryUnescape(v)
		if err1 != nil || err2 != nil {
			uk, uv = k, v
		}
		pairs = append(pairs, kv{uriEncode(uk, true), uriEncode(uv, true)})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].k != pairs[j].k {
			return pairs[i].k < pairs[j].k
		}
		return pairs[i].v < pairs[j].v
	})
	out := make([]string, len(pairs))
	for i, p := range pairs {
		out[i] = p.k + "=" + p.v
	}
	return strings.Join(out, "&")
}

// uriEncode percent-encodes everything except unreserved characters; '/' is kept unless encodeSlash.
func uriEncode(s string, encodeSlash bool) string {
	const hexd = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		case c == '/' && !encodeSlash:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hexd[c>>4])
			b.WriteByte(hexd[c&15])
		}
	}
	return b.String()
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func hexSHA256(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
