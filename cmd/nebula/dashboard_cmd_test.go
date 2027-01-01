package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goodDashboard = `{"kind":"nebula.dashboard","schemaVersion":2,"dashboard":{"id":"demo","name":"Demo","timeRange":{"from":"now-6h","to":"now"},
"panels":[{"id":"p1","title":"T","viz":{"type":"nebula.viz.stat","options":{}},"queries":[{"ref":"A","datasourceId":"prom","query":{"expr":"up"}}],"x":0,"y":0,"w":6,"h":4}],"schemaVersion":2}}`

func dashRun(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	c := runDashboard(args, &out, &errb)
	return c, out.String(), errb.String()
}

func writeTmp(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDashboardValidateCommand(t *testing.T) {
	good := writeTmp(t, "good.json", goodDashboard)
	bad := writeTmp(t, "bad.json", strings.Replace(goodDashboard, `"id":"demo"`, `"id":"demo","extra":"password=hunter2"`, 1))
	proto := writeTmp(t, "proto.json", strings.Replace(goodDashboard, `"options":{}`, `"options":{"__proto__":{"x":1}}`, 1))

	if c, out, _ := dashRun("validate", good); c != 0 || strings.TrimSpace(out) != good+": ok" {
		t.Fatalf("valid file: %d %q", c, out)
	}
	c, out, _ := dashRun("validate", good, bad)
	if c != 1 || !strings.Contains(out, good+": ok") || !strings.Contains(out, bad+": /dashboard: has a key that is not part of the format: extra") {
		t.Fatalf("one bad file: %d %q", c, out)
	}
	if strings.Contains(out, "hunter2") {
		t.Fatalf("a value was echoed: %q", out)
	}
	if c, out, _ := dashRun("validate", proto); c != 1 || !strings.Contains(out, "prototype") {
		t.Fatalf("a prototype key: %d %q", c, out)
	}
	if c, out, _ := dashRun("validate", filepath.Join(t.TempDir(), "missing.json")); c != 1 || !strings.Contains(out, "could not be read") {
		t.Fatalf("a missing file: %d %q", c, out)
	}
	if c, out, _ := dashRun("validate", t.TempDir()); c != 1 || !strings.Contains(out, "could not be read") {
		t.Fatalf("a directory: %d %q", c, out)
	}
	huge := writeTmp(t, "huge.json", `{"a":"`+strings.Repeat("x", 300<<10)+`"}`)
	if c, out, _ := dashRun("validate", huge); c != 1 || !strings.Contains(out, "larger than 256 KiB") {
		t.Fatalf("a huge file: %d %q", c, out)
	}

	c, out, _ = dashRun("validate", "--json", good, bad)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if c != 1 || len(lines) != 2 {
		t.Fatalf("json: %d %q", c, out)
	}
	var r struct {
		File     string
		Valid    bool
		Problems []struct{ Path, Issue string }
	}
	if err := json.Unmarshal([]byte(lines[0]), &r); err != nil || !r.Valid || r.Problems == nil || len(r.Problems) != 0 {
		t.Fatalf("json valid: %v %+v", err, r)
	}
	if err := json.Unmarshal([]byte(lines[1]), &r); err != nil || r.Valid || len(r.Problems) != 1 || r.Problems[0].Path != "/dashboard" {
		t.Fatalf("json invalid: %v %+v", err, r)
	}

	for _, args := range [][]string{nil, {"check", good}, {"validate"}, {"validate", "--nope", good}} {
		if c, _, _ := dashRun(args...); c != 2 {
			t.Errorf("usage %v: exit %d", args, c)
		}
	}
	if _, _, e := dashRun(); !strings.Contains(e, "nebula dashboard validate") {
		t.Errorf("the usage text names the command: %q", e)
	}
}

func TestDashboardValidateReadsStandardInput(t *testing.T) {
	r, w, _ := os.Pipe()
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()
	go func() { w.WriteString(goodDashboard); w.Close() }()
	if c, out, _ := dashRun("validate", "-"); c != 0 || strings.TrimSpace(out) != "-: ok" {
		t.Fatalf("stdin: %d %q", c, out)
	}
}

// The usage line of the program names the command, and the shipped help documents it.
func TestDashboardCommandIsListedAndDocumented(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil || !strings.Contains(string(src), "nebula dashboard validate") || !strings.Contains(string(src), `case "dashboard":`) {
		t.Fatal("main.go does not register the dashboard command")
	}
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "INTERFACES.md"))
	if err != nil || !strings.Contains(string(doc), "nebula dashboard validate") {
		t.Fatal("docs/INTERFACES.md does not document nebula dashboard validate")
	}
}

