package report

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/scheduler"
	"nebula.dev/nebula/core/server/tenant"
	"nebula.dev/nebula/core/server/vault"
)

type recAudit struct {
	mu   sync.Mutex
	rows []audit.Entry
	fail bool
}

func (a *recAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fail {
		return errors.New("audit down")
	}
	a.rows = append(a.rows, e)
	return nil
}
func (a *recAudit) count(action string) (n int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range a.rows {
		if r.Action == action {
			n++
		}
	}
	return
}

type memSecrets struct {
	mu sync.Mutex
	m  map[string]map[string]string
}

func (v *memSecrets) Put(ctx context.Context, name string, vals map[string]string) error {
	tn, _ := tenant.ID(ctx)
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.m == nil {
		v.m = map[string]map[string]string{}
	}
	v.m[tn+"/"+name] = vals
	return nil
}
func (v *memSecrets) Get(ctx context.Context, name string) (map[string]string, error) {
	tn, _ := tenant.ID(ctx)
	v.mu.Lock()
	defer v.mu.Unlock()
	if x, ok := v.m[tn+"/"+name]; ok {
		return x, nil
	}
	return nil, vault.ErrNotFound
}

type people struct {
	mu sync.Mutex
	m  map[string]tenant.Principal
}

func (p *people) Resolve(_ context.Context, tn, id string) (tenant.Principal, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	x, ok := p.m[tn+"/"+id]
	return x, ok, nil
}
func (p *people) set(x tenant.Principal) {
	p.mu.Lock()
	p.m[x.TenantID+"/"+x.UserID] = x
	p.mu.Unlock()
}
func (p *people) remove(tn, id string) { p.mu.Lock(); delete(p.m, tn+"/"+id); p.mu.Unlock() }

type dir struct{}

func (dir) ResolvePrincipal(_ context.Context, _ string, kind authz.Kind, name string) (string, bool, error) {
	return name, kind == authz.KindUser, nil
}

type env struct {
	t     *testing.T
	s     *Service
	eng   *authz.Engine
	aud   *recAudit
	ppl   *people
	now   time.Time
	mu    sync.Mutex
	data  map[string]connector.Frame // datasource -> what it holds
	asked []query.Request
	seen  []tenant.Principal
}

func (e *env) clock() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now }

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, aud: &recAudit{}, ppl: &people{m: map[string]tenant.Principal{}}, now: time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC), data: map[string]connector.Frame{}}
	reg := authz.NewRegistry()
	for _, d := range authz.CoreTypes() {
		if err := reg.Register(d); err != nil {
			t.Fatal(err)
		}
	}
	eng, err := authz.New(authz.Config{Dir: t.TempDir(), Types: reg, Audit: e.aud, Directory: dir{}})
	if err != nil {
		t.Fatal(err)
	}
	e.eng = eng
	// the query engine stand in: a principal sees only the datasources it may use, like the allowlist of the real engine
	qf := func(ctx context.Context, req query.Request) (*query.Result, error) {
		p, _ := tenant.PrincipalFrom(ctx)
		e.mu.Lock()
		e.asked = append(e.asked, req)
		e.seen = append(e.seen, p)
		e.mu.Unlock()
		if !p.MayUseDatasource(req.Datasource) {
			return nil, apierr.Forbidden("datasource_not_allowed", "no", "")
		}
		return &query.Result{Frames: []connector.Frame{e.data[req.Datasource]}}, nil
	}
	s, err := Open(t.TempDir(), Config{Authz: eng, Audit: e.aud, Principals: e.ppl, Query: qf, Cipher: &VaultCipher{S: &memSecrets{}}, Redact: redact.NewEngine(redact.Options{}), Now: e.clock})
	if err != nil {
		t.Fatal(err)
	}
	e.s = s
	t.Cleanup(func() { _ = s.Close(); _ = eng.Close() })
	return e
}

func (e *env) person(tn, id string, roles ...string) context.Context {
	sc := []string{"read"}
	for _, r := range roles {
		if r == "editor" {
			sc = []string{"read", "write", "query"}
		}
		if r == "admin" {
			sc = []string{"admin", "read", "write", "query"}
		}
	}
	p := tenant.Principal{TenantID: tn, UserID: id, Roles: roles, Scopes: sc, AuthMethod: tenant.AuthSession}
	e.ppl.set(p)
	return tenant.WithPrincipal(context.Background(), p)
}

