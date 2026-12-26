package cx

import (
	"errors"
	"net/netip"
	"testing"

	"nebula.dev/nebula/core/server/connector/netguard"
)

func TestNetPolicy(t *testing.T) {
	old := netguard.Platform()
	t.Cleanup(func() { netguard.SetPlatform(old) })
	netguard.SetPlatform(netguard.DefaultPolicy())
	narrow, err := ParseRanges([]string{"8.8.8.0/24"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		ip      string
		pol     NetPolicy
		blocked bool
	}{
		{"8.8.8.8", NetPolicy{}, false},
		{"10.0.0.5", NetPolicy{}, true}, // private ranges are blocked unless the operator allows them
		{"127.0.0.1", NetPolicy{}, true},
		{"::1", NetPolicy{}, true},
		{"::ffff:127.0.0.1", NetPolicy{}, true}, // v4-mapped must not bypass
		{"127.0.0.1", NetPolicy{AllowLoopback: true}, false},
		{"127.0.0.1", NetPolicy{Narrow: narrow}, true}, // a datasource list never opens loopback
		{"169.254.10.10", NetPolicy{}, true},
		{"169.254.169.254", NetPolicy{AllowLoopback: true}, true},
		{"::ffff:169.254.169.254", NetPolicy{}, true},
		{"fd00:ec2::254", NetPolicy{}, true},
		{"100.100.100.200", NetPolicy{}, true},
		{"8.8.4.4", NetPolicy{Narrow: narrow}, true}, // outside the datasource's own range
		{"8.8.8.9", NetPolicy{Narrow: narrow}, false},
		{"0.0.0.0", NetPolicy{}, true},
		{"0.1.2.3", NetPolicy{}, true},
		{"224.0.0.1", NetPolicy{}, true},
		{"fe80::1", NetPolicy{}, true},
	}
	for _, c := range cases {
		err := c.pol.Check(netip.MustParseAddr(c.ip))
		if (err != nil) != c.blocked || (err != nil && !errors.Is(err, ErrBlocked)) {
			t.Errorf("%s: blocked=%v err=%v", c.ip, c.blocked, err)
		}
	}
	if _, err := ParseRanges([]string{"nope"}); !errors.Is(err, ErrBadRequest) {
		t.Fatal(err)
	}
}

func TestParseBaseURL(t *testing.T) {
	for _, bad := range []string{"", "ftp://x", "http://", "http://u:p@h", "http://h?x=1", "http://h#f", "//h"} {
		if _, err := ParseBaseURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := ParseBaseURL("https://h:9200/prefix"); err != nil {
		t.Fatal(err)
	}
}

func TestInsecureTLSNeedsTheOperator(t *testing.T) {
	old := netguard.Platform()
	t.Cleanup(func() { netguard.SetPlatform(old) })
	netguard.SetPlatform(netguard.DefaultPolicy())
	if _, err := NewClient(NetPolicy{}, TLSOptions{InsecureSkip: true}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("a datasource must not turn off TLS verification by itself: %v", err)
	}
	p := netguard.DefaultPolicy()
	p.AllowInsecureTLS = true
	netguard.SetPlatform(p)
	if _, err := NewClient(NetPolicy{}, TLSOptions{InsecureSkip: true}); err != nil {
		t.Fatal(err)
	}
}
