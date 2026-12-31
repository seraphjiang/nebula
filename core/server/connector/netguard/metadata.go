package netguard

import (
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// MetadataService is one of the two cloud credential endpoints the server may call for its OWN identity (X46.1: an instance role, a container
// role). They are link-local, so the datasource clients above block them for ever; the one use that needs them is a fixed call chosen by the
// server's code, never by a datasource, and it goes through NewMetadataClient, which dials that one address and nothing else.
type MetadataService string

const (
	InstanceMetadata  MetadataService = "instance"  // EC2 instance metadata (IMDSv2)
	ContainerMetadata MetadataService = "container" // ECS and Fargate task credentials
)

var metadataAddr = map[MetadataService]netip.Addr{
	InstanceMetadata:  netip.MustParseAddr("169.254.169.254"),
	ContainerMetadata: netip.MustParseAddr("169.254.170.2"),
}

// MetadataBase is the base URL of the service.
func MetadataBase(s MetadataService) string { return "http://" + metadataAddr[s].String() }

// NewMetadataClient is an HTTP client that connects to the address of s only: no proxy, no redirects, a short timeout. Any other destination, also
// one that a redirect or a changed name would lead to, is refused at dial time.
func NewMetadataClient(s MetadataService) *http.Client {
	want := metadataAddr[s]
	d := &net.Dialer{Timeout: 2 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil || ip != want {
			slog.Warn("destination address blocked", "reason", "only the "+string(s)+" credential endpoint may be called here")
			return BlockedError{}
		}
		return nil
	}}
	return &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{Proxy: nil, DialContext: d.DialContext, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
