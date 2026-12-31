package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type provEnv struct {
	t         *testing.T
	bin, addr string
	dir       string
	admin     string
	user      string
	bad       string
}

// startProvisionServer builds the real binary and starts it with two fixture extensions in a scratch directory.
func startProvisionServer(t *testing.T) *provEnv { return startProvisionServerWith(t, "") }

// startProvisionServerWith adds one more fixture, nebula.core-fixture, marked coreExtension (empty means none).
func startProvisionServerWith(t *testing.T, corePerms string) *provEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("builds a binary")
	}
	bin := os.Getenv("NEBULA_BIN")
	if bin == "" {
		bin = filepath.Join(t.TempDir(), "nebula")
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", bin, ".")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build: %v\n%s", err, out)
		}
	}
	dir := t.TempDir()
	exts := filepath.Join(dir, "exts")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range []struct{ dir, id, perms string }{
		{"hello", "nebula.hello", `"kv"`},
		{"multi", "nebula.multi", `"kv", "agent:invoke"`},
	} {
		write(filepath.Join(exts, e.dir, "nebula.json"), `{"id":"`+e.id+`","name":"`+e.id+`","version":"1.0.0","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"web":{"entry":"web/index.js","isolation":"shadow"},"permissions":[`+e.perms+`]}`)
	}
	if corePerms != "-" && corePerms != "" || corePerms == "-" {
		perms := corePerms
		if perms == "-" {
			perms = ""
		}
		write(filepath.Join(exts, "corefix", "nebula.json"), `{"id":"nebula.core-fixture","name":"core","version":"1.0.0","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"coreExtension":true,"web":{"entry":"web/index.js","isolation":"shadow"},"permissions":[`+perms+`]}`)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	var stderr lockedBuf
	srv := exec.Command(bin, "serve", "--dev", "--addr", addr, "--home", dir, "--extensions", exts, "--base-path", "/nb")
	srv.Env = append(os.Environ(), "NEBULA_DEV_LOCAL_ONLY=1")
	srv.Stderr = &stderr
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Process.Kill(); _ = srv.Wait() })
	deadline := time.Now().Add(serverReadyWait)
	for {
		if r, err := http.Get("http://" + addr + "/nb/healthz"); err == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("server never answered; stderr:\n%s", stderr.String())
		}
		time.Sleep(serverReadyPoll)
	}
	tok := func(name, v string) string {
		p := filepath.Join(dir, name)
		write(p, v+"\n")
		return p
	}
	return &provEnv{t: t, bin: bin, addr: addr, dir: dir, admin: tok("admin.token", "dev-admin"), user: tok("user.token", "dev-user"), bad: tok("bad.token", "not-a-token")}
}

func (e *provEnv) file(content string) string {
	p := filepath.Join(e.dir, "p"+time.Now().Format("150405.000000")+".yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return p
}

// run executes `nebula provision` and returns exit code, stdout and stderr.
func (e *provEnv) run(tokenFile, file string, extra ...string) (int, string, string) {
	e.t.Helper()
	args := append([]string{"provision", "--url", "http://" + e.addr + "/nb", "--token-file", tokenFile, "--file", file}, extra...)
	cmd := exec.Command(e.bin, args...)
	cmd.Env = append(os.Environ(), "NEBULA_PROVISION_TEST_TOKEN=super-secret-bearer-value-123")
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		e.t.Fatal(err)
	}
	if strings.Contains(so.String()+se.String(), "super-secret-bearer-value-123") {
		e.t.Fatalf("a secret reached the output:\n%s\n%s", so.String(), se.String())
	}
	return code, so.String(), se.String()
}

func (e *provEnv) api(method, path, token string, body any) (int, map[string]any) {
	e.t.Helper()
	return e.apiH(method, path, token, body)
}

