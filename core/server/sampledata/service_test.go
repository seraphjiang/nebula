package sampledata

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/sampledata"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/tenant"
)

// fakeOS keeps indices in memory; marker says whether the index carries the sample marker.
type fakeOS struct {
	mu       sync.Mutex
	indices  map[string]*idx
	authSeen []string
}
type idx struct {
	meta bool
	docs int
}

func (f *fakeOS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authSeen = append(f.authSeen, r.Header.Get("Authorization"))
	body, _ := io.ReadAll(r.Body)
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.URL.Path == "/_bulk":
		lines := strings.Split(strings.TrimSpace(string(body)), "\n")
		for i := 0; i < len(lines); i += 2 {
			var a struct {
				Index struct {
					I string `json:"_index"`
				}
			}
			json.Unmarshal([]byte(lines[i]), &a)
			if x := f.indices[a.Index.I]; x != nil {
				x.docs++
			}
		}
		io.WriteString(w, `{"errors":false}`)
	case r.Method == "GET" && len(p) == 2 && p[1] == "_mapping":
		x := f.indices[p[0]]
		if x == nil {
			http.NotFound(w, r)
			return
		}
		m := `{}`
		if x.meta {
			m = `{"nebula-sample":{}}`
		}
		io.WriteString(w, `{"`+p[0]+`":{"mappings":{"_meta":`+m+`}}}`)
	case r.Method == "PUT" && len(p) == 1:
		f.indices[p[0]] = &idx{meta: strings.Contains(string(body), "nebula-sample")}
		io.WriteString(w, `{}`)
	case r.Method == "DELETE" && len(p) == 1:
		delete(f.indices, p[0])
		io.WriteString(w, `{}`)
	default:
		http.Error(w, "unexpected", 400)
	}
}

type fakeDS struct {
	m map[string]*datasource.Resolved
}

func (f fakeDS) Resolve(ctx context.Context, id string) (*datasource.Resolved, error) {
	p, _ := tenant.PrincipalFrom(ctx)
	if r, ok := f.m[p.TenantID+"/"+id]; ok {
		return r, nil
	}
	return nil, apierr.NotFound("no such datasource", "")
}

type recAudit struct {
	mu sync.Mutex
	e  []audit.Entry
}

func (a *recAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.e = append(a.e, e)
	return nil
}

type env struct {
	svc *Service
	os  *fakeOS
	url string
	aud *recAudit
	ds  fakeDS
}

func setup(t *testing.T) *env {
	f := &fakeOS{indices: map[string]*idx{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	// the operator allows loopback, as for the dev stack; the default policy is tested separately
	old := netguard.Platform()
	netguard.SetPlatform(netguard.Policy{Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}, BlockPrivate: true})
	t.Cleanup(func() { netguard.SetPlatform(old) })
	cfg := func(extra string) json.RawMessage {
		return json.RawMessage(`{"baseUrl":"` + srv.URL + `"` + extra + `}`)
	}
	ds := fakeDS{m: map[string]*datasource.Resolved{
		"t1/os":    {ID: "os", Name: "demo-os", Type: "opensearch", Config: cfg(`,"authType":"basic","username":"u"`), Secrets: map[string]string{"password": "pw-ro-1234"}},
		"t1/oswr":  {ID: "oswr", Name: "demo-os-write", Type: "opensearch", Config: cfg(`,"authType":"basic","username":"w"`), Secrets: map[string]string{"password": "pw-rw-5678"}},
		"t1/other": {ID: "other", Name: "elsewhere", Type: "opensearch", Config: json.RawMessage(`{"baseUrl":"http://127.0.0.1:1"}`)},
		"t1/prom":  {ID: "prom", Name: "prom", Type: "prometheus", Config: json.RawMessage(`{"baseUrl":"` + srv.URL + `"}`)},
		"t1/s3":    {ID: "s3", Name: "bucket", Type: "s3", Config: json.RawMessage(`{}`)},
		"t2/os":    {ID: "os", Name: "t2-os", Type: "opensearch", Config: cfg("")},
	}}
	aud := &recAudit{}
	svc, err := Open("", Options{Datasources: ds, Audit: aud})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	return &env{svc: svc, os: f, url: srv.URL, aud: aud, ds: ds}
}

func as(tn string, scopes ...string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: "u-" + tn, Scopes: scopes})
}

func wait(t *testing.T, e *env, ctx context.Context, dsID, want string) Install {
	t.Helper()
	e.svc.Wait()
	st, err := e.svc.Status(ctx, dsID)
	if err != nil || len(st) != 1 || st[0].State != want {
		t.Fatalf("status: %+v err %v, want state %s", st, err, want)
	}
	return st[0]
}

func req() Request {
	return Request{DatasourceID: "os", Datasets: []string{"logs", "traces", "metrics"}, Preset: "small", Confirm: true}
}

func code(err error) string {
	if ae, ok := err.(*apierr.Error); ok {
		return ae.Code
	}
	return ""
}

