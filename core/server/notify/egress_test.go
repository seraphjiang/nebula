package notify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
)

func fixed(addrs ...string) Resolver {
	return func(context.Context, string) ([]netip.Addr, error) {
		var out []netip.Addr
		for _, a := range addrs {
			out = append(out, netip.MustParseAddr(a))
		}
		return out, nil
	}
}

// NTF-S1 (R85-03): a name that resolves to an internal address is refused at dial time, whatever the name looks like.
func TestDialerRefusesInternalAnswers(t *testing.T) {
	for _, c := range []struct {
		name  string
		host  string
		addrs []string
	}{
		{"localtest.me style name to loopback", "localtest.me", []string{"127.0.0.1"}},
		{"nip.io style name to private", "10.0.0.5.nip.io", []string{"10.0.0.5"}},
		{"metadata address", "meta.example.com", []string{"169.254.169.254"}},
		{"ipv6 mapped loopback", "mapped.example.com", []string{"::ffff:127.0.0.1"}},
		{"aws ipv6 metadata", "meta6.example.com", []string{"fd00:ec2::254"}},
		{"unique local", "ula.example.com", []string{"fd12:3456::1"}},
		{"shared address space", "cgn.example.com", []string{"100.64.1.1"}},
		{"nat64 wrapping loopback", "nat64.example.com", []string{"64:ff9b::7f00:1"}},
		{"one public one private answer", "split.example.com", []string{"93.184.216.34", "192.168.1.10"}},
		{"unspecified", "zero.example.com", []string{"0.0.0.0"}},
		{"benchmarking space", "bench.example.com", []string{"198.18.0.9"}},
		{"ietf protocol assignments", "ietf.example.com", []string{"192.0.0.8"}},
		{"reserved class E", "e.example.com", []string{"240.0.0.1"}},
		{"limited broadcast", "bcast.example.com", []string{"255.255.255.255"}},
		{"6to4 relay anycast", "relay.example.com", []string{"192.88.99.1"}},
		{"local use nat64 wrapping loopback", "nat64lu.example.com", []string{"64:ff9b:1::7f00:1"}},
		{"teredo", "teredo.example.com", []string{"2001:0:4136:e378:8000:63bf:3fff:fdd2"}},
	} {
		d := NewDialer(DialerOptions{Resolve: fixed(c.addrs...)})
		if r := d.Do(context.Background(), Request{Host: c.host, Path: "/x", Body: []byte("{}")}); r.Result != ResultBlocked {
			t.Errorf("%s: %s, want refused", c.name, r)
		}
		if res := d.Check(context.Background(), c.host); res != ResultBlocked {
			t.Errorf("%s: Check = %q, want refused", c.name, res)
		}
	}
}

func TestDialerRefusesBadHostsPortsAndHeaders(t *testing.T) {
	d := NewDialer(DialerOptions{Resolve: fixed("93.184.216.34")})
	for _, h := range []string{"127.0.0.1", "2130706433", "0x7f.1", "localhost", "a.local", "[::1]", "a b.example.com", "UPPER.example.com", "x.example.com:8443", ""} {
		if r := d.Do(context.Background(), Request{Host: h, Path: "/x"}); r.Result != ResultBlocked {
			t.Errorf("host %q: %s", h, r)
		}
	}
	for _, port := range []int{25, 80, 8080, 22} {
		if r := d.Do(context.Background(), Request{Host: "hook.example.com", Port: port, Path: "/x"}); r.Result != ResultBlocked {
			t.Errorf("port %d: %s", port, r)
		}
	}
	for _, h := range []map[string]string{{"X-A\r\nX-B": "1"}, {"X-A": "1\r\nX-B: 2"}, {"X:A": "1"}} {
		if r := d.Do(context.Background(), Request{Host: "hook.example.com", Path: "/x", Header: h}); r.Result != ResultBlocked {
			t.Errorf("header %v: %s", h, r)
		}
	}
	if r := d.Do(context.Background(), Request{Host: "hook.example.com", Path: "/x\r\nHost: evil"}); r.Result != ResultBlocked {
		t.Errorf("path injection: %s", r)
	}
	if r := d.Do(context.Background(), Request{Host: "hook.example.com", Path: "/x", Body: make([]byte, 20<<10)}); r.Result != ResultLimit {
		t.Errorf("oversized body: %s", r)
	}
}

