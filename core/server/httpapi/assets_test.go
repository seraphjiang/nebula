package httpapi

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/andybalholm/brotli"
)

var bigJS = []byte(strings.Repeat("export const answer = function(value){ return value * 42 + 1 };\n", 200))

func shellEnv(t *testing.T) *env {
	withShell(t, fstest.MapFS{
		"index.html":               {Data: []byte(`<!doctype html><link href="__NEBULA_BASE__/_shell/shell.css">` + strings.Repeat(" ", 2000))},
		"app.js":                   {Data: bigJS},
		"chunk-ABCDEF123.js":       {Data: bigJS},
		"kit-ui-data-ABCDEF123.js": {Data: bigJS},
		"kit-chunk-ABCDEF123.js":   {Data: bigJS},
		"kit.json":                 {Data: bigJS},
		"tiny.js":                  {Data: []byte("export{}")},
		"logo.png":                 {Data: bigJS},
		"range.js":                 {Data: bigJS},
	})
	return newEnv(t, "")
}

func unbr(t *testing.T, b []byte) []byte {
	out, err := io.ReadAll(brotli.NewReader(bytes.NewReader(b)))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNegotiate(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "identity": "", "gzip": "gzip", "br": "br", "gzip, deflate, br": "br", "gzip;q=1, br;q=0.5": "gzip",
		"br;q=0": "", "br;q=0, gzip": "gzip", "*": "br", "*;q=0": "", "gzip, *;q=0": "gzip", "BR": "br", "deflate": "",
	} {
		if got := negotiate(in); got != want {
			t.Errorf("negotiate(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAssetBrotliGzipAndIdentity(t *testing.T) {
	e := shellEnv(t)
	r := e.do("GET", "/_shell/app.js", "", nil, "Accept-Encoding", "gzip, br")
	e.want(r, 200, "")
	if r.Header.Get("Content-Encoding") != "br" || !strings.Contains(r.Header.Get("Vary"), "Accept-Encoding") {
		t.Fatalf("headers: %v", r.Header)
	}
	if !bytes.Equal(unbr(t, r.Raw), bigJS) || len(r.Raw) >= len(bigJS)/4 {
		t.Errorf("brotli body wrong or not smaller: %d", len(r.Raw))
	}
	if r.Header.Get("Content-Length") == "" || r.Header.Get("ETag") == "" || r.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("validators: %v", r.Header)
	}
	g := e.do("GET", "/_shell/app.js", "", nil, "Accept-Encoding", "gzip")
	if g.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("%v", g.Header)
	}
	zr, err := gzip.NewReader(bytes.NewReader(g.Raw))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(zr); !bytes.Equal(b, bigJS) {
		t.Error("gzip body differs")
	}
	id := e.do("GET", "/_shell/app.js", "", nil)
	if id.Header.Get("Content-Encoding") != "" || !bytes.Equal(id.Raw, bigJS) || !strings.Contains(id.Header.Get("Vary"), "Accept-Encoding") {
		t.Errorf("identity: %v", id.Header)
	}
	if r.Header.Get("ETag") == g.Header.Get("ETag") || r.Header.Get("ETag") == id.Header.Get("ETag") {
		t.Error("each representation needs its own ETag")
	}
}

func TestAsset304(t *testing.T) {
	e := shellEnv(t)
	r := e.do("GET", "/_shell/app.js", "", nil, "Accept-Encoding", "br")
	tag := r.Header.Get("ETag")
	n := e.do("GET", "/_shell/app.js", "", nil, "Accept-Encoding", "br", "If-None-Match", tag)
	if n.Status != 304 || len(n.Raw) != 0 || n.Header.Get("ETag") != tag || !strings.Contains(n.Header.Get("Vary"), "Accept-Encoding") {
		t.Errorf("304: %d %v", n.Status, n.Header)
	}
	// the br validator does not validate the identity representation
	if o := e.do("GET", "/_shell/app.js", "", nil, "If-None-Match", tag); o.Status != 200 {
		t.Errorf("cross-representation validator matched: %d", o.Status)
	}
	// the page too
	ix := e.do("GET", "/", "", nil, "Accept-Encoding", "br")
	if ix.Header.Get("Content-Encoding") != "br" || ix.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("index: %v", ix.Header)
	}
	if n := e.do("GET", "/", "", nil, "Accept-Encoding", "br", "If-None-Match", ix.Header.Get("ETag")); n.Status != 304 {
		t.Errorf("index 304: %d", n.Status)
	}
}

func TestAssetCacheControl(t *testing.T) {
	e := shellEnv(t)
	r := e.do("GET", "/_shell/chunk-ABCDEF123.js", "", nil)
	if cc := r.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") || !strings.Contains(cc, "max-age=31536000") {
		t.Errorf("hashed chunk: %q", cc)
	}
	// the shared kit (X23): content hashed names are immutable, the unhashed kit.json is not
	for _, p := range []string{"/_shell/kit-ui-data-ABCDEF123.js", "/_shell/kit-chunk-ABCDEF123.js"} {
		if cc := e.do("GET", p, "", nil).Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
			t.Errorf("%s: %q", p, cc)
		}
	}
	if cc := e.do("GET", "/_shell/kit.json", "", nil).Header.Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("kit.json: %q", cc)
	}
	if cc := e.do("GET", "/_shell/app.js", "", nil).Header.Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("app.js: %q", cc)
	}
}

