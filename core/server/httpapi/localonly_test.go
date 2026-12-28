package httpapi

import (
	"net/http/httptest"
	"testing"
)

func TestLocalOnlyRefusesForwardedAndRemote(t *testing.T) {
	a := LocalOnly(TokenAuth{"dev-admin": {TenantID: "dev", UserID: "dev-admin"}})
	cases := []struct {
		name, peer string
		hdr        map[string]string
		ok         bool
	}{
		{"loopback", "127.0.0.1:5000", nil, true},
		{"loopback v6", "[::1]:5000", nil, true},
		{"remote peer", "203.0.113.9:5000", nil, false},
		{"unparsable peer", "garbage", nil, false},
		{"Forwarded", "127.0.0.1:5000", map[string]string{"Forwarded": "for=1.2.3.4"}, false},
		{"X-Forwarded-For", "127.0.0.1:5000", map[string]string{"X-Forwarded-For": "1.2.3.4"}, false},
		{"X-Forwarded-Host", "127.0.0.1:5000", map[string]string{"X-Forwarded-Host": "x"}, false},
		{"X-Forwarded-Proto", "127.0.0.1:5000", map[string]string{"X-Forwarded-Proto": "https"}, false},
		{"X-Real-IP", "127.0.0.1:5000", map[string]string{"X-Real-IP": "1.2.3.4"}, false},
		{"Via", "127.0.0.1:5000", map[string]string{"Via": "1.1 proxy"}, false},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/v1/x", nil)
		r.RemoteAddr = c.peer
		r.Host = "127.0.0.1:8210"
		r.Header.Set("Authorization", "Bearer dev-admin")
		for k, v := range c.hdr {
			r.Header.Set(k, v)
		}
		if _, ok := a.Authenticate(r); ok != c.ok {
			t.Errorf("%s: got %v want %v", c.name, ok, c.ok)
		}
	}
}

func TestLocalOnlyRefusesForeignHost(t *testing.T) {
	a := LocalOnly(TokenAuth{"dev-admin": {TenantID: "dev", UserID: "dev-admin"}}, "127.0.0.2:8210")
	for host, want := range map[string]bool{"evil.example": false, "evil.example:8210": false, "localhost:8210": true, "[::1]:8210": true, "127.0.0.2:8210": true, "127.0.0.3:8210": false} {
		r := httptest.NewRequest("GET", "/v1/x", nil)
		r.RemoteAddr, r.Host = "127.0.0.1:5000", host
		r.Header.Set("Authorization", "Bearer dev-admin")
		if _, ok := a.Authenticate(r); ok != want {
			t.Errorf("Host %q: got %v want %v", host, ok, want)
		}
	}
}
