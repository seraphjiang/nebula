package netguard

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func pol(allowed ...string) Policy {
	r, err := ParseRanges(allowed)
	if err != nil {
		panic(err)
	}
	return Policy{Allowed: r, BlockPrivate: true}
}

func TestCheckDefaultPolicy(t *testing.T) {
	blocked := []string{
		// metadata of the big clouds, every encoding of the loopback, link-local, unspecified, multicast, private
		"169.254.169.254", "169.254.170.2", "::ffff:169.254.169.254", "fd00:ec2::254", "100.100.100.200", "192.0.0.192", "168.63.129.16",
		"fe80::1", "0.0.0.0", "0.1.2.3", "224.0.0.1", "ff02::1", "::",
		"127.0.0.1", "127.1.2.3", "::1", "::ffff:127.0.0.1",
		"10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1", "100.64.0.1", "fc00::1", "fd12:3456::1",
	}
	for _, ip := range blocked {
		if err := Check(netip.MustParseAddr(ip), DefaultPolicy(), nil, false); err == nil || !errors.Is(err, ErrBlocked) {
			t.Errorf("%s must be blocked by default: %v", ip, err)
		}
	}
	for _, ip := range []string{"93.184.216.34", "8.8.8.8", "2606:4700::1111", "172.32.0.1", "11.0.0.1"} {
		if err := Check(netip.MustParseAddr(ip), DefaultPolicy(), nil, false); err != nil {
			t.Errorf("%s must be allowed: %v", ip, err)
		}
	}
}

func TestOperatorAllowanceAndMetadataNeverAllowed(t *testing.T) {
	p := pol("127.0.0.1/32", "10.0.0.0/8", "169.254.0.0/16", "100.100.100.200", "fd00:ec2::/32", "0.0.0.0/0")
	for ip, want := range map[string]bool{
		"127.0.0.1": true, "10.9.9.9": true, "8.8.8.8": true, "192.168.1.1": true /* covered by 0.0.0.0/0 */, "::1": false,
		"169.254.169.254": false, "100.100.100.200": false, "fd00:ec2::254": false, "168.63.129.16": false, "fe80::1": false,
	} {
		err := Check(netip.MustParseAddr(ip), p, nil, false)
		if want && err != nil {
			t.Errorf("%s should be allowed by the operator: %v", ip, err)
		}
		if !want && err == nil {
			t.Errorf("%s must stay blocked", ip)
		}
	}
	// private ranges can be switched off for dev and on-prem installs
	if err := Check(netip.MustParseAddr("10.1.2.3"), Policy{BlockPrivate: false}, nil, false); err != nil {
		t.Fatalf("BlockPrivate=false: %v", err)
	}
	if err := Check(netip.MustParseAddr("127.0.0.1"), Policy{BlockPrivate: false}, nil, false); err == nil {
		t.Fatal("loopback is blocked even when private ranges are allowed")
	}
}

// A datasource can only narrow: its own list never opens an address the platform blocks.
func TestDatasourceRangesOnlyNarrow(t *testing.T) {
	loop := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	if err := Check(netip.MustParseAddr("127.0.0.1"), DefaultPolicy(), loop, false); err == nil {
		t.Fatal("a datasource opened loopback for itself")
	}
	meta := []netip.Prefix{netip.MustParsePrefix("169.254.0.0/16")}
	if err := Check(netip.MustParseAddr("169.254.169.254"), pol("169.254.0.0/16"), meta, false); err == nil {
		t.Fatal("metadata reachable")
	}
	// narrowing inside what the operator allows
	p := pol("10.0.0.0/8")
	narrow := []netip.Prefix{netip.MustParsePrefix("10.1.0.0/16")}
	if err := Check(netip.MustParseAddr("10.1.2.3"), p, narrow, false); err != nil {
		t.Fatal(err)
	}
	if err := Check(netip.MustParseAddr("10.2.0.1"), p, narrow, false); err == nil {
		t.Fatal("outside the datasource's own range")
	}
	if err := Check(netip.MustParseAddr("8.8.8.8"), p, narrow, false); err == nil {
		t.Fatal("public address outside the datasource's own range")
	}
}

