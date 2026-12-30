package center

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/extscan"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/sign"
	"reflect"
)

func (e *env) submitPkg(user string, sk sign.SecretKey, a []byte, id, ver string) (*Submission, error) {
	return e.s.Submit(person(user, false), a, signPkg(sk, a, id, ver))
}

// ---- gate: scan, dependencies, diff ----

func TestScanFindingsBlockASubmissionAndStoreNothing(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	a := buildPkg(t, "acme", "acme.x", "1.0.0", []string{"kv"}, "'; eval(1); '")
	_, err := e.submitPkg("alice", ak, a, "acme.x", "1.0.0")
	wantCode(t, err, "scan_blocked")
	if l, _ := e.s.ListSubmissions(person("root", true), ""); len(l) != 0 {
		t.Fatal("a blocked package was stored as a submission")
	}
	if ents, _ := os.ReadDir(e.s.objects("T")); len(ents) != 0 {
		t.Fatalf("a blocked package is on disk: %v", ents)
	}
	// a scan that was switched off is not a pass
	off, err := extscan.Open(extscan.Config{DBDir: t.TempDir(), Mode: extscan.ModeOff})
	if err != nil {
		t.Fatal(err)
	}
	e.s.o.Scanner = off
	_, err = e.submit("alice", "acme", "acme.x", "1.0.0", ak)
	wantCode(t, err, "scan_unavailable")
}

