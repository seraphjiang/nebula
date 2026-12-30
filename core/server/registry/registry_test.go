package registry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/sign"
)

func lo() *http.Client { return netguard.NewClient(netguard.Options{AllowLoopback: true}) }

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

type fixture struct {
	dir string
	pkg []byte
}

// publish writes a registry directory with one extension and returns the index bytes.
func publish(t *testing.T, dir string, serial int64, mutate func(*Index)) (idx []byte, archive []byte) {
	t.Helper()
	archive = []byte("not a real archive but hashed like one")
	vdir := filepath.Join(dir, "acme.hello", "1.0.0")
	os.MkdirAll(vdir, 0o755)
	os.WriteFile(filepath.Join(vdir, "acme.hello-1.0.0.nebulaext"), archive, 0o644)
	os.WriteFile(filepath.Join(vdir, "acme.hello-1.0.0.nebulaext.minisig"), []byte("sig text"), 0o644)
	ix := Index{Schema: 1, Serial: serial, Extensions: []Extension{{
		ID: "acme.hello", Name: "Hello World", Description: "greets", Publisher: "acme", Categories: []string{"demo"}, Keywords: []string{"greeting"},
		Versions: []Version{
			{Version: "1.0.0", SHA256: sha(archive), Size: int64(len(archive)), Permissions: []string{"kv"}},
			{Version: "2.0.0-beta.1", SHA256: sha(archive), Size: int64(len(archive))},
		}}}}
	if mutate != nil {
		mutate(&ix)
	}
	b, _ := json.Marshal(ix)
	os.WriteFile(filepath.Join(dir, "index.json"), b, 0o644)
	return b, archive
}

func TestFileRegistrySearchAndFetch(t *testing.T) {
	dir := t.TempDir()
	_, archive := publish(t, dir, 1, nil)
	c, err := New("main", dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	hits, err := c.Search(ctx, "GREET", "")
	if err != nil || len(hits) != 1 || hits[0].Latest.Version != "1.0.0" {
		t.Fatalf("search: %v %+v", err, hits) // beta must not win over stable
	}
	if h, _ := c.Search(ctx, "nothing-like-this", ""); len(h) != 0 {
		t.Fatal("non matching query returned hits")
	}
	if h, _ := c.Search(ctx, "", "other"); len(h) != 0 {
		t.Fatal("category filter ignored")
	}
	d, err := c.Fetch(ctx, "acme.hello", "")
	if err != nil || string(d.Archive) != string(archive) || d.Signature != "sig text" || d.Version.Version != "1.0.0" {
		t.Fatalf("fetch: %v %+v", err, d)
	}
	if _, err := c.Fetch(ctx, "acme.hello", "9.9.9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing version: %v", err)
	}
	if _, err := c.Fetch(ctx, "nope", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing ext: %v", err)
	}
	// file:// URL form works too
	if _, err := New("u", "file://"+dir, Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := New("bad", "ftp://x/y", Options{}); err == nil {
		t.Fatal("ftp accepted")
	}
}

func TestFetchRejectsTamperedDownload(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, 1, nil)
	os.WriteFile(filepath.Join(dir, "acme.hello", "1.0.0", "acme.hello-1.0.0.nebulaext"), []byte("not a real archive but hashed like EVIL")[:38], 0o644)
	c, _ := New("main", dir, Options{})
	if _, err := c.Fetch(context.Background(), "acme.hello", "1.0.0"); err == nil || !strings.Contains(err.Error(), "does not match the index") {
		t.Fatalf("tamper: %v", err)
	}
}

