package cx

import (
	"errors"
	"net/netip"
	"testing"
)

func TestNetPolicy(t *testing.T) {
	rng, err := ParseRanges([]string{"169.254.0.0/16", "10.1.2.3", "fd00:ec2::/32"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		ip      string
		pol     NetPolicy
		blocked bool
	}{
		{"8.8.8.8", NetPolicy{}, false},
		{"10.0.0.5", NetPolicy{}, false}, // private ranges are allowed by default
		{"127.0.0.1", NetPolicy{}, true},
		{"::1", NetPolicy{}, true},
		{"::ffff:127.0.0.1", NetPolicy{}, true}, // v4-mapped must not bypass
		{"127.0.0.1", NetPolicy{AllowLoopback: true}, false},
		{"169.254.10.10", NetPolicy{}, true},
		{"169.254.10.10", NetPolicy{AllowedRanges: rng}, false},
		{"169.254.169.254", NetPolicy{AllowedRanges: rng, AllowLoopback: true}, true},
		{"::ffff:169.254.169.254", NetPolicy{AllowedRanges: rng}, true},
		{"fd00:ec2::254", NetPolicy{AllowedRanges: rng}, true},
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
