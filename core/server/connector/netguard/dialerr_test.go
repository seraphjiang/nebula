package netguard

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
)

// R160-02: every transport failure reaches a workspace administrator as one plain sentence; the resolver, the address and the port stay in the log.
func TestPlainDialErrorShapes(t *testing.T) {
	op := func(inner error) error {
		return &url.Error{Op: "Get", URL: "https://secret-host.internal:9200/x", Err: &net.OpError{Op: "dial", Net: "tcp", Err: inner}}
	}
	cases := []struct {
		name  string
		err   error
		class DialClass
		want  string
	}{
		{"resolver no such host", op(&net.DNSError{Err: "no such host", Name: "secret-host.internal", Server: "127.0.0.53:53", IsNotFound: true}), DialName, "The name could not be found. Check the address."},
		{"resolver server misbehaving", op(&net.DNSError{Err: "server misbehaving", Name: "secret-host.internal", Server: "10.0.0.2:53"}), DialName, "The name could not be found. Check the address."},
		{"refused", op(&os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}), DialRefused, "The connection was refused. Check the address and the port."},
		{"deadline", op(context.DeadlineExceeded), DialTimeout, "The server did not answer in time. Check the address and the network."},
		{"net timeout", op(&net.DNSError{Err: "i/o timeout", Name: "secret-host.internal", Server: "127.0.0.53:53", IsTimeout: true}), DialTimeout, "The server did not answer in time. Check the address and the network."},
		{"unknown authority", op(x509.UnknownAuthorityError{}), DialTLS, "The secure connection could not be set up. Check the address and the certificate."},
		{"hostname mismatch", op(x509.HostnameError{Host: "secret-host.internal", Certificate: &x509.Certificate{}}), DialTLS, "The secure connection could not be set up. Check the address and the certificate."},
		{"certificate verification", op(&tls.CertificateVerificationError{Err: x509.CertificateInvalidError{Reason: x509.Expired}}), DialTLS, "The secure connection could not be set up. Check the address and the certificate."},
		{"not tls", op(tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}), DialTLS, "The secure connection could not be set up. Check the address and the certificate."},
		{"reset", op(syscall.ECONNRESET), DialOther, "The connection failed. Check the address and the network."},
		{"eof", io.EOF, DialOther, "The connection failed. Check the address and the network."},
	}
	for _, c := range cases {
		got, class := PlainDialError(c.err)
		if got != c.want || class != c.class {
			t.Errorf("%s: %q (%s), want %q (%s)", c.name, got, class, c.want, c.class)
		}
		for _, leak := range []string{"127.0.0.53", "10.0.0.2", "secret-host", "lookup", "dial", "tcp", ":53", "9200", "no such host"} {
			if strings.Contains(got, leak) {
				t.Errorf("%s: the sentence names %q: %s", c.name, leak, got)
			}
		}
	}
	// a name that is a real resolver answer from this machine
	_, err := net.LookupHost("nebula-test-no-such-name.invalid")
	var dns *net.DNSError
	if errors.As(err, &dns) {
		if _, class := PlainDialError(&url.Error{Err: err}); class != DialName && !dns.IsTimeout {
			t.Errorf("a real resolver failure was %s", class)
		}
	}
}