// apiH is api with extra request headers (name, value pairs).
func (e *provEnv) apiH(method, path, token string, body any, hdr ...string) (int, map[string]any) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r, _ := http.NewRequest(method, "http://"+e.addr+"/nb"+path, rd)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func TestProvisionEndToEnd(t *testing.T) {
	e := startProvisionServer(t)
	sample, err := os.ReadFile(filepath.Join("..", "..", "core", "provision", "testdata", "provision.sample.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f := e.file(string(sample))

	// all-requested without the flag is refused, and nothing was changed
	if code, _, se := e.run(e.admin, f); code != exitFail || !strings.Contains(se, "--allow-all-requested") {
		t.Fatalf("all-requested without the flag: code %d, %s", code, se)
	}
	if _, m := e.api("GET", "/v1/extensions", "dev-admin", nil); len(m["items"].([]any)) != 0 {
		t.Fatalf("a refused plan changed something: %v", m)
	}

	// dry run prints the plan and changes nothing
	code, so, se := e.run(e.admin, f, "--dry-run", "--allow-all-requested")
	if code != 0 || !strings.Contains(so, "+ extension nebula.hello: install 1.0.0; grant kv; policy opt-in") || !strings.Contains(so, "+ datasource demo-metrics: create prometheus with secrets bearerToken") || !strings.Contains(so, "dry run: 3 change(s)") {
		t.Fatalf("dry run: code %d\n%s\n%s", code, so, se)
	}
	if _, m := e.api("GET", "/v1/extensions", "dev-admin", nil); len(m["items"].([]any)) != 0 {
		t.Fatalf("dry run changed something: %v", m)
	}

	// apply: install, approve, create the datasource
	code, so, se = e.run(e.admin, f, "--allow-all-requested")
	if code != 0 || !strings.Contains(so, "done: 3 change(s) applied") {
		t.Fatalf("apply: code %d\n%s\n%s", code, so, se)
	}
	_, m := e.api("GET", "/v1/extensions/nebula.multi", "dev-admin", nil)
	if m["policy"] != "default-on" || len(m["grantedPermissions"].([]any)) != 2 {
		t.Fatalf("multi after apply: %v", m)
	}
	_, ds := e.api("GET", "/v1/datasources", "dev-admin", nil)
	items := ds["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["default"] != true {
		t.Fatalf("datasources: %v", ds)
	}
	if b, _ := json.Marshal(ds); strings.Contains(string(b), "super-secret") {
		t.Fatal("the secret came back from the API")
	}
	// G7.2: what provisioning created is marked, and an ordinary change or delete is refused with a plain error naming the file
	dsID := items[0].(map[string]any)["id"].(string)
	if items[0].(map[string]any)["provisioned"] != true {
		t.Fatalf("the provisioned datasource is not marked: %v", items[0])
	}
	if c, m := e.api("PATCH", "/v1/datasources/"+dsID, "dev-admin", map[string]any{"name": "renamed"}); c != 409 || m["code"] != "datasource_provisioned" || !strings.Contains(toJSON(m), "provisioning file") {
		t.Fatalf("ordinary edit of a provisioned datasource: %d %v", c, m)
	}
	if c, m := e.api("DELETE", "/v1/datasources/"+dsID, "dev-admin", nil); c != 409 || m["code"] != "datasource_provisioned" {
		t.Fatalf("ordinary delete of a provisioned datasource: %d %v", c, m)
	}

	// second run is a no-op, also with the datasource secrets untouched
	code, so, _ = e.run(e.admin, f, "--allow-all-requested")
	if code != 0 || !strings.Contains(so, "no changes: the server already matches the file") || strings.Contains(so, "+ ") {
		t.Fatalf("rerun: code %d\n%s", code, so)
	}

	// drift: an admin blocks an extension, the next run restores the policy only
	e.api("PATCH", "/v1/extensions/nebula.hello", "dev-admin", map[string]any{"policy": "blocked"})
	code, so, _ = e.run(e.admin, f, "--allow-all-requested")
	if code != 0 || !strings.Contains(so, "policy blocked -> opt-in") || !strings.Contains(so, "done: 1 change(s)") {
		t.Fatalf("drift repair: code %d\n%s", code, so)
	}

	// a config change updates the datasource and re-sends the secret reference
	changed := strings.Replace(string(sample), "prometheus.example.com:9090", "prometheus.example.org:9090", 1)
	code, so, se = e.run(e.admin, e.file(changed), "--allow-all-requested")
	if code != 0 || !strings.Contains(so, "update config; re-send secrets bearerToken") {
		t.Fatalf("datasource update: code %d\n%s\n%s", code, so, se)
	}
}

func TestProvisionErrors(t *testing.T) {
	e := startProvisionServer(t)
	secrets := "    secretRef:\n      bearerToken: { env: NEBULA_PROVISION_TEST_TOKEN }\n"
	_ = secrets

	// missing extension: clear error, exit 1, nothing applied even for the valid entry listed first
	f := e.file("version: 1\nextensions:\n  - {id: nebula.hello, grantPermissions: [kv], allowUnsigned: true}\n  - {id: nebula.nope, allowUnsigned: true}\n")
	code, _, se := e.run(e.admin, f)
	if code != exitFail || !strings.Contains(se, "extension nebula.nope: not found in the store") {
		t.Fatalf("missing extension: code %d: %s", code, se)
	}
	if _, m := e.api("GET", "/v1/extensions", "dev-admin", nil); len(m["items"].([]any)) != 0 {
		t.Fatalf("a failed plan applied part of the file: %v", m)
	}

	// wrong token: exit 3
	f = e.file("version: 1\nextensions:\n  - {id: nebula.hello, grantPermissions: [kv], allowUnsigned: true}\n")
	if code, _, se = e.run(e.bad, f); code != exitAuth || !strings.Contains(se, "rejected the token") {
		t.Fatalf("wrong token: code %d: %s", code, se)
	}
	// valid but not an admin: exit 3
	if code, _, se = e.run(e.user, f); code != exitAuth || !strings.Contains(se, "admin scope") {
		t.Fatalf("non-admin token: code %d: %s", code, se)
	}

	// permission narrowing: granting fewer permissions than requested while approving is refused up front
	f = e.file("version: 1\nextensions:\n  - {id: nebula.multi, policy: opt-in, grantPermissions: [kv], allowUnsigned: true}\n")
	if code, _, se = e.run(e.admin, f); code != exitFail || !strings.Contains(se, "leaves out agent:invoke") {
		t.Fatalf("narrowing: code %d: %s", code, se)
	}
	// ... and a grant the extension never asked for is refused too
	f = e.file("version: 1\nextensions:\n  - {id: nebula.hello, grantPermissions: [kv, agent:invoke], allowUnsigned: true}\n")
	if code, _, se = e.run(e.admin, f); code != exitFail || !strings.Contains(se, "does not request") {
		t.Fatalf("over-grant: code %d: %s", code, se)
	}
	// narrower grant with policy blocked is fine, and a later run never widens it silently
	f = e.file("version: 1\nextensions:\n  - {id: nebula.multi, policy: blocked, grantPermissions: [kv], allowUnsigned: true}\n")
	if code, so, se := e.run(e.admin, f); code != 0 {
		t.Fatalf("blocked narrow grant: code %d %s %s", code, so, se)
	}
	_, m := e.api("GET", "/v1/extensions/nebula.multi", "dev-admin", nil)
	if g := m["grantedPermissions"].([]any); len(g) != 1 || g[0] != "kv" || m["policy"] != "blocked" {
		t.Fatalf("multi: %v", m)
	}
	// narrowing an already wider grant warns that the API cannot revoke
	e.api("PATCH", "/v1/extensions/nebula.multi", "dev-admin", map[string]any{"grantPermissions": []string{"agent:invoke"}})
	if code, so, _ := e.run(e.admin, f); code != 0 || !strings.Contains(so, "cannot revoke") {
		t.Fatalf("extra grant should warn: %d %s", code, so)
	}

	// unresolvable secret reference fails the plan (also in dry run) without printing anything secret
	f = e.file("version: 1\ndatasources:\n  - name: m\n    type: prometheus\n    config: {baseUrl: \"https://prometheus.example.com:9090\", authType: bearer}\n    secretRef:\n      bearerToken: {env: NEBULA_PROVISION_UNSET_VAR}\n")
	if code, _, se = e.run(e.admin, f, "--dry-run"); code != exitFail || !strings.Contains(se, "NEBULA_PROVISION_UNSET_VAR is not set") {
		t.Fatalf("unset secret: code %d: %s", code, se)
	}
	// invalid files and usage: exit 2
	for name, content := range map[string]string{
		"literal secret": "version: 1\ndatasources:\n  - name: m\n    type: prometheus\n    secretRef:\n      bearerToken: hunter2\n",
		"unknown key":    "version: 1\nextensionz: []\n",
		"bad policy":     "version: 1\nextensions:\n  - {id: a, policy: sometimes}\n",
	} {
		code, _, se := e.run(e.admin, e.file(content))
		if code != exitUsage || strings.Contains(se, "hunter2") {
			t.Fatalf("%s: code %d: %s", name, code, se)
		}
	}
	if code, _, _ := e.run(e.admin, filepath.Join(e.dir, "missing.yaml")); code != exitUsage {
		t.Fatalf("missing file: %d", code)
	}
	// a token file readable by others is refused
	loose := filepath.Join(e.dir, "loose.token")
	_ = os.WriteFile(loose, []byte("dev-admin"), 0o644)
	if code, _, se := e.run(loose, f); code != exitUsage || !strings.Contains(se, "chmod 600") {
		t.Fatalf("loose token file: %d %s", code, se)
	}
	// a wrong base path says so
	cmd := exec.Command(e.bin, "provision", "--url", "http://"+e.addr+"/wrong", "--token-file", e.admin, "--file", f)
	out, _ := cmd.CombinedOutput()
	if cmd.ProcessState.ExitCode() == 0 || !strings.Contains(string(out), "base path") && !strings.Contains(string(out), "rejected") {
		t.Fatalf("wrong base path: %s", out)
	}
	// plain http to a non-loopback host is refused before any request
	cmd = exec.Command(e.bin, "provision", "--url", "http://example.com/nb", "--token-file", e.admin, "--file", f)
	out, _ = cmd.CombinedOutput()
	if cmd.ProcessState.ExitCode() != exitUsage || !strings.Contains(string(out), "plain http") {
		t.Fatalf("insecure url: %s", out)
	}
}

func TestProvisionExampleFileParses(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "provision.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "p.yaml")
	_ = os.WriteFile(f, b, 0o600)
	var so, se bytes.Buffer
	// no server: parsing succeeds, so the failure must come from the network step, not from the file (exit 1/2 distinguished by message)
	code := runProvision([]string{"--url", "http://127.0.0.1:1", "--token-file", writeTok(t), "--file", f}, &so, &se)
	if code == exitUsage {
		t.Fatalf("example file rejected: %s", se.String())
	}
}

func writeTok(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "t")
	if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// X19.1: an extension flagged coreExtension is installed default-on by provisioning even when the file does not mention it; a second run
// changes nothing; an entry in the file wins; the store listing flags it.
func TestProvisionCoreExtension(t *testing.T) {
	e := startProvisionServerWith(t, "-")
	f := e.file("version: 1\n")
	code, so, se := e.run(e.admin, f, "--dry-run", "--allow-unsigned-core")
	if code != 0 || !strings.Contains(so, "+ extension nebula.core-fixture: install 1.0.0; policy default-on") {
		t.Fatalf("dry run: code %d\n%s\n%s", code, so, se)
	}
	if _, m := e.api("GET", "/v1/extensions", "dev-admin", nil); len(m["items"].([]any)) != 0 {
		t.Fatalf("dry run changed something: %v", m)
	}
	if code, so, se = e.run(e.admin, f, "--allow-unsigned-core"); code != 0 || !strings.Contains(so, "done: 1 change(s) applied") {
		t.Fatalf("apply: code %d\n%s\n%s", code, so, se)
	}
	_, m := e.api("GET", "/v1/extensions/nebula.core-fixture", "dev-admin", nil)
	if m["policy"] != "default-on" || m["state"] != "enabled" {
		t.Fatalf("core extension not default-on: %v", m)
	}
	if code, so, se = e.run(e.admin, f, "--allow-unsigned-core"); code != 0 || !strings.Contains(so, "no changes") {
		t.Fatalf("second run: code %d\n%s\n%s", code, so, se)
	}
	// the store listing flags it; an entry of the file wins over the default
	_, st := e.api("GET", "/v1/store/extensions", "dev-admin", nil)
	if items := st["items"].([]any); len(items) == 0 || items[0].(map[string]any)["core"] != true {
		t.Fatalf("store entry not flagged core: %v", st)
	}
	f2 := e.file("version: 1\nextensions:\n  - {id: nebula.core-fixture, policy: blocked, allowUnsigned: true}\n")
	if code, so, se = e.run(e.admin, f2); code != 0 {
		t.Fatalf("file entry: code %d\n%s\n%s", code, so, se)
	}
	if _, m := e.api("GET", "/v1/extensions/nebula.core-fixture", "dev-admin", nil); m["policy"] != "blocked" {
		t.Fatalf("the file entry did not win: %v", m)
	}
}
