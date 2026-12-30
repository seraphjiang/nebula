package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/extsrc/exttest"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

// X45.4: two real server processes. One runs `--profile center`, the other is a normal instance that subscribes to it through a `center`
// source. Everything between them goes over HTTP, as in production. Rotation of publisher keys is not part of the center yet (key revoke and
// rotation statements in the center are open in BACKLOG X45.2), so it is not exercised here.

type proc struct {
	cmd    *exec.Cmd
	addr   string
	stderr *bytes.Buffer
}

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func buildBin(t *testing.T) string {
	if b := os.Getenv("NEBULA_BIN"); b != "" {
		return b
	}
	bin := filepath.Join(t.TempDir(), "nebula")
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", bin, ".")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

func start(t *testing.T, bin string, env []string, args ...string) *proc {
	t.Helper()
	p := &proc{addr: freeAddr(t), stderr: &bytes.Buffer{}}
	p.cmd = exec.Command(bin, append([]string{"serve", "--addr", p.addr}, args...)...)
	p.cmd.Env = append(os.Environ(), env...)
	p.cmd.Stderr = p.stderr
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.cmd.Process.Kill(); _ = p.cmd.Wait() })
	deadline := time.Now().Add(20 * time.Second)
	for {
		if r, err := http.Get("http://" + p.addr + "/healthz"); err == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				return p
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no /healthz; stderr:\n%s", p.stderr.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// req sends a request as a proxied user (center) or with a token (subscriber).
type e2eCaller struct {
	base string
	hdr  map[string]string
}

func (c e2eCaller) do(t *testing.T, method, path string, body any, as map[string]string) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	ct := ""
	switch b := body.(type) {
	case nil:
	case *bytes.Buffer:
		rd = b
	default:
		j, _ := json.Marshal(b)
		rd, ct = bytes.NewReader(j), "application/json"
	}
	rq, _ := http.NewRequest(method, c.base+path, rd)
	for k, v := range c.hdr {
		rq.Header.Set(k, v)
	}
	for k, v := range as {
		rq.Header.Set(k, v)
	}
	if ct != "" {
		rq.Header.Set("Content-Type", ct)
	}
	res, err := http.DefaultClient.Do(rq)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var m map[string]any
	json.Unmarshal(raw, &m)
	return res.StatusCode, m
}

func asUser(u string) map[string]string { return map[string]string{"X-Forwarded-User": u} }

func submit(t *testing.T, c e2eCaller, user string, archive []byte, sig string) (int, map[string]any) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, _ := w.CreateFormFile("package", "x.nebulaext")
	fw.Write(archive)
	w.WriteField("signature", sig)
	w.Close()
	h := asUser(user)
	h["Content-Type"] = w.FormDataContentType()
	return c.do(t, "POST", "/v1/center/submissions", &buf, h)
}