func TestInstallRefreshRemoveTracksExactlyWhatWasCreated(t *testing.T) {
	e := setup(t)
	admin := as("t1", "admin", "read")
	in, err := e.svc.Install(admin, req())
	if err != nil || in.State != "installing" {
		t.Fatalf("install: %+v %v", in, err)
	}
	got := wait(t, e, admin, "os", "installed")
	if got.Mode != "deterministic" || got.Seed != sampledata.SampleSeed || len(got.Targets) != 3 || got.Rows == 0 || got.Progress.Done != got.Progress.Total {
		t.Fatalf("install row: %+v", got)
	}
	for _, tg := range got.Targets {
		if x := e.os.indices[tg.Name]; x == nil || !x.meta || x.docs == 0 {
			t.Fatalf("index %s: %+v", tg.Name, x)
		}
	}
	// Somebody else's index in the same store must survive everything.
	e.os.indices["otel-logs-prod"] = &idx{docs: 5}
	// Refresh: install again, random mode with a pinned seed, the row is reused and the seed is reported.
	r := req()
	r.Mode, r.Seed = "random", 777
	in2, err := e.svc.Install(admin, r)
	if err != nil || in2.ID != got.ID {
		t.Fatalf("refresh: %+v %v", in2, err)
	}
	g2 := wait(t, e, admin, "os", "installed")
	if g2.Mode != "random" || g2.Seed != 777 {
		t.Fatalf("refresh row %+v", g2)
	}
	// Removal needs confirmation, then deletes exactly the tracked targets.
	if _, err := e.svc.Remove(admin, RemoveRequest{DatasourceID: "os"}, false); code(err) != "confirmation_required" {
		t.Fatalf("remove without confirm: %v", err)
	}
	if _, err := e.svc.Remove(admin, RemoveRequest{DatasourceID: "os", Confirm: true}, false); err != nil {
		t.Fatal(err)
	}
	e.svc.Wait()
	if st, _ := e.svc.Status(admin, ""); len(st) != 0 {
		t.Fatalf("install row must be gone: %+v", st)
	}
	if len(e.os.indices) != 1 || e.os.indices["otel-logs-prod"] == nil {
		t.Fatalf("only the sample indices may be deleted: %v", e.os.indices)
	}
	// audit trail: start and finish of both jobs, no secret, actor from the principal
	var acts []string
	for _, a := range e.aud.e {
		acts = append(acts, a.Action+":"+a.Outcome)
		if strings.Contains(strings.ToLower(jsonStr(a.Detail)), "pw-") {
			t.Fatalf("secret in audit: %+v", a)
		}
	}
	want := []string{"sampledata.install:ok", "sampledata.install.finish:ok", "sampledata.install:ok", "sampledata.install.finish:ok", "sampledata.remove:ok", "sampledata.remove.finish:ok"}
	if strings.Join(acts, ",") != strings.Join(want, ",") {
		t.Fatalf("audit %v", acts)
	}
}

