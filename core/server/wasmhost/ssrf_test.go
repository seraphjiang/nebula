package wasmhost

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// R143-01: http.fetch uses connector/netguard, the platform's one outbound guard. Every address below is one the old private copy let through
// (or one a guard must always refuse); each must be refused at dial time with permission_denied, even though the extension holds an http
// permission naming exactly that host.
func TestHTTPFetchRefusesEveryInternalAddress(t *testing.T) {
	h, _, _ := newHost(t, nil)
	addrs := []string{
		"64:ff9b::a9fe:a9fe", "64:ff9b::7f00:1", // NAT64 to the metadata address and to loopback
		"2002:a9fe:a9fe::1", "2002:7f00:1::1", // 6to4 to the same
		"fec0::1", "fe80::1", "fd00:ec2::254", // site-local, link-local, AWS IPv6 metadata
		"198.18.0.1", "192.0.0.8", "192.0.0.192", "240.0.0.1", "255.255.255.255", // benchmarking, IETF block, Oracle metadata, class E, broadcast
		"::ffff:127.0.0.1", "::ffff:169.254.169.254", // IPv4-mapped
		"127.0.0.1", "::1", "0.0.0.0", "::", // loopback, unspecified
		"169.254.169.254", "169.254.170.2", "100.100.100.200", "168.63.129.16", // metadata
		"10.1.2.3", "172.16.0.1", "192.168.1.1", "100.64.0.1", "fc00::1", "fd12::1", // private, shared, unique local
		"224.0.0.1", "ff02::1", "ff05::2", // multicast
		"64:ff9b:1::1", "2001::1", // local-use NAT64, Teredo
	}
	for _, a := range addrs {
		host := a
		if strings.Contains(a, ":") {
			host = "[" + a + "]"
		}
		e := loadHostile(t, h, []string{"http:" + host + ":80"}, Limits{})
		got := mustCall(t, e, "A", "fetch", map[string]string{"URL": "http://" + host + "/latest/meta-data/"})
		msg, _ := got["err"].(string)
		if !strings.Contains(msg, "permission_denied") || !strings.Contains(msg, "not allowed") || got["body"] == "internal" {
			t.Errorf("%s must be refused by the guard: %v", a, got)
		}
	}
}

// The check is on the address that is dialled, not on the name: an allowlisted name that resolves to an internal address (the extension
// author controls that DNS) never reaches the server. A stub resolver answers the name with 127.0.0.1 where a server is listening.
func TestHTTPFetchChecksTheDialledAddressNotTheName(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); fmt.Fprint(w, "internal") }))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	stubResolver(t, map[string]string{"api.rebind.test.": "127.0.0.1", "meta.rebind.test.": "169.254.169.254", "nat.rebind.test.": "64:ff9b::a9fe:a9fe"})
	h, _, _ := newHost(t, nil)
	for _, name := range []string{"api.rebind.test", "meta.rebind.test", "nat.rebind.test"} {
		e := loadHostile(t, h, []string{fmt.Sprintf("http:%s:%d", name, port)}, Limits{})
		got := mustCall(t, e, "A", "fetch", map[string]string{"URL": fmt.Sprintf("http://%s:%d/", name, port)})
		if msg, _ := got["err"].(string); !strings.Contains(msg, "permission_denied") || got["body"] == "internal" {
			t.Errorf("%s resolves to an internal address and must be refused: %v", name, got)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("the internal server was reached %d times", hits.Load())
	}
}

// A redirect is returned to the guest, never followed: an allowlisted host cannot bounce the host to a private or metadata address, and even
// where the operator allows the loopback the target is not requested. Host and Authorization headers from guest code are dropped.
func TestHTTPFetchNeverFollowsARedirectToAPrivateTarget(t *testing.T) {
	var target atomic.Int32
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { target.Add(1); fmt.Fprint(w, "internal") }))
	defer internal.Close()
	var host atomic.Value
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host.Store(r.Host)
		switch r.URL.Path {
		case "/to-meta":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		default:
			http.Redirect(w, r, internal.URL+"/secret", http.StatusFound)
		}
	}))
	defer front.Close()
	// the loopback is allowed here (a test switch), so only the redirect rule can keep the second server from being asked
	h, _, _ := newHost(t, func(o *Options) { o.AllowPrivateNet = true })
	e := loadHostile(t, h, []string{"http:" + strings.TrimPrefix(front.URL, "http://")}, Limits{})
	for _, p := range []string{"/to-meta", "/to-internal"} {
		got := mustCall(t, e, "A", "fetch", map[string]string{"URL": front.URL + p})
		if got["body"] == "internal" || strings.Contains(fmt.Sprint(got["err"]), "internal") {
			t.Errorf("%s: redirect was followed: %v", p, got)
		}
	}
	if target.Load() != 0 {
		t.Fatalf("the redirect target was requested %d times", target.Load())
	}
	if want := strings.TrimPrefix(front.URL, "http://"); host.Load() != want {
		t.Errorf("the Host header is the allowlisted one: got %v want %s", host.Load(), want)
	}
}

// stubResolver points net.DefaultResolver at a tiny UDP DNS server that answers A queries from names (and AAAA for an IPv6 value) and nothing else.
func stubResolver(t *testing.T, names map[string]string) {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 13 {
				continue
			}
			q := buf[:n]
			i := 12
			var labels []string
			for i < n && q[i] != 0 {
				l := int(q[i])
				if i+1+l > n {
					break
				}
				labels = append(labels, string(q[i+1:i+1+l]))
				i += 1 + l
			}
			if i+5 > n {
				continue
			}
			name := strings.ToLower(strings.Join(labels, ".")) + "."
			qtype := int(q[i+1])<<8 | int(q[i+2])
			question := q[12 : i+5]
			resp := []byte{q[0], q[1], 0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0}
			var rdata []byte
			if v, ok := names[name]; ok {
				ip := net.ParseIP(v)
				if ip4 := ip.To4(); ip4 != nil && qtype == 1 {
					rdata = ip4
				} else if ip4 == nil && qtype == 28 {
					rdata = ip.To16()
				}
			}
			if rdata != nil {
				resp[7] = 1
			}
			resp = append(resp, question...)
			if rdata != nil {
				resp = append(resp, 0xc0, 0x0c, byte(qtype>>8), byte(qtype), 0, 1, 0, 0, 0, 0, 0, byte(len(rdata)))
				resp = append(resp, rdata...)
			}
			pc.WriteTo(resp, from)
		}
	}()
	old := net.DefaultResolver
	t.Cleanup(func() { net.DefaultResolver = old; pc.Close() })
	addr := pc.LocalAddr().String()
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: dialUDP(addr)}
}

func dialUDP(addr string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "udp", addr)
	}
}
