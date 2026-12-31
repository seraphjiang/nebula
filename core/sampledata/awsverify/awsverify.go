// Package awsverify checks AWS Signature Version 4 on the receiving side, with an implementation of the algorithm that is separate from the signer
// (written from the AWS documentation). It exists for tests of code that signs requests (sample data writes, X50.1): a fake store that refuses
// any request the real service would refuse. Nothing in the server imports it.
package awsverify

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

func vHMAC(k []byte, s string) []byte {
	m := hmac.New(sha256.New, k)
	m.Write([]byte(s))
	return m.Sum(nil)
}
func vHex(b []byte) string { return hex.EncodeToString(b) }
func vSHA(b []byte) string { h := sha256.Sum256(b); return vHex(h[:]) }
func vEsc(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.~", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// Verify recomputes the signature of r (whose body is body) for the given secret, region and service.
func Verify(r *http.Request, body []byte, accessKey, secret, region, service string) error {
	a := r.Header.Get("Authorization")
	if !strings.HasPrefix(a, "AWS4-HMAC-SHA256 ") {
		return errors.New("not signed")
	}
	f := map[string]string{}
	for _, p := range strings.Split(strings.TrimPrefix(a, "AWS4-HMAC-SHA256 "), ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		f[k] = v
	}
	cred := strings.Split(f["Credential"], "/")
	if len(cred) != 5 || cred[0] != accessKey || cred[2] != region || cred[3] != service || cred[4] != "aws4_request" {
		return fmt.Errorf("credential scope %q", f["Credential"])
	}
	date := r.Header.Get("X-Amz-Date")
	if len(date) != 16 || date[:8] != cred[1] {
		return errors.New("x-amz-date does not match the scope")
	}
	signed := strings.Split(f["SignedHeaders"], ";")
	need := map[string]bool{"host": false, "x-amz-date": false}
	if r.Header.Get("X-Amz-Security-Token") != "" {
		need["x-amz-security-token"] = false
	}
	if service == "aoss" {
		need["x-amz-content-sha256"] = false
		if r.Header.Get("X-Amz-Content-Sha256") != vSHA(body) {
			return errors.New("x-amz-content-sha256 is not the body hash")
		}
	}
	var canonH strings.Builder
	for _, h := range signed {
		if _, ok := need[h]; ok {
			need[h] = true
		}
		v := r.Host
		if h != "host" {
			v = r.Header.Get(h)
		}
		canonH.WriteString(h + ":" + strings.TrimSpace(v) + "\n")
	}
	for h, ok := range need {
		if !ok {
			return fmt.Errorf("header %s is not signed", h)
		}
	}
	var qs []string
	for k, vs := range r.URL.Query() {
		for _, v := range vs {
			qs = append(qs, vEsc(k)+"="+vEsc(v))
		}
	}
	sort.Strings(qs)
	segs := strings.Split(r.URL.EscapedPath(), "/")
	for i := range segs {
		segs[i] = vEsc(segs[i])
	}
	canon := strings.Join([]string{r.Method, strings.Join(segs, "/"), strings.Join(qs, "&"), canonH.String(), f["SignedHeaders"], vSHA(body)}, "\n")
	scope := strings.Join(cred[1:], "/")
	sts := "AWS4-HMAC-SHA256\n" + date + "\n" + scope + "\n" + vSHA([]byte(canon))
	k := vHMAC([]byte("AWS4"+secret), cred[1])
	k = vHMAC(k, region)
	k = vHMAC(k, service)
	k = vHMAC(k, "aws4_request")
	if vHex(vHMAC(k, sts)) != f["Signature"] {
		return errors.New("signature does not match")
	}
	return nil
}
