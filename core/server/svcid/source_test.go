package svcid

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestSourceResolution(t *testing.T) {
	trusted, err := ParseTrusted([]string{"10.0.0.0/8", "192.168.1.1", "fd00::/8"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseTrusted([]string{"nonsense"}); err == nil {
		t.Fatal("bad trusted proxy accepted")
	}
	r := SourceResolver{Trusted: trusted}
	for _, c := range []struct {
		name, remote, xff, want string
	}{
		{"direct", "203.0.113.5:4000", "", "203.0.113.5"},
		{"forwarded header from an untrusted peer is ignored", "203.0.113.5:4000", "198.51.100.9", "203.0.113.5"},
		{"trusted proxy, one hop", "10.1.2.3:80", "198.51.100.9", "198.51.100.9"},
		{"the leftmost entry is the client's to write: take the first untrusted from the right", "10.1.2.3:80", "1.1.1.1, 198.51.100.9", "198.51.100.9"},
		{"a chain of trusted proxies is skipped", "10.1.2.3:80", "198.51.100.9, 10.9.9.9, 192.168.1.1", "198.51.100.9"},
		{"all trusted: the proxy itself", "10.1.2.3:80", "10.5.5.5", "10.1.2.3"},
		{"malformed chain counts the proxy, not an invented address", "10.1.2.3:80", "198.51.100.9, not-an-ip", "10.1.2.3"},
		{"no header", "10.1.2.3:80", "", "10.1.2.3"},
		{"ipv6 /64", "[2001:db8:1:2:aaaa:bbbb:cccc:dddd]:80", "", "2001:db8:1:2::/64"},
		{"ipv6 behind a proxy", "10.1.2.3:80", "2001:db8:1:2:1:2:3:4", "2001:db8:1:2::/64"},
		{"ipv4 in ipv6 form", "[::ffff:203.0.113.5]:80", "", "203.0.113.5"},
		{"no port", "203.0.113.5", "", "203.0.113.5"},
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = c.remote
		if c.xff != "" {
			req.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := r.Key(req); got != c.want {
			t.Errorf("%s: %q want %q", c.name, got, c.want)
		}
	}
	// two hosts of one /64 share a bucket; another /64 does not
	a, b, c := "2001:db8:1:2::1", "2001:db8:1:2:ffff::9", "2001:db8:1:3::1"
	ka, kb, kc := bucketOf(t, a), bucketOf(t, b), bucketOf(t, c)
	if ka != kb || ka == kc {
		t.Fatalf("buckets %s %s %s", ka, kb, kc)
	}
}

func bucketOf(t *testing.T, s string) string {
	t.Helper()
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "[" + s + "]:1"
	return SourceResolver{}.Key(r)
}

func TestFailureWindow(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	f := newFailures(3, 10*time.Minute, 4)
	for i := 0; i < 2; i++ {
		if _, blocked := f.add("k", now); blocked {
			t.Fatal("blocked early")
		}
	}
	if n, blocked := f.add("k", now); n != 3 || !blocked {
		t.Fatalf("third: %d %v", n, blocked)
	}
	if !f.blocked("k", now.Add(9*time.Minute)) || f.blocked("k", now.Add(10*time.Minute)) {
		t.Fatal("block window is not 10 minutes")
	}
	if f.blocked("", now) || f.blocked("other", now) {
		t.Fatal("unrelated key blocked")
	}
	if n, _ := f.add("", now); n != 0 {
		t.Fatal("empty key counted")
	}
	// memory is bounded
	for _, k := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		f.add(k, now)
	}
	f.mu.Lock()
	n := len(f.entries)
	f.mu.Unlock()
	if n > 4 {
		t.Fatalf("entries %d exceed the bound", n)
	}
	// old failures fall out of the window
	g := newFailures(5, time.Minute, 10)
	g.add("x", now)
	if g.count("x", now.Add(2*time.Minute)) != 0 {
		t.Fatal("old failure counted")
	}
	o := newOnceEvery(time.Minute, 2)
	if !o.allow("a", now) || o.allow("a", now.Add(time.Second)) || !o.allow("a", now.Add(time.Minute)) {
		t.Fatal("onceEvery")
	}
	o.allow("b", now)
	if o.allow("c", now) { // full: nothing new until something ages out
		t.Fatal("onceEvery grew past its bound")
	}
}
