package opensearch

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sort"
	"strings"
	"time"
)

// AWS Signature Version 4, stdlib only. Signs host, x-amz-date, x-amz-security-token (if any) and,
// for OpenSearch Serverless (aoss), x-amz-content-sha256.
type awsCreds struct{ AccessKeyID, SecretAccessKey, SessionToken string }

func sha256Hex(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func hmacSHA256(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

// awsEscape percent-encodes everything except RFC 3986 unreserved characters.
func awsEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			b.WriteString("%" + strings.ToUpper(hex.EncodeToString([]byte{c})))
		}
	}
	return b.String()
}

func signV4(req *http.Request, body []byte, service, region string, cr awsCreds, now time.Time) {
	now = now.UTC()
	amzDate, day := now.Format("20060102T150405Z"), now.Format("20060102")
	req.Header.Set("X-Amz-Date", amzDate)
	if cr.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", cr.SessionToken)
	}
	payload := sha256Hex(body)
	if service == "aoss" {
		req.Header.Set("X-Amz-Content-Sha256", payload)
	}
	hdrs := map[string]string{"host": req.URL.Host, "x-amz-date": amzDate}
	if cr.SessionToken != "" {
		hdrs["x-amz-security-token"] = cr.SessionToken
	}
	if service == "aoss" {
		hdrs["x-amz-content-sha256"] = payload
	}
	names := make([]string, 0, len(hdrs))
	for k := range hdrs {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonH strings.Builder
	for _, k := range names {
		canonH.WriteString(k + ":" + strings.TrimSpace(hdrs[k]) + "\n")
	}
	signed := strings.Join(names, ";")
	// Non-S3 services double-encode the path: encode each segment of the already-escaped path.
	segs := strings.Split(req.URL.EscapedPath(), "/")
	for i, s := range segs {
		segs[i] = awsEscape(s)
	}
	canonPath := strings.Join(segs, "/")
	if canonPath == "" {
		canonPath = "/"
	}
	var qs []string
	for k, vs := range req.URL.Query() {
		for _, v := range vs {
			qs = append(qs, awsEscape(k)+"="+awsEscape(v))
		}
	}
	sort.Strings(qs)
	canon := strings.Join([]string{req.Method, canonPath, strings.Join(qs, "&"), canonH.String(), signed, payload}, "\n")
	scope := day + "/" + region + "/" + service + "/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canon))
	k := hmacSHA256([]byte("AWS4"+cr.SecretAccessKey), day)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, service)
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+cr.AccessKeyID+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
}
