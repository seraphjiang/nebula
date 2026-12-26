// Package netguard provides an SSRF-safe HTTP client for connectors. The check runs in the dialer's
// Control hook, i.e. on the already-resolved IP, so DNS rebinding and redirects cannot bypass it.
package netguard

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// ErrBlocked is wrapped by every dial refusal.
var ErrBlocked = errors.New("destination address is blocked")

// Options select what is allowed beyond the always-blocked set.
type Options struct {
	AllowLoopback bool // explicit opt-in (local dev, MinIO/localstack on the same host)
	Timeout       time.Duration
}

// CheckIP returns an error if ip may not be dialled. Link-local (cloud metadata 169.254.169.254,
// fd00:ec2::254 and fe80::/10), unspecified and multicast are always blocked. Loopback needs opt-in.
func CheckIP(ip netip.Addr, allowLoopback bool) error {
	ip = ip.Unmap()
	switch {
	case ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast(), ip.IsInterfaceLocalMulticast():
		return fmt.Errorf("%w: link-local/metadata range %s", ErrBlocked, ip)
	case ip == netip.MustParseAddr("fd00:ec2::254"):
		return fmt.Errorf("%w: cloud metadata address", ErrBlocked)
	case ip.IsUnspecified():
		return fmt.Errorf("%w: unspecified address", ErrBlocked)
	case ip.IsMulticast():
		return fmt.Errorf("%w: multicast address", ErrBlocked)
	case ip.IsLoopback() && !allowLoopback:
		return fmt.Errorf("%w: loopback requires allowLoopback", ErrBlocked)
	}
	return nil
}

// NewClient returns a client that never uses proxies from the environment, never follows redirects,
// and refuses blocked destinations at dial time.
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
			return CheckIP(ap.Addr(), o.AllowLoopback)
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
