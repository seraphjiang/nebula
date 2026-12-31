package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const provDash = `{"id":"ops","name":"Ops","timeRange":{"from":"now-1h","to":"now"},"panels":[{"id":"p1","title":"Requests","viz":{"type":"nebula.viz.markdown","options":{"text":"hi"}},"queries":[],"x":0,"y":0,"w":6,"h":4}],"schemaVersion":2}`

func (e *provEnv) stored(token, scope, id string) (int, map[string]any) {
	return e.api("GET", "/v1/ext-storage/nebula.dashboards/"+scope+"/dashboards:"+id, token, nil)
}

func TestProvisionDashboards(t *testing.T) {
	e := startProvisionServer(t)
	f := e.file("version: 1\ndashboards:\n  - " + provDash + "\n")

	// dry run: a diff, nothing written
	code, so, se := e.run(e.admin, f, "--dry-run")
	if code != 0 || !strings.Contains(so, "+ dashboard ops: create (1 panel)") || !strings.Contains(so, "dry run: 1 change(s)") {
		t.Fatalf("dry run: %d\n%s\n%s", code, so, se)
	}
	if c, _ := e.stored("dev-admin", "tenant", "ops"); c != 404 {
		t.Fatalf("a dry run wrote the dashboard: %d", c)
	}

	// apply, then the stored document is the file's
	code, so, se = e.run(e.admin, f)
	if code != 0 || !strings.Contains(so, "applied dashboard ops") {
		t.Fatalf("apply: %d\n%s\n%s", code, so, se)
	}
	c, m := e.stored("dev-admin", "tenant", "ops")
	if c != 200 {
		t.Fatalf("stored: %d %v", c, m)
	}
	if v, _ := m["value"].(map[string]any); v["name"] != "Ops" || v["schemaVersion"] != float64(2) {
		t.Fatalf("stored value: %v", m)
	}

	// idempotent
	code, so, _ = e.run(e.admin, f)
	if code != 0 || !strings.Contains(so, "no changes") || !strings.Contains(so, "= dashboard ops: up to date") {
		t.Fatalf("rerun: %d\n%s", code, so)
	}

	// G7.2: the document is marked, and an ordinary save or delete by the administrator is refused (also as a dry run); the answer names the file
	if _, m := e.stored("dev-admin", "tenant", "ops"); m["provisioned"] != true {
		t.Fatalf("the provisioned dashboard is not marked: %v", m)
	}
	var doc map[string]any
	_ = json.Unmarshal([]byte(provDash), &doc)
	doc["updatedAt"] = "2026-01-02T03:04:05Z"
	for _, q := range []string{"", "?dryRun=true"} {
		if c, m := e.api("PUT", "/v1/ext-storage/nebula.dashboards/tenant/dashboards:ops"+q, "dev-admin", map[string]any{"value": doc}); c != 409 || m["code"] != "dashboard_provisioned" || !strings.Contains(toJSON(m), "provisioning file") {
			t.Fatalf("ordinary save%s: %d %v", q, c, m)
		}
		if c, m := e.api("DELETE", "/v1/ext-storage/nebula.dashboards/tenant/dashboards:ops"+q, "dev-admin", nil); c != 409 || m["code"] != "dashboard_provisioned" {
			t.Fatalf("ordinary delete%s: %d %v", q, c, m)
		}
	}
	// a person who is not an administrator gains nothing from the header
	if c, _ := e.apiH("PUT", "/v1/ext-storage/nebula.dashboards/tenant/dashboards:ops", "dev-user", map[string]any{"value": doc}, "X-Nebula-Source", "provision"); c != 403 {
		t.Fatalf("header from a reader: %d", c)
	}
	// a request marked as provisioning by an administrator is the way to change it by hand (a person's save in the editor never is)
	if c, m := e.apiH("PUT", "/v1/ext-storage/nebula.dashboards/tenant/dashboards:ops", "dev-admin", map[string]any{"value": doc}, "X-Nebula-Source", "provision"); c != 200 {
		t.Fatalf("put: %d %v", c, m)
	}
	// (updatedAt appears): still no change
	if code, so, _ = e.run(e.admin, f); code != 0 || !strings.Contains(so, "no changes") {
		t.Fatalf("updatedAt made a difference: %d\n%s", code, so)
	}

	// a change in the file: the diff names the place and never the value; dry run does not write
	changed := e.file("version: 1\ndashboards:\n  - " + strings.Replace(provDash, `"Requests"`, `"Hunter2Title"`, 1) + "\n")
	code, so, _ = e.run(e.admin, changed, "--dry-run")
	if code != 0 || !strings.Contains(so, "+ dashboard ops: update: changed panels[0].title") || strings.Contains(so, "Hunter2Title") {
		t.Fatalf("diff: %d\n%s", code, so)
	}
	if _, m := e.stored("dev-admin", "tenant", "ops"); strings.Contains(toJSON(m), "Hunter2Title") {
		t.Fatal("dry run wrote")
	}
	if code, so, _ = e.run(e.admin, changed); code != 0 || !strings.Contains(so, "done: 1 change(s)") {
		t.Fatalf("update: %d\n%s", code, so)
	}
	if _, m := e.stored("dev-admin", "tenant", "ops"); !strings.Contains(toJSON(m), "Hunter2Title") {
		t.Fatal("update not stored")
	}

	// a file reference, relative to the provisioning file
	if err := os.WriteFile(filepath.Join(e.dir, "ex.json"), []byte(`{"kind":"nebula.dashboard","schemaVersion":2,"dashboard":`+strings.Replace(provDash, `"ops"`, `"exported"`, 1)+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, so, se = e.run(e.admin, e.file("version: 1\ndashboards:\n  - {file: ex.json}\n")); code != 0 || !strings.Contains(so, "applied dashboard exported") {
		t.Fatalf("file entry: %d\n%s\n%s", code, so, se)
	}

	// releasing one by hand: an administrator's request marked as provisioning may delete it (the documented way out when it left the file)
	if c, _ := e.apiH("DELETE", "/v1/ext-storage/nebula.dashboards/tenant/dashboards:exported", "dev-admin", nil, "X-Nebula-Source", "provision"); c != 204 {
		t.Fatalf("delete as provisioning: %d", c)
	}
	if c, _ := e.stored("dev-admin", "tenant", "exported"); c != 404 {
		t.Fatalf("still stored: %d", c)
	}

	// a token without the admin scope is refused before anything is read
	if code, _, _ = e.run(e.user, f); code != exitAuth {
		t.Fatalf("non admin: %d", code)
	}
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestProvisionDashboardsInvalidAndHostile(t *testing.T) {
	e := startProvisionServer(t)
	ds := "datasources:\n  - {name: m, type: prometheus, config: {baseUrl: 'https://p.example.com:9090'}}\n"
	bad := strings.Replace(provDash, `"name":"Ops"`, `"name":"Ops","unknown":"Hunter2Secret"`, 1)
	good := strings.Replace(provDash, `"ops"`, `"good"`, 1)

	// all-or-none (the default): exit 2, the message names path and rule, never the value, and nothing else is applied
	f := e.file("version: 1\n" + ds + "dashboards:\n  - " + good + "\n  - " + bad + "\n")
	code, so, se := e.run(e.admin, f)
	if code != exitUsage || !strings.Contains(se, "dashboards[1]") || !strings.Contains(se, "nothing is applied") || strings.Contains(so+se, "Hunter2Secret") {
		t.Fatalf("all-or-none: %d\n%s\n%s", code, so, se)
	}
	if _, m := e.api("GET", "/v1/datasources", "dev-admin", nil); len(m["items"].([]any)) != 0 {
		t.Fatalf("a refused file applied the datasource: %v", m)
	}
	if c, _ := e.stored("dev-admin", "tenant", "good"); c != 404 {
		t.Fatalf("a refused file wrote the valid dashboard: %d", c)
	}

	// per-entry: the valid one is applied, the invalid one is reported, the run fails
	f = e.file("version: 1\ndashboardsMode: per-entry\ndashboards:\n  - " + good + "\n  - " + bad + "\n")
	code, so, se = e.run(e.admin, f)
	if code != exitFail || !strings.Contains(so, "applied dashboard good") || !strings.Contains(so, "x dashboard dashboards[1]") || strings.Contains(so+se, "Hunter2Secret") {
		t.Fatalf("per-entry: %d\n%s\n%s", code, so, se)
	}
	if c, _ := e.stored("dev-admin", "tenant", "good"); c != 200 {
		t.Fatalf("per-entry did not write the valid dashboard: %d", c)
	}

	// hostile files: huge, deep, duplicate ids, prototype keys, a reference
	huge := filepath.Join(e.dir, "huge.json")
	_ = os.WriteFile(huge, []byte(strings.Repeat(" ", 300<<10)+provDash), 0o600)
	deep := filepath.Join(e.dir, "deep.json")
	_ = os.WriteFile(deep, []byte(strings.Repeat(`{"a":`, 5000)+"1"+strings.Repeat("}", 5000)), 0o600)
	for name, entries := range map[string]string{
		"huge":      "  - {file: huge.json}\n",
		"deep":      "  - {file: deep.json}\n",
		"dup ids":   "  - " + good + "\n  - " + good + "\n",
		"proto":     "  - " + strings.Replace(provDash, `"name":"Ops"`, `"name":"Ops","__proto__":{"x":1}`, 1) + "\n",
		"ctor":      "  - " + strings.Replace(provDash, `"options":{"text":"hi"}`, `"options":{"constructor":{"prototype":{"x":1}}}`, 1) + "\n",
		"reference": "  - " + strings.Replace(provDash, `"options":{"text":"hi"}`, `"options":{"$ref":"#/x"}`, 1) + "\n",
		"escape":    "  - {file: ../../../etc/passwd}\n",
	} {
		code, so, se := e.run(e.admin, e.file("version: 1\ndashboards:\n"+entries), "--dry-run")
		if code != exitUsage || !strings.Contains(se, "dashboards[") || len(so)+len(se) > 6000 {
			t.Errorf("%s: %d\n%s\n%s", name, code, so, se)
		}
	}
}

// A document of another person is never overwritten: their private document with the same id stays theirs (the workspace document is a separate
// one), and a document they shared for reading with everyone cannot be replaced by provisioning, which fails in the plan before anything is written.
func TestProvisionDashboardsOtherPersonsDocuments(t *testing.T) {
	s := startAuthzServer(t)
	admin, editor := s.Login("admin", "ta"), s.Login("editor", "ta")
	tokTxt, _ := s.MintToken(admin, "admin")
	tokFile := filepath.Join(t.TempDir(), "admin.token")
	if err := os.WriteFile(tokFile, []byte(tokTxt+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prov := func(yaml string, extra ...string) (int, string, string) {
		t.Helper()
		pf := filepath.Join(filepath.Dir(tokFile), "p"+time.Now().Format("150405.000000")+".yaml")
		if err := os.WriteFile(pf, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(s.Bin, append([]string{"provision", "--url", s.Base, "--token-file", tokFile, "--file", pf}, extra...)...)
		var so, se bytes.Buffer
		cmd.Stdout, cmd.Stderr = &so, &se
		code := 0
		if err := cmd.Run(); err != nil {
			ee, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatal(err)
			}
			code = ee.ExitCode()
		}
		return code, so.String(), se.String()
	}

	// 1. the editor's private document "ops" and the provisioned workspace document "ops" are two documents
	s.mustStatus(t, "editor creates", s.Do("PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:ops", editor, map[string]any{"value": json.RawMessage(strings.Replace(provDash, `"Ops"`, `"Private of the editor"`, 1))}), 200)
	if code, so, se := prov("version: 1\ndashboards:\n  - " + provDash + "\n"); code != 0 {
		t.Fatalf("apply: %d\n%s\n%s", code, so, se)
	}
	if r := s.Do("GET", "/v1/ext-storage/nebula.dashboards/user/dashboards:ops", editor, nil); r.Status != 200 || !strings.Contains(string(r.Raw), "Private of the editor") {
		t.Fatalf("the private document changed: %d %s", r.Status, r.Raw)
	}
	if r := s.Do("GET", "/v1/ext-storage/nebula.dashboards/tenant/dashboards:ops", admin, nil); r.Status != 200 || strings.Contains(string(r.Raw), "Private of the editor") {
		t.Fatalf("workspace document: %d %s", r.Status, r.Raw)
	}

	// 2. a document someone shared for reading is theirs: provisioning an id that names it is refused while planning, and nothing else is applied
	s.mustStatus(t, "editor creates", s.Do("PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:theirs", editor, map[string]any{"value": json.RawMessage(strings.Replace(provDash, `"ops"`, `"theirs"`, 1))}), 200)
	s.mustStatus(t, "editor shares it", s.Do("PUT", "/v1/resources/nebula.dashboards.dashboard/dashboards:theirs/grants", editor, map[string]any{"kind": "everyone", "level": "read"}), 200)
	listed := s.Do("GET", "/v1/ext-storage/nebula.dashboards/tenant?prefix=dashboards:", admin, nil)
	stored := regexp.MustCompile(`dashboards:(theirs-[0-9a-z]{6})`).FindStringSubmatch(string(listed.Raw))
	if stored == nil {
		t.Fatalf("the shared document is not listed for the admin: %s", listed.Raw)
	}
	mine := strings.Replace(strings.Replace(provDash, `"ops"`, `"`+stored[1]+`"`, 1), `"Ops"`, `"Hunter2Overwrite"`, 1)
	ds := "datasources:\n  - {name: m, type: prometheus, config: {baseUrl: 'https://p.example.com:9090'}}\n"
	code, so, se := prov("version: 1\n" + ds + "dashboards:\n  - " + mine + "\n")
	if code != exitFail || !strings.Contains(se, "the server would refuse the write") || strings.Contains(so+se, "Hunter2Overwrite") {
		t.Fatalf("overwrite of a shared document: %d\n%s\n%s", code, so, se)
	}
	if r := s.Do("GET", "/v1/datasources", admin, nil); strings.Contains(string(r.Raw), `"m"`) {
		t.Fatalf("a refused plan applied the datasource: %s", r.Raw)
	}
	// per entry: the refused entry is skipped and reported, the rest is applied, the run fails at the end
	code, so, se = prov("version: 1\ndashboardsMode: per-entry\n"+ds+"dashboards:\n  - "+mine+"\n  - "+strings.Replace(provDash, `"ops"`, `"fresh"`, 1)+"\n", "--dry-run")
	if code != exitFail || !strings.Contains(so, "x dashboard theirs-") || !strings.Contains(so, "the server would refuse the write") || !strings.Contains(so, "+ dashboard fresh: create") || strings.Contains(so+se, "Hunter2Overwrite") {
		t.Fatalf("per-entry refusal: %d\n%s\n%s", code, so, se)
	}
	code, so, se = prov("version: 1\ndashboardsMode: per-entry\n" + ds + "dashboards:\n  - " + mine + "\n  - " + strings.Replace(provDash, `"ops"`, `"fresh"`, 1) + "\n")
	if code != exitFail || !strings.Contains(so, "applied dashboard fresh") || !strings.Contains(so, "applied datasource m") {
		t.Fatalf("per-entry apply: %d\n%s\n%s", code, so, se)
	}
	if r := s.Do("GET", "/v1/ext-storage/nebula.dashboards/tenant/dashboards:"+stored[1], admin, nil); strings.Contains(string(r.Raw), "Hunter2Overwrite") {
		t.Fatalf("the shared document was overwritten: %s", r.Raw)
	}
}