// R176-04: an untrusted key or file name is printed without anything a terminal acts on (C1 controls such as CSI, bidi, zero width, line separators).
func TestDashboardValidateNeverPrintsTerminalActiveCharacters(t *testing.T) {
	dir := t.TempDir()
	name := "x\u009b31m\u202eevil\u200b\u2028.json"
	p := filepath.Join(dir, name)
	body := strings.Replace(goodDashboard, `"id":"demo"`, `"id":"demo","\u009b31m\u202eevil\u200b":1`, 1)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Skip("this file system does not take the name:", err)
	}
	for _, args := range [][]string{{"validate", p}, {"validate", "--json", p}} {
		c, out, _ := dashRun(args...)
		if c != 1 {
			t.Fatalf("%v: %d %q", args, c, out)
		}
		for _, r := range strings.TrimSuffix(out, "\n") {
			if r == '\u009b' || r == '\u202e' || r == '\u200b' || r == '\u2028' || (r < 0x20 && r != '\n') {
				t.Errorf("%v: printed %U in %q", args, r, out)
			}
		}
		if strings.Count(out, "\n") != strings.Count(strings.TrimSuffix(out, "\n"), "\n")+1 {
			t.Errorf("odd line structure %q", out)
		}
	}
}

// X25.p32-4: a problem with no place prints "FILE: sentence", the help says what "-" means, and the help names the enum rule.
func TestDashboardValidatePrintsNoEmptyPlaceAndHelpsRead(t *testing.T) {
	bad := writeTmp(t, "bad.json", `{"name":`)
	c, out, _ := dashRun("validate", bad)
	if c != 1 || strings.Contains(out, ": :") || !strings.Contains(out, bad+": the document is not valid JSON") {
		t.Fatalf("%d %q", c, out)
	}
	_, _, errs := dashRun("validate")
	if strings.Contains(errs, "FILE - reads") || !strings.Contains(errs, "A FILE of - reads the standard input") {
		t.Fatalf("usage: %q", errs)
	}
}

// G11.3: `nebula dashboard validate` accepts a version 3 file that uses a datasource variable and a repeat, refuses the same content under version 2 and
// says what to do, and a reference to a variable that is not there names the place and never the text.
func TestDashboardValidateVersionThree(t *testing.T) {
	v3 := strings.NewReplacer(`"schemaVersion":2`, `"schemaVersion":3`).Replace(goodDashboard)
	v3 = strings.Replace(v3, `"timeRange"`, `"variables":[{"name":"ds","kind":"datasource","dsType":"prometheus","multi":true,"default":"a"}],"timeRange"`, 1)
	v3 = strings.Replace(v3, `"datasourceId":"prom"`, `"datasourceId":"$ds"`, 1)
	v3 = strings.Replace(v3, `"x":0,"y":0`, `"repeat":{"variable":"ds","max":4},"x":0,"y":0`, 1)
	ok := writeTmp(t, "v3.json", v3)
	if c, out, _ := dashRun("validate", ok); c != 0 || strings.TrimSpace(out) != ok+": ok" {
		t.Fatalf("a version 3 file: %d %q", c, out)
	}
	v2 := writeTmp(t, "v2.json", strings.NewReplacer(`"schemaVersion":3`, `"schemaVersion":2`).Replace(v3))
	c, out, _ := dashRun("validate", v2)
	for _, want := range []string{"/dashboard/variables/0/kind: datasource needs schemaVersion 3", "/dashboard/panels/0/repeat: needs schemaVersion 3", "a variable reference needs schemaVersion 3"} {
		if c != 1 || !strings.Contains(out, want) {
			t.Errorf("version 2 with version 3 content: want %q in %d %q", want, c, out)
		}
	}
	gone := writeTmp(t, "gone.json", strings.Replace(v3, `"datasourceId":"$ds"`, `"datasourceId":"$Hunter2"`, 1))
	c, out, _ = dashRun("validate", gone)
	if c != 1 || !strings.Contains(out, "must name a datasource variable of this dashboard") || strings.Contains(out, "Hunter2") {
		t.Fatalf("a reference to nothing: %d %q", c, out)
	}
}
