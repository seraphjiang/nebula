package svcid

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// SourceResolver turns a request into the source address bucket the failure limits count (R73-06, SERVICE-IDENTITIES 8). The address is
// the peer of the connection unless that peer is a configured trusted proxy; then the X-Forwarded-For chain is walked from the right and
// the first address that is not itself a trusted proxy is the client. A forwarded header from an untrusted peer is never read, and the
// leftmost entry (the one a client can write) never is. IPv4 is one bucket per address, IPv6 one per /64, because a single host
// holds a whole /64 and rotating inside it must not evade the limit.
type SourceResolver struct{ Trusted []netip.Prefix }

// ParseTrusted parses the configured trusted proxy list (addresses or CIDRs).
func ParseTrusted(list []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(s)
		if err != nil {
			return nil, err
		}
		out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
	}
	return out, nil
}

func (s SourceResolver) trusted(a netip.Addr) bool {
	for _, p := range s.Trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// Addr returns the resolved client address (invalid when nothing parses).
func (s SourceResolver) Addr(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return netip.Addr{}
	}
	peer = peer.Unmap()
	if !s.trusted(peer) {
		return peer
	}
	var hops []string
	for _, h := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(h, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return peer // a malformed chain is not trusted: count the proxy, never an invented address
		}
		a = a.Unmap()
		if !s.trusted(a) {
			return a
		}
	}
	return peer
}

// Bucket is the limiter key of an address: the address itself for IPv4, the /64 for IPv6, "" when unknown.
func Bucket(a netip.Addr) string {
	if !a.IsValid() {
		return ""
	}
	a = a.Unmap()
	if a.Is4() {
		return a.String()
	}
	p, _ := a.Prefix(64)
	return p.String()
}

// Key returns the bucket of the request.
func (s SourceResolver) Key(r *http.Request) string { return Bucket(s.Addr(r)) }

// ---- failure counting ----

// failures counts failures per key inside a sliding window and blocks a key that reached the limit for one window. Memory is bounded: a
// full table drops the oldest entries first.
type failures struct {
	mu      sync.Mutex
	window  time.Duration
	limit   int
	max     int
	entries map[string]*failEntry
}

type failEntry struct {
	times        []time.Time
	blockedUntil time.Time
}

func newFailures(limit int, window time.Duration, max int) *failures {
	return &failures{window: window, limit: limit, max: max, entries: map[string]*failEntry{}}
}

func (f *failures) prune(e *failEntry, now time.Time) {
	i := 0
	for i < len(e.times) && now.Sub(e.times[i]) >= f.window {
		i++
	}
	e.times = e.times[i:]
}

// add records one failure and returns the count in the window and whether the key is now blocked.
func (f *failures) add(key string, now time.Time) (n int, blocked bool) {
	if key == "" {
		return 0, false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.entries[key]
	if e == nil {
		if len(f.entries) >= f.max {
			f.evict(now)
		}
		e = &failEntry{}
		f.entries[key] = e
	}
	f.prune(e, now)
	e.times = append(e.times, now)
	if len(e.times) >= f.limit && !now.Before(e.blockedUntil) {
		e.blockedUntil = now.Add(f.window)
	}
	return len(e.times), now.Before(e.blockedUntil)
}

// count returns the failures in the window.
func (f *failures) count(key string, now time.Time) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if e := f.entries[key]; e != nil {
		f.prune(e, now)
		return len(e.times)
	}
	return 0
}

// blocked reports whether the key is refused right now.
func (f *failures) blocked(key string, now time.Time) bool {
	if key == "" {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.entries[key]
	return e != nil && now.Before(e.blockedUntil)
}

func (f *failures) evict(now time.Time) {
	for k, e := range f.entries {
		f.prune(e, now)
		if len(e.times) == 0 && !now.Before(e.blockedUntil) {
			delete(f.entries, k)
		}
	}
	for k := range f.entries { // still full: drop an arbitrary tenth, a flood cannot grow memory
		if len(f.entries) < f.max*9/10 {
			break
		}
		delete(f.entries, k)
	}
}

// onceEvery lets an event through at most once per interval per key (aggregated audit rows: bad secrets and refused routes write one row
// per key per minute, not one per request).
type onceEvery struct {
	mu   sync.Mutex
	d    time.Duration
	max  int
	last map[string]time.Time
}

func newOnceEvery(d time.Duration, max int) *onceEvery {
	return &onceEvery{d: d, max: max, last: map[string]time.Time{}}
}

func (o *onceEvery) allow(key string, now time.Time) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if t, ok := o.last[key]; ok && now.Sub(t) < o.d {
		return false
	}
	if len(o.last) >= o.max {
		for k, t := range o.last {
			if now.Sub(t) >= o.d {
				delete(o.last, k)
			}
		}
		if len(o.last) >= o.max {
			return false
		}
	}
	o.last[key] = now
	return true
}
