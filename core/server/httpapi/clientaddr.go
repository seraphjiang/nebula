package httpapi

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// ParseProxies parses a list of addresses and CIDR ranges (the config key auth.trusted_proxies). Entries that do not parse are
// returned in bad so the caller can refuse the configuration.
func ParseProxies(list []string) (ok []netip.Prefix, bad []string) {
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if p, err := netip.ParsePrefix(s); err == nil {
			ok = append(ok, p.Masked())
		} else if a, err := netip.ParseAddr(s); err == nil {
			ok = append(ok, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
		} else {
			bad = append(bad, s)
		}
	}
	return ok, bad
}

func inAny(a netip.Addr, ps []netip.Prefix) bool {
	for _, p := range ps {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ClientAddr is the one place that decides which address a request came from (R73-06): the peer address of the connection, replaced
// by the forwarded client address only when the peer is a trusted proxy. The forwarded list is read from the right and the first entry
// that is not itself a trusted proxy wins, so a value the client put in front of the list is never believed. With no trusted proxy
// configured the header is ignored. ok is false when no usable address exists.
func ClientAddr(remoteAddr string, h http.Header, trusted []netip.Prefix) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	peer, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return netip.Addr{}, false
	}
	peer = peer.Unmap().WithZone("")
	if len(trusted) == 0 || !inAny(peer, trusted) {
		return peer, true
	}
	var parts []string
	for _, v := range h.Values("X-Forwarded-For") {
		parts = append(parts, strings.Split(v, ",")...)
	}
	for i := len(parts) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
		if err != nil {
			return peer, true // a malformed entry: do not guess, count the proxy
		}
		a = a.Unmap().WithZone("")
		if !inAny(a, trusted) {
			return a, true
		}
	}
	return peer, true
}

// LimitKey is the key address based limits count under: an IPv4 address by itself and an IPv6 address by its /64, so rotating through
// the addresses of one network does not evade a limit.
func LimitKey(a netip.Addr) string {
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.String()
}