func TestParseRanges(t *testing.T) {
	if r, err := ParseRanges([]string{"10.0.0.0/8", "1.2.3.4", "::1", "10.1.2.3/8"}); err != nil || len(r) != 4 || r[3].String() != "10.0.0.0/8" {
		t.Fatalf("%v %v", r, err)
	}
	for _, bad := range []string{"", "nope", "10.0.0.0/33", "1.2.3"} {
		if _, err := ParseRanges([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func setPlatform(t *testing.T, p Policy) {
	old := Platform()
	SetPlatform(p)
	t.Cleanup(func() { SetPlatform(old) })
}

// The check is on the resolved address, so a name that resolves to loopback (DNS rebinding style) is blocked, and
// so are other spellings of the same address.
func TestHostnamesAndSpellingsResolvingToLoopbackAreBlocked(t *testing.T) {
	setPlatform(t, DefaultPolicy())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	for _, host := range []string{"localhost", "127.0.0.1", "127.1", "2130706433", "0x7f000001", "0177.0.0.1", "[::1]", "[::ffff:127.0.0.1]", "0.0.0.0", "ip6-localhost"} {
		resp, err := NewClient(Options{}).Get("http://" + host + ":" + port)
		if err == nil {
			resp.Body.Close()
			t.Errorf("%s reached the loopback server", host)
			continue
		}
		var ne *net.DNSError
		if !errors.Is(err, ErrBlocked) && !errors.As(err, &ne) && !strings.Contains(err.Error(), "refused") && !strings.Contains(err.Error(), "invalid") {
			t.Logf("%s: %v", host, err)
		}
	}
	// The operator's allowance (and only that) opens it, per range.
	setPlatform(t, pol("127.0.0.1/32"))
	resp, err := NewClient(Options{}).Get("http://localhost:" + port)
	if err != nil {
		t.Fatalf("operator allowed 127.0.0.1: %v", err)
	}
	resp.Body.Close()
	// ... and a datasource list that excludes it narrows it away again.
	_, err = NewClient(Options{Narrow: []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}}).Get("http://127.0.0.1:" + port)
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("narrowing: %v", err)
	}
}

func TestMetadataBlockedAtDialEvenIfOperatorAllowsEverything(t *testing.T) {
	setPlatform(t, pol("0.0.0.0/0", "::/0"))
	for _, u := range []string{"http://169.254.169.254/latest/meta-data/", "http://[fd00:ec2::254]/", "http://100.100.100.200/", "http://192.0.0.192/", "http://168.63.129.16/"} {
		c := NewClient(Options{Timeout: 2 * time.Second})
		if resp, err := c.Get(u); err == nil || !errors.Is(err, ErrBlocked) {
			if resp != nil {
				resp.Body.Close()
			}
			t.Errorf("%s: %v", u, err)
		}
	}
}

func TestPlatformDefaultsAreSecure(t *testing.T) {
	d := DefaultPolicy()
	if !d.BlockPrivate || d.AllowInsecureTLS || len(d.Allowed) != 0 {
		t.Fatalf("%+v", d)
	}
}

func TestClientBlocksLoopbackUnlessAllowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer srv.Close()
	setPlatform(t, DefaultPolicy())
	_, err := NewClient(Options{}).Get(srv.URL)
	if err == nil || !errors.Is(err, ErrBlocked) {
		t.Fatalf("want ErrBlocked, got %v", err)
	}
	resp, err := NewClient(Options{AllowLoopback: true}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer srv.Close()
	resp, err := NewClient(Options{AllowLoopback: true}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 302 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestEmbeddedIPv4Forms(t *testing.T) {
	p := Policy{BlockPrivate: true, Allowed: []netip.Prefix{netip.MustParsePrefix("::/0"), netip.MustParsePrefix("0.0.0.0/0")}}
	for _, s := range []string{
		"64:ff9b::a9fe:a9fe", "2002:a9fe:a9fe::1", "::a9fe:a9fe", "::ffff:169.254.169.254",
		"2001:0:a9fe:a9fe::1",      // Teredo server is metadata
		"2001:0:1:2:0:0:5601:5601", // Teredo client obfuscated: ^0x5601 = a9fe
	} {
		if err := Check(netip.MustParseAddr(s), p, nil, false); err == nil {
			t.Errorf("%s reaches metadata and must be blocked even when allowed", s)
		}
	}
	// private IPv4 embedded in NAT64 follows the private policy
	d := Policy{BlockPrivate: true}
	if err := Check(netip.MustParseAddr("64:ff9b::a00:1"), d, nil, false); err == nil {
		t.Error("NAT64 embedded 10.0.0.1 must be blocked")
	}
	if err := Check(netip.MustParseAddr("64:ff9b::808:808"), d, nil, false); err != nil {
		t.Errorf("NAT64 embedded public address must pass: %v", err)
	}
}

func TestExtraBlockedRanges(t *testing.T) {
	p := Policy{ExtraBlocked: []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}, Allowed: []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}}
	if err := Check(netip.MustParseAddr("203.0.113.5"), p, nil, false); err == nil {
		t.Error("operator extra blocked range must win over allowed")
	}
	if err := Check(netip.MustParseAddr("100.96.0.1"), DefaultPolicy(), nil, false); err == nil {
		// 100.96/16 is shared space: blocked only as private, and allowed once the operator allows it
		t.Log("blocked as private by default")
	}
	if err := Check(netip.MustParseAddr("100.96.0.1"), Policy{}, nil, false); err != nil {
		t.Errorf("100.96/16 is not metadata: %v", err)
	}
}

// R88-04: ranges that are not routable on the public internet are blocked like loopback; an operator may allow one; NAT64 and 6to4 keep
// following the embedded address.
func TestReservedRangesAreBlockedUnlessAllowed(t *testing.T) {
	for _, s := range []string{"198.18.0.1", "198.19.255.254", "192.0.0.8", "240.0.0.1", "255.255.255.254", "255.255.255.255", "192.88.99.1", "2001::1", "2001:0:4136:e378:8000:63bf:3fff:fdd2",
		"::ffff:198.18.0.1", "64:ff9b::c612:1", "2002:c612:1::1", "64:ff9b:1::7f00:1", "64:ff9b:1::808:808", "64:ff9b:1:ffff::1", "fec0::1", "feff::1"} {
		if err := Check(netip.MustParseAddr(s), DefaultPolicy(), nil, false); err == nil {
			t.Errorf("%s must be blocked", s)
		}
	}
	for _, s := range []string{"198.17.255.255", "198.20.0.0", "192.0.1.1", "93.184.216.34", "64:ff9b::808:808", "2002:808:808::1", "2606:4700::1111"} {
		if err := Check(netip.MustParseAddr(s), DefaultPolicy(), nil, false); err != nil {
			t.Errorf("%s must pass: %v", s, err)
		}
	}
	allow := Policy{BlockPrivate: true, Allowed: []netip.Prefix{netip.MustParsePrefix("198.18.0.0/15")}}
	if err := Check(netip.MustParseAddr("198.18.0.1"), allow, nil, false); err != nil {
		t.Errorf("an operator allowance must open the benchmarking range: %v", err)
	}
	if err := Check(netip.MustParseAddr("240.0.0.1"), allow, nil, false); err == nil {
		t.Error("an allowance for one reserved range must not open the others")
	}
}
