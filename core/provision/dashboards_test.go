package provision

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const okDash = `{"id":"ops","name":"Ops","timeRange":{"from":"now-1h","to":"now"},"panels":[{"id":"p1","title":"T","viz":{"type":"nebula.viz.markdown","options":{"text":"hi"}},"queries":[],"x":0,"y":0,"w":6,"h":4}],"schemaVersion":2}`

func yamlWith(entries ...string) string {
	return "version: 1\ndashboards:\n" + strings.Join(entries, "")
}

func inline(doc string) string { return "  - " + doc + "\n" } // JSON is YAML

func TestDashboardsInlineAndFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.json"), []byte(`{"kind":"nebula.dashboard","schemaVersion":2,"dashboard":`+strings.Replace(okDash, `"ops"`, `"from-file"`, 1)+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := ParseIn([]byte(yamlWith(inline(okDash), "  - {file: a.json}\n")), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.ValidDashboards) != 2 || f.ValidDashboards[0].ID != "ops" || f.ValidDashboards[1].ID != "from-file" || f.DashboardsMode != ModeAllOrNone {
		t.Fatalf("%+v", f)
	}
	if strings.Contains(string(f.ValidDashboards[1].Raw), "kind") {
		t.Fatal("the envelope was stored instead of the bare dashboard")
	}
}

func TestDashboardsRefusedEntries(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) { _ = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600) }
	write("huge.json", strings.Repeat(" ", 300<<10)+okDash)
	write("notjson.json", "{nope")
	write("deep.json", strings.Repeat(`{"a":`, 400)+"1"+strings.Repeat("}", 400))
	write("dup.json", strings.Replace(okDash, `"id":"ops",`, `"id":"ops","id":"ops2",`, 1))
	write("proto.json", strings.Replace(okDash, `"options":{"text":"hi"}`, `"options":{"__proto__":{"x":1}}`, 1))
	write("ref.json", strings.Replace(okDash, `"options":{"text":"hi"}`, `"options":{"$ref":"x"}`, 1))
	if err := os.Mkdir(filepath.Join(dir, "adir"), 0o700); err != nil {
		t.Fatal(err)
	}
	secret := "hunter2-secret-value"
	cases := map[string]string{
		"huge file":          "  - {file: huge.json}\n",
		"not json":           "  - {file: notjson.json}\n",
		"deep file":          "  - {file: deep.json}\n",
		"duplicate key":      "  - {file: dup.json}\n",
		"prototype key":      "  - {file: proto.json}\n",
		"ref key":            "  - {file: ref.json}\n",
		"absolute path":      "  - {file: /etc/passwd}\n",
		"parent path":        "  - {file: ../x.json}\n",
		"missing file":       "  - {file: nope.json}\n",
		"directory":          "  - {file: adir}\n",
		"unknown field":      inline(strings.Replace(okDash, `"name":"Ops"`, `"name":"Ops","extra":"`+secret+`"`, 1)),
		"bad type value":     inline(strings.Replace(okDash, `"name":"Ops"`, `"name":["`+secret+`"]`, 1)),
		"wrong version":      inline(strings.Replace(okDash, `"schemaVersion":2`, `"schemaVersion":4`, 1)),
		"not a mapping":      "  - 5\n",
		"empty file value":   "  - {file: ''}\n",
		"inline proto":       inline(strings.Replace(okDash, `"name":"Ops"`, `"name":"Ops","__proto__":{"a":1}`, 1)),
		"inline too deep":    "  - " + strings.Repeat(`{"a":`, 80) + "1" + strings.Repeat("}", 80) + "\n",
		"duplicate id":       inline(okDash) + inline(okDash),
		"yaml duplicate key": "  - {id: a, id: b}\n",
	}
	for name, entries := range cases {
		_, err := ParseIn([]byte(yamlWith(entries)), dir)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "passwd") && name != "absolute path" {
			t.Errorf("%s: echoed a value: %v", name, err)
		}
		if name == "inline too deep" && !strings.Contains(err.Error(), "deeper than") {
			t.Errorf("deep inline entry: %v", err)
		}
		if !strings.Contains(err.Error(), "dashboards[") {
			t.Errorf("%s: the answer does not name the entry: %v", name, err)
		}
		if len(err.Error()) > 4000 {
			t.Errorf("%s: unbounded answer (%d bytes)", name, len(err.Error()))
		}
	}
	// a file reference without a directory is refused
	if _, err := Parse([]byte(yamlWith("  - {file: a.json}\n"))); err == nil {
		t.Error("file entry accepted without a directory")
	}
}