func (e *env) create(ctx context.Context, ds string) *Report {
	e.t.Helper()
	r, err := e.s.Create(ctx, Spec{Name: "Errors by service", Source: Source{Type: SourceQuery, Datasource: ds, Language: "sql", Text: "select * from errors"}, Format: FormatCSV})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// job is the scheduler's view of an approved report job (the handler reads the job and the run, and the run principal from the context).
func (e *env) job(r *Report, author string, approver string) *scheduler.Job {
	return &scheduler.Job{ID: "j_1", Tenant: r.Tenant, Kind: scheduler.KindReportRun, Params: json.RawMessage(`{"reportId":"` + r.ID + `"}`), CreatedBy: author, WorkflowHash: r.ContentHash,
		Binding: &scheduler.Binding{ApprovedBy: approver}}
}

func svcCtx(tn string, datasources []string, scopes ...string) context.Context {
	if len(scopes) == 0 {
		scopes = []string{"read", "query"}
	}
	return tenant.WithPrincipal(context.Background(), tenant.Principal{AuthMethod: tenant.AuthService, TenantID: tn, UserID: "svc:si_x", Scopes: scopes, Datasources: datasources, Roles: []string{}})
}

var runN int

func run(e *env, ctx context.Context, j *scheduler.Job, key string) (any, error) {
	runN++
	return e.s.Handler().Run(ctx, j, &scheduler.Run{ID: "r_" + key, RunKey: key, Tenant: j.Tenant, JobID: j.ID})
}

func rows(t *testing.T, b []byte) [][]string {
	t.Helper()
	out, err := csv.NewReader(strings.NewReader(string(b))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func tbl(ds string, vals ...string) connector.Frame {
	f := connector.Frame{Fields: []connector.Field{{Name: "ds"}, {Name: "v"}}}
	for _, v := range vals {
		f.Values = append(f.Values, nil)
		_ = v
	}
	f.Values = [][]any{{}, {}}
	for _, v := range vals {
		f.Values[0] = append(f.Values[0], ds)
		f.Values[1] = append(f.Values[1], v)
	}
	return f
}

func code(err error) string {
	var he *scheduler.HandlerError
	if errors.As(err, &he) {
		return he.Code
	}
	return ""
}

// RPT-1: the output never exceeds what the author could see, and a lost right ends the run and sends the report to review.
func TestRunIsCappedByTheAuthorsRights(t *testing.T) {
	e := newEnv(t)
	author := e.person("A", "alice", "editor")
	r := e.create(author, "ds-a")
	e.data["ds-a"] = tbl("a", "1", "2")
	e.data["ds-b"] = tbl("b", "9")
	// the identity may use A and B; the author only A: a report on B is not allowed to hold its data
	a := e.ppl.m["A/alice"]
	a.Datasources = []string{"ds-a"}
	e.ppl.set(a)
	out, err := run(e, svcCtx("A", []string{"ds-a", "ds-b"}), e.job(r, "alice", "alice"), "k1")
	if err != nil {
		t.Fatal(err)
	}
	if out.(map[string]any)["rows"] != 2 {
		t.Fatalf("%v", out)
	}
	e.mu.Lock()
	p := e.seen[len(e.seen)-1]
	e.mu.Unlock()
	if len(p.Datasources) != 1 || p.Datasources[0] != "ds-a" || p.AuthMethod != tenant.AuthService || len(p.Roles) != 0 {
		t.Fatalf("the query ran as %+v", p)
	}
	// the same report pointed at B (a second report, same identity): the author cannot see B, so nothing is returned
	rb := e.create(author, "ds-b")
	_, err = run(e, svcCtx("A", []string{"ds-a", "ds-b"}), e.job(rb, "alice", "alice"), "k2")
	if err == nil || code(err) != "query_failed" && code(err) != "" {
		t.Logf("err %v", err)
	}
	if err == nil {
		t.Fatal("the author's missing datasource did not stop the query")
	}
	// the author is demoted mid schedule: the next run is denied and the report is in review
	e.ppl.remove("A", "alice")
	_, err = run(e, svcCtx("A", []string{"ds-a"}), e.job(r, "alice", "alice"), "k3")
	if code(err) != "denied" {
		t.Fatalf("%v", err)
	}
	if g, _ := e.s.db.getReport(context.Background(), "A", r.ID); g.State != StatePendingReview || g.StateReason != "person_gone" {
		t.Fatalf("%+v", g)
	}
}

func TestAuthorWhoLostReadDeniesTheRun(t *testing.T) {
	e := newEnv(t)
	author := e.person("A", "alice", "editor")
	r := e.create(author, "ds-a")
	e.data["ds-a"] = tbl("a", "1")
	e.person("A", "bob", "editor")
	// someone else's job: bob is named as author but holds no read on alice's private report
	_, err := run(e, svcCtx("A", []string{"ds-a"}), e.job(r, "bob", "bob"), "k1")
	if code(err) != "denied" {
		t.Fatalf("%v", err)
	}
	if n, _ := e.s.db.countArtifacts(context.Background(), "A", r.ID); n != 0 {
		t.Fatal("an artifact was stored for a denied run")
	}
}

func TestSourceChangedAfterApprovalIsDenied(t *testing.T) {
	e := newEnv(t)
	author := e.person("A", "alice", "editor")
	r := e.create(author, "ds-a")
	e.data["ds-a"] = tbl("a", "1")
	j := e.job(r, "alice", "alice")
	// the report is edited (a different query): the job still carries the old hash
	if _, err := e.s.Update(author, r.ID, r.Version, Spec{Name: r.Name, Source: Source{Type: SourceQuery, Datasource: "ds-a", Language: "sql", Text: "select * from secrets"}, Format: FormatCSV}); err != nil {
		t.Fatal(err)
	}
	_, err := run(e, svcCtx("A", []string{"ds-a"}), j, "k1")
	if code(err) != "denied" {
		t.Fatalf("%v", err)
	}
	if len(e.asked) != 0 {
		t.Fatal("the query ran with content nobody approved")
	}
}

// RPT-3 and RPT-9 through the whole run: hostile cells and headers.
func TestRunNeutralizesCellsAndHeaders(t *testing.T) {
	e := newEnv(t)
	author := e.person("A", "alice", "editor")
	r := e.create(author, "ds-a")
	e.data["ds-a"] = connector.Frame{Fields: []connector.Field{{Name: "=cmd|' /C calc'!A0"}, {Name: "\uff1dx"}, {Name: "n"}},
		Values: [][]any{{"=1+1", "@SUM(A1)"}, {"\t-2", "ok"}, {int64(-4), 7.5}}}
	if _, err := run(e, svcCtx("A", []string{"ds-a"}), e.job(r, "alice", "alice"), "k1"); err != nil {
		t.Fatal(err)
	}
	_, data, err := e.s.Download(author, "r_k1")
	if err != nil {
		t.Fatal(err)
	}
	got := rows(t, data)
	if got[0][0] != "'=cmd|' /C calc'!A0" || got[0][1] != "'\uff1dx" || got[1][0] != "'=1+1" || got[1][1] != "'\t-2" || got[2][0] != "'@SUM(A1)" || got[1][2] != "-4" {
		t.Fatalf("%q", got)
	}
}

// RPT-5: a credential in the result stops the run before anything is stored; a replay of the same run key makes one artifact.
func TestSecretInResultFailsClosedAndReplayIsOneArtifact(t *testing.T) {
	e := newEnv(t)
	author := e.person("A", "alice", "editor")
	r := e.create(author, "ds-a")
	e.data["ds-a"] = tbl("a", "AKIAIOSFODNN7EXAMPLE")
	_, err := run(e, svcCtx("A", []string{"ds-a"}), e.job(r, "alice", "alice"), "k1")
	if code(err) != "redacted_secret" {
		t.Fatalf("%v", err)
	}
	if n, _ := e.s.db.countArtifacts(context.Background(), "A", r.ID); n != 0 {
		t.Fatal("an artifact was stored")
	}
	e.data["ds-a"] = tbl("a", "fine")
	for i := 0; i < 3; i++ {
		if _, err := run(e, svcCtx("A", []string{"ds-a"}), e.job(r, "alice", "alice"), "k2"); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := e.s.db.countArtifacts(context.Background(), "A", r.ID); n != 1 {
		t.Fatalf("%d artifacts for one run key", n)
	}
}

// RPT-4: row cap, truncation flag, retention and deletion.
func TestCapsRetentionAndDelete(t *testing.T) {
	e := newEnv(t)
	author := e.person("A", "alice", "editor")
	r, err := e.s.Create(author, Spec{Name: "Capped report", Source: Source{Type: SourceQuery, Datasource: "ds-a", Language: "sql", Text: "select 1"}, Format: FormatJSON, Options: Options{RowCap: 3, RetentionDays: 2}})
	if err != nil {
		t.Fatal(err)
	}
	var vs []string
	for i := 0; i < 10; i++ {
		vs = append(vs, "x")
	}
	e.data["ds-a"] = tbl("a", vs...)
	if _, err := run(e, svcCtx("A", []string{"ds-a"}), e.job(r, "alice", "alice"), "k1"); err != nil {
		t.Fatal(err)
	}
	if e.asked[0].MaxRows != 4 { // one more than the cap, so a cut result is known
		t.Fatalf("maxRows %d", e.asked[0].MaxRows)
	}
	a, data, err := e.s.Download(author, "r_k1")
	if err != nil || a.Rows != 3 || !a.Truncated || a.Reason != "row_cap" {
		t.Fatalf("%v %+v", err, a)
	}
	var doc struct {
		Meta map[string]any `json:"meta"`
		Rows []any          `json:"rows"`
	}
	if json.Unmarshal(data, &doc) != nil || len(doc.Rows) != 3 || doc.Meta["truncated"] != true || doc.Meta["sourceHash"] != r.ContentHash {
		t.Fatalf("%s", data)
	}
	if a.ExpiresAt.Sub(a.CreatedAt) != 48*time.Hour {
		t.Fatalf("retention %v", a.ExpiresAt.Sub(a.CreatedAt))
	}
	// the ceiling of the level is refused at create
	if _, err := e.s.Create(author, Spec{Name: "Too long kept", Source: r.Source, Format: FormatCSV, Options: Options{RetentionDays: 400}}); err == nil {
		t.Fatal("retention above the ceiling was accepted")
	}
	// expiry: the sweep removes it
	e.mu.Lock()
	e.now = e.now.Add(49 * time.Hour)
	e.mu.Unlock()
	if n, err := e.s.Sweep(context.Background()); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if _, _, err := e.s.Download(author, "r_k1"); err == nil {
		t.Fatal("an expired artifact was served")
	}
	// delete removes the artifacts and the resource
	if _, err := run(e, svcCtx("A", []string{"ds-a"}), e.job(r, "alice", "alice"), "k2"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Delete(author, r.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.s.db.countArtifacts(context.Background(), "A", r.ID); n != 0 {
		t.Fatal("artifacts survived the report")
	}
	if _, err := e.s.Get(author, r.ID); err == nil {
		t.Fatal("deleted report is readable")
	}
}

// The download: audited, needs read now, never for another person or a service principal, and the file is sealed at rest.
func TestDownloadNeedsReadNowAndIsAudited(t *testing.T) {
	e := newEnv(t)
	author := e.person("A", "alice", "editor")
	other := e.person("A", "carol", "editor")
	r := e.create(author, "ds-a")
	e.data["ds-a"] = tbl("a", "1")
	if _, err := run(e, svcCtx("A", []string{"ds-a"}), e.job(r, "alice", "alice"), "k1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.Download(other, "r_k1"); err == nil { // a person without read gets the same answer as for a missing one
		t.Fatal("another person downloaded the file")
	}
	if _, _, err := e.s.Download(svcCtx("A", []string{"ds-a"}), "r_k1"); err == nil {
		t.Fatal("a service principal downloaded the file")
	}
	if e.aud.count("report.download") != 0 {
		t.Fatal("a refused download left a download row")
	}
	if _, _, err := e.s.Download(author, "r_k1"); err != nil || e.aud.count("report.download") != 1 {
		t.Fatalf("%v %d", err, e.aud.count("report.download"))
	}
	// share, then revoke: the access dies with the grant
	ap := authz.FromTenant(e.ppl.m["A/alice"])
	ref := authz.Ref{Tenant: "A", Type: authz.ReportType, ID: r.ID}
	if _, err := e.eng.Grant(context.Background(), ap, ref, authz.GrantSpec{Kind: authz.KindUser, ID: "carol", Level: "read"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.Download(other, "r_k1"); err != nil {
		t.Fatalf("a shared reader: %v", err)
	}
	if err := e.eng.Revoke(context.Background(), ap, ref, authz.KindUser, "carol"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.Download(other, "r_k1"); err == nil {
		t.Fatal("the link outlived the grant")
	}
	// the sealed bytes are not the file
	var sealed []byte
	_ = e.s.db.QueryRow(`SELECT sealed FROM rp_artifact LIMIT 1`).Scan(&sealed)
	if len(sealed) == 0 || strings.Contains(string(sealed), "ds") && strings.Contains(string(sealed), "v\r\n") {
		t.Fatal("the artifact is stored in the clear")
	}
	// an audit log that is down means no download (fail closed)
	e.aud.mu.Lock()
	e.aud.fail = true
	e.aud.mu.Unlock()
	if _, _, err := e.s.Download(author, "r_k1"); err == nil {
		t.Fatal("a download without its audit row")
	}
}

func TestNamesAreValidatedAtCreate(t *testing.T) {
	e := newEnv(t)
	author := e.person("A", "alice", "editor")
	src := Source{Type: SourceQuery, Datasource: "ds-a", Language: "sql", Text: "select 1"}
	for _, bad := range []string{"two\nlines", "see http://evil.example", "<b>x</b>", "ab", "\u202eevil"} {
		if _, err := e.s.Create(author, Spec{Name: bad, Source: src, Format: FormatCSV}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := e.s.Create(author, Spec{Name: "Fine name", Source: src, Format: "pdf"}); err == nil {
		t.Error("pdf is not offered")
	}
	if _, err := e.s.Create(author, Spec{Name: "Fine name", Source: Source{Type: SourceDashboard, ID: "d1"}, Format: FormatCSV}); err == nil {
		t.Error("a dashboard without a resolver was accepted")
	}
	if _, err := e.s.Create(e.person("A", "viewer", "viewer"), Spec{Name: "Fine name", Source: src, Format: FormatCSV}); err == nil {
		t.Error("a viewer created a report")
	}
}

func TestContentHashFollowsTheContent(t *testing.T) {
	e := newEnv(t)
	author := e.person("A", "alice", "editor")
	r := e.create(author, "ds-a")
	same, _ := e.s.Update(author, r.ID, r.Version, Spec{Name: "Renamed report", Source: r.Source, Format: FormatCSV})
	if same.ContentHash != r.ContentHash {
		t.Fatal("a rename changed what runs")
	}
	for name, sp := range map[string]Spec{
		"text":    {Name: "Renamed report", Source: Source{Type: SourceQuery, Datasource: "ds-a", Language: "sql", Text: "select 2"}, Format: FormatCSV},
		"ds":      {Name: "Renamed report", Source: Source{Type: SourceQuery, Datasource: "ds-b", Language: "sql", Text: r.Source.Text}, Format: FormatCSV},
		"format":  {Name: "Renamed report", Source: r.Source, Format: FormatJSON},
		"columns": {Name: "Renamed report", Source: r.Source, Format: FormatCSV, Options: Options{Columns: []string{"v"}}},
		"range":   {Name: "Renamed report", Source: r.Source, Format: FormatCSV, Options: Options{TimeRange: "1h"}},
	} {
		cur, _ := e.s.Get(author, r.ID)
		up, err := e.s.Update(author, r.ID, cur.Version, sp)
		if err != nil || up.ContentHash == r.ContentHash {
			t.Errorf("%s: %v", name, err)
		}
		e.s.Update(author, r.ID, up.Version, Spec{Name: "Renamed report", Source: r.Source, Format: FormatCSV})
	}
	if _, err := e.s.Update(author, r.ID, 1, Spec{Name: "Stale update", Source: r.Source, Format: FormatCSV}); err == nil {
		t.Fatal("a stale version was accepted")
	}
}

// RPT-6: no path from report.run to a connector except the query engine: the package uses the connector package only for its frame types.
func TestNoConnectorCodePathFromTheReportKind(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range af.Imports {
			p := strings.Trim(im.Path.Value, `"`)
			if strings.Contains(p, "/datasource") || strings.Contains(p, "/connector/") || strings.Contains(p, "/vault") {
				t.Errorf("%s imports %s", f, p)
			}
		}
		ast.Inspect(af, func(n ast.Node) bool {
			if se, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := se.X.(*ast.Ident); ok && id.Name == "connector" && se.Sel.Name != "Frame" && se.Sel.Name != "Field" {
					t.Errorf("%s uses connector.%s", f, se.Sel.Name)
				}
			}
			return true
		})
	}
}
