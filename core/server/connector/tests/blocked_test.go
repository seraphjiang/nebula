package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/clickhouse"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/connector/opensearch"
	"nebula.dev/nebula/core/server/connector/prometheus"
	"nebula.dev/nebula/core/server/connector/s3"
	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/registry"
)

var (
	ipLiteral = regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b|\[?[0-9a-fA-F:]{2,}::[0-9a-fA-F:]*\]?`)
	leakWords = []string{"private", "loopback", "link-local", "metadata", "allowedaddressranges", "allowed_address_ranges", "connectors.", "netguard", "range", "cidr"}
)

func assertPlain(t *testing.T, who, text string) {
	t.Helper()
	if text != netguard.BlockedSentence && !strings.Contains(text, netguard.BlockedSentence) {
		t.Errorf("%s: not the one blocked sentence: %q", who, text)
	}
	if ipLiteral.MatchString(text) {
		t.Errorf("%s: carries an IP literal: %q", who, text)
	}
	low := strings.ToLower(text)
	for _, w := range leakWords {
		if strings.Contains(low, w) {
			t.Errorf("%s: carries %q: %q", who, w, text)
		}
	}
}

// R161-01: every blocked destination answers with the same sentence; the address and the setting name stay in the log.
func TestBlockedDestinationIsOneSentenceEverywhere(t *testing.T) {
	old := netguard.Platform()
	t.Cleanup(func() { netguard.SetPlatform(old) })
	netguard.SetPlatform(netguard.DefaultPolicy())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer srv.Close()
	targets := map[string]string{
		"loopback": srv.URL,
		"private":  "http://10.1.2.3:9",
		"metadata": "http://169.254.169.254",
		"ipv6":     "http://[::1]:9",
	}
	secrets := map[string]string{"accessKeyId": "A", "secretAccessKey": "topsecretkey"}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for tn, u := range targets {
		cases := []struct {
			name string
			c    connector.Connector
			cfg  string
			sec  map[string]string
		}{
			{"opensearch", opensearch.New(opensearch.Options{}), `{"baseUrl":"` + u + `"}`, nil},
			{"prometheus", prometheus.New(prometheus.Options{}), `{"baseUrl":"` + u + `"}`, nil},
			{"clickhouse", clickhouse.New(), `{"url":"` + u + `"}`, nil},
			{"s3", s3.New(), `{"endpoint":"` + u + `","bucket":"b","region":"us-east-1"}`, secrets},
		}
		for _, tc := range cases {
			in := connector.Instance{Config: json.RawMessage(tc.cfg), Secrets: tc.sec}
			if err := tc.c.Test(ctx, in); err == nil {
				t.Errorf("%s/%s: Test succeeded", tc.name, tn)
			} else {
				assertPlain(t, tc.name+"/"+tn+" Test", err.Error())
			}
		}
		// the extension source fetcher and the registry client use the same guarded client
		hc := netguard.NewClient(netguard.Options{})
		sc, err := extsrc.NewS3Client(extsrc.S3Config{Endpoint: u, Bucket: "bkt-test", Region: "us-east-1"}, hc, time.Now)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := sc.Get(ctx, "x", 10, ""); err == nil {
			t.Errorf("extsrc/%s: Get succeeded", tn)
		} else {
			assertPlain(t, "extsrc/"+tn, err.Error())
		}
		rc, err := registry.New("r", u+"/", registry.Options{HTTP: hc, AllowUnsignedIndex: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rc.Index(ctx); err == nil {
			t.Errorf("registry/%s: Index succeeded", tn)
		} else {
			assertPlain(t, "registry/"+tn, err.Error())
		}
	}
}