func TestDashboardsYAMLAliasBomb(t *testing.T) {
	y := "version: 1\ndashboards:\n  - {id: a, x: &a [1,1,1,1,1,1,1,1,1], y: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a], z: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b], w: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c], v: &e [*d,*d,*d,*d,*d,*d,*d,*d,*d], u: &f [*e,*e,*e,*e,*e,*e,*e,*e,*e], t: &g [*f,*f,*f,*f,*f,*f,*f,*f,*f]}\n"
	if _, err := Parse([]byte(y)); err == nil {
		t.Fatal("accepted")
	}
}

func TestDashboardsModes(t *testing.T) {
	bad := inline(`{"id":"bad"}`)
	y := yamlWith(inline(okDash), bad)
	if _, err := Parse([]byte(y)); err == nil || !strings.Contains(err.Error(), "nothing is applied") {
		t.Fatalf("default mode must be all-or-none: %v", err)
	}
	f, err := Parse([]byte("dashboardsMode: per-entry\n" + y))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.ValidDashboards) != 1 || len(f.DashboardIssues) != 1 || f.DashboardIssues[0].Target != "dashboards[1] id bad" {
		t.Fatalf("%+v", f)
	}
	if _, err := Parse([]byte("version: 1\ndashboardsMode: some\n")); err == nil {
		t.Fatal("unknown mode accepted")
	}
	if _, err := Parse([]byte("version: 1\n" + "dashboardsMode: per-entry\ndashboards:\n" + strings.Repeat(inline(okDash), 1))); err != nil {
		t.Fatal(err)
	}
}

func TestDashboardsTooMany(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 501; i++ {
		b.WriteString("  - {file: x.json}\n")
	}
	if _, err := ParseIn([]byte(yamlWith(b.String())), t.TempDir()); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("%v", err)
	}
}

func TestDiffIgnoresUpdatedAtAndNamesPathsOnly(t *testing.T) {
	a, _ := decodeDoc([]byte(strings.Replace(okDash, `"schemaVersion":2`, `"schemaVersion":2,"updatedAt":"2026-01-01T00:00:00Z"`, 1)))
	b, _ := decodeDoc([]byte(okDash))
	if d := diffDoc(a, b); len(d) != 0 {
		t.Fatalf("updatedAt counted: %v", d)
	}
	n := strings.Replace(okDash, `"text":"hi"`, `"text":"hunter2-secret"`, 1)
	n = strings.Replace(n, `"w":6`, `"w":7`, 1)
	c, _ := decodeDoc([]byte(n))
	d := diffDoc(b, c)
	if len(d) != 2 || d[0] != "changed panels[0].viz.options.text" || d[1] != "changed panels[0].w" {
		t.Fatalf("%v", d)
	}
	if strings.Contains(strings.Join(d, " "), "hunter2") {
		t.Fatal("a value was named")
	}
	// numbers compare by value, not text
	x, _ := decodeDoc([]byte(`{"a":1.0,"b":[1,2]}`))
	y, _ := decodeDoc([]byte(`{"a":1,"b":[1,2,3]}`))
	if d := diffDoc(x, y); len(d) != 1 || d[0] != "added b[2]" {
		t.Fatalf("%v", d)
	}
	if got := limitPaths(make([]string, 30)); len(got) != maxShownPaths+1 || !strings.Contains(got[maxShownPaths], "18 more") {
		t.Fatalf("%v", got)
	}
}

