// Package netguard is the outbound network policy of every connector (SSRF protection). The check runs in the
// dialer's Control hook, on the already resolved IP, so DNS rebinding, hostnames that resolve to internal
// addresses and redirects cannot bypass it.
//
// Who decides what:
//
//   - The operator (platform configuration, Platform / SetPlatform) decides what may be reached beyond the
//     defaults: extra allowed ranges (for example a dev stack on 127.0.0.1), whether private ranges are blocked, and
//     whether TLS verification may be switched off.
//   - A datasource (its config, set by a tenant admin) can only narrow: allowedAddressRanges limits the datasource to
//     those ranges. It can never open an address the platform blocks.
//   - Cloud metadata endpoints are blocked for everyone, always.
package netguard

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sync/atomic"
	"syscall"
	"time"
)

// ErrBlocked is wrapped by every dial refusal.
var ErrBlocked = errors.New("destination address is blocked")

// Policy is the platform level outbound policy. It comes from operator configuration only.
type Policy struct {
	// Allowed re-opens ranges that are blocked by default (loopback, link-local except metadata, unspecified,
	// multicast, private ranges when BlockPrivate). Metadata addresses can never be allowed.
	Allowed []netip.Prefix
	// BlockPrivate also blocks RFC 1918, unique local (fc00::/7) and shared address space (100.64.0.0/10) unless
	// listed in Allowed. On by default; dev setups and on-prem installs switch it off or allow their ranges.
	BlockPrivate bool
	// AllowInsecureTLS lets a datasource turn TLS verification off (tlsInsecureSkipVerify). Off by default.
	AllowInsecureTLS bool
}

// DefaultPolicy is what applies until the operator configures something: secure.
func DefaultPolicy() Policy { return Policy{BlockPrivate: true} }

var platform atomic.Pointer[Policy]

func init() { p := DefaultPolicy(); platform.Store(&p) }

// SetPlatform installs the operator's policy. The server calls it at startup and on configuration reload.
func SetPlatform(p Policy) { platform.Store(&p) }

// Platform returns the policy in force.
func Platform() Policy { return *platform.Load() }

// metadata addresses and ranges: blocked for everyone, even when listed in Allowed.
var metadata = []netip.Prefix{
	netip.MustParsePrefix("169.254.0.0/16"),     // AWS, GCP, Azure, DigitalOcean link-local metadata (169.254.169.254, .170.2 ECS)
	netip.MustParsePrefix("fd00:ec2::/32"),      // AWS IPv6 metadata (fd00:ec2::254)
	netip.MustParsePrefix("100.100.100.200/32"), // Alibaba Cloud
	netip.MustParsePrefix("192.0.0.192/32"),     // Oracle Cloud
	netip.MustParsePrefix("168.63.129.16/32"),   // Azure wire server
	netip.MustParsePrefix("100.96.0.0/16"),      // Tencent Cloud metadata range
	netip.MustParsePrefix("192.88.99.254/32"),   // OpenStack / misc metadata alias
	netip.MustParsePrefix("fe80::/10"),          // IPv6 link-local
}

var private = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("100.64.0.0/10"),
}

// ParseRanges parses CIDRs or bare IPs.
func ParseRanges(in []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, s := range in {
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("%q is not a CIDR or IP address", s)
		}
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

func contains(ps []netip.Prefix, ip netip.Addr) bool {
	for _, p := range ps {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Check decides whether ip may be dialled under platform policy p. narrow is the datasource's own list (empty
// means no restriction beyond the platform's). testLoopback is a code level switch for unit tests that talk to
// httptest servers; it is never set from configuration.
func Check(ip netip.Addr, p Policy, narrow []netip.Prefix, testLoopback bool) error {
	ip = ip.Unmap()
	if contains(metadata, ip) {
		return fmt.Errorf("%w: %s is a cloud metadata or link-local address and is never allowed", ErrBlocked, ip)
	}
	if len(narrow) > 0 && !contains(narrow, ip) {
		return fmt.Errorf("%w: %s is outside this datasource's allowedAddressRanges", ErrBlocked, ip)
	}
	if testLoopback && ip.IsLoopback() {
		return nil
	}
	if contains(p.Allowed, ip) {
		return nil
	}
	switch {
	case ip.IsLoopback():
		return fmt.Errorf("%w: loopback %s; an operator must allow it in connectors.allowed_address_ranges", ErrBlocked, ip)
	case ip.IsUnspecified(), ip.IsMulticast(), ip.IsLinkLocalMulticast(), ip.IsInterfaceLocalMulticast(), ip.Is4() && ip.As4()[0] == 0:
		return fmt.Errorf("%w: unspecified or multicast address %s", ErrBlocked, ip)
	case p.BlockPrivate && (ip.IsPrivate() || contains(private, ip)):
		return fmt.Errorf("%w: private address %s; an operator must allow its range in connectors.allowed_address_ranges", ErrBlocked, ip)
	}
	return nil
}

// Options for NewClient.
type Options struct {
	// Narrow restricts the client to these ranges (a datasource's allowedAddressRanges).
	Narrow []netip.Prefix
	// AllowLoopback is for unit tests with httptest servers. Never set it from configuration.
	AllowLoopback bool
	Timeout       time.Duration
}

// NewClient returns a client that never uses proxies from the environment, never follows redirects,
// and refuses blocked destinations at dial time under the platform policy.
func NewClient(o Options) *http.Client {
	if o.Timeout <= 0 {
		o.Timeout = 60 * time.Second
	}
	d := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("%w: unparsable address", ErrBlocked)
			}
			return Check(ap.Addr(), Platform(), o.Narrow, o.AllowLoopback)
		},
	}
	return &http.Client{
		Timeout: o.Timeout,
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         d.DialContext,
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConnsPerHost: 4,
			IdleConnTimeout:     30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
