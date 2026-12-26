package cx

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// NetPolicy is the SSRF policy applied at dial time, to the IP actually being connected to
// (so DNS rebinding and hostnames resolving to internal addresses are covered).
//
// Always blocked: the cloud metadata addresses 169.254.169.254 and fd00:ec2::254.
// Blocked by default: loopback, link-local, unspecified (0.0.0.0/8, ::) and multicast.
// Private RFC 1918 ranges are allowed, since on-prem datasources live there.
// AllowedRanges re-opens specific blocked ranges (explicit operator opt-in).
// AllowLoopback is a test option and opens 127.0.0.0/8 and ::1 only.
type NetPolicy struct {
	AllowedRanges []netip.Prefix
	AllowLoopback bool
}

var metadataAddrs = []netip.Addr{netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("fd00:ec2::254")}

var blockedPrefixes = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/8")}

// ParseRanges parses CIDRs (or bare IPs) from config.
func ParseRanges(in []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, s := range in {
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(s)
		if err != nil {
			return nil, Errf(KindBadRequest, "allowedAddressRanges: %q is not a CIDR or IP", s)
		}
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

// Check reports whether connecting to ip is allowed.
func (p NetPolicy) Check(ip netip.Addr) error {
	ip = ip.Unmap()
	for _, m := range metadataAddrs {
		if ip == m {
			return Errf(KindBlocked, "destination %s is a cloud metadata address and is never allowed", ip)
		}
	}
	for _, r := range p.AllowedRanges {
		if r.Contains(ip) {
			return nil
		}
	}
	if ip.IsLoopback() {
		if p.AllowLoopback {
			return nil
		}
		return Errf(KindBlocked, "destination %s is loopback; add it to allowedAddressRanges to opt in", ip)
	}
	blocked := ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified()
	for _, b := range blockedPrefixes {
		if b.Contains(ip) {
			blocked = true
		}
	}
	if blocked {
		return Errf(KindBlocked, "destination %s is in a blocked address range; add it to allowedAddressRanges to opt in", ip)
	}
	return nil
}

// TLSOptions configure the outbound TLS client. Key material comes from Secrets.
type TLSOptions struct {
	CAPEM        string
	ServerName   string
	InsecureSkip bool
	CertPEM      string
	KeyPEM       string
}

// NewClient builds a one-shot client: no proxy from the environment, no redirects, dial-time SSRF check.
func NewClient(p NetPolicy, t TLSOptions) (*http.Client, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: t.ServerName, InsecureSkipVerify: t.InsecureSkip} //nolint:gosec // explicit operator opt-in
	if t.CAPEM != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(t.CAPEM)) {
			return nil, Errf(KindBadRequest, "tlsCaPem contains no valid certificate")
		}
		cfg.RootCAs = pool
	}
	if (t.CertPEM == "") != (t.KeyPEM == "") {
		return nil, Errf(KindBadRequest, "mTLS needs both tlsClientCert and tlsClientKey secrets")
	}
	if t.CertPEM != "" {
		c, err := tls.X509KeyPair([]byte(t.CertPEM), []byte(t.KeyPEM))
		if err != nil {
			return nil, Errf(KindBadRequest, "invalid mTLS client certificate or key")
		}
		cfg.Certificates = []tls.Certificate{c}
	}
	d := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return err
		}
		return p.Check(ip)
	}}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           d.DialContext,
		TLSClientConfig:       cfg,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 0, // bounded by the request context
		DisableKeepAlives:     true,
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

// ParseBaseURL validates a datasource base URL (http/https, host, no credentials or query).
func ParseBaseURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, Errf(KindBadRequest, "baseUrl must be an absolute http(s) URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, Errf(KindBadRequest, "baseUrl must not contain credentials, query or fragment; use the secrets")
	}
	return u, nil
}

// Response is a fully read upstream response.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Do sends req and reads at most maxBytes of body. Transport problems are mapped to cx errors.
// Non-2xx statuses are NOT errors here; use StatusError.
func Do(client *http.Client, req *http.Request, maxBytes int64) (*Response, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, mapTransport(req.Context(), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, Errf(KindUpstream, "upstream redirected (status %d); redirects are not followed, fix baseUrl", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		if ce := req.Context().Err(); ce != nil {
			return nil, mapTransport(req.Context(), ce)
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, Errf(KindTruncated, "response body ended early")
		}
		return nil, mapTransport(req.Context(), err)
	}
	if int64(len(body)) > maxBytes {
		return nil, Errf(KindTooLarge, "response exceeds %d bytes; narrow the query", maxBytes)
	}
	return &Response{Status: resp.StatusCode, Header: resp.Header, Body: body}, nil
}

func mapTransport(ctx context.Context, err error) error {
	var ce *Error
	if errors.As(err, &ce) {
		return ce
	}
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return Errf(KindTimeout, "request to datasource timed out")
	case errors.Is(err, context.Canceled):
		return err
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err // drops the URL (may hold query text)
	}
	return Errf(KindUpstream, "cannot reach datasource: %v", err)
}

// DecodeJSON decodes a complete JSON document; incomplete input maps to KindTruncated.
func DecodeJSON(body []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(v); err != nil {
		var se *json.SyntaxError
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || (errors.As(err, &se) && strings.Contains(se.Error(), "end of JSON")) {
			return Errf(KindTruncated, "response is truncated JSON")
		}
		return Errf(KindUpstream, "response is not valid JSON")
	}
	return nil
}

// Timeout derives the per-call context from a configured number of seconds.
func Timeout(ctx context.Context, seconds, def, max int) (context.Context, context.CancelFunc) {
	if seconds <= 0 {
		seconds = def
	}
	if seconds > max {
		seconds = max
	}
	return context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
}