func TestDiffRemovedAndShownKeys(t *testing.T) {
	x, _ := decodeDoc([]byte(`{"a":1,"c":2,"b":[1,2,3],"k\u0001ey":1}`))
	y, _ := decodeDoc([]byte(`{"a":1,"b":[1],"k\u0001ey":2}`))
	if d := diffDoc(map[string]any{"a": json.Number("1")}, map[string]any{"a": json.Number("1"), "d": json.Number("1")}); len(d) != 1 || d[0] != "added d" {
		t.Fatalf("%v", d)
	}
	got := strings.Join(diffDoc(x, y), "|")
	if got != "changed k?ey|removed b[1]|removed b[2]|removed c" {
		t.Fatalf("%s", got)
	}
	long := strings.Repeat("k", 100)
	z, _ := decodeDoc([]byte(`{"` + long + `":1}`))
	if d := diffDoc(z, map[string]any{}); len(d) != 1 || len(d[0]) > 60 {
		t.Fatalf("a long key is not shortened: %v", d)
	}
}

func TestReadDashboardFileIsBounded(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "big.json"), []byte(strings.Repeat("x", 2<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := readDashboardFile(dir, "big.json")
	if err != nil || len(b) > 256<<10+1 {
		t.Fatalf("read %d bytes, %v", len(b), err)
	}
	if err := os.Mkdir(filepath.Join(dir, "d"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := readDashboardFile(dir, "d"); err == nil {
		t.Fatal("a directory was read")
	}
}

// A path that leaves the directory of the provisioning file is refused even when the file it names exists and is valid.
func TestDashboardFileCannotLeaveItsDirectory(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "outside.json")
	if err := os.WriteFile(out, []byte(okDash), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../outside.json", out, "./../outside.json"} {
		if _, err := ParseIn([]byte(yamlWith("  - {file: "+name+"}\n")), sub); err == nil || !strings.Contains(err.Error(), "relative to the provisioning file") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the same file inside the directory is fine
	if err := os.WriteFile(filepath.Join(sub, "in.json"), []byte(okDash), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseIn([]byte(yamlWith("  - {file: in.json}\n")), sub); err != nil {
		t.Fatal(err)
	}
}

// An answer of the server that is not "not found" stops the plan; it is never read as "the dashboard does not exist".
func TestPlanDashboardServerErrorIsNotAbsence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"code":"internal","message":"boom"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`)) // the rehearsal of the write is fine
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL, "t", false)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := canonical([]byte(okDash))
	if _, err := c.planDashboard(context.Background(), d); err == nil {
		t.Fatal("a server error was planned as a create")
	}
}

// Load reads file entries relative to the directory of the provisioning file, wherever the process runs.
func TestLoadResolvesFileEntriesNextToTheFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "d"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "d", "a.json"), []byte(okDash), 0o600); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "p.yaml")
	if err := os.WriteFile(p, []byte(yamlWith("  - {file: d/a.json}\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Load(p)
	if err != nil || len(f.ValidDashboards) != 1 {
		t.Fatalf("%v %+v", err, f)
	}
}

// Core runs without any particular extension (extension-first rule, tests/vanilla/guard.test.mjs): the package names no extension id; the id
// of the extension behind the managed dashboard keys comes from the table in core/server/extkv.
func TestProvisionPackageNamesNoExtensionID(t *testing.T) {
	if dashboardsExt() == "" {
		t.Fatal("the managed key prefix has no owner")
	}
	manifests, _ := filepath.Glob(filepath.Join("..", "..", "extensions", "*", "nebula.json"))
	if len(manifests) < 5 {
		t.Fatalf("found %d manifests", len(manifests))
	}
	var ids []string
	for _, m := range manifests {
		b, err := os.ReadFile(m)
		if err != nil {
			t.Fatal(err)
		}
		var v struct{ ID string }
		if json.Unmarshal(b, &v) == nil && v.ID != "" {
			ids = append(ids, v.ID)
		}
	}
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, id := range ids {
			for _, q := range []string{`"` + id + `"`, "`" + id + "`", "/" + id + "/"} {
				if strings.Contains(string(b), q) {
					t.Errorf("%s names the extension %s", f, id)
				}
			}
		}
	}
	if !strings.HasPrefix(dashPath("x"), "/v1/ext-storage/") || strings.Contains(dashPath("x"), "//") {
		t.Fatalf("path: %s", dashPath("x"))
	}
}

func TestAProblemNamesTheDashboardByIdAndTheRange(t *testing.T) {
	bad := strings.Replace(okDash, `"w":6`, `"w":99`, 1)
	_, err := Parse([]byte(yamlWith(inline(okDash), inline(strings.Replace(bad, `"ops"`, `"wide"`, 1)))))
	if err == nil {
		t.Fatal("accepted")
	}
	m := err.Error()
	if !strings.Contains(m, "dashboards[1] id wide") || !strings.Contains(m, "the largest allowed is 12") {
		t.Fatalf("%s", m)
	}
	// an id that is not the safe form is never echoed
	_, err = Parse([]byte(yamlWith(inline(strings.Replace(bad, `"ops"`, `"Hunter2 Secret"`, 1)))))
	if err == nil || strings.Contains(err.Error(), "Hunter2") || !strings.Contains(err.Error(), "dashboards[0]") {
		t.Fatalf("%v", err)
	}
	// a file in the envelope form is named by its id too
	if got := withID("dashboards[2]", []byte(`{"dashboard":{"id":"env"}}`)); got != "dashboards[2] id env" {
		t.Fatal(got)
	}
	// R178-02: an id in the shape of a credential is not echoed into an error (CI logs)
	for _, id := range []string{"AKIAIOSFODNN7EXAMPLE", "ghp_abcdefghijklmnopqrstuvwxyz0123456789", "0123456789abcdef0123456789abcdef01234567", "0123456789abcdef0123456789abcdef", "xoxb-1234-abcd", "eyJhbGciOiJIUzI1NiJ9"} {
		if got := withID("dashboards[2]", []byte(`{"id":"`+id+`"}`)); got != "dashboards[2]" {
			t.Errorf("the id %s was echoed: %s", id, got)
		}
	}
}

// R180-03: a stored dashboard that equals the file is not "up to date" when the workspace lost its read access; the plan says so and the write is
// the same PUT a change would be. Without the right to see the grants the plan invents nothing.
func TestPlanDashboardSeesALostWorkspaceGrant(t *testing.T) {
	d, _ := canonical([]byte(okDash))
	for _, tc := range []struct {
		name, access string
		want         string
	}{
		{"shared", `{"mine":["read","write","share"],"grants":[{"kind":"everyone","id":"","level":"read"}]}`, "up to date"},
		{"lost", `{"mine":["read","write","share"]}`, "sharing: give the workspace read access back"},
		{"only a person", `{"mine":["read","write","share"],"grants":[{"kind":"user","id":"u1","level":"read"}]}`, "sharing: give the workspace read access back"},
		{"cannot see the grants", `{"mine":["read"]}`, "up to date"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/access"):
				_, _ = w.Write([]byte(tc.access))
			case r.Method == "GET":
				_, _ = w.Write([]byte(`{"value":` + string(d.Raw) + `}`))
			default:
				_, _ = w.Write([]byte(`{}`))
			}
		}))
		c, err := NewClient(srv.URL, "t", false)
		if err != nil {
			t.Fatal(err)
		}
		st, err := c.planDashboard(context.Background(), d)
		srv.Close()
		if err != nil || st.Summary != tc.want || st.Change != (tc.want != "up to date") {
			t.Errorf("%s: %+v %v", tc.name, st, err)
		}
	}
}