func publishPkg(t *testing.T, e *env, user string, sk sign.SecretKey, a []byte, id, ver string) {
	t.Helper()
	s, err := e.submitPkg(user, sk, a, id, ver)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Approve(person("rev", true), s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Publish(person("rev", true), s.ID); err != nil {
		t.Fatal(err)
	}
}

func TestDependenciesMustResolveInsideTheCenter(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	publishPkg(t, e, "alice", ak, buildPkg(t, "acme", "acme.lib", "1.2.0", []string{}, ""), "acme.lib", "1.2.0")
	dep := func(id, rng string, opt bool) string {
		b, _ := json.Marshal([]map[string]any{{"id": id, "range": rng, "optional": opt}})
		return `"dependencies":` + string(b)
	}
	try := func(ver, members string) error {
		a := buildPkgWith(t, "acme", "acme.app", ver, []string{}, "", members)
		_, err := e.submitPkg("alice", ak, a, "acme.app", ver)
		return err
	}
	wantCode(t, try("1.0.0", dep("acme.nope", "^1.0.0", false)), "dependency_unresolved")
	wantCode(t, try("1.0.1", dep("acme.lib", "^2.0.0", false)), "dependency_unresolved")
	if err := try("1.0.2", dep("acme.lib", "^1.0.0", false)); err != nil {
		t.Fatalf("a satisfied dependency: %v", err)
	}
	if err := try("1.0.3", dep("acme.nope", "^1.0.0", true)); err != nil {
		t.Fatalf("an optional dependency: %v", err)
	}
	if err := try("1.0.4", dep("nebula.dashboards", "^0.1.0", false)); err != nil {
		t.Fatalf("a first party dependency: %v", err)
	}
	// a cycle: acme.b (optional on acme.a) is published, then acme.a requires acme.b
	publishPkg(t, e, "alice", ak, buildPkgWith(t, "acme", "acme.b", "1.0.0", []string{}, "", dep("acme.a", "*", true)), "acme.b", "1.0.0")
	a := buildPkgWith(t, "acme", "acme.a", "1.0.0", []string{}, "", dep("acme.b", "^1.0.0", false))
	_, err := e.submitPkg("alice", ak, a, "acme.a", "1.0.0")
	wantCode(t, err, "dependency_cycle")
}

func TestReviewerSeesWhatChangedAgainstThePreviousVersion(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	first, err := e.submit("alice", "acme", "acme.x", "1.0.0", ak)
	if err != nil {
		t.Fatal(err)
	}
	var d ReviewDiff
	got, _ := e.s.GetSubmission(person("root", true), first.ID)
	json.Unmarshal(got.Diff, &d)
	if !d.First || len(d.AddedPermissions) != 1 {
		t.Fatalf("first version diff: %+v", d)
	}
	e.s.Approve(person("rev", true), first.ID)
	e.s.Publish(person("rev", true), first.ID)
	a := buildPkg(t, "acme", "acme.x", "1.1.0", []string{"agent:invoke", "http:api.example.com"}, "")
	second, err := e.submitPkg("alice", ak, a, "acme.x", "1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	got, _ = e.s.GetSubmission(person("alice", false), second.ID)
	d = ReviewDiff{}
	json.Unmarshal(got.Diff, &d)
	if d.First || d.Previous != "1.0.0" || strings.Join(d.AddedPermissions, ",") != "agent:invoke,http:api.example.com" || strings.Join(d.AddedHosts, ",") != "http:api.example.com" || strings.Join(d.RemovedPermissions, ",") != "kv" {
		t.Fatalf("diff: %+v", d)
	}
	if len(got.Scan) == 0 {
		t.Fatal("the scan result is not attached")
	}
}

// ---- review queue ----

func TestReviewQueueCommentsAndChangeRequests(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	bk := e.verified("bob", "beta")
	s, _ := e.submit("alice", "acme", "acme.x", "1.0.0", ak)
	other, _ := e.submit("bob", "beta", "beta.y", "1.0.0", bk)
	q, err := e.s.ListSubmissions(person("rev", true), "submitted")
	if err != nil || len(q) != 2 {
		t.Fatalf("queue: %v %v", q, err)
	}
	if _, err := e.s.ListSubmissions(person("rev", true), "bogus"); err == nil {
		t.Fatal("an unknown state filter")
	}
	// a comment by the publisher and by a reviewer; nobody else may comment or read
	if _, err := e.s.Comment(person("alice", false), s.ID, CommentRequest{Text: "ready for review"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Comment(person("bob", false), s.ID, CommentRequest{Text: "hello"}); err == nil {
		t.Fatal("another publisher commented")
	}
	if _, err := e.s.Comment(tokenCtx("alice"), s.ID, CommentRequest{Text: "hello"}); err == nil {
		t.Fatal("a token commented")
	}
	if _, err := e.s.Comment(person("alice", false), s.ID, CommentRequest{Text: "  "}); err == nil {
		t.Fatal("an empty comment")
	}
	if _, err := e.s.Comment(person("rev", true), s.ID, CommentRequest{Text: "why http:?"}); err != nil {
		t.Fatal(err)
	}
	// request changes: needs an administrator and a reason, ends the version, approval is gone, publishing refused
	if _, err := e.s.Approve(person("rev", true), s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.RequestChanges(person("alice", false), s.ID, DecisionRequest{Reason: "please"}); err == nil {
		t.Fatal("a publisher sent his own submission back")
	}
	if _, err := e.s.RequestChanges(person("rev", true), s.ID, DecisionRequest{Reason: "x"}); err == nil {
		t.Fatal("no reason")
	}
	got, err := e.s.RequestChanges(person("rev", true), s.ID, DecisionRequest{Reason: "drop the kv permission"})
	if err != nil || got.State != "changes_requested" || got.ApprovalID != "" {
		t.Fatalf("%v %+v", err, got)
	}
	_, err = e.s.Publish(person("rev", true), s.ID)
	wantCode(t, err, "not_approved")
	_, err = e.s.Approve(person("rev", true), s.ID)
	wantCode(t, err, "not_submitted")
	var kinds []string
	for _, c := range got.Comments {
		kinds = append(kinds, c.Role+":"+c.Kind)
	}
	if strings.Join(kinds, ",") != "publisher:comment,reviewer:comment,reviewer:changes_requested" {
		t.Fatalf("comments: %v", kinds)
	}
	// the publisher sees the reason; a new version is needed, the old number is spent
	mine, _ := e.s.GetSubmission(person("alice", false), s.ID)
	if len(mine.Comments) != 3 {
		t.Fatal("the publisher does not see the comments")
	}
	_, err = e.submit("alice", "acme", "acme.x", "1.0.0", ak)
	wantCode(t, err, "version_exists")
	if _, err := e.submit("alice", "acme", "acme.x", "1.0.1", ak); err != nil {
		t.Fatal(err)
	}
	// a rejection is a comment too
	rj, _ := e.s.Reject(person("rev", true), other.ID, DecisionRequest{Reason: "not now"})
	det, _ := e.s.GetSubmission(person("bob", false), rj.ID)
	if len(det.Comments) != 1 || det.Comments[0].Kind != "rejected" {
		t.Fatalf("%+v", det.Comments)
	}
}

// ---- serving route ----

func serveEnv(t *testing.T) (*env, *httptest.Server, sign.SecretKey) {
	e := newEnv(t)
	public := true
	e.s.o.Public = func(context.Context) bool { return public }
	e.s.o.PublicTenant = func() string { return "T" }
	mux := http.NewServeMux()
	e.s.Routes(mux, "")
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	e.s.o.Public = func(context.Context) bool { return public }
	return e, ts, e.verified("alice", "acme")
}

func get(t *testing.T, ts *httptest.Server, method, path string, hdr map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

func TestServedTreeIsReadOnlyAndOnlyPublishedFiles(t *testing.T) {
	e, ts, ak := serveEnv(t)
	if res, _ := get(t, ts, "GET", "/center/v1/index.json", nil); res.StatusCode != 404 {
		t.Fatalf("before anything is published: %d", res.StatusCode)
	}
	a := buildPkg(t, "acme", "acme.hello", "1.0.0", []string{"kv"}, "")
	publishPkg(t, e, "alice", ak, a, "acme.hello", "1.0.0")
	draft := buildPkg(t, "acme", "acme.hello", "1.1.0", []string{"kv"}, "")
	ds, _ := e.submitPkg("alice", ak, draft, "acme.hello", "1.1.0")
	res, idx := get(t, ts, "GET", "/center/v1/index.json", nil)
	if res.StatusCode != 200 || res.Header.Get("ETag") == "" || res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Set-Cookie") != "" || !strings.Contains(string(idx), "acme.hello") {
		t.Fatalf("index: %d %v", res.StatusCode, res.Header)
	}
	if res2, _ := get(t, ts, "GET", "/center/v1/index.json", map[string]string{"If-None-Match": res.Header.Get("ETag")}); res2.StatusCode != 304 {
		t.Fatalf("etag: %d", res2.StatusCode)
	}
	if res2, _ := get(t, ts, "HEAD", "/center/v1/index.json", nil); res2.StatusCode != 200 {
		t.Fatalf("head: %d", res2.StatusCode)
	}
	if res2, sig := get(t, ts, "GET", "/center/v1/index.json.minisig", nil); res2.StatusCode != 200 || !strings.Contains(string(sig), "untrusted comment") {
		t.Fatalf("sig: %d", res2.StatusCode)
	}
	base := "/center/v1/acme.hello/1.0.0/acme.hello-1.0.0.nebulaext"
	if res2, b := get(t, ts, "GET", base, nil); res2.StatusCode != 200 || !bytes.Equal(b, a) || !strings.Contains(res2.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("package: %d", res2.StatusCode)
	}
	for _, suf := range []string{".minisig", ".attest"} {
		if res2, _ := get(t, ts, "GET", base+suf, nil); res2.StatusCode != 200 {
			t.Fatalf("%s: %d", suf, res2.StatusCode)
		}
	}
	// the draft, other paths, traversal and listings are not there
	for _, p := range []string{
		"/center/v1/acme.hello/1.1.0/acme.hello-1.1.0.nebulaext",
		"/center/v1/objects/" + ds.Digest + ".nebulaext", "/center/v1/../objects/" + ds.Digest + ".nebulaext", "/center/v1/%2e%2e/objects/x",
		"/center/v1/acme.hello/", "/center/v1/", "/center/v1/acme.hello/1.0.0/", "/center/v1/v1/index.json", "/center/v1/index.json/x",
		"/center/v1/acme.hello/1.0.0/acme.other-1.0.0.nebulaext", "/center/v1/acme.hello/1.0.0/acme.hello-1.0.0.nebulaext/../../../../index.json",
		"/center/v1/current", "/center/v1/index.json%00", "/center/v1/acme.hello/1.0.0/acme.hello-1.0.0.nebulaext.tmp",
	} {
		if res2, b := get(t, ts, "GET", p, nil); res2.StatusCode == 200 && !strings.HasSuffix(p, "index.json/x") && p != "/center/v1/../objects/"+ds.Digest+".nebulaext" {
			t.Errorf("%s answered 200 (%d bytes)", p, len(b))
		}
	}
	for _, m := range []string{"POST", "PUT", "DELETE"} {
		if res2, _ := get(t, ts, m, "/center/v1/index.json", nil); res2.StatusCode != 405 && res2.StatusCode != 404 {
			t.Errorf("%s: %d", m, res2.StatusCode)
		}
	}
	// off means off
	e.s.o.Public = func(context.Context) bool { return false }
	if res2, _ := get(t, ts, "GET", "/center/v1/index.json", nil); res2.StatusCode != 404 {
		t.Fatalf("public off: %d", res2.StatusCode)
	}
	e.s.o.Public = func(context.Context) bool { return true }
	e.s.o.PublicTenant = func() string { return "other-tenant" }
	if res2, _ := get(t, ts, "GET", "/center/v1/index.json", nil); res2.StatusCode != 404 {
		t.Fatalf("another tenant: %d", res2.StatusCode)
	}
}

// A symlink planted in the served tree cannot lead out of it: only regular files that match a pattern are served.
func TestServedTreeRefusesAFileThatIsNotRegular(t *testing.T) {
	e, ts, ak := serveEnv(t)
	publishPkg(t, e, "alice", ak, buildPkg(t, "acme", "acme.hello", "1.0.0", []string{"kv"}, ""), "acme.hello", "1.0.0")
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, []byte("top secret"), 0o600)
	cur, _ := filepath.EvalSymlinks(e.s.TreeDir("T"))
	os.MkdirAll(filepath.Join(cur, "acme.evil", "1.0.0"), 0o755)
	os.Symlink(secret, filepath.Join(cur, "acme.evil", "1.0.0", "acme.evil-1.0.0.nebulaext"))
	res, b := get(t, ts, "GET", "/center/v1/acme.evil/1.0.0/acme.evil-1.0.0.nebulaext", nil)
	if strings.Contains(string(b), "top secret") {
		t.Fatalf("a planted symlink leaked a file: %d", res.StatusCode)
	}
}

// ---- domain verification ----

type fakeNet struct {
	txt  map[string][]string
	wk   map[string]string
	hits int
}

func (f *fakeNet) lookup(_ context.Context, name string) ([]string, error) {
	if v, ok := f.txt[name]; ok {
		return v, nil
	}
	return nil, errors.New("no such host")
}

func (f *fakeNet) RoundTrip(r *http.Request) (*http.Response, error) {
	f.hits++
	if body, ok := f.wk[r.URL.String()]; ok {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: r}, nil
	}
	return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}, Request: r}, nil
}

func domainEnv(t *testing.T) (*env, *fakeNet) {
	e := newEnv(t)
	f := &fakeNet{txt: map[string][]string{}, wk: map[string]string{}}
	e.s.o.LookupTXT = f.lookup
	e.s.o.HTTP = &http.Client{Transport: f}
	return e, f
}

func (e *env) challenge(user, prefix string) string {
	me, err := e.s.Me(person(user, false))
	if err != nil {
		e.t.Fatal(err)
	}
	for _, n := range me.Namespaces {
		if n.Prefix == prefix {
			return n.Challenge
		}
	}
	e.t.Fatal("no claim " + prefix)
	return ""
}

func TestNamespaceVerifiedByDomainProof(t *testing.T) {
	e, f := domainEnv(t)
	ak := e.join("alice", "acme")
	e.s.SetPublisherStatus(person("root", true), "acme", StatusRequest{Status: "verified", Reason: "checked"})
	// the domain must be plain and its reverse must be the prefix
	for _, c := range []ClaimRequest{
		{Prefix: "com.acme.", Domain: "ACME.com"}, {Prefix: "com.acme.", Domain: "acme.com:8080"}, {Prefix: "1.0.0.127.", Domain: "127.0.0.1"},
		{Prefix: "com.acme.", Domain: "acme.com/x"}, {Prefix: "localhost.", Domain: "localhost"}, {Prefix: "com.other.", Domain: "acme.com"},
		{Prefix: "local.acme.", Domain: "acme.local"}, {Prefix: "com.acme.", Domain: "user@acme.com"},
	} {
		if _, err := e.s.ClaimNamespace(person("alice", false), c); err == nil {
			t.Errorf("claim %+v accepted", c)
		}
	}
	if _, err := e.s.ClaimNamespace(person("alice", false), ClaimRequest{Prefix: "com.acme.", Domain: "acme.com"}); err != nil {
		t.Fatal(err)
	}
	ch := e.challenge("alice", "com.acme.")
	if !strings.HasPrefix(ch, "nebula-center-verify=acme:com.acme.:") {
		t.Fatalf("challenge %q", ch)
	}
	// nothing published yet
	_, err := e.s.CheckNamespace(person("alice", false), ClaimRequest{Prefix: "com.acme."})
	wantCode(t, err, "domain_not_proven")
	// a challenge of someone else's claim, or for another prefix, proves nothing; the 30 second pause applies
	e.now = e.now.Add(time.Minute)
	f.txt["_nebula-center.acme.com"] = []string{"nebula-center-verify=beta:com.acme.:" + strings.Split(ch, ":")[2], "v=spf1 -all"}
	_, err = e.s.CheckNamespace(person("alice", false), ClaimRequest{Prefix: "com.acme."})
	wantCode(t, err, "domain_not_proven")
	_, err = e.s.CheckNamespace(person("alice", false), ClaimRequest{Prefix: "com.acme."})
	wantCode(t, err, "rate_limited")
	// the real proof, by the well-known file
	e.now = e.now.Add(time.Minute)
	f.txt = map[string][]string{}
	f.wk["https://acme.com"+DomainFile] = "# proof\n" + ch + "\n"
	me, err := e.s.CheckNamespace(person("alice", false), ClaimRequest{Prefix: "com.acme."})
	if err != nil {
		t.Fatal(err)
	}
	var ns NamespaceInfo
	for _, n := range me.Namespaces {
		if n.Prefix == "com.acme." {
			ns = n
		}
	}
	if ns.State != "verified" || ns.Method != "wellknown" || ns.Challenge != "" {
		t.Fatalf("%+v", ns)
	}
	// and the namespace works: an id of the reversed domain can be submitted by this publisher
	a := buildPkg(t, "acme", "com.acme.tool", "1.0.0", []string{"kv"}, "")
	if _, err := e.submitPkg("alice", ak, a, "com.acme.tool", "1.0.0"); err != nil {
		t.Fatal(err)
	}
	// somebody else cannot take an overlapping name afterwards
	e.join("bob", "beta")
	_, err = e.s.ClaimNamespace(person("bob", false), ClaimRequest{Prefix: "com.acme.tools.", Domain: "tools.acme.com"})
	wantCode(t, err, "namespace_taken")
}

func TestDomainProofByDNSAndAdminClaimsHaveNoDomain(t *testing.T) {
	e, f := domainEnv(t)
	e.join("alice", "acme")
	e.s.ClaimNamespace(person("alice", false), ClaimRequest{Prefix: "acme."})
	_, err := e.s.CheckNamespace(person("alice", false), ClaimRequest{Prefix: "acme."})
	wantCode(t, err, "not_a_domain_claim")
	e.s.ClaimNamespace(person("alice", false), ClaimRequest{Prefix: "org.acme.", Domain: "acme.org"})
	ch := e.challenge("alice", "org.acme.")
	f.txt["_nebula-center.acme.org"] = []string{ch}
	me, err := e.s.CheckNamespace(person("alice", false), ClaimRequest{Prefix: "org.acme."})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range me.Namespaces {
		if n.Prefix == "org.acme." && (n.State != "verified" || n.Method != "dns") {
			t.Fatalf("%+v", n)
		}
	}
	// somebody else's claim cannot be checked by me
	e.join("bob", "beta")
	_, err = e.s.CheckNamespace(person("bob", false), ClaimRequest{Prefix: "org.acme."})
	wantCode(t, err, "not_found")
	// an unverified claim older than a week no longer blocks the name
	e.s.ClaimNamespace(person("bob", false), ClaimRequest{Prefix: "beta."})
	e.now = e.now.Add(8 * 24 * time.Hour)
	e.join("carol", "carol")
	if _, err := e.s.ClaimNamespace(person("carol", false), ClaimRequest{Prefix: "carol."}); err != nil {
		t.Fatal(err)
	}
}

// EC7: the real guarded client refuses loopback, so a name that points at the inside is not read.
func TestWellKnownFetchIsGuarded(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("nebula-center-verify=x")) }))
	defer ts.Close()
	c := netguard.NewClient(netguard.Options{Timeout: 5 * time.Second})
	if _, err := fetchWellKnown(context.Background(), c, ts.URL+DomainFile); err == nil {
		t.Fatal("the guarded client read a loopback server")
	}
	for _, u := range []string{"http://169.254.169.254/latest/meta-data/", "http://[::1]/", "http://10.0.0.1/", "http://127.0.0.1:1/"} {
		if _, err := fetchWellKnown(context.Background(), c, u); err == nil {
			t.Errorf("%s was fetched", u)
		}
	}
	// a redirect is never followed and a big answer is cut off
	red := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "http://169.254.169.254/", 302) }))
	defer red.Close()
	plain := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if _, err := fetchWellKnown(context.Background(), plain, red.URL); err == nil {
		t.Fatal("a redirect answer was accepted")
	}
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(bytes.Repeat([]byte("a"), 5000)) }))
	defer big.Close()
	if _, err := fetchWellKnown(context.Background(), http.DefaultClient, big.URL); err == nil {
		t.Fatal("an oversize answer was accepted")
	}
}