func packWith(t *testing.T, id, version string, perms []string, js string) []byte {
	d := exttest.Dir(t, id, version, perms)
	if pub, _, ok := strings.Cut(id, "."); ok && pub != "acme" { // the manifest publisher must equal the center publisher id
		mp := filepath.Join(d, "nebula.json")
		b, _ := os.ReadFile(mp)
		os.WriteFile(mp, bytes.Replace(b, []byte(`"publisher":"acme"`), []byte(`"publisher":"`+pub+`"`), 1), 0o644)
	}
	if js != "" {
		os.WriteFile(filepath.Join(d, "web", "index.js"), []byte(js), 0o644)
	}
	b, err := pkg.Pack(d, pkg.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// replayProxy forwards to the center and can freeze index.json to an old copy or tamper with package bytes.
type replayProxy struct {
	mu       sync.Mutex
	freeze   []byte // when set, index.json is answered with this copy
	freezeSg []byte
	tamper   bool
	rp       *httputil.ReverseProxy
}

func (p *replayProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	freeze, sg, tamper := p.freeze, p.freezeSg, p.tamper
	p.mu.Unlock()
	switch {
	case freeze != nil && strings.HasSuffix(r.URL.Path, "/index.json"):
		w.Write(freeze)
	case freeze != nil && strings.HasSuffix(r.URL.Path, "/index.json.minisig"):
		w.Write(sg)
	case tamper && strings.HasSuffix(r.URL.Path, ".nebulaext"):
		rec := httptest.NewRecorder()
		p.rp.ServeHTTP(rec, r)
		b := rec.Body.Bytes()
		if len(b) > 0 {
			b[len(b)/2] ^= 0xff
		}
		w.Write(b)
	default:
		p.rp.ServeHTTP(w, r)
	}
}

func TestCenterAndSubscriberAsProcesses(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and starts two servers")
	}
	bin := buildBin(t)
	dir := t.TempDir()
	// ---- the center ----
	idxSk, idxPk, _ := sign.GenerateKey()
	keyFile := filepath.Join(dir, "idx.key")
	os.WriteFile(keyFile, []byte(idxSk.String()), 0o600)
	secret := strings.Repeat("s", 40)
	secFile := filepath.Join(dir, "proxy.secret")
	os.WriteFile(secFile, []byte(secret), 0o600)
	chome := filepath.Join(dir, "center")
	os.MkdirAll(chome, 0o755)
	cp := start(t, bin, []string{"NEBULA_CENTER_ENABLED=true", "NEBULA_CENTER_PUBLIC=true", "NEBULA_CENTER_PUBLIC_TENANT=default", "NEBULA_CENTER_INDEX_KEY=" + keyFile},
		"--profile", "center", "--home", chome, "--db", filepath.Join(chome, "n.db"), "--proxy-secret-file", secFile, "--proxy-tenant", "default", "--admins", "root,rev,pat")
	cc := e2eCaller{base: "http://" + cp.addr, hdr: map[string]string{"X-Nebula-Proxy-Secret": secret}}

	// the profile really is only the center: the normal API is not there
	for _, p := range []string{"/v1/store/registries", "/v1/dashboards"} {
		if c, _ := cc.do(t, "GET", p, nil, asUser("root")); c != 404 && c != 405 {
			t.Errorf("center profile answered %s with %d", p, c)
		}
	}

	if r, err := http.Get(cc.base + "/openapi.json"); err == nil {
		var doc struct {
			Paths map[string]any `json:"paths"`
		}
		json.NewDecoder(r.Body).Decode(&doc)
		r.Body.Close()
		for p := range doc.Paths {
			if strings.HasPrefix(p, "/v1/store/registries") || strings.HasPrefix(p, "/v1/store/trust") || strings.HasPrefix(p, "/v1/dashboards") {
				t.Errorf("the center's openapi.json advertises %s", p)
			}
		}
		if _, ok := doc.Paths["/v1/center"]; !ok {
			t.Error("the center's openapi.json does not describe the center")
		}
	}
	pubSk, pubPk, _ := sign.GenerateKey()
	invite := func() string {
		c, m := cc.do(t, "POST", "/v1/center/invites", map[string]any{}, asUser("root"))
		if c != 201 {
			t.Fatalf("invite %d %v", c, m)
		}
		return m["code"].(string)
	}
	step := func(want int, method, path, user string, body any) map[string]any {
		t.Helper()
		c, m := cc.do(t, method, path, body, asUser(user))
		if c != want {
			t.Fatalf("%s %s as %s: %d %v", method, path, user, c, m)
		}
		return m
	}
	step(201, "POST", "/v1/center/publishers", "alice", map[string]any{"invite": invite(), "id": "acme", "displayName": "Acme", "contact": "a@example.org", "publicKey": pubPk.File()})
	step(200, "POST", "/v1/center/publishers/acme/status", "root", map[string]any{"status": "verified", "reason": "known company"})
	step(201, "POST", "/v1/center/publishers/me/namespaces", "alice", map[string]any{"prefix": "acme."})
	step(200, "POST", "/v1/center/namespaces/verify", "root", map[string]any{"prefix": "acme.", "note": "checked by phone"})
	publishAs := func(version string, key sign.SecretKey) {
		a := packWith(t, "acme.hello", version, []string{"kv"}, "")
		c, sub := submit(t, cc, "alice", a, exttest.Sign(key, a, "acme.hello", version))
		if c != 201 {
			t.Fatalf("submit %s: %d %v", version, c, sub)
		}
		id := sub["id"].(string)
		step(200, "POST", "/v1/center/submissions/"+id+"/approve", "rev", nil)
		step(200, "POST", "/v1/center/submissions/"+id+"/publish", "rev", nil)
	}
	publish := func(version string) { publishAs(version, pubSk) }
	publish("1.0.0")

	// malicious package: refused by the center's gate, nothing is published for it
	bad := packWith(t, "acme.evil", "1.0.0", []string{"kv"}, "eval(atob('YWxlcnQoMSk='));")
	if c, m := submit(t, cc, "alice", bad, exttest.Sign(pubSk, bad, "acme.evil", "1.0.0")); c == 201 {
		t.Errorf("a package with a blocking scan finding was accepted: %v", m)
	}
	// publisher self review: an administrator who is also a publisher cannot approve his own submission
	patSk, patPk, _ := sign.GenerateKey()
	step(201, "POST", "/v1/center/publishers", "pat", map[string]any{"invite": invite(), "id": "pat", "displayName": "Pat", "contact": "p@example.org", "publicKey": patPk.File()})
	step(200, "POST", "/v1/center/publishers/pat/status", "root", map[string]any{"status": "verified", "reason": "staff"})
	step(201, "POST", "/v1/center/publishers/me/namespaces", "pat", map[string]any{"prefix": "pat."})
	step(200, "POST", "/v1/center/namespaces/verify", "root", map[string]any{"prefix": "pat.", "note": "staff"})
	pa := packWith(t, "pat.tool", "1.0.0", []string{"kv"}, "")
	c, ps := submit(t, cc, "pat", pa, exttest.Sign(patSk, pa, "pat.tool", "1.0.0"))
	if c != 201 {
		t.Fatalf("pat submit: %d %v", c, ps)
	}
	if c, m := cc.do(t, "POST", "/v1/center/submissions/"+ps["id"].(string)+"/approve", nil, asUser("pat")); c != 403 || m["code"] != "self_review" {
		t.Errorf("self review: %d %v", c, m)
	}

	// ---- the subscriber ----
	px := &replayProxy{}
	target, _ := url.Parse(cc.base)
	px.rp = httputil.NewSingleHostReverseProxy(target)
	pxs := httptest.NewServer(px)
	defer pxs.Close()
	_, otherPk, _ := sign.GenerateKey()
	src := func(name, key string, ns ...string) map[string]any {
		return map[string]any{"name": name, "type": "center", "settings": map[string]any{"url": pxs.URL + "/center/v1/", "indexKey": key, "namespaces": ns, "refreshSeconds": 0, "revokeNamespaces": []string{"acme."}}}
	}
	sources, _ := json.Marshal([]any{src("ctr", idxPk.File(), "acme."), src("wrongkey", otherPk.File(), "acme."), src("confused", idxPk.File(), "beta.")})
	shome := filepath.Join(dir, "sub")
	os.MkdirAll(shome, 0o755)
	sp := start(t, bin, []string{"NEBULA_EXTENSIONS_SOURCES=" + string(sources), "NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.0/8"},
		"--dev", "--dev-local-only", "--home", shome, "--db", filepath.Join(shome, "n.db"))
	sc := e2eCaller{base: "http://" + sp.addr, hdr: map[string]string{"Authorization": "Bearer dev-admin"}}
	listed := func(reg string) (int, []string) {
		c, m := sc.do(t, "GET", "/v1/store/registries/"+reg+"/extensions", nil, nil)
		var ids []string
		if items, ok := m["items"].([]any); ok {
			for _, it := range items {
				ids = append(ids, it.(map[string]any)["id"].(string))
			}
		}
		return c, ids
	}
	// grant: the subscriber sees the granted namespace and nothing else; subscribing installed nothing
	if c, ids := listed("ctr"); c != 200 || fmt.Sprint(ids) != "[acme.hello]" {
		t.Fatalf("subscriber list: %d %v\n%s", c, ids, sp.stderr.String())
	}
	if c, m := sc.do(t, "GET", "/v1/extensions", nil, nil); c == 200 {
		for _, it := range m["items"].([]any) {
			if it.(map[string]any)["id"] == "acme.hello" {
				t.Error("subscribing installed an extension")
			}
		}
	}
	// wrong pinned key: nothing is readable
	if c, ids := listed("wrongkey"); c == 200 && len(ids) > 0 {
		t.Errorf("wrong index key listed %v", ids)
	}
	// namespace confusion (EC10): a source granted another namespace offers nothing of acme. and cannot install it
	if _, ids := listed("confused"); len(ids) != 0 {
		t.Errorf("confused source listed %v", ids)
	}
	if c, m := sc.do(t, "POST", "/v1/store/extensions/acme.hello/install", map[string]any{"registry": "confused"}, nil); c == 201 {
		t.Errorf("installed an id outside the granted namespaces: %v", m)
	}
	// the package signer is not trusted yet: install refused; after the admin trusts the key it works
	if c, m := sc.do(t, "POST", "/v1/store/extensions/acme.hello/install", map[string]any{"registry": "ctr"}, nil); c == 201 {
		t.Errorf("installed from a signer nobody trusted: %v", m)
	}
	// the review shows what the dialog needs and that the signer is not trusted yet
	c, rev := sc.do(t, "GET", "/v1/store/registries/ctr/extensions/acme.hello/review", nil, nil)
	if c != 200 || rev["signerFingerprint"] != pubPk.ID.String() || rev["signerTrusted"] != false || rev["attested"] != true || len(rev["permissionWords"].([]any)) != 1 {
		t.Fatalf("review: %d %v\n%s", c, rev, sp.stderr.String())
	}
	if c, _ := sc.do(t, "GET", "/v1/store/registries/confused/extensions/acme.hello/review", nil, nil); c == 200 {
		t.Error("review of an id outside the granted namespaces")
	}
	trusted := func() string {
		_, m := sc.do(t, "GET", "/v1/store/policy", nil, nil)
		return fmt.Sprint(m["trustedKeys"])
	}
	// the CLI, as a subscriber would use it
	pubFile := filepath.Join(dir, "idx.pub")
	os.WriteFile(pubFile, []byte(idxPk.File()), 0o644)
	if out, err := exec.Command(bin, "center", "inspect", "--allow-range", "127.0.0.0/8", "--url", cc.base+"/center/v1/", "--index-key", pubFile).CombinedOutput(); err != nil || !strings.Contains(string(out), "acme.hello@1.0.0  attested") || !strings.Contains(string(out), "namespace acme.") {
		t.Errorf("center inspect: %v\n%s", err, out)
	}
	_, wrongPk, _ := sign.GenerateKey()
	wrongFile := filepath.Join(dir, "wrong.pub")
	os.WriteFile(wrongFile, []byte(wrongPk.File()), 0o644)
	if out, err := exec.Command(bin, "center", "inspect", "--allow-range", "127.0.0.0/8", "--url", cc.base+"/center/v1/", "--index-key", wrongFile).CombinedOutput(); err == nil {
		t.Errorf("center inspect verified an index under the wrong key:\n%s", out)
	}
	rc := exec.Command(bin, "center", "review", "--server", sc.base, "ctr", "acme.hello")
	rc.Env = append(os.Environ(), "NEBULA_TOKEN=dev-admin")
	if out, err := rc.CombinedOutput(); err != nil || !strings.Contains(string(out), "--trust-signer "+pubPk.ID.String()) || !strings.Contains(string(out), "will be able to") {
		t.Errorf("center review: %v\n%s", err, out)
	}
	// a key the center does not list is refused; a confirmed key does not stay trusted when the install fails (tampered bytes)
	wrong := sign.KeyID{1, 2, 3, 4, 5, 6, 7, 8}.String()
	if c, m := sc.do(t, "POST", "/v1/store/extensions/acme.hello/install", map[string]any{"registry": "ctr", "trustSigner": wrong}, nil); c == 201 {
		t.Errorf("trustSigner with a key the center does not list: %v", m)
	}
	px.mu.Lock()
	px.tamper = true
	px.mu.Unlock()
	if c, m := sc.do(t, "POST", "/v1/store/extensions/acme.hello/install", map[string]any{"registry": "ctr", "trustSigner": pubPk.ID.String()}, nil); c == 201 {
		t.Errorf("a tampered package was installed: %v", m)
	}
	px.mu.Lock()
	px.tamper = false
	px.mu.Unlock()
	if strings.Contains(trusted(), pubPk.ID.String()) {
		t.Error("a signer key was trusted by an install that failed")
	}
	if c, m := sc.do(t, "POST", "/v1/store/extensions/acme.hello/install", map[string]any{"registry": "ctr", "version": "1.0.0", "trustSigner": pubPk.ID.String()}, nil); c != 201 {
		t.Fatalf("install: %d %v\n%s", c, m, sp.stderr.String())
	}
	if !strings.Contains(trusted(), pubPk.ID.String()) {
		t.Error("the confirmed signer key was not added to the trusted set")
	}

	// replayed old index: freeze the index at serial N, publish more, then serve the frozen copy again
	get := func(p string) []byte {
		r, err := http.Get(cc.base + "/center/v1/" + p)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return b
	}
	oldIdx, oldSig := get("index.json"), get("index.json.minisig")
	publish("1.1.0")
	if _, ids := listed("ctr"); fmt.Sprint(ids) != "[acme.hello]" { // the subscriber sees serial N+k
		t.Fatalf("after publish: %v", ids)
	}
	px.mu.Lock()
	px.freeze, px.freezeSg = oldIdx, oldSig
	px.mu.Unlock()
	if c, ids := listed("ctr"); c == 200 && len(ids) > 0 {
		t.Errorf("a replayed older index was accepted: %v", ids)
	}
	px.mu.Lock()
	px.freeze, px.freezeSg = nil, nil
	px.mu.Unlock()

	// updates take trustSigner too: with the key no longer trusted the update is refused, with the confirmation it is staged and the key is trusted
	if c, _ := sc.do(t, "DELETE", "/v1/store/trust/"+pubPk.ID.String(), nil, nil); c/100 != 2 {
		t.Fatalf("untrust: %d", c)
	}
	if c, m := sc.do(t, "POST", "/v1/extensions/acme.hello/update", map[string]any{"registry": "ctr", "version": "1.1.0"}, nil); c == 200 {
		t.Errorf("update from an untrusted signer was staged: %v", m)
	}
	if strings.Contains(trusted(), pubPk.ID.String()) {
		t.Error("the signer was trusted without a confirmation")
	}
	if c, m := sc.do(t, "POST", "/v1/extensions/acme.hello/update", map[string]any{"registry": "ctr", "version": "1.1.0", "trustSigner": pubPk.ID.String()}, nil); c != 200 {
		t.Fatalf("update with trustSigner: %d %v\n%s", c, m, sp.stderr.String())
	}
	if strings.Contains(trusted(), pubPk.ID.String()) { // R92-05: staging only parks the update; the key is trusted when it is approved
		t.Error("a signer key was trusted by a staged update that nobody approved")
	}
	if c, m := sc.do(t, "POST", "/v1/extensions/acme.hello/update/approve", map[string]any{"version": "1.1.0", "grantPermissions": []string{"kv"}}, nil); c != 200 {
		t.Fatalf("approve: %d %v\n%s", c, m, sp.stderr.String())
	}
	if !strings.Contains(trusted(), pubPk.ID.String()) {
		t.Error("the confirmed signer key was not trusted after the update was approved")
	}

	// key rotation at the center: alice hands over to a new key with a statement signed by the old one; the subscriber, pinned to the old key,
	// follows it (via rotation) once the administrator confirms the new key, and not before
	newSk, newPk, _ := sign.GenerateKey()
	exp := time.Now().UTC().Add(30 * 24 * time.Hour).Format(time.RFC3339)
	stmt := map[string]any{"extension": "acme.hello", "expires": exp,
		"signature": pubSk.Sign(registry.KeyRotationMessage("acme.hello", pubPk.ID.String(), newPk.ID.String(), exp), "key-rotation").String()}
	step(200, "POST", "/v1/center/publishers/me/keys/"+pubPk.ID.String()+"/rotate", "alice", map[string]any{"publicKey": newPk.File(), "statements": []any{stmt}})
	publishAs("1.2.0", newSk)
	if c, m := sc.do(t, "POST", "/v1/extensions/acme.hello/update", map[string]any{"registry": "ctr", "version": "1.2.0"}, nil); c == 200 {
		t.Errorf("update signed by a new key nobody confirmed: %v", m)
	}
	c, up := sc.do(t, "POST", "/v1/extensions/acme.hello/update", map[string]any{"registry": "ctr", "version": "1.2.0", "trustSigner": newPk.ID.String()}, nil)
	if c != 200 || fmt.Sprint(up["pending"]) == "" || !strings.Contains(fmt.Sprint(up["pending"]), "signerVia:rotation") {
		t.Fatalf("update over a rotation: %d %v\n%s", c, up, sp.stderr.String())
	}
	// revoking the new key at the center takes 1.2.0 out of use for the subscriber
	step(200, "POST", "/v1/center/publishers/keys/"+newPk.ID.String()+"/revoke", "alice", map[string]any{"reason": "key leaked"})
	if _, m := sc.do(t, "GET", "/v1/store/registries/ctr/extensions", nil, nil); strings.Contains(fmt.Sprint(m), "1.2.0") && !strings.Contains(fmt.Sprint(m), "revoked:true") {
		t.Errorf("a version of a revoked key is still offered as usable: %v", m)
	}
	if c, m := sc.do(t, "POST", "/v1/extensions/acme.hello/update", map[string]any{"registry": "ctr", "version": "1.2.0"}, nil); c == 200 {
		t.Errorf("an update signed by a revoked key was staged again: %v", m)
	}

	// yank: 1.1.0 disappears from new installs
	step(200, "POST", "/v1/center/extensions/acme.hello/versions/1.1.0/yank", "alice", map[string]any{"reason": "bug"})
	if _, m := sc.do(t, "GET", "/v1/store/registries/ctr/extensions", nil, nil); strings.Contains(fmt.Sprint(m), "1.1.0") {
		t.Errorf("a yanked version is still offered: %v", m)
	}
	// revoke: the subscriber (granted revokeNamespaces acme.) lists it among its revocations after a refresh
	step(200, "POST", "/v1/center/extensions/acme.hello/versions/1.0.0/revoke", "alice", map[string]any{"reason": "secret in the bundle"})
	sc.do(t, "POST", "/v1/store/revocations/refresh", nil, nil)
	_, rv := sc.do(t, "GET", "/v1/store/revocations", nil, nil)
	if !strings.Contains(fmt.Sprint(rv), "acme.hello") {
		t.Errorf("the revocation did not reach the subscriber: %v", rv)
	}

	// restart: replay protection lives in the subscriber's database, not in memory. Stop the subscriber, start it again on the same data and
	// let the (hostile) network serve the older index: it must be refused, and the current one must still be accepted.
	_ = sp.cmd.Process.Kill()
	_ = sp.cmd.Wait()
	sp = start(t, bin, []string{"NEBULA_EXTENSIONS_SOURCES=" + string(sources), "NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.0/8"},
		"--dev", "--dev-local-only", "--home", shome, "--db", filepath.Join(shome, "n.db"))
	sc = e2eCaller{base: "http://" + sp.addr, hdr: map[string]string{"Authorization": "Bearer dev-admin"}}
	px.mu.Lock()
	px.freeze, px.freezeSg = oldIdx, oldSig
	px.mu.Unlock()
	if c, ids := listed("ctr"); c == 200 && len(ids) > 0 {
		t.Errorf("after a restart an older index was accepted: %v", ids)
	}
	px.mu.Lock()
	px.freeze, px.freezeSg = nil, nil
	px.mu.Unlock()
	if c, _ := listed("ctr"); c != 200 {
		t.Errorf("after the restart the current index is refused: %d\n%s", c, sp.stderr.String())
	}
}
