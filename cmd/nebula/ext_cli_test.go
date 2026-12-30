package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/sign"
)

func codeOf(err error) int {
	if err == nil {
		return 0
	}
	c, _ := errExit(err)
	return c
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const goodManifest = `{"id":"acme.hello","name":"Hello","version":"1.2.3","engines":{"nebula":"^0.1.0","sdk":"^0.1.0"},"permissions":["kv"],"web":{"entry":"web/index.js","styles":["web/index.css"]}}`

func goodDir(t *testing.T) string {
	d := t.TempDir()
	write(t, d, "nebula.json", goodManifest)
	write(t, d, "web/index.js", "export default {}")
	write(t, d, "web/index.css", ".a{}")
	return d
}

// X5: validate. Every directory below is one case; the code is what a script would see, the want lists are parts of the plain messages.
func TestExtValidateTable(t *testing.T) {
	mk := func(edit func(d string)) string { d := goodDir(t); edit(d); return d }
	nebulaKey := func() string { sk, _, _ := sign.GenerateKey(); return sk.String() }()
	cases := []struct {
		name string
		dir  string
		code int
		want []string
	}{
		{"good", goodDir(t), 0, []string{"ok  acme.hello@1.2.3"}},
		{"no manifest", t.TempDir(), 1, []string{"nebula.json is missing"}},
		{"not json", mk(func(d string) { write(t, d, "nebula.json", "{") }), 1, []string{"not valid JSON"}},
		{"schema violation", mk(func(d string) { write(t, d, "nebula.json", `{"id":"acme.hello"}`) }), 1, []string{"manifest invalid"}},
		{"reserved id", mk(func(d string) {
			write(t, d, "nebula.json", strings.Replace(goodManifest, "acme.hello", "core.hello", 1))
		}), 1, []string{"core."}},
		{"permission that does not exist", mk(func(d string) {
			write(t, d, "nebula.json", strings.Replace(goodManifest, `"kv"`, `"kv","root:everything","datasource:*"`, 1))
		}), 1, []string{`permission "root:everything" does not exist`}},
		{"entry missing", mk(func(d string) { os.Remove(filepath.Join(d, "web/index.js")) }), 1, []string{"web.entry names \"web/index.js\", which does not exist"}},
		{"entry missing, source present", mk(func(d string) {
			os.Remove(filepath.Join(d, "web/index.js"))
			write(t, d, "web/src/index.ts", "export default {}")
		}), 1, []string{"run nebula ext build first"}},
		{"style missing", mk(func(d string) { os.Remove(filepath.Join(d, "web/index.css")) }), 1, []string{"web.styles names \"web/index.css\""}},
		{"entry escapes the directory", mk(func(d string) {
			write(t, d, "nebula.json", strings.Replace(goodManifest, "web/index.js", "../outside.js", 1))
		}), 1, []string{`web.entry "../outside.js" must not contain ..`}},
		{"entry is a link", mk(func(d string) {
			os.Remove(filepath.Join(d, "web/index.js"))
			_ = os.WriteFile(filepath.Join(d, "real.js"), []byte("x"), 0o644)
			_ = os.Symlink("../real.js", filepath.Join(d, "web/index.js"))
		}), 1, []string{"not a regular file"}},
		{"environment file", mk(func(d string) { write(t, d, ".env", "A=1") }), 1, []string{"\".env\" is an environment file"}},
		{"key file", mk(func(d string) { write(t, d, "keys/publisher.key", "x") }), 1, []string{"\"keys/publisher.key\" is a key file"}},
		{"private key block", mk(func(d string) { write(t, d, "web/note.txt", "-----BEGIN PRIVATE KEY-----\nabc") }), 1, []string{"\"web/note.txt\" contains a private key block"}},
		{"nebula secret key", mk(func(d string) { write(t, d, "web/note.txt", "key: "+nebulaKey) }), 1, []string{"contains a Nebula secret key"}},
		{"dev token", mk(func(d string) {
			write(t, d, "web/index.js", `fetch("/v1/x",{headers:{Authorization:"Bearer dev-admin"}})`)
		}), 1, []string{"development token"}},
		{"file type a server refuses", mk(func(d string) { write(t, d, "web/page.html", "<p>x") }), 1, []string{"cannot be packaged", ".html"}},
		{"two problems are both listed", mk(func(d string) { os.Remove(filepath.Join(d, "web/index.js")); write(t, d, ".env", "A=1") }), 1, []string{"web.entry names", "\".env\" is"}},
		{"directory missing", filepath.Join(t.TempDir(), "nope"), 2, []string{"no such file"}},
	}
	for _, c := range cases {
		var out bytes.Buffer
		err := extValidate([]string{c.dir}, &out)
		msg := out.String()
		if err != nil {
			_, m := errExit(err)
			msg += m
		}
		if codeOf(err) != c.code {
			t.Errorf("%s: exit %d, want %d: %s", c.name, codeOf(err), c.code, msg)
		}
		for _, w := range c.want {
			if !strings.Contains(msg, w) {
				t.Errorf("%s: output lacks %q: %s", c.name, w, msg)
			}
		}
		for _, secret := range []string{nebulaKey, "-----BEGIN PRIVATE KEY-----"} {
			if strings.Contains(msg, secret) {
				t.Errorf("%s: the output repeats a secret", c.name)
			}
		}
	}
	// usage errors are exit 2
	if codeOf(extValidate([]string{"a", "b"}, &bytes.Buffer{})) != 2 || codeOf(extValidate([]string{"--nope"}, &bytes.Buffer{})) != 2 {
		t.Error("misuse is exit 2")
	}
}

// Pack validates first: nothing is written from a directory with problems, and a key other users can read is refused before anything is written.
func TestExtPackValidatesFirstAndRefusesOpenKeys(t *testing.T) {
	work := t.TempDir()
	var out bytes.Buffer
	bad := goodDir(t)
	write(t, bad, ".env", "A=1")
	file := filepath.Join(work, "bad.nebulaext")
	if err := runExt([]string{"pack", bad, "--out", file}, &out); codeOf(err) != 1 {
		t.Fatalf("pack of a directory with a secret: %v", err)
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("an archive was written from a directory with problems")
	}
	prefix := filepath.Join(work, "k")
	if err := runExt([]string{"keygen", "--out", prefix}, &out); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(work, "good.nebulaext")
	for _, mode := range []os.FileMode{0o644, 0o640, 0o604} {
		_ = os.Chmod(prefix+".key", mode)
		out.Reset()
		err := runExt([]string{"pack", goodDir(t), "--out", good, "--key", prefix + ".key"}, &out)
		if codeOf(err) != 2 || !strings.Contains(err.Error(), "can be read by other users") {
			t.Errorf("mode %o: %v", mode, err)
		}
		if _, err := os.Stat(good); err == nil {
			t.Errorf("mode %o: a package was written before the key was checked", mode)
		}
	}
}

// sign: separate from pack; the key comes from a mode 600 file or the environment; it is never printed; a wrong key text says so without showing it.
func TestExtSign(t *testing.T) {
	work := t.TempDir()
	var out bytes.Buffer
	prefix := filepath.Join(work, "k")
	_ = runExt([]string{"keygen", "--out", prefix}, &out)
	keyText, _ := os.ReadFile(prefix + ".key")
	arch := filepath.Join(work, "h.nebulaext")
	if err := runExt([]string{"pack", goodDir(t), "--out", arch}, &out); err != nil {
		t.Fatal(err)
	}
	t.Setenv(signKeyEnv, "")
	if err := runExt([]string{"sign", arch}, &out); codeOf(err) != 2 || !strings.Contains(err.Error(), "no signing key") {
		t.Errorf("no key at all: %v", err)
	}
	out.Reset()
	if err := runExt([]string{"sign", arch, "--key", prefix + ".key"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), strings.TrimSpace(string(keyText))) {
		t.Error("sign printed the key")
	}
	if err := runExt([]string{"verify", arch, "--trust", prefix + ".pub"}, &out); err != nil {
		t.Errorf("the signature does not verify: %v", err)
	}
	// from the environment, to another file
	_ = os.Remove(arch + ".minisig")
	t.Setenv(signKeyEnv, strings.TrimSpace(string(keyText)))
	out.Reset()
	if err := runExt([]string{"sign", arch}, &out); err != nil || strings.Contains(out.String(), strings.TrimSpace(string(keyText))) {
		t.Errorf("env key: %v %q", err, out.String())
	}
	if _, err := os.Stat(arch + ".minisig"); err != nil {
		t.Error("no signature written")
	}
	// an open key file is refused
	_ = os.Chmod(prefix+".key", 0o644)
	if err := runExt([]string{"sign", arch, "--key", prefix + ".key"}, &out); codeOf(err) != 2 || !strings.Contains(err.Error(), "can be read by other users") {
		t.Errorf("open key file: %v", err)
	}
	// a directory or a link to somewhere else is not a key file
	kd := filepath.Join(work, "keydir")
	_ = os.Mkdir(kd, 0o700)
	if err := runExt([]string{"sign", arch, "--key", kd}, &out); codeOf(err) != 2 || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a directory as the key: %v", err)
	}
	// text that is not a key: refused, and the text is not in the message
	bogus := "not-a-key-but-secret-looking-text-0123456789"
	t.Setenv(signKeyEnv, bogus)
	err := runExt([]string{"sign", arch}, &out)
	if codeOf(err) != 2 || strings.Contains(err.Error(), bogus) {
		t.Errorf("bogus key: %v", err)
	}
	// only a package a server would accept is signed
	_ = os.WriteFile(filepath.Join(work, "junk.nebulaext"), []byte("junk"), 0o644)
	t.Setenv(signKeyEnv, strings.TrimSpace(string(keyText)))
	if err := runExt([]string{"sign", filepath.Join(work, "junk.nebulaext")}, &out); err == nil {
		t.Error("signed a file that is not a package")
	}
}

