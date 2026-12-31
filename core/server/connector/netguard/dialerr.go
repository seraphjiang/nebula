package netguard

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/url"
	"strings"
	"syscall"
)

// DialClass is what kind of failure an outbound call had. It is the one place that turns a transport error into a sentence a workspace administrator
// may read: the text of the raw error names the server's resolver (`dial tcp: lookup name on 127.0.0.53:53`), its network and the address it tried, which
// is the operator's setup and not the administrator's business (R160-02). The raw error goes to the log.
type DialClass string

const (
	DialName    DialClass = "name"    // the name did not resolve
	DialRefused DialClass = "refused" // the port answered with a refusal
	DialTimeout DialClass = "timeout"
	DialTLS     DialClass = "tls"
	DialBlocked DialClass = "blocked" // the address policy refused the destination
	DialOther   DialClass = "other"
)

// PlainDialError classifies err and returns one plain sentence for it. The sentence never contains a name, an address, a port or the resolver.
func PlainDialError(err error) (string, DialClass) {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if errors.Is(err, ErrBlocked) {
		return BlockedSentence, DialBlocked
	}
	var (
		dns *net.DNSError
		ne  net.Error
		ua  x509.UnknownAuthorityError
		hn  x509.HostnameError
		ci  x509.CertificateInvalidError
		cv  *tls.CertificateVerificationError
		rh  tls.RecordHeaderError
		ae  *tls.AlertError
	)
	switch {
	case errors.As(err, &dns) && !dns.IsTimeout:
		return "The name could not be found. Check the address.", DialName
	case errors.Is(err, syscall.ECONNREFUSED):
		return "The connection was refused. Check the address and the port.", DialRefused
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return "The server did not answer in time. Check the address and the network.", DialTimeout
	case errors.As(err, &ua) || errors.As(err, &hn) || errors.As(err, &ci) || errors.As(err, &cv) || errors.As(err, &rh) || errors.As(err, &ae) || strings.Contains(err.Error(), "tls:") || strings.Contains(err.Error(), "x509:"):
		return "The secure connection could not be set up. Check the address and the certificate.", DialTLS
	}
	return "The connection failed. Check the address and the network.", DialOther
}
