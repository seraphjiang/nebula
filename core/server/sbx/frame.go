package sbx

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// runtimeJS is the fixed script of the sandbox document: core owned, no network, no framework. Its sha256 is in the document's CSP, so
// only these bytes run as a script there, and the revision in the URL is derived from it (a change of the runtime is a new URL).
//
//go:embed frame-runtime.js
var runtimeJS []byte

// FramePath is the URL prefix of the sandbox document, below the base path.
const FramePath = "/_sbx/frame/"

// Frame is the one sandbox document of this build.
type Frame struct {
	Rev  string // first 16 hex digits of the runtime hash
	Hash string // CSP hash source of the runtime script
	html []byte
}

// NewFrame builds the document. It is the same bytes for every tenant and user.
func NewFrame() *Frame {
	sum := sha256.Sum256(runtimeJS)
	f := &Frame{Rev: hex.EncodeToString(sum[:])[:16], Hash: "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"}
	f.html = []byte("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"referrer\" content=\"no-referrer\"><title>sandbox</title></head><body><script>" +
		string(runtimeJS) + "</script></body></html>")
	return f
}

// Path is the document path (below the base path) of this revision.
func (f *Frame) Path() string { return FramePath + f.Rev + "/frame.html" }

// CSP is the policy of the sandbox document. ancestors is the frame-ancestors source list: 'self' when the frame host is the shell's own
// origin (development), or the shell origin when it is a separate site (production).
//
// sandbox allow-scripts makes the document an opaque origin even when somebody navigates to its URL directly. script-src is the pinned
// runtime plus blob: (the shell hands the pack's bytes over the bridge; the runtime imports them as a blob module). connect-src and
// every other fetch directive that could leave the page are 'none'; there are no nested frames and no workers.
func (f *Frame) CSP(ancestors string) string {
	return "sandbox allow-scripts; default-src 'none'; script-src " + f.Hash + " blob:; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; " +
		"connect-src 'none'; frame-src 'none'; worker-src 'none'; object-src 'none'; manifest-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors " + ancestors
}

// Headers writes the security headers of the sandbox document. It never sets a cookie.
func (f *Frame) Headers(h http.Header, ancestors string) {
	h.Set("Content-Security-Policy", f.CSP(ancestors))
	h.Set("Permissions-Policy", "accelerometer=(), camera=(), display-capture=(), fullscreen=(), geolocation=(), microphone=(), payment=(), usb=(), clipboard-read=(), clipboard-write=(), midi=(), serial=(), hid=(), bluetooth=()")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-DNS-Prefetch-Control", "off")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
}

// Handler serves the document for the current revision only (any other revision is a 404, so a stale URL cannot pin an old runtime).
func (f *Frame) Handler(ancestors func(r *http.Request) string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("rev") != f.Rev {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		f.Headers(w.Header(), ancestors(r))
		_, _ = w.Write(f.html)
	}
}

// Origin returns the scheme and host of a request as the browser addressed it (X-Forwarded-Proto is honoured for the scheme only).
func Origin(r *http.Request) string {
	sch := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		sch = "https"
	}
	return sch + "://" + r.Host
}

// NormalizeOrigin accepts scheme://host[:port] and nothing else (no path, query, userinfo, wildcard); it returns "" for anything else.
func NormalizeOrigin(s string) (string, error) {
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	if s == "" {
		return "", nil
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(s, " ;,'\"*") {
		return "", fmt.Errorf("%q is not an origin (scheme://host[:port])", s)
	}
	return u.Scheme + "://" + u.Host, nil
}

// twoLevel are second level labels that make a three label registrable domain (example.co.uk). This is a conservative stand in for the
// public suffix list (no network, no new dependency): when in doubt it treats two hosts as the same site, which refuses a configuration.
var twoLevel = map[string]bool{"co": true, "com": true, "org": true, "net": true, "gov": true, "ac": true, "edu": true, "or": true, "ne": true, "go": true}

// Registrable returns the registrable domain of a host (without port): the last two labels, or three when the second to last is a known
// second level label under a two letter country code. An IP address or a single label host is its own registrable domain.
func Registrable(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if i := strings.LastIndex(host, ":"); i >= 0 && !strings.Contains(host[i:], "]") {
		host = host[:i]
	}
	labels := strings.Split(host, ".")
	if len(labels) <= 2 || strings.ContainsAny(host, "[]") {
		return host
	}
	n := len(labels)
	if len(labels[n-1]) == 2 && twoLevel[labels[n-2]] && n >= 3 {
		return strings.Join(labels[n-3:], ".")
	}
	return strings.Join(labels[n-2:], ".")
}

// SameSite reports whether two origins share a registrable domain (R43-07). Same host, different port counts as same site.
func SameSite(a, b string) bool {
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	if err1 != nil || err2 != nil {
		return true
	}
	return Registrable(ua.Host) == Registrable(ub.Host)
}
