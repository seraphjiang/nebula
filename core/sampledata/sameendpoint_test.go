package sampledata

import "testing"

// X25.p26-4: a write credential must point at the same server: host AND port.
func TestSameEndpointComparesPort(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"https://es.example.com:9200", "https://es.example.com:9200", true},
		{"https://es.example.com:9200", "https://es.example.com:9201", false},
		{"http://127.0.0.1:19200", "http://127.0.0.1:19201", false},
		{"https://es.example.com", "https://es.example.com:443", true},
		{"http://es.example.com", "http://es.example.com:80", true},
		{"https://es.example.com", "https://es.example.com:8443", false},
		{"https://es.example.com:9200/", "https://es.example.com:9200", true},
		{"https://ES.example.com:9200", "https://es.example.com:9200", true},
		{"https://es.example.com:9200", "http://es.example.com:9200", false},
		{"https://es.example.com:9200/a", "https://es.example.com:9200/b", false},
		{"https://es.example.com:9200", "https://other.example.com:9200", false},
		{"://bad", "https://es.example.com", false},
	} {
		if got := SameEndpoint(Conn{BaseURL: c.a}, Conn{BaseURL: c.b}); got != c.want {
			t.Errorf("SameEndpoint(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
