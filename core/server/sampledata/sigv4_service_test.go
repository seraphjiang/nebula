package sampledata

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"nebula.dev/nebula/core/sampledata/awsverify"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/connector/opensearch"
	"nebula.dev/nebula/core/server/datasource"
)

// X50.1: a SigV4 datasource that passes Test connection also passes sample data plan, install and remove, for a domain (es) and a Serverless
// collection (aoss), with stored keys and with a separate write datasource. The store behind it refuses every request whose signature is not right.

const (
	sigAK, sigSK   = "AKIAREADKEY00000", "read/secret+0123456789abcdef"
	sigWAK, sigWSK = "AKIAWRITEKEY0000", "write/secret+0123456789abcdef"
	sigRegion      = "eu-west-1"
)

type sigStore struct {
	os              *fakeOS
	service         string
	key, secret     string // the only identity that may write
	readKey, readSK string // the identity that may only read: its writes answer 403
	bad, reqs       atomic.Int64
}

func (s *sigStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.reqs.Add(1)
	body, _ := io.ReadAll(r.Body)
	who := ""
	for _, id := range [][2]string{{s.key, s.secret}, {s.readKey, s.readSK}} {
		if id[0] != "" && awsverify.Verify(r, body, id[0], id[1], sigRegion, s.service) == nil {
			who = id[0]
		}
	}
	if who == "" {
		s.bad.Add(1)
		http.Error(w, `{"error":"the request signature does not match"}`, 403)
		return
	}
	if who == s.readKey && r.Method != "GET" && r.URL.Path != "/_cat/indices" {
		http.Error(w, `{"error":"no write permission"}`, 403)
		return
	}
	if s.service == "aoss" && (r.URL.Query().Has("refresh") || bytes.Contains(body, []byte(`"_id"`)) || bytes.Contains(body, []byte(`"settings"`)) || (r.Method == "GET" && r.URL.Path == "/")) {
		s.bad.Add(1)
		http.Error(w, `{"error":"not supported by a collection"}`, 400)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	switch {
	case r.Method == "GET" && r.URL.Path == "/":
		io.WriteString(w, `{"version":{"number":"2.11.0"}}`)
	case r.Method == "GET" && r.URL.Path == "/_cat/indices":
		io.WriteString(w, `[]`)
	default:
		s.os.ServeHTTP(w, r)
	}
}

func TestASigV4DatasourceThatPassesTestConnectionPassesSampleData(t *testing.T) {
	for _, service := range []string{"es", "aoss"} {
		t.Run(service, func(t *testing.T) {
			st := &sigStore{os: &fakeOS{indices: map[string]*idx{}}, service: service, key: sigWAK, secret: sigWSK, readKey: sigAK, readSK: sigSK}
			srv := httptest.NewServer(st)
			defer srv.Close()
			old := netguard.Platform()
			netguard.SetPlatform(netguard.Policy{Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}, BlockPrivate: true})
			defer netguard.SetPlatform(old)
			cfg := json.RawMessage(`{"baseUrl":"` + srv.URL + `","authType":"sigv4","region":"` + sigRegion + `","service":"` + service + `"}`)
			ro := map[string]string{"awsAccessKeyId": sigAK, "awsSecretAccessKey": sigSK}
			wr := map[string]string{"awsAccessKeyId": sigWAK, "awsSecretAccessKey": sigWSK}
			ds := fakeDS{m: map[string]*datasource.Resolved{
				"t1/os":   {ID: "os", Name: "domain", Type: "opensearch", Config: cfg, Secrets: ro},
				"t1/oswr": {ID: "oswr", Name: "domain-write", Type: "opensearch", Config: cfg, Secrets: wr},
			}}
			// 1. the same datasource passes Test connection
			if err := opensearch.Default().Test(as("t1", "admin"), connector.Instance{Config: cfg, Secrets: ro}); err != nil {
				t.Fatalf("test connection: %v", err)
			}
			aud := &recAudit{}
			svc, err := Open("", Options{Datasources: ds, Audit: aud})
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			admin := as("t1", "admin")
			r := Request{DatasourceID: "os", Datasets: []string{"logs", "traces", "metrics"}, Preset: "small", Confirm: true}
			// 2. plan works with the read identity (it only reads)
			pl, err := svc.Plan(admin, r)
			if err != nil || pl == nil {
				t.Fatalf("plan: %v", err)
			}
			if strings.Contains(err2s(err), `not supported for writing sample data`) {
				t.Fatal("the old refusal is back")
			}
			// 3. the read identity cannot write: a plain upstream refusal that points at writeDatasourceId, not a crash
			if _, err := svc.Install(admin, r); err == nil {
				svc.Wait()
				st2, _ := svc.Status(admin, "os")
				if len(st2) != 1 || st2[0].State == "installed" {
					t.Fatalf("a read only identity installed sample data: %+v", st2)
				}
			}
			// 4. with a write datasource at the same endpoint everything installs and removes, every request signed
			r.WriteDatasourceID = "oswr"
			if _, err := svc.Install(admin, r); err != nil {
				t.Fatalf("install: %v", err)
			}
			in := wait(t, e2(svc), admin, "os", "installed")
			if in.WriteDatasourceID != "oswr" {
				t.Fatalf("%+v", in)
			}
			// X25.p26-5: the status says which region and service the data was signed for
			if st3, _ := svc.Status(admin, "os"); len(st3) != 1 || st3[0].Signing != sigRegion+", "+service {
				t.Fatalf("signing: %+v", st3)
			}
			if len(st.os.indices) != 3 {
				t.Fatalf("indices: %d", len(st.os.indices))
			}
			if _, err := svc.Remove(admin, RemoveRequest{DatasourceID: "os", Confirm: true}, false); err != nil {
				t.Fatalf("remove: %v", err)
			}
			svc.Wait()
			if len(st.os.indices) != 0 {
				t.Fatalf("remove left %d indices (it must sign too)", len(st.os.indices))
			}
			if st.bad.Load() != 0 {
				t.Fatalf("%d requests were unsigned, mis-signed or used what a collection does not offer", st.bad.Load())
			}
			// 5. a write datasource at another endpoint is still refused
			if _, err := svc.Plan(admin, Request{DatasourceID: "os", Datasets: []string{"logs"}, Preset: "small", WriteDatasourceID: "elsewhere"}); err == nil {
				t.Fatal("unknown write datasource accepted")
			}
		})
	}
}

func err2s(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// e2 adapts a bare service to the helper that waits for an install.
func e2(s *Service) *env { return &env{svc: s} }
