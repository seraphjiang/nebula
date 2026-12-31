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
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync/atomic"
	"syscall"
	"time"
)

// ErrBlocked is wrapped by every dial refusal.
var ErrBlocked = errors.New("destination address is blocked")

// BlockedSentence is the one answer for every blocked destination, on every connector path (R161-01). Which address, which range and which operator
// setting are the operator's business: they go to the log at WARN and never to the person who configured the data source.
const BlockedSentence = "The address of this data source is not allowed. Ask the person who runs this server."

// BlockedError is the plain refusal: its text is BlockedSentence and nothing else, and errors.Is(err, ErrBlocked) holds.
type BlockedError struct{}

func (BlockedError) Error() string        { return BlockedSentence }
func (BlockedError) Is(target error) bool { return target == ErrBlocked }

// blocked logs the detail and returns the plain refusal.
func blocked(ip netip.Addr, why string) error {
	slog.Warn("destination address blocked", "address", ip.String(), "reason", why)
	return BlockedError{}
}

// PlainErr replaces any error that wraps ErrBlocked, whose text may carry the address a dial tried (`dial tcp 172.31.5.217:443: ...`), by the plain
// refusal. Other errors pass through. Use it where a transport error becomes an answer, an audit detail or a log line shown to a person.
func PlainErr(err error) error {
	if err != nil && errors.Is(err, ErrBlocked) {
		slog.Warn("destination address blocked", "detail", err.Error())
		return BlockedError{}
	}
	return err
}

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
	// AllowAWSEnvironmentCredentials lets a datasource sign AWS requests with the server's own AWS identity (environment variables, web identity,
	// container or instance role) instead of keys stored in the datasource. Off by default: it lends the server's IAM permissions to whoever can edit a datasource.
	AllowAWSEnvironmentCredentials bool
	// AWSEnvironmentTenants are the workspaces that may use it (connectors.aws_environment_tenants). Empty: none, so the switch alone lends nothing.
	AWSEnvironmentTenants []string
	// AWSEnvironmentHosts are host patterns (exact, or "*.suffix") that may receive the server's AWS identity besides the AWS OpenSearch endpoints of the
	// datasource's region and service (connectors.aws_environment_hosts), for example a private DNS name in front of a VPC endpoint.
	AWSEnvironmentHosts []string
	// AWSEnvironmentIdentity is the operator's name for the lent role (connectors.aws_environment_identity). A datasource must carry the same
	// awsIdentityLabel, and audit rows of that datasource name it.
	AWSEnvironmentIdentity string
	// ExtraBlocked extends the built-in metadata list (operator config connectors.extra_blocked_ranges). Like the
	// built-in entries it can never be overridden by Allowed or by a datasource.
	ExtraBlocked []netip.Prefix
}

// DefaultPolicy is what applies until the operator configures something: secure.
func DefaultPolicy() Policy { return Policy{BlockPrivate: true} }

var platform atomic.Pointer[Policy]

func init() { p := DefaultPolicy(); platform.Store(&p) }

// SetPlatform installs the operator's policy. The server calls it at startup and on configuration reload.
func SetPlatform(p Policy) { platform.Store(&p) }

// Platform returns the policy in force.
func Platform() Policy { return *platform.Load() }

// metadata addresses and ranges: blocked for everyone, even when listed in Allowed. Only endpoints documented by
// their providers are listed; operators add others with connectors.extra_blocked_ranges.
var metadata = []netip.Prefix{
	netip.MustParsePrefix("169.254.0.0/16"),     // link-local: AWS/GCP/Azure/DO 169.254.169.254, AWS ECS 169.254.170.2
	netip.MustParsePrefix("fd00:ec2::/32"),      // AWS IPv6 metadata (fd00:ec2::254)
	netip.MustParsePrefix("100.100.100.200/32"), // Alibaba Cloud
	netip.MustParsePrefix("192.0.0.192/32"),     // Oracle Cloud
	netip.MustParsePrefix("168.63.129.16/32"),   // Azure wire server
	netip.MustParsePrefix("fe80::/10"),          // IPv6 link-local
}

