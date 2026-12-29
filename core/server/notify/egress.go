package notify

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nebula.dev/nebula/core/server/connector/netguard"
)

// The core egress dialer of notification channels (X34.2b, NOTIFICATIONS 8, S-106). A channel names one exact host; a name proves nothing about
// where it points (localtest.me and every *.nip.io name resolve to loopback or a private address, R85-03), so the address is decided at dial
// time, never at configuration time: resolve, check EVERY answer against the platform policy, connect to the one address that was checked
// (a rebinding answer cannot change it between check and connect), verify TLS for the named host, follow no redirect, read at most 4 KiB.

// Status classes of an attempt. No provider text is ever kept (a response body can hold secrets and is a blind SSRF oracle).
const (
	ResultOK      = "ok"
	ResultDNS     = "dns"
	ResultBlocked = "refused"
	ResultConnect = "connect"
	ResultTLS     = "tls"
	ResultTimeout = "timeout"
	Result4xx     = "status_4xx"
	Result5xx     = "status_5xx"
	ResultRedir   = "status_3xx"
	ResultLimit   = "limit"
)

// Resolver looks up the addresses of a host. Tests replace it; the default is the system resolver.
type Resolver func(ctx context.Context, host string) ([]netip.Addr, error)

// SystemResolver is the default Resolver.
func SystemResolver(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// DialerOptions configure a Dialer. The zero value is the production dialer.
type DialerOptions struct {
	Resolve Resolver
	// Policy returns the platform policy in force (operator config). Nil: netguard.Platform.
	Policy func() netguard.Policy
	// AllowLoopback is for unit tests with httptest servers only; it is never set from configuration.
	AllowLoopback bool
	// Ports are the ports a channel may use; empty means 443. Tests add the port of their server.
	Ports []int
	// SMTPPorts are the relay ports and how each is secured ("tls": implicit, "starttls": upgrade, both required). Nil: 465 and 587. Tests add theirs.
	SMTPPorts map[int]string
	// RootCAs for tests (a TLS test server). Nil: the system roots.
	TLS *tls.Config
	// Connect and Timeout bound one attempt (defaults 2 s and 5 s).
	Connect, Timeout time.Duration
}

// Dialer sends HTTPS requests to named hosts through the guarded path. It holds no state per request.
type Dialer struct {
	o DialerOptions
}

// NewDialer builds a Dialer.
func NewDialer(o DialerOptions) *Dialer {
	if o.Resolve == nil {
		o.Resolve = SystemResolver
	}
	if o.Policy == nil {
		o.Policy = netguard.Platform
	}
	if len(o.Ports) == 0 {
		o.Ports = []int{443}
	}
	if o.Connect <= 0 {
		o.Connect = 2 * time.Second
	}
	if o.Timeout <= 0 {
		o.Timeout = 5 * time.Second
	}
	return &Dialer{o: o}
}

// errBlocked marks an address the policy refuses (mapped to ResultBlocked).
var errBlocked = errors.New("notify: blocked destination")

// Pin resolves host and returns the one address to connect to. Every answer must pass the policy: a name with one public and one internal
// answer is refused as a whole (an attacker controls which answer a later lookup returns), and an empty answer is a DNS failure.
func (d *Dialer) Pin(ctx context.Context, host string) (netip.Addr, string) {
	if err := ValidHost(host); err != nil {
		return netip.Addr{}, ResultBlocked
	}
	rctx, cancel := context.WithTimeout(ctx, d.o.Connect)
	defer cancel()
	addrs, err := d.o.Resolve(rctx, host)
	if err != nil || len(addrs) == 0 {
		if errors.Is(err, context.DeadlineExceeded) {
			return netip.Addr{}, ResultTimeout
		}
		return netip.Addr{}, ResultDNS
	}
	pol := d.o.Policy()
	for _, a := range addrs {
		if err := netguard.Check(a, pol, nil, d.o.AllowLoopback); err != nil {
			return netip.Addr{}, ResultBlocked
		}
	}
	return addrs[0].Unmap(), ""
}

// Check is the configuration time answer ("would this host be refused now?"). It is advisory: Do decides again at dial time.
func (d *Dialer) Check(ctx context.Context, host string) string {
	_, res := d.Pin(ctx, host)
	return res
}

// Request is one outbound call. The URL is built here from the host, never from data.
type Request struct {
	Host    string
	Port    int // 0: 443
	Path    string
	Method  string
	Header  map[string]string
	Body    []byte
	MaxBody int // refuse a body over this many bytes before dialing (0: 16 KiB)
}

// Response is what is kept of a reply: a status class and a numeric code. Nothing of the body.
type Response struct {
	Result string
	Status int
}

// Do performs the request. It never returns an error: every failure is a Result code.
func (d *Dialer) Do(ctx context.Context, r Request) Response {
	port := r.Port
	if port == 0 {
		port = 443
	}
	okPort := false
	for _, p := range d.o.Ports {
		okPort = okPort || p == port
	}
	if !okPort {
		return Response{Result: ResultBlocked}
	}
	max := r.MaxBody
	if max <= 0 {
		max = 16 << 10
	}
	if len(r.Body) > max {
		return Response{Result: ResultLimit}
	}
	if !strings.HasPrefix(r.Path, "/") || strings.ContainsAny(r.Path, "\r\n ") {
		return Response{Result: ResultBlocked}
	}
	addr, res := d.Pin(ctx, r.Host)
	if res != "" {
		return Response{Result: res}
	}
	pol := d.o.Policy
	dialer := &net.Dialer{
		Timeout: d.o.Connect,
		// The address is checked again by the kernel level hook, so a change between Pin and connect (or a redirect target) cannot reach an
		// internal address: the connection goes to the pinned address only.
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return errBlocked
			}
			if err := netguard.Check(ap.Addr(), pol(), nil, d.o.AllowLoopback); err != nil {
				return errBlocked
			}
			return nil
		},
	}
	target := net.JoinHostPort(addr.String(), strconv.Itoa(port))
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if d.o.TLS != nil {
		cfg = d.o.TLS.Clone()
		cfg.MinVersion = tls.VersionTLS12
	}
	cfg.ServerName = r.Host
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, target) // always the pinned address, whatever the URL says
		},
		TLSClientConfig:        cfg,
		TLSHandshakeTimeout:    d.o.Connect,
		ResponseHeaderTimeout:  d.o.Timeout,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 8 << 10,
	}
	defer tr.CloseIdleConnections()
	cl := &http.Client{Transport: tr, Timeout: d.o.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	method := r.Method
	if method == "" {
		method = http.MethodPost
	}
	u := "https://" + r.Host
	if port != 443 {
		u = "https://" + net.JoinHostPort(r.Host, strconv.Itoa(port))
	}
	req, err := http.NewRequestWithContext(ctx, method, u+r.Path, bytesReader(r.Body))
	if err != nil {
		return Response{Result: ResultBlocked}
	}
	for k, v := range r.Header {
		if strings.ContainsAny(k, "\r\n:") || strings.ContainsAny(v, "\r\n") {
			return Response{Result: ResultBlocked} // header injection
		}
		req.Header.Set(k, v)
	}
	resp, err := cl.Do(req)
	if err != nil {
		return Response{Result: classify(err)}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096)) // read and discard: the body is never kept
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return Response{Result: ResultOK, Status: resp.StatusCode}
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return Response{Result: ResultRedir, Status: resp.StatusCode}
	case resp.StatusCode >= 400 && resp.StatusCode < 500:
		return Response{Result: Result4xx, Status: resp.StatusCode}
	}
	return Response{Result: Result5xx, Status: resp.StatusCode}
}

// classify maps a transport error to a code. The text of the error is dropped on purpose (it can hold the URL and so a secret).
func classify(err error) string {
	var ne net.Error
	var ce *tls.CertificateVerificationError
	switch {
	case errors.Is(err, errBlocked), strings.Contains(err.Error(), errBlocked.Error()):
		return ResultBlocked
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return ResultTimeout
	case errors.As(err, &ce), strings.Contains(err.Error(), "tls:"), strings.Contains(err.Error(), "x509:"):
		return ResultTLS
	}
	return ResultConnect
}

func bytesReader(b []byte) io.Reader {
	if len(b) == 0 {
		return nil
	}
	return strings.NewReader(string(b))
}

// String is for logs and tests.
func (r Response) String() string { return fmt.Sprintf("%s(%d)", r.Result, r.Status) }