func jsonStr(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestSafetyGuards(t *testing.T) {
	e := setup(t)
	admin := as("t1", "admin")
	// not admin
	if _, err := e.svc.Install(as("t1", "read", "write"), req()); code(err) != "insufficient_scope" {
		t.Fatalf("non admin: %v", err)
	}
	if _, err := e.svc.Plan(as("t1", "read"), req()); code(err) != "insufficient_scope" {
		t.Fatalf("plan non admin: %v", err)
	}
	// no confirmation
	r := req()
	r.Confirm = false
	if _, err := e.svc.Install(admin, r); code(err) != "confirmation_required" || len(e.os.indices) != 0 {
		t.Fatalf("confirm: %v", err)
	}
	// plan writes nothing and lists the targets
	pl, err := e.svc.Plan(admin, req())
	if err != nil || len(pl.Targets) != 3 || len(e.os.indices) != 0 {
		t.Fatalf("plan: %+v %v", pl, err)
	}
	// unknown or other tenant's datasource
	r = req()
	r.DatasourceID = "nope"
	if _, err := e.svc.Install(admin, r); code(err) != "not_found" {
		t.Fatalf("unknown datasource: %v", err)
	}
	// unsupported datasource type
	r.DatasourceID = "s3"
	if _, err := e.svc.Install(admin, r); err == nil || !strings.Contains(err.Error(), "s3") {
		t.Fatalf("s3: %v", err)
	}
	// namespace without the word sample
	r = req()
	r.Options = map[string]string{"namespace": "prod"}
	if _, err := e.svc.Install(admin, r); err == nil || len(e.os.indices) != 0 {
		t.Fatalf("namespace: %v", err)
	}
	// collision with a non sample index: refused, nothing written, the foreign index is untouched
	e.os.indices["otel-traces-nebula-sample"] = &idx{docs: 3}
	if _, err := e.svc.Install(admin, req()); code(err) != "sample_data_collision" {
		t.Fatalf("collision: %v", err)
	}
	if len(e.os.indices) != 1 || e.os.indices["otel-traces-nebula-sample"].docs != 3 {
		t.Fatalf("store changed: %v", e.os.indices)
	}
	if st, _ := e.svc.Status(admin, ""); len(st) != 0 {
		t.Fatal("a refused install must not be tracked")
	}
	// write datasource must be the same endpoint
	delete(e.os.indices, "otel-traces-nebula-sample")
	r = req()
	r.WriteDatasourceID = "other"
	if _, err := e.svc.Install(admin, r); code(err) != "write_datasource_mismatch" {
		t.Fatalf("write mismatch: %v", err)
	}
	// prometheus datasource that is really an OpenSearch fake: remote write is not accepted there
	r = req()
	r.DatasourceID = "prom"
	r.Datasets = []string{"metrics"}
	if _, err := e.svc.Install(admin, r); err == nil {
		t.Fatal("prometheus without a receiver must be refused")
	}
	// operator switch
	off := false
	e.svc.o.Enabled = func(context.Context) bool { return off }
	if _, err := e.svc.Install(admin, req()); code(err) != "sample_data_disabled" {
		t.Fatalf("disabled: %v", err)
	}
}

func TestSeparateWriteCredentialIsUsedAndNeverExposed(t *testing.T) {
	e := setup(t)
	admin := as("t1", "admin")
	r := req()
	r.Datasets = []string{"logs"}
	r.WriteDatasourceID = "oswr"
	if _, err := e.svc.Install(admin, r); err != nil {
		t.Fatal(err)
	}
	in := wait(t, e, admin, "os", "installed")
	if in.WriteDatasourceID != "oswr" {
		t.Fatalf("%+v", in)
	}
	// the write credential (w:pw-rw-5678) was sent to the store, the read one was not used for writes
	var sawWrite bool
	for _, a := range e.os.authSeen {
		if strings.Contains(a, "dzpwdy1ydy01Njc4") { // base64 of w:pw-rw-5678
			sawWrite = true
		}
	}
	if !sawWrite {
		t.Fatalf("write credential not used: %v", e.os.authSeen)
	}
	if b := jsonStr(in); strings.Contains(b, "pw-") {
		t.Fatalf("secret in status: %s", b)
	}
}

func TestOtherTenantSeesAndRemovesNothing(t *testing.T) {
	e := setup(t)
	if _, err := e.svc.Install(as("t1", "admin"), req()); err != nil {
		t.Fatal(err)
	}
	e.svc.Wait()
	t2 := as("t2", "admin")
	if st, _ := e.svc.Status(t2, ""); len(st) != 0 {
		t.Fatalf("tenant leak: %+v", st)
	}
	if _, err := e.svc.Remove(t2, RemoveRequest{DatasourceID: "os", Confirm: true}, false); code(err) != "not_found" {
		t.Fatalf("cross tenant remove: %v", err)
	}
	if len(e.os.indices) != 3 {
		t.Fatal("other tenant's remove touched the store")
	}
}

func TestLoopbackIsBlockedByTheDefaultGuard(t *testing.T) {
	e := setup(t)
	netguard.SetPlatform(netguard.DefaultPolicy())
	_, err := e.svc.Plan(as("t1", "admin"), req())
	if err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("SSRF guard must refuse loopback by default: %v", err)
	}
	if len(e.os.authSeen) != 0 {
		t.Fatal("a request reached the blocked address")
	}
}

func TestRestartMarksRunningJobsFailed(t *testing.T) {
	dir := t.TempDir()
	s1, err := Open(dir, Options{Datasources: fakeDS{}})
	if err != nil {
		t.Fatal(err)
	}
	s1.db.Exec(`INSERT INTO installs(tenant,id,datasource_id,datasource_name,type,state,signals,options,preset,mode,seed,actor,created_at,updated_at) VALUES('t1','a','os','n','opensearch','installing','[]','{}','small','deterministic',42,'u','',''),('t1','b','x','n2','opensearch','removing','[]','{}','small','deterministic',42,'u','','')`)
	s1.Close()
	s2, err := Open(dir, Options{Datasources: fakeDS{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	st, _ := s2.Status(as("t1", "admin"), "")
	if len(st) != 2 || st[0].State != "failed" || st[1].State != "remove_failed" || !strings.Contains(st[0].Error, "restart") {
		t.Fatalf("%+v", st)
	}
}

func TestCatalogAndExport(t *testing.T) {
	c := catalog()
	if len(c["sinks"].([]sinkInfo)) < 3 {
		t.Fatalf("sinks: %+v", c["sinks"])
	}
	a, err := exportFile("small", "", "", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := exportFile("small", "", "", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	if a.(exportResult).Content != b.(exportResult).Content || !strings.HasSuffix(a.(exportResult).Content, "# EOF\n") {
		t.Fatal("deterministic export must be identical")
	}
	if _, err := exportFile("medium", "", "", time.Now()); code(err) != "export_too_large" {
		t.Fatalf("medium: %v", err)
	}
}
