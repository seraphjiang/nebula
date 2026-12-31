package cx

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
)

// R160-02 through the client every connector built on cx uses: the error a workspace administrator reads names neither the resolver nor the address.
func TestTransportErrorsReachTheCallerAsOnePlainSentence(t *testing.T) {
	cl, err := NewClient(NetPolicy{AllowLoopback: true}, TLSOptions{})
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close() // nothing listens there now: a refusal
	for name, tc := range map[string]struct{ url, want string }{
		"refused": {"http://" + addr + "/x", "The connection was refused. Check the address and the port."},
		"name":    {"http://nebula-test-no-such-name.invalid/x", "The name could not be found. Check the address."},
	} {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, tc.url, nil)
		_, err := Do(cl, req, 1024)
		if err == nil {
			t.Fatalf("%s: no error", name)
		}
		var e *Error
		if !asCx(err, &e) || e.Msg != tc.want {
			t.Errorf("%s: %v", name, err)
		}
		for _, leak := range []string{"127.0.0", "lookup", "dial", "tcp", ":53", "invalid"} {
			if strings.Contains(err.Error(), leak) {
				t.Errorf("%s: the error names %q: %v", name, leak, err)
			}
		}
	}
}

func asCx(err error, e **Error) bool {
	ce, ok := err.(*Error)
	if ok {
		*e = ce
	}
	return ok
}