// tlsServer is a test HTTPS server whose certificate covers example.com; the dialer reaches it through a resolver that maps the name to loopback
// (allowed only by the test switch AllowLoopback).
func tlsServer(t *testing.T, h http.HandlerFunc) (*httptest.Server, int, *tls.Config) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return srv, port, &tls.Config{RootCAs: pool}
}

func TestDialerDeliversPinsOnceAndKeepsNothingOfTheReply(t *testing.T) {
	var got struct {
		path, auth, ctype, body string
	}
	srv, port, cfg := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 100)
		n, _ := r.Body.Read(b)
		got.path, got.auth, got.ctype, got.body = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), string(b[:n])
		_, _ = w.Write([]byte("secret provider text that must never be kept"))
	})
	_ = srv
	var lookups atomic.Int32
	res := func(context.Context, string) ([]netip.Addr, error) {
		lookups.Add(1)
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	d := NewDialer(DialerOptions{Resolve: res, AllowLoopback: true, Ports: []int{port}, TLS: cfg})
	r := d.Do(context.Background(), Request{Host: "example.com", Port: port, Path: "/hook/1?x=1", Header: map[string]string{"Authorization": "Bearer abc", "Content-Type": "application/json"}, Body: []byte(`{"a":1}`)})
	if r.Result != ResultOK || r.Status != 200 {
		t.Fatalf("delivery: %s", r)
	}
	if got.path != "/hook/1" || got.auth != "Bearer abc" || got.ctype != "application/json" || got.body != `{"a":1}` {
		t.Fatalf("server saw %+v", got)
	}
	if lookups.Load() != 1 {
		t.Fatalf("the name was resolved %d times; one lookup, one pinned address", lookups.Load())
	}
	// the same server without the test switch: loopback is refused
	d2 := NewDialer(DialerOptions{Resolve: res, Ports: []int{port}, TLS: cfg})
	if r := d2.Do(context.Background(), Request{Host: "example.com", Port: port, Path: "/x"}); r.Result != ResultBlocked {
		t.Fatalf("loopback without the test switch: %s", r)
	}
}

func TestDialerFollowsNoRedirectAndMapsStatusClasses(t *testing.T) {
	var inner atomic.Int32
	_, innerPort, _ := tlsServer(t, func(w http.ResponseWriter, r *http.Request) { inner.Add(1) })
	for code, want := range map[int]string{200: ResultOK, 204: ResultOK, 301: ResultRedir, 302: ResultRedir, 400: Result4xx, 404: Result4xx, 429: Result4xx, 500: Result5xx, 503: Result5xx} {
		_, port, cfg := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
			if code/100 == 3 {
				w.Header().Set("Location", "https://example.com:"+strconv.Itoa(innerPort)+"/internal")
			}
			w.WriteHeader(code)
		})
		d := NewDialer(DialerOptions{Resolve: fixed("127.0.0.1"), AllowLoopback: true, Ports: []int{port, innerPort}, TLS: cfg})
		if r := d.Do(context.Background(), Request{Host: "example.com", Port: port, Path: "/x"}); r.Result != want || r.Status != code {
			t.Errorf("status %d: %s, want %s", code, r, want)
		}
	}
	if inner.Load() != 0 {
		t.Fatalf("a redirect was followed (%d requests reached the target)", inner.Load())
	}
}

func TestDialerMapsTransportErrorsWithoutText(t *testing.T) {
	_, port, _ := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {})
	// no trust for the test certificate: a TLS failure, not a success and not a raw error text
	d := NewDialer(DialerOptions{Resolve: fixed("127.0.0.1"), AllowLoopback: true, Ports: []int{port}})
	if r := d.Do(context.Background(), Request{Host: "example.com", Port: port, Path: "/x"}); r.Result != ResultTLS {
		t.Errorf("untrusted certificate: %s", r)
	}
	// nothing listens: connect
	d = NewDialer(DialerOptions{Resolve: fixed("127.0.0.1"), AllowLoopback: true, Ports: []int{1}})
	if r := d.Do(context.Background(), Request{Host: "example.com", Port: 1, Path: "/x"}); r.Result != ResultConnect {
		t.Errorf("closed port: %s", r)
	}
	// a name that does not resolve: dns
	d = NewDialer(DialerOptions{Resolve: func(context.Context, string) ([]netip.Addr, error) { return nil, context.Canceled }})
	if r := d.Do(context.Background(), Request{Host: "example.com", Path: "/x"}); r.Result != ResultDNS {
		t.Errorf("no answer: %s", r)
	}
}