// new: the scaffold is valid, names are checked, and it is the guide's example (the files under web/src are compared with docs/examples/hello-extension).
func TestExtNewScaffold(t *testing.T) {
	files, err := scaffoldHello("acme", "hello-guide", "@nebula/testkit", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"web/src/index.ts", "web/src/style.css"} {
		want, err := os.ReadFile(filepath.Join("..", "..", "docs", "examples", "hello-extension", filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(files[rel], want) {
			t.Errorf("%s drifted from docs/examples/hello-extension: change the template in templates/ext-hello or the example", rel)
		}
	}
	for _, bad := range []struct{ pub, name string }{{"acme", "Hello"}, {"acme", "hello_world"}, {"acme", "1x"}, {"acme", "-x"}, {"acme", ""}, {"core", "x"}, {"Acme", "x"}, {"acme", strings.Repeat("a", 41)}, {"acme", "../x"}} {
		if _, err := scaffoldHello(bad.pub, bad.name, "t", ""); err == nil {
			t.Errorf("accepted publisher %q name %q", bad.pub, bad.name)
		}
	}
	// on disk: valid once built output exists, never overwrites
	d := filepath.Join(t.TempDir(), "my-ext")
	var out bytes.Buffer
	if err := runExt([]string{"new", "my-ext", "--out", d, "--publisher", "acme"}, &out); err != nil {
		t.Fatal(err)
	}
	if _, problems, _ := validateDir(d); len(problems) != 2 || !strings.Contains(problems[0], "run nebula ext build first") {
		t.Errorf("a fresh scaffold needs only its build: %v", problems)
	}
	write(t, d, "web/index.js", "export default {}")
	write(t, d, "web/index.css", ".a{}")
	if m, problems, _ := validateDir(d); len(problems) != 0 || m.ID != "acme.my-ext" {
		t.Errorf("scaffold after a build: %v %v", problems, m)
	}
	if err := runExt([]string{"new", "my-ext", "--out", d}, &out); codeOf(err) != 2 || !strings.Contains(err.Error(), "never overwrites") {
		t.Errorf("second new into the same directory: %v", err)
	}
	// the viz scaffold is still reachable
	if err := runExt([]string{"new", filepath.Join(t.TempDir(), "v"), "--kind", "viz", "--id", "acme.viz-x"}, &out); err != nil {
		t.Errorf("viz: %v", err)
	}
}

// build: the clear refusals that need no Node.js or checkout.
func TestExtBuildRefusals(t *testing.T) {
	d := goodDir(t)
	t.Setenv("NEBULA_REPO", t.TempDir())
	err := extBuild([]string{d}, &bytes.Buffer{})
	if codeOf(err) != 2 || !strings.Contains(err.Error(), "no web/src/index.ts") {
		t.Errorf("no sources: %v", err)
	}
	write(t, d, "web/src/index.ts", "export default {}")
	if err := extBuild([]string{d}, &bytes.Buffer{}); codeOf(err) != 2 || !strings.Contains(err.Error(), "needs a Nebula checkout") {
		t.Errorf("no checkout: %v", err)
	}
	if err := extBuild([]string{t.TempDir()}, &bytes.Buffer{}); codeOf(err) != 2 || !strings.Contains(err.Error(), "no nebula.json") {
		t.Errorf("no manifest: %v", err)
	}
}

// publish: a dry run by default (nothing leaves the machine), no token in any output, no unsigned package without saying so, no token over plain http to a remote host.
func TestExtPublish(t *testing.T) {
	var hits int
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"acme.hello","version":"1.2.3","digest":"abcdef0123456789abcdef","signed":true,"permissions":["kv"]}`))
	}))
	defer srv.Close()
	work := t.TempDir()
	var out bytes.Buffer
	prefix := filepath.Join(work, "k")
	_ = runExt([]string{"keygen", "--out", prefix}, &out)
	arch := filepath.Join(work, "h.nebulaext")
	if err := runExt([]string{"pack", goodDir(t), "--out", arch}, &out); err != nil {
		t.Fatal(err)
	}
	const token = "tok-super-secret-value-123"
	t.Setenv("NEBULA_TOKEN", token)
	t.Setenv("NEBULA_URL", "")
	// unsigned: refused until said
	if err := extPublish([]string{arch, "--to", srv.URL}, &out); codeOf(err) != 2 || !strings.Contains(err.Error(), "no signature") {
		t.Errorf("unsigned: %v", err)
	}
	if err := runExt([]string{"sign", arch, "--key", prefix + ".key"}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := extPublish([]string{arch, "--to", srv.URL}, &out); err != nil || hits != 0 || !strings.Contains(out.String(), "dry run: nothing was sent") {
		t.Fatalf("dry run: %v hits=%d %s", err, hits, out.String())
	}
	if strings.Contains(out.String(), token) {
		t.Error("the token is in the output")
	}
	out.Reset()
	if err := extPublish([]string{arch, "--to", srv.URL, "--yes"}, &out); err != nil || hits != 1 || gotAuth != "Bearer "+token {
		t.Fatalf("send: %v hits=%d auth ok=%v", err, hits, gotAuth == "Bearer "+token)
	}
	if strings.Contains(out.String(), token) {
		t.Error("the token is in the output after sending")
	}
	hits = 0
	for _, c := range []struct {
		name string
		args []string
		env  map[string]string
		want string
	}{
		{"no target", []string{arch, "--yes"}, nil, "say where to publish"},
		{"plain http to a remote host", []string{arch, "--to", "http://registry.example.com", "--yes"}, nil, "plain http"},
		{"credentials in the URL", []string{arch, "--to", "https://u:p@registry.example.com"}, nil, "without credentials"},
		{"not a url", []string{arch, "--to", "ftp://x"}, nil, "http(s) URL"},
		{"no token on --yes", []string{arch, "--to", srv.URL, "--yes"}, map[string]string{"NEBULA_TOKEN": ""}, "NEBULA_TOKEN"},
		{"no file", []string{"--to", srv.URL}, nil, "exactly one"},
	} {
		for k, v := range c.env {
			t.Setenv(k, v)
		}
		err := extPublish(c.args, &out)
		if codeOf(err) != 2 || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
		t.Setenv("NEBULA_TOKEN", token)
	}
	if hits != 0 {
		t.Errorf("a refused publish still sent (%d)", hits)
	}
}

// dev removes only a directory it made.
func TestRemoveOwnedTempGuard(t *testing.T) {
	victim := t.TempDir()
	for _, p := range []string{"", "/", victim, filepath.Join(victim, extDevTmpPrefix+"x"), filepath.Join(os.TempDir(), "other-prefix"), os.TempDir()} {
		if err := removeOwnedTemp(p); err == nil {
			t.Errorf("removed %q", p)
		}
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatal("the guard let a foreign directory go")
	}
	own, err := os.MkdirTemp("", extDevTmpPrefix)
	if err != nil {
		t.Fatal(err)
	}
	if err := removeOwnedTemp(own); err != nil {
		t.Errorf("own directory: %v", err)
	}
	if _, err := os.Stat(own); err == nil {
		t.Error("own directory still there")
	}
}

// The usage text, the dispatch and the guide agree: every `case` of runExt is named in the usage, and the author commands are in docs/EXTENSION-GUIDE.md (X5).
func TestExtUsageAndGuideNameEverySubcommand(t *testing.T) {
	src, err := os.ReadFile("ext.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src[strings.Index(string(src), "func runExt"):])
	body = body[:strings.Index(body, "\n}\n")]
	guide, _ := os.ReadFile(filepath.Join("..", "..", "docs", "EXTENSION-GUIDE.md"))
	n := 0
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "case \"") {
			continue
		}
		sub := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(line, `case "`), ":"), `"`)
		n++
		if !strings.Contains(extUsage, "nebula ext "+sub) {
			t.Errorf("the usage text does not name `nebula ext %s`", sub)
		}
		switch sub {
		case "new", "validate", "build", "dev", "pack", "sign", "publish":
			if !strings.Contains(string(guide), "nebula ext "+sub) {
				t.Errorf("docs/EXTENSION-GUIDE.md does not show `nebula ext %s`", sub)
			}
		}
	}
	if n < 12 {
		t.Errorf("the parser found %d subcommands", n)
	}
	// main's one line usage names the author commands too
	m, _ := os.ReadFile("main.go")
	for _, sub := range []string{"new", "validate", "build", "dev", "pack", "sign", "publish"} {
		if !strings.Contains(string(m), sub) {
			t.Errorf("main.go usage lacks %s", sub)
		}
	}
}
