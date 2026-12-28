package localreq

import (
	"net/http/httptest"
	"testing"
)

func TestCheck(t *testing.T) {
	cases := []struct {
		name, peer, host string
		hdr              map[string]string
		bound            []string
		ok               bool
	}{
		{"ip", "127.0.0.1:1", "127.0.0.1:8210", nil, nil, true},
		{"localhost", "127.0.0.1:1", "localhost:8210", nil, nil, true},
		{"localhost no port", "[::1]:1", "localhost", nil, nil, true},
		{"v6", "[::1]:1", "[::1]:8210", nil, nil, true},
		{"bound address", "127.0.0.1:1", "127.0.0.2:8210", nil, []string{"127.0.0.2:8210"}, true},
		{"bound address other port", "127.0.0.1:1", "127.0.0.2:9", nil, []string{"127.0.0.2:8210"}, false},
		{"rebinding host", "127.0.0.1:1", "evil.example:8210", nil, nil, false},
		{"rebinding host lookalike", "127.0.0.1:1", "localhost.evil.example", nil, nil, false},
		{"remote peer", "203.0.113.9:1", "127.0.0.1:8210", nil, nil, false},
		{"bad peer", "garbage", "127.0.0.1:8210", nil, nil, false},
		{"forwarded", "127.0.0.1:1", "127.0.0.1:8210", map[string]string{"X-Forwarded-For": "1.2.3.4"}, nil, false},
		{"via", "127.0.0.1:1", "127.0.0.1:8210", map[string]string{"Via": "1.1 p"}, nil, false},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr, r.Host = c.peer, c.host
		for k, v := range c.hdr {
			r.Header.Set(k, v)
		}
		if got := Check(r, c.bound...); got != c.ok {
			t.Errorf("%s: got %v want %v", c.name, got, c.ok)
		}
	}
}
