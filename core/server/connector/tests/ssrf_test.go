// Package tests holds cross connector checks.
package tests

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/clickhouse"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/connector/opensearch"
	"nebula.dev/nebula/core/server/connector/prometheus"
	"nebula.dev/nebula/core/server/connector/s3"
)

// A tenant admin writes the datasource config. With no operator allowance, naming 127.0.0.1 in the datasource's own
// allowedAddressRanges (or a loopback allowLoopback flag) must not open loopback: Test and Query both fail on every
// connector that takes an address. Datadog and CloudWatch cannot be pointed at an address at all (fixed hosts).
func TestTenantConfigCannotOpenLoopback(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true; w.WriteHeader(200) }))
	defer srv.Close()
	old := netguard.Platform()
	t.Cleanup(func() { netguard.SetPlatform(old) })
	netguard.SetPlatform(netguard.DefaultPolicy())

	secrets := map[string]string{"accessKeyId": "A", "secretAccessKey": "topsecretkey"}
	cases := []struct {
		name string
		c    connector.Connector
		cfg  string
		q    string
	}{
		{"opensearch", opensearch.New(opensearch.Options{}), `{"baseUrl":"` + srv.URL + `","allowedAddressRanges":["127.0.0.1/32"]}`, `{"index":"i","query":"{}"}`},
		{"prometheus", prometheus.New(prometheus.Options{}), `{"baseUrl":"` + srv.URL + `","allowedAddressRanges":["127.0.0.1/32"]}`, `{"query":"up"}`},
		{"clickhouse", clickhouse.New(), `{"url":"` + srv.URL + `","allowedAddressRanges":["127.0.0.1/32"],"allowLoopback":true}`, `{"sql":"select 1"}`},
		{"s3", s3.New(), `{"endpoint":"` + srv.URL + `","allowedAddressRanges":["127.0.0.1/32"],"allowLoopback":true}`, `{"op":"list","bucket":"b"}`},
	}
	for _, tc := range cases {
		in := connector.Instance{Config: json.RawMessage(tc.cfg), Secrets: secrets}
		if err := tc.c.Test(context.Background(), in); err == nil {
			t.Errorf("%s: Test reached loopback", tc.name)
		}
		if _, err := tc.c.Query(context.Background(), in, connector.Request{Query: json.RawMessage(tc.q), MaxRows: 10}); err == nil {
			t.Errorf("%s: Query reached loopback", tc.name)
		} else if errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	if hit {
		t.Fatal("the loopback server received a request")
	}
}