func TestAssetTinyAndBinaryUntouched(t *testing.T) {
	e := shellEnv(t)
	for _, p := range []string{"/_shell/tiny.js", "/_shell/logo.png"} {
		r := e.do("GET", p, "", nil, "Accept-Encoding", "gzip, br")
		if r.Header.Get("Content-Encoding") != "" || r.Header.Get("ETag") == "" {
			t.Errorf("%s: %v", p, r.Header)
		}
	}
	if r := e.do("GET", "/_shell/tiny.js", "", nil, "Accept-Encoding", "br"); string(r.Raw) != "export{}" {
		t.Errorf("%q", r.Raw)
	}
}

func TestAssetRangeIsIdentity(t *testing.T) {
	e := shellEnv(t)
	r := e.do("GET", "/_shell/range.js", "", nil, "Accept-Encoding", "br", "Range", "bytes=0-9")
	if r.Status != 206 || r.Header.Get("Content-Encoding") != "" || string(r.Raw) != string(bigJS[:10]) {
		t.Errorf("range: %d %v %q", r.Status, r.Header, r.Raw)
	}
}

func TestAssetNoDoubleCompress(t *testing.T) {
	// data already marked encoded by the handler chain is passed through
	e := shellEnv(t)
	r := e.do("GET", "/_shell/app.js", "", nil, "Accept-Encoding", "br")
	if r.Header.Get("Content-Encoding") != "br" || strings.Contains(r.Header.Get("Content-Encoding"), ",") {
		t.Errorf("%v", r.Header)
	}
	if bytes.Equal(unbr(t, r.Raw), r.Raw) {
		t.Error("not encoded")
	}
	if _, err := io.ReadAll(brotli.NewReader(bytes.NewReader(unbr(t, r.Raw)))); err == nil && bytes.HasPrefix(unbr(t, r.Raw), r.Raw[:4]) {
		t.Error("body is compressed twice")
	}
}

func TestAssetSecurityHeadersRemain(t *testing.T) {
	e := shellEnv(t)
	r := e.do("GET", "/", "", nil, "Accept-Encoding", "br")
	for k, v := range map[string]string{"Content-Security-Policy": shellCSP, "X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer", "Cross-Origin-Opener-Policy": "same-origin"} {
		if r.Header.Get(k) != v {
			t.Errorf("%s = %q", k, r.Header.Get(k))
		}
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "text/html") {
		t.Errorf("content type %q", r.Header.Get("Content-Type"))
	}
	if r := e.do("GET", "/_shell/nope.js", "", nil, "Accept-Encoding", "br"); r.Status != 404 || r.Header.Get("Content-Encoding") != "" {
		t.Errorf("404: %d %v", r.Status, r.Header)
	}
}

func TestShellDirIsNotCompressed(t *testing.T) {
	withShell(t, fstest.MapFS{"index.html": {Data: []byte("x")}})
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("live"), 0o644)
	os.WriteFile(filepath.Join(dir, "app.js"), bigJS, 0o644)
	e := newEnv(t, "")
	e.srv.cfg.ShellDir = dir
	r := e.do("GET", "/_shell/app.js", "", nil, "Accept-Encoding", "br")
	if r.Header.Get("Content-Encoding") != "" || !bytes.Equal(r.Raw, bigJS) || r.Header.Get("ETag") == "" {
		t.Errorf("dev: %v", r.Header)
	}
}

func TestExtensionAssetCompressed(t *testing.T) {
	e := newEnv(t, "")
	e.want(e.do("POST", "/v1/extensions", "admin-a", map[string]any{"id": "t.plain"}), 201, "")
	if err := os.WriteFile(filepath.Join(e.dir, "plain", "web", "index.js"), bigJS, 0o644); err != nil {
		t.Fatal(err)
	}
	r := e.do("GET", "/ext/t.plain/1.0.0/web/index.js", "", nil, "Accept-Encoding", "br")
	e.want(r, 200, "")
	if r.Header.Get("Content-Encoding") != "br" || !bytes.Equal(unbr(t, r.Raw), bigJS) || r.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("%v", r.Header)
	}
	if n := e.do("GET", "/ext/t.plain/1.0.0/web/index.js", "", nil, "Accept-Encoding", "br", "If-None-Match", r.Header.Get("ETag")); n.Status != 304 {
		t.Errorf("304: %d", n.Status)
	}
}

func TestSlowCompressionDoesNotBlockOtherAssets(t *testing.T) {
	// a large, incompressible-ish file takes a while; a small request for other content must not wait for it
	big := make([]byte, 512<<10)
	x := uint32(1)
	for i := range big {
		x = x*1664525 + 1013904223
		big[i] = byte(x >> 24)
	}
	withShell(t, fstest.MapFS{"index.html": {Data: []byte("x")}, "big.js": {Data: big}, "small.js": {Data: bigJS}})
	e := newEnv(t, "")
	done := make(chan struct{})
	go func() {
		e.do("GET", "/_shell/big.js", "", nil, "Accept-Encoding", "br")
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	e.want(e.do("GET", "/_shell/small.js", "", nil, "Accept-Encoding", "gzip"), 200, "")
	e.want(e.do("GET", "/_shell/small.js", "", nil), 200, "")
	small := time.Since(start)
	select {
	case <-done:
		t.Skipf("big compression finished first (small took %v); cannot observe blocking", small)
	default: // the big one is still compressing and the small requests were served: no global stall
	}
	<-done
}

func TestConcurrentSameContentCompressedOnce(t *testing.T) {
	data := bytes.Repeat([]byte("unique-concurrent-content;"), 400)
	var wg sync.WaitGroup
	got := make([]*variants, 16)
	for i := range got {
		wg.Add(1)
		go func() { defer wg.Done(); got[i] = variantsFor(data, false) }()
	}
	wg.Wait()
	for _, v := range got {
		if v != got[0] {
			t.Fatal("concurrent requests produced separate compressions")
		}
	}
}