func TestIndexURLsCannotEscapeRegistry(t *testing.T) {
	for _, bad := range []string{"../../etc/passwd", "/etc/passwd", "http://evil.example/x", "a/../../b", "a\\b", "//evil/x"} {
		dir := t.TempDir()
		publish(t, dir, 1, func(ix *Index) { ix.Extensions[0].Versions[0].URL = bad })
		c, _ := New("main", dir, Options{})
		if _, err := c.Fetch(context.Background(), "acme.hello", "1.0.0"); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestReplayedOlderIndexIsRejected(t *testing.T) {
	dir := t.TempDir()
	old, _ := publish(t, dir, 5, nil)
	st := NewMemState()
	ctx := context.Background()
	c, _ := New("main", dir, Options{State: st})
	if _, err := c.Index(ctx); err != nil {
		t.Fatal(err)
	}
	publish(t, dir, 6, func(ix *Index) { ix.Revoked = []Revocation{{ID: "acme.hello", Version: "1.0.0", Reason: "cve"}} })
	if _, err := c.Index(ctx); err != nil {
		t.Fatal(err)
	}
	// attacker restores the old index (which has no revocation); a fresh client with the persisted state refuses it
	os.WriteFile(filepath.Join(dir, "index.json"), old, 0o644)
	c2, _ := New("main", dir, Options{State: st})
	if _, err := c2.Index(ctx); !errors.Is(err, ErrReplay) {
		t.Fatalf("replay not detected: %v", err)
	}
	// same serial, different content
	publish(t, dir, 6, func(ix *Index) { ix.Extensions[0].Description = "changed" })
	c3, _ := New("main", dir, Options{State: st})
	if _, err := c3.Index(ctx); !errors.Is(err, ErrTampered) {
		t.Fatalf("same-serial tamper not detected: %v", err)
	}
	// state is per registry name
	c4, _ := New("other", dir, Options{State: st})
	if _, err := c4.Index(ctx); err != nil {
		t.Fatalf("independent registry: %v", err)
	}
}

func TestRevokedVersionIsHiddenAndNotFetchable(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, 2, func(ix *Index) { ix.Revoked = []Revocation{{ID: "acme.hello", Version: "1.0.0", Reason: "bad"}} })
	c, _ := New("main", dir, Options{})
	ctx := context.Background()
	if _, err := c.Fetch(ctx, "acme.hello", "1.0.0"); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("fetch revoked: %v", err)
	}
	h, _ := c.Search(ctx, "", "")
	if len(h) != 1 || h[0].Latest.Version != "2.0.0-beta.1" {
		t.Fatalf("revoked version leaked into search: %+v", h)
	}
}

func TestSignedIndexRequired(t *testing.T) {
	dir := t.TempDir()
	body, _ := publish(t, dir, 1, nil)
	sk, pk, _ := sign.GenerateKey()
	rogue, _, _ := sign.GenerateKey()
	ring := sign.NewKeyring(pk)
	ctx := context.Background()
	c, _ := New("main", dir, Options{IndexKeys: ring})
	if _, err := c.Index(ctx); err == nil {
		t.Fatal("unsigned index accepted when keys configured")
	}
	os.WriteFile(filepath.Join(dir, "index.json.minisig"), []byte(rogue.Sign(body, "x").String()), 0o644)
	if _, err := c.Index(ctx); err == nil {
		t.Fatal("index signed by unknown key accepted")
	}
	os.WriteFile(filepath.Join(dir, "index.json.minisig"), []byte(sk.Sign(body, "x").String()), 0o644)
	if _, err := c.Index(ctx); err != nil {
		t.Fatalf("good signature: %v", err)
	}
	// modify the index but keep the old signature
	publish(t, dir, 2, nil)
	c2, _ := New("main", dir, Options{IndexKeys: ring})
	if _, err := c2.Index(ctx); err == nil {
		t.Fatal("index with stale signature accepted")
	}
}