// embedded returns the IPv4 address carried inside an IPv6 transition address (NAT64 64:ff9b::/96, 6to4 2002::/16,
// Teredo 2001::/32 (server and obfuscated client), IPv4-compatible ::a.b.c.d), so policy is applied to what the
// packet can actually reach on a dual stack or NAT64 host.
func embedded(ip netip.Addr) (netip.Addr, bool) {
	if !ip.Is6() {
		return netip.Addr{}, false
	}
	b := ip.As16()
	switch {
	case ip.Is4In6():
		return ip.Unmap(), true
	case bytes.HasPrefix(b[:], []byte{0, 0x64, 0xff, 0x9b, 0, 0, 0, 0, 0, 0, 0, 0}): // 64:ff9b::/96
		return netip.AddrFrom4([4]byte(b[12:16])), true
	case b[0] == 0x20 && b[1] == 0x02: // 6to4
		return netip.AddrFrom4([4]byte(b[2:6])), true
	case b[0] == 0x20 && b[1] == 0x01 && b[2] == 0 && b[3] == 0: // Teredo: server in 4..8, client obfuscated in 12..16
		return netip.AddrFrom4([4]byte(b[4:8])), true
	case bytes.Equal(b[:12], make([]byte, 12)) && !ip.IsUnspecified() && !ip.IsLoopback(): // IPv4-compatible
		return netip.AddrFrom4([4]byte(b[12:16])), true
	}
	return netip.Addr{}, false
}

var private = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("100.64.0.0/10"),
}

// reserved are ranges that are not routable on the public internet: benchmarking space (some internal networks use it), IETF protocol
// assignments, the former 6to4 relay anycast, the reserved class E block, the limited broadcast address and the Teredo prefix. Like
// loopback they are blocked unless the operator lists them in Allowed (R88-04).
var reserved = []netip.Prefix{
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("255.255.255.255/32"), netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("fec0::/10"),      // deprecated IPv6 site-local (RFC 3879): internal by definition, R143-01
	netip.MustParsePrefix("64:ff9b:1::/48"), // RFC 8215 local-use NAT64: not decoded, so refused (R89-02)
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
	if ip.Is6() && contains(reserved, ip) && !contains(p.Allowed, ip) { // Teredo: the tunnel address itself is not a destination (its embedded addresses are checked below only when allowed)
		return blocked(ip, "reserved address")
	}
	if e, ok := embedded(ip); ok {
		if err := Check(e, p, narrow, testLoopback); err != nil {
			return err
		}
		if b := ip.As16(); b[0] == 0x20 && b[1] == 0x01 && b[2] == 0 && b[3] == 0 { // Teredo: also the obfuscated client
			c := netip.AddrFrom4([4]byte{^b[12], ^b[13], ^b[14], ^b[15]})
			if err := Check(c, p, narrow, testLoopback); err != nil {
				return err
			}
		}
		return nil
	}
	if contains(metadata, ip) || contains(p.ExtraBlocked, ip) {
		return blocked(ip, "cloud metadata or link-local address, never allowed")
	}
	if len(narrow) > 0 && !contains(narrow, ip) {
		return blocked(ip, "outside the datasource's allowedAddressRanges")
	}
	if testLoopback && ip.IsLoopback() {
		return nil
	}
	if contains(p.Allowed, ip) {
		return nil
	}
	switch {
	case ip.IsLoopback():
		return blocked(ip, "loopback; an operator must allow it in connectors.allowed_address_ranges")
	case ip.IsUnspecified(), ip.IsMulticast(), ip.IsLinkLocalMulticast(), ip.IsInterfaceLocalMulticast(), ip.Is4() && ip.As4()[0] == 0:
		return blocked(ip, "unspecified or multicast address")
	case contains(reserved, ip):
		return blocked(ip, "reserved address; an operator must allow its range in connectors.allowed_address_ranges")
	case p.BlockPrivate && (ip.IsPrivate() || contains(private, ip)):
		return blocked(ip, "private address; an operator must allow its range in connectors.allowed_address_ranges")
	}
	return nil
}

// Options for NewClient.
type Options struct {
	// Narrow restricts the client to these ranges (a datasource's allowedAddressRanges).
	Narrow []netip.Prefix
	// AllowLoopback is for unit tests with httptest servers. Never set it from configuration.
	AllowLoopback bool
	// NoLocal refuses loopback, unspecified, multicast and link-local addresses whatever the operator allowed: for a request that carries the
	// server's own AWS identity. AllowLoopback (tests) still opens loopback.
	NoLocal bool
	Timeout time.Duration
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
				slog.Warn("destination address blocked", "reason", "unparsable address")
				return BlockedError{}
			}
			if o.NoLocal && !o.AllowLoopback && IsLocal(ap.Addr()) {
				slog.Warn("destination address blocked", "address", ap.Addr().String(), "reason", "the server's own AWS identity is never sent to a local address")
				return BlockedError{}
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

// IsLocal reports an address that is the machine itself or only meaningful on its link (loopback, unspecified, multicast, link-local). A request that
// carries the server's own AWS identity is never sent to one, whatever the operator allowed (p73a).
func IsLocal(ip netip.Addr) bool {
	v := ip.Unmap()
	return v.IsLoopback() || v.IsUnspecified() || v.IsMulticast() || v.IsLinkLocalUnicast() || v.IsLinkLocalMulticast() || v.IsInterfaceLocalMulticast()
}
