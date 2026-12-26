package clickhouse

import (
	"net/netip"

	"nebula.dev/nebula/core/server/connector/netguard"
)

// These tests talk to httptest servers on loopback, so the platform policy of the test process allows it, the way an
// operator would with connectors.allowed_address_ranges. Metadata addresses stay blocked whatever the policy says.
func init() {
	netguard.SetPlatform(netguard.Policy{BlockPrivate: true, Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}})
}