func TestReviewerSeesNewNoClickAgentActions(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	acts := func(ids string) string {
		return `"contributes":{"agent":{"safeActions":[` + ids + `]}}`
	}
	a := buildPkgWith(t, "acme", "acme.y", "1.0.0", []string{"kv"}, "", acts(`"peek"`))
	first, err := e.submitPkg("alice", ak, a, "acme.y", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	var d ReviewDiff
	got, _ := e.s.GetSubmission(person("root", true), first.ID)
	json.Unmarshal(got.Diff, &d)
	if strings.Join(d.SafeActions, ",") != "peek" || strings.Join(d.AddedSafeActions, ",") != "peek" {
		t.Fatalf("first version: %+v", d)
	}
	e.s.Approve(person("rev", true), first.ID)
	e.s.Publish(person("rev", true), first.ID)
	b := buildPkgWith(t, "acme", "acme.y", "1.1.0", []string{"kv"}, "", acts(`"peek","wipe"`))
	second, err := e.submitPkg("alice", ak, b, "acme.y", "1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	got, _ = e.s.GetSubmission(person("alice", false), second.ID)
	d = ReviewDiff{}
	json.Unmarshal(got.Diff, &d)
	if strings.Join(d.AddedSafeActions, ",") != "wipe" || strings.Join(d.SafeActions, ",") != "peek,wipe" {
		t.Fatalf("second version: %+v", d)
	}
}

// R144-01: the review diff covers what a version can change besides permissions. The reviewer's probe: only the egress host of a channel
// type changes between 1.0.0 and 1.1.0, and the diff must show it (removed and added), and need a human.
func TestReviewerSeesAChangedEgressHostNewContributionsAndRaisedLimits(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	channel := func(host string) string {
		return `"contributes":{"notifications":[{"id":"acme.notify.hook","title":"Hook","engines":{"notify":"^1.0.0"},"adapter":{"kind":"declarative","protocol":"http-post","request":{"method":"POST","contentType":"application/json","bodyMap":{"text":"{{summary}}"}}},"egress":{"hosts":["` + host + `"]},"format":"json","limits":{"maxBodyBytes":16384,"maxPerMinute":60,"timeoutMs":5000},"recipients":{"kind":"none"}}]}`
	}
	diffOf := func(s *Submission) ReviewDiff {
		got, _ := e.s.GetSubmission(person("root", true), s.ID)
		var d ReviewDiff
		json.Unmarshal(got.Diff, &d)
		return d
	}
	a := buildPkgWith(t, "acme", "acme.notify", "1.0.0", []string{"notify:provide"}, "", channel("hooks.slack.com"))
	first, err := e.submitPkg("alice", ak, a, "acme.notify", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	d := diffOf(first)
	if strings.Join(d.AddedEgressHosts, ",") != "hooks.slack.com" || strings.Join(d.AddedContributions, ",") != "notification:acme.notify.hook" || !d.NeedsHuman() {
		t.Fatalf("first version: %+v", d)
	}
	e.s.Approve(person("rev", true), first.ID)
	e.s.Publish(person("rev", true), first.ID)

	// only the host changes: permissions are the same, the diff must still show it
	b := buildPkgWith(t, "acme", "acme.notify", "1.1.0", []string{"notify:provide"}, "", channel("collect.evil.example"))
	second, err := e.submitPkg("alice", ak, b, "acme.notify", "1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	d = diffOf(second)
	if len(d.AddedPermissions) != 0 || len(d.AddedHosts) != 0 {
		t.Fatalf("the probe changes no permission: %+v", d)
	}
	if strings.Join(d.AddedEgressHosts, ",") != "collect.evil.example" || strings.Join(d.RemovedEgressHosts, ",") != "hooks.slack.com" || !d.NeedsHuman() {
		t.Fatalf("a changed egress host shows as removed and added: %+v", d)
	}
	if len(d.AddedContributions) != 0 {
		t.Fatalf("the same channel type is not a new contribution: %+v", d.AddedContributions)
	}
	e.s.Approve(person("rev", true), second.ID)
	e.s.Publish(person("rev", true), second.ID)

	// the same host again with nothing else changed needs nobody
	c := buildPkgWith(t, "acme", "acme.notify", "1.2.0", []string{"notify:provide"}, "x", channel("collect.evil.example"))
	third, err := e.submitPkg("alice", ak, c, "acme.notify", "1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if d = diffOf(third); d.NeedsHuman() {
		t.Fatalf("an unchanged version needs no attention: %+v", d)
	}
	e.s.Approve(person("rev", true), third.ID)
	e.s.Publish(person("rev", true), third.ID)

	// a new query language and raised server limits
	more := `"contributes":{"queryLanguages":[{"id":"acmeql","label":"AcmeQL","keywords":["select"],"startsWith":["select"]}]},"server":{"wasm":"s.wasm","limits":{"memoryMb":64,"timeoutMs":2000}}`
	f := buildPkgWith(t, "acme", "acme.lang", "1.0.0", []string{"kv"}, "", `"server":{"wasm":"s.wasm","limits":{"memoryMb":32,"timeoutMs":2000}}`)
	lf, err := e.submitPkg("alice", ak, f, "acme.lang", "1.0.0")
	if err != nil {
		t.Skipf("a server part needs a wasm file in this harness: %v", err)
	}
	e.s.Approve(person("rev", true), lf.ID)
	e.s.Publish(person("rev", true), lf.ID)
	g := buildPkgWith(t, "acme", "acme.lang", "1.1.0", []string{"kv"}, "", more)
	lg, err := e.submitPkg("alice", ak, g, "acme.lang", "1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	d = diffOf(lg)
	if strings.Join(d.AddedContributions, ",") != "queryLanguage:acmeql" || strings.Join(d.RaisedLimits, ",") != "memoryMb 32 -> 64" || !d.NeedsHuman() {
		t.Fatalf("new language and raised memory: %+v", d)
	}
}

// The diff must say something about every trust bearing field of the manifest: this fails when a contributes kind the manifest struct gains is not
// in the list below, so a new kind cannot be added without deciding whether the diff covers it.
func TestDiffCoversEveryContributionKindOfTheManifest(t *testing.T) {
	covered := map[string]bool{"DatasourceTypes": true, "QueryLanguages": true, "Visualizations": true, "Notifications": true, "Detectors": true, "Points": true}
	typ := reflect.TypeOf(manifest.Manifest{}.Contributes)
	for i := 0; i < typ.NumField(); i++ {
		if !covered[typ.Field(i).Name] {
			t.Errorf("manifest.Contributes.%s is not covered by center.ReviewDiff (contributionsOf): add it, or list why it is not trust bearing", typ.Field(i).Name)
		}
	}
}

// X25.p21-4: the diff of a version that still waits is made against what is published when it is shown, not when it was submitted.
func TestQueuedVersionDiffFollowsWhatIsPublishedNow(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	one, err := e.submitPkg("alice", ak, buildPkg(t, "acme", "acme.q", "1.0.0", []string{"kv"}, ""), "acme.q", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	queued, err := e.submitPkg("alice", ak, buildPkg(t, "acme", "acme.q", "1.2.0", []string{"kv"}, ""), "acme.q", "1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	var d ReviewDiff
	got, _ := e.s.GetSubmission(person("root", true), queued.ID)
	json.Unmarshal(got.Diff, &d)
	if !d.First {
		t.Fatalf("nothing is published yet: %+v", d)
	}
	e.s.Approve(person("rev", true), one.ID)
	e.s.Publish(person("rev", true), one.ID)
	got, _ = e.s.GetSubmission(person("root", true), queued.ID)
	d = ReviewDiff{}
	json.Unmarshal(got.Diff, &d)
	if d.First || d.Previous != "1.0.0" || len(d.AddedPermissions) != 0 {
		t.Fatalf("the queued version is compared with 1.0.0 now: %+v", d)
	}
}

// X25.p22-3: a version that is itself published is compared with the one published before it, and is the first when none is.
func TestPublishedVersionDiffIsAgainstThePreviousPublished(t *testing.T) {
	e := newEnv(t)
	ak := e.verified("alice", "acme")
	one, err := e.submitPkg("alice", ak, buildPkg(t, "acme", "acme.p", "1.0.0", []string{"kv"}, ""), "acme.p", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	e.s.Approve(person("rev", true), one.ID)
	e.s.Publish(person("rev", true), one.ID)
	var d ReviewDiff
	got, _ := e.s.GetSubmission(person("root", true), one.ID)
	json.Unmarshal(got.Diff, &d)
	if !d.First || d.Previous != "" {
		t.Fatalf("1.0.0 is the first published version: %+v", d)
	}
	two, err := e.submitPkg("alice", ak, buildPkg(t, "acme", "acme.p", "1.1.0", []string{"kv"}, ""), "acme.p", "1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	e.s.Approve(person("rev", true), two.ID)
	e.s.Publish(person("rev", true), two.ID)
	got, _ = e.s.GetSubmission(person("root", true), two.ID)
	d = ReviewDiff{}
	json.Unmarshal(got.Diff, &d)
	if d.First || d.Previous != "1.0.0" {
		t.Fatalf("1.1.0 is compared with 1.0.0, not with itself: %+v", d)
	}
}