func TestHTTPRegistryETagAndOutageFallback(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, 1, nil)
	var full, notMod atomic.Int32
	down := atomic.Bool{}
	fs := http.FileServer(http.Dir(dir))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "boom", 500)
			return
		}
		if r.URL.Path == "/reg/index.json" {
			if r.Header.Get("If-None-Match") == `"v1"` {
				notMod.Add(1)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			full.Add(1)
			w.Header().Set("ETag", `"v1"`)
		}
		http.StripPrefix("/reg", fs).ServeHTTP(w, r)
	}))
	defer srv.Close()
	c, err := New("main", srv.URL+"/reg", Options{HTTP: lo(), AllowUnsignedIndex: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := c.Index(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if full.Load() != 1 || notMod.Load() != 2 {
		t.Fatalf("etag: full=%d notModified=%d", full.Load(), notMod.Load())
	}
	if d, err := c.Fetch(ctx, "acme.hello", "1.0.0"); err != nil || d.Signature != "sig text" {
		t.Fatalf("http fetch: %v", err)
	}
	down.Store(true)
	if _, err := c.Index(ctx); err != nil {
		t.Fatalf("should serve last good index during an outage: %v", err)
	}
	c2, _ := New("main", srv.URL+"/reg", Options{HTTP: lo()})
	if _, err := c2.Index(ctx); err == nil {
		t.Fatal("cold client with registry down should fail")
	}
}

func TestOversizeIndexAndBadIndexRejected(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.json"), []byte(strings.Repeat(" ", MaxIndexSize+10)), 0o644)
	c, _ := New("m", dir, Options{})
	if _, err := c.Index(context.Background()); err == nil {
		t.Fatal("oversize index accepted")
	}
	for name, body := range map[string]string{
		"not json":      "{",
		"wrong schema":  `{"schema":2,"serial":1,"extensions":[]}`,
		"no serial":     `{"schema":1,"extensions":[]}`,
		"dup ids":       `{"schema":1,"serial":1,"extensions":[{"id":"a","versions":[]},{"id":"a","versions":[]}]}`,
		"slash in id":   `{"schema":1,"serial":1,"extensions":[{"id":"a/b","versions":[]}]}`,
		"no hash":       `{"schema":1,"serial":1,"extensions":[{"id":"a","versions":[{"version":"1.0.0"}]}]}`,
		"huge size":     `{"schema":1,"serial":1,"extensions":[{"id":"a","versions":[{"version":"1.0.0","size":99999999999,"sha256":"` + strings.Repeat("a", 64) + `"}]}]}`,
		"traversal ver": `{"schema":1,"serial":1,"extensions":[{"id":"a","versions":[{"version":"..","size":5,"sha256":"` + strings.Repeat("a", 64) + `"}]}]}`,
	} {
		d := t.TempDir()
		os.WriteFile(filepath.Join(d, "index.json"), []byte(body), 0o644)
		c, _ := New("m", d, Options{})
		if _, err := c.Index(context.Background()); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	order := []string{"0.9.0", "1.0.0-alpha", "1.0.0-alpha.2", "1.0.0-beta", "1.0.0", "1.0.1", "1.10.0", "2.0.0"}
	for i := range order {
		for j := range order {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := CompareVersions(order[i], order[j]); got != want {
				t.Errorf("%s vs %s = %d want %d", order[i], order[j], got, want)
			}
		}
	}
	if CompareVersions("1.0.0+a", "1.0.0+b") != 0 {
		t.Error("build metadata should be ignored")
	}
}

// S-005 gap 3: a registry reached over the network without operator index keys is refused, not trusted.
func TestNetworkRegistryWithoutIndexKeysIsRefused(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, 1, nil)
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	c, err := New("main", srv.URL, Options{HTTP: lo()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Index(context.Background()); !errors.Is(err, ErrUnsignedIndex) {
		t.Fatalf("unsigned network index accepted: %v", err)
	}
	// a local directory registry (development) and an explicit opt-in still work
	if f, _ := New("local", dir, Options{}); f != nil {
		if _, err := f.Index(context.Background()); err != nil {
			t.Fatalf("file registry: %v", err)
		}
	}
	if o, _ := New("opt", srv.URL, Options{HTTP: lo(), AllowUnsignedIndex: true}); o != nil {
		if _, err := o.Index(context.Background()); err != nil {
			t.Fatalf("explicit opt-in: %v", err)
		}
	}
}

// A validly signed but older index (a replay of a captured, genuine file) is refused once a newer one was seen.
func TestSignedOldIndexReplayAndDowngradeAreRefused(t *testing.T) {
	dir := t.TempDir()
	sk, pk, _ := sign.GenerateKey()
	st := NewMemState()
	ctx := context.Background()
	put := func(serial int64, mut func(*Index)) []byte {
		b, _ := publish(t, dir, serial, mut)
		os.WriteFile(filepath.Join(dir, "index.json.minisig"), []byte(sk.Sign(b, "x").String()), 0o644)
		return b
	}
	old := put(5, nil)
	oldSig, _ := os.ReadFile(filepath.Join(dir, "index.json.minisig"))
	put(6, func(ix *Index) { ix.Revoked = []Revocation{{ID: "acme.hello", Version: "1.0.0", Reason: "cve"}} })
	c, _ := New("main", dir, Options{IndexKeys: sign.NewKeyring(pk), State: st})
	if _, err := c.Index(ctx); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "index.json"), old, 0o644)
	os.WriteFile(filepath.Join(dir, "index.json.minisig"), oldSig, 0o644)
	c2, _ := New("main", dir, Options{IndexKeys: sign.NewKeyring(pk), State: st})
	if _, err := c2.Index(ctx); !errors.Is(err, ErrReplay) {
		t.Fatalf("signed replay accepted: %v", err)
	}
}

func TestIndexKeyRotationStatementsAreValidated(t *testing.T) {
	a, _, _ := sign.GenerateKey()
	b, _, _ := sign.GenerateKey()
	ok := KeyRotation{From: a.Public().ID.String(), To: b.Public().ID.String(), Expires: "2027-01-01T00:00:00Z", Signature: "sig"}
	cases := map[string]func(*KeyRotation){
		"bad from":       func(r *KeyRotation) { r.From = "xyz" },
		"bad to":         func(r *KeyRotation) { r.To = "" },
		"same keys":      func(r *KeyRotation) { r.To = r.From },
		"bad expiry":     func(r *KeyRotation) { r.Expires = "tomorrow" },
		"no signature":   func(r *KeyRotation) { r.Signature = "" },
		"huge signature": func(r *KeyRotation) { r.Signature = strings.Repeat("a", 3000) },
	}
	for name, mut := range cases {
		dir := t.TempDir()
		r := ok
		mut(&r)
		publish(t, dir, 1, func(ix *Index) { ix.Extensions[0].Rotations = []KeyRotation{r} })
		c, _ := New("main", dir, Options{})
		if _, err := c.Index(context.Background()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	dir := t.TempDir()
	publish(t, dir, 1, func(ix *Index) { ix.Extensions[0].Rotations = []KeyRotation{ok} })
	c, _ := New("main", dir, Options{})
	if _, err := c.Index(context.Background()); err != nil {
		t.Fatalf("valid statement refused: %v", err)
	}
	dir = t.TempDir()
	publish(t, dir, 1, func(ix *Index) {
		for i := 0; i <= MaxRotationsPerExtension; i++ {
			ix.Extensions[0].Rotations = append(ix.Extensions[0].Rotations, ok)
		}
	})
	c, _ = New("main", dir, Options{})
	if _, err := c.Index(context.Background()); err == nil {
		t.Error("too many statements accepted")
	}
}

// X45.2d: yanked versions leave latest and search but stay downloadable by exact version; a revoked latest never wins.
func TestYankedVersionsLeaveLatestOnly(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, 1, func(ix *Index) {
		ix.Extensions[0].Versions = []Version{
			{Version: "1.0.0", SHA256: ix.Extensions[0].Versions[0].SHA256, Size: ix.Extensions[0].Versions[0].Size},
			{Version: "1.1.0", SHA256: ix.Extensions[0].Versions[0].SHA256, Size: ix.Extensions[0].Versions[0].Size, Yanked: &Yank{At: "2026-01-01T00:00:00Z", Reason: "bug"}},
			{Version: "1.2.0", SHA256: ix.Extensions[0].Versions[0].SHA256, Size: ix.Extensions[0].Versions[0].Size},
		}
		ix.Revoked = []Revocation{{ID: "acme.hello", Version: "1.2.0", Reason: "cve"}}
	})
	for _, v := range []string{"1.0.0", "1.1.0", "1.2.0"} {
		os.MkdirAll(filepath.Join(dir, "acme.hello", v), 0o755)
		os.WriteFile(filepath.Join(dir, "acme.hello", v, "acme.hello-"+v+".nebulaext"), []byte("not a real archive but hashed like one"), 0o644)
	}
	c, _ := New("main", dir, Options{})
	ctx := context.Background()
	d, err := c.Fetch(ctx, "acme.hello", "")
	if err != nil || d.Version.Version != "1.0.0" {
		t.Fatalf("latest: %v %+v", err, d)
	}
	if _, err := c.Fetch(ctx, "acme.hello", "1.1.0"); err != nil {
		t.Fatalf("a pinned install of a yanked version: %v", err)
	}
	if _, err := c.Fetch(ctx, "acme.hello", "1.2.0"); err == nil {
		t.Fatal("a revoked version downloads")
	}
	if h, _ := c.Search(ctx, "", ""); len(h) != 1 || h[0].Latest.Version != "1.0.0" {
		t.Fatalf("search: %+v", h)
	}
}

func TestNetworkRegistryWithoutAClientIsRefused(t *testing.T) {
	for _, u := range []string{"https://reg.example/x", "http://reg.example/x"} {
		if _, err := New("n", u, Options{}); err == nil {
			t.Fatalf("%s accepted without a guarded client", u)
		}
	}
	if _, err := New("f", t.TempDir(), Options{}); err != nil {
		t.Fatal(err)
	}
}

func TestRegistryRedirectToAPrivateAddressIsRefused(t *testing.T) {
	inner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) }))
	defer inner.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, inner.URL+r.URL.Path, http.StatusFound)
	}))
	defer srv.Close()
	// production client: loopback is blocked at dial, so the registry host itself is refused
	c, err := New("r", srv.URL, Options{HTTP: netguard.NewClient(netguard.Options{}), AllowUnsignedIndex: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Index(context.Background()); err == nil {
		t.Fatal("a registry on a loopback address was read")
	}
	// even where loopback is allowed, redirects are never followed
	c, _ = New("r", srv.URL, Options{HTTP: lo(), AllowUnsignedIndex: true})
	if _, err := c.Index(context.Background()); err == nil {
		t.Fatal("a redirecting registry was followed")
	}
}
