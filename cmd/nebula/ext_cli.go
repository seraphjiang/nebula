package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/sign"
	"nebula.dev/nebula/schema"
	exthello "nebula.dev/nebula/templates/ext-hello"
)

// X5: the author side of `nebula ext`: new, validate, build, dev, pack, sign, publish. The package, signature and scan commands are in ext.go and
// ext_remote.go; this file holds the rest and the checks they share. Exit codes: 0 done, 1 the thing checked is wrong, 2 the command was used wrongly or
// something it needs is missing.

// exitError makes the process exit with a code other than the default 1. An empty message means the command already said what is wrong.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

func usageErr(format string, a ...any) error {
	return &exitError{code: 2, msg: fmt.Sprintf(format, a...)}
}

// ---- secret keys ----

// loadSecretKey reads the signing key from a file or from an environment variable and never repeats it. A key file readable by other users is refused:
// anyone who can read it can sign as the publisher.
func loadSecretKey(file, envName string) (sign.SecretKey, error) {
	var raw string
	switch {
	case file != "":
		st, err := os.Stat(file)
		if err != nil {
			return sign.SecretKey{}, fmt.Errorf("key file: %v", err)
		}
		if !st.Mode().IsRegular() {
			return sign.SecretKey{}, fmt.Errorf("key file %s is not a regular file", file)
		}
		if st.Mode().Perm()&0o077 != 0 {
			return sign.SecretKey{}, fmt.Errorf("key file %s can be read by other users (mode %04o); run: chmod 600 %s", file, st.Mode().Perm(), file)
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return sign.SecretKey{}, fmt.Errorf("key file: %v", err)
		}
		raw = string(b)
	case envName != "" && os.Getenv(envName) != "":
		raw = os.Getenv(envName)
	default:
		return sign.SecretKey{}, fmt.Errorf("no signing key: give --key <file> (made by `nebula ext keygen`) or set %s", envName)
	}
	sk, err := sign.ParseSecretKey(raw)
	if err != nil {
		return sign.SecretKey{}, fmt.Errorf("the signing key is not a Nebula secret key (the text is not shown)")
	}
	return sk, nil
}

const signKeyEnv = "NEBULA_SIGN_KEY"

// extSign is `nebula ext sign <file.nebulaext> [--key file] [--out file]`: sign an existing package, separately from packing it, so the key can live on
// another machine than the build.
func extSign(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext sign", flag.ContinueOnError)
	keyFile := fs.String("key", "", "secret key file (mode 600) from `nebula ext keygen`; without it the key is read from $"+signKeyEnv)
	outFile := fs.String("out", "", "signature file to write (default <file>.minisig)")
	pos, err := parseMixed(fs, args)
	if err != nil {
		return usageErr("%v", err)
	}
	if len(pos) != 1 {
		return usageErr("sign needs exactly one .nebulaext file\n%s", extUsage)
	}
	archive, err := os.ReadFile(pos[0])
	if err != nil {
		return usageErr("%v", err)
	}
	p, err := pkg.Read(archive, pkg.Limits{}) // sign only what a server would accept
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(pos[0]), err)
	}
	sk, err := loadSecretKey(*keyFile, signKeyEnv)
	if err != nil {
		return usageErr("%v", err)
	}
	name := *outFile
	if name == "" {
		name = pos[0] + ".minisig"
	}
	sig := sk.Sign(archive, pkg.SignedComment(p.Manifest.ID, p.Manifest.Version))
	if err := os.WriteFile(name, []byte(sig.String()), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s  signed %s@%s with key %s\n", name, p.Manifest.ID, p.Manifest.Version, sk.ID)
	return nil
}

// ---- validate ----

var permissionRE = func() *regexp.Regexp {
	var s struct {
		Properties struct {
			Permissions struct {
				Items struct {
					Pattern string `json:"pattern"`
				} `json:"items"`
			} `json:"permissions"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schema.Manifest, &s); err != nil || s.Properties.Permissions.Items.Pattern == "" {
		panic("the manifest schema has no permission pattern")
	}
	return regexp.MustCompile(s.Properties.Permissions.Items.Pattern)
}()

// secret shaped content and file names; the findings name the file and the kind, never the text matched
var secretContent = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"a private key block", regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},
	{"a minisign or Nebula secret key", regexp.MustCompile(`untrusted comment: [^\n]*secret key`)},
	{"an AWS access key id", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"a NEBULA_TOKEN assignment", regexp.MustCompile(`NEBULA_(TOKEN|SIGN_KEY)\s*=\s*[A-Za-z0-9_./+=-]{8,}`)},
	{"a bearer token", regexp.MustCompile(`[Bb]earer\s+[A-Za-z0-9._~+/-]{24,}`)},
	{"a development token of the dev server (dev-admin, dev-user, dev-other)", regexp.MustCompile(`\bdev-(admin|user|other)\b`)},
}

var nebulaKeyShape = regexp.MustCompile(`[A-Za-z0-9+/]{54}==`)

func secretFileName(name string) string {
	l := strings.ToLower(name)
	switch {
	case l == ".env" || strings.HasPrefix(l, ".env."):
		return "an environment file"
	case l == ".npmrc" || l == ".netrc":
		return "a credentials file"
	case strings.HasSuffix(l, ".key") || strings.HasSuffix(l, ".pem") || strings.HasSuffix(l, ".p12") || strings.HasSuffix(l, ".pfx"):
		return "a key file"
	case strings.HasPrefix(l, "id_rsa") || strings.HasPrefix(l, "id_ed25519") || strings.HasPrefix(l, "id_ecdsa"):
		return "an ssh key"
	}
	return ""
}

// referencedFiles lists the files a manifest names, as (field, path): the build output and the server module. Remote or inline values are not files.
func referencedFiles(raw []byte) (refs [][2]string) {
	var m struct {
		Web *struct {
			Entry        string   `json:"entry"`
			BundledEntry string   `json:"bundledEntry"`
			Styles       []string `json:"styles"`
		} `json:"web"`
		Server *struct {
			Wasm string `json:"wasm"`
		} `json:"server"`
		Icon        string   `json:"icon"`
		Screenshots []string `json:"screenshots"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	if m.Web != nil {
		if m.Web.Entry != "" {
			refs = append(refs, [2]string{"web.entry", m.Web.Entry})
		}
		if m.Web.BundledEntry != "" {
			// "a file name next to entry"
			refs = append(refs, [2]string{"web.bundledEntry", path.Join(path.Dir(m.Web.Entry), m.Web.BundledEntry)})
		}
		for _, s := range m.Web.Styles {
			refs = append(refs, [2]string{"web.styles", s})
		}
	}
	if m.Server != nil && m.Server.Wasm != "" {
		refs = append(refs, [2]string{"server.wasm", m.Server.Wasm})
	}
	imageFile := func(s string) bool {
		if strings.Contains(s, ":") || !strings.Contains(s, ".") {
			return false // a URL, a data: URL or an icon name
		}
		switch strings.ToLower(path.Ext(s)) {
		case ".png", ".jpg", ".webp", ".gif":
			return true
		}
		return false
	}
	if imageFile(m.Icon) {
		refs = append(refs, [2]string{"icon", m.Icon})
	}
	for _, s := range m.Screenshots {
		if imageFile(s) {
			refs = append(refs, [2]string{"screenshots", s})
		}
	}
	return refs
}

// validateDir checks an extension directory the way a server and the packager will, and returns every problem it finds in plain words (not just the first).
// The error is only for a directory that cannot be read at all.
func validateDir(dir string) (m *manifest.Manifest, problems []string, err error) {
	m, problems, _, err = validateDirNotes(dir)
	return
}

// validateDirNotes is validateDir that also says what it did not check (files it could not scan for secrets), so an author is never told "no secrets" about a file
// that was not looked at.
func validateDirNotes(dir string) (m *manifest.Manifest, problems, notes []string, err error) {
	st, err := os.Stat(dir)
	if err != nil {
		return nil, nil, nil, err
	}
	if !st.IsDir() {
		return nil, nil, nil, fmt.Errorf("%s is not a directory", dir)
	}
	raw, rerr := os.ReadFile(filepath.Join(dir, manifest.FileName))
	if rerr != nil {
		if os.IsNotExist(rerr) {
			return nil, []string{"nebula.json is missing: an extension directory holds its manifest at nebula.json (nebula ext new <name> writes one)"}, nil, nil
		}
		return nil, nil, nil, rerr
	}
	// permissions first, so a wrong one is named plainly instead of as a pattern mismatch
	var pm struct {
		Permissions []any `json:"permissions"`
	}
	permBad := false
	if json.Unmarshal(raw, &pm) == nil {
		for _, p := range pm.Permissions {
			s, ok := p.(string)
			if !ok || !permissionRE.MatchString(s) {
				permBad = true
				problems = append(problems, fmt.Sprintf("permission %s does not exist (see \"Permissions and grants\" in docs/EXTENSION-GUIDE.md for the list)", quoteSafe(p)))
			}
		}
	}
	m, perr := manifest.Parse(raw)
	if perr != nil && !permBad {
		problems = append(problems, perr.Error())
	}
	if perr == nil {
		for _, ref := range referencedFiles(raw) {
			if why := manifest.SafeRelPath(ref[1]); why != "" {
				problems = append(problems, fmt.Sprintf("%s %q %s", ref[0], ref[1], why))
				continue
			}
			fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(ref[1])))
			switch {
			case err != nil && os.IsNotExist(err):
				msg := fmt.Sprintf("%s names %q, which does not exist", ref[0], ref[1])
				if ref[0] == "web.entry" {
					if _, e := os.Stat(filepath.Join(dir, "web/src/index.ts")); e == nil {
						msg += " (the source is there: run nebula ext build first)"
					}
				}
				problems = append(problems, msg)
			case err != nil:
				problems = append(problems, fmt.Sprintf("%s names %q: %v", ref[0], ref[1], err))
			case !fi.Mode().IsRegular():
				problems = append(problems, fmt.Sprintf("%s names %q, which is not a regular file (links are not packaged)", ref[0], ref[1]))
			}
		}
	}
	found, skipped := secretFindings(dir)
	problems = append(problems, found...)
	if skipped > 0 {
		notes = append(notes, fmt.Sprintf("%d file(s) were not scanned for secrets (over 2 MiB or binary, such as images and wasm)", skipped))
	}
	if perr == nil && len(problems) == 0 {
		if _, err := pkg.Pack(dir, pkg.Limits{}); err != nil { // what pack would refuse, said before it is asked
			problems = append(problems, "it cannot be packaged: "+err.Error())
		}
	}
	return m, problems, notes, nil
}

func quoteSafe(v any) string {
	b, _ := json.Marshal(v)
	if len(b) > 80 {
		b = append(b[:77], "..."...)
	}
	return string(b)
}

// secretFindings walks the files a package would carry and reports secret shaped file names and content. The dependency folder and .git are skipped like pack does.
func secretFindings(dir string) (out []string, skipped int) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if p != dir && (d.Name() == ".git" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if kind := secretFileName(d.Name()); kind != "" {
			out = append(out, fmt.Sprintf("%q is %s and would be packaged: remove it from the directory (keep keys outside the extension)", rel, kind))
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if fi, err := d.Info(); err != nil || fi.Size() > 2<<20 {
			skipped++
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil || bytes.IndexByte(b, 0) >= 0 {
			skipped++
			return nil
		}
		for _, s := range secretContent {
			if s.re.Match(b) {
				out = append(out, fmt.Sprintf("%q contains %s: remove it before you pack (the text is not shown)", rel, s.kind))
			}
		}
		for _, c := range nebulaKeyShape.FindAll(b, 4) {
			if _, err := sign.ParseSecretKey(string(c)); err == nil {
				out = append(out, fmt.Sprintf("%q contains a Nebula secret key: remove it before you pack (the text is not shown)", rel))
				break
			}
		}
		return nil
	})
	sort.Strings(out)
	return out, skipped
}

// extValidate is `nebula ext validate [dir]`: 0 valid, 1 problems (all listed), 2 the directory cannot be read or the command was misused.
func extValidate(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext validate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	pos, err := parseMixed(fs, args)
	if err != nil || len(pos) > 1 {
		return usageErr("usage: nebula ext validate [dir]")
	}
	dir := "."
	if len(pos) == 1 {
		dir = pos[0]
	}
	m, problems, notes, err := validateDirNotes(dir)
	if err != nil {
		return usageErr("%v", err)
	}
	for _, n := range notes {
		fmt.Fprintln(out, "note:", n)
	}
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(out, "error:", p)
		}
		return &exitError{code: 1, msg: fmt.Sprintf("%s is not valid: %d problem(s)", dir, len(problems))}
	}
	fmt.Fprintf(out, "ok  %s@%s  manifest, permissions, referenced files, secrets and packaging checked\n", m.ID, m.Version)
	return nil
}

// ---- new ----

var extNameRE = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// repoRoot finds the Nebula checkout whose build scripts `ext build` and `ext dev` run. The scripts are code run with the developer's rights, so the root is never
// the extension itself or anything inside it (a downloaded extension must not bring its own build.mjs): it comes from NEBULA_REPO, or from an ancestor of the
// directories in starts, and it must look like the checkout: the build script, its preflight, the shared styles, a go.mod that names this module and cmd/nebula.
// "" when there is none. A root that lies inside the extension is refused even when NEBULA_REPO names it.
func repoRoot(ext string, starts ...string) string {
	extAbs, _ := filepath.Abs(ext)
	inside := func(d string) bool { // d is the extension or below it
		rel, err := filepath.Rel(extAbs, d)
		return ext != "" && err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	ok := func(d string) bool {
		if inside(d) {
			return false
		}
		for _, f := range []string{"scripts/build.mjs", "scripts/lib/esbuild-check.mjs", "extensions/_shared/viz.css", "cmd/nebula/main.go"} {
			if st, err := os.Stat(filepath.Join(d, f)); err != nil || st.IsDir() {
				return false
			}
		}
		mod, err := os.ReadFile(filepath.Join(d, "go.mod"))
		return err == nil && regexp.MustCompile(`(?m)^module nebula\.dev/nebula\s*$`).Match(mod)
	}
	if d := os.Getenv("NEBULA_REPO"); d != "" {
		abs, _ := filepath.Abs(d)
		if ok(abs) {
			return abs
		}
		return ""
	}
	for _, s := range starts {
		abs, err := filepath.Abs(s)
		if err != nil {
			continue
		}
		for d := abs; ; d = filepath.Dir(d) {
			if ok(d) {
				return d
			}
			if filepath.Dir(d) == d {
				break
			}
		}
	}
	return ""
}

// scaffoldHello returns relative path -> content for `nebula ext new <name>`. Pure, so tests need no disk. testkit is the import the conformance stub uses and
// tsExtends the tsconfig it extends ("" when there is no checkout to extend).
func scaffoldHello(publisher, name, testkit, tsExtends string) (map[string][]byte, error) {
	if !extNameRE.MatchString(name) || len(name) > 40 {
		return nil, fmt.Errorf("the name %q must be lower case words joined by hyphens, starting with a letter (for example hello-world)", name)
	}
	if !regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`).MatchString(publisher) || len(publisher) > 40 || publisher == "core" {
		return nil, fmt.Errorf("--publisher %q must be a lower case namespace such as acme (core is reserved for the shell)", publisher)
	}
	id := publisher + "." + name
	title := strings.ToUpper(name[:1]) + strings.ReplaceAll(name[1:], "-", " ")
	files := map[string][]byte{}
	rep := strings.NewReplacer("__SLUG__", name, "__TESTKIT__", testkit)
	err := fs.WalkDir(exthello.FS, "files", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := exthello.FS.ReadFile(p)
		if err != nil {
			return err
		}
		rel := strings.TrimSuffix(strings.TrimPrefix(p, "files/"), ".tmpl")
		if rel == "gitignore" {
			rel = ".gitignore"
		}
		files[rel] = []byte(rep.Replace(string(b)))
		return nil
	})
	if err != nil {
		return nil, err
	}
	man := map[string]any{
		"id": id, "name": title, "version": "0.1.0", "publisher": publisher,
		"description": "A new Nebula extension: one page that says who is signed in and keeps a counter in the extension's own storage.",
		"engines":     map[string]string{"nebula": "^0.1.0", "sdk": "^0.1.0"},
		"web":         map[string]any{"entry": "web/index.js", "styles": []string{"web/index.css"}, "isolation": "shadow"},
		"contributes": map[string]any{"nav": []map[string]string{{"id": name, "title": title, "route": "/" + name, "icon": "sparkles"}}},
		"permissions": []string{"kv"},
	}
	files["nebula.json"] = append(mustJSON(man), '\n')
	ts := map[string]any{"include": []string{"web/src"}}
	if tsExtends != "" {
		ts["extends"] = tsExtends
	} else {
		ts["compilerOptions"] = map[string]any{"strict": true, "noEmit": true, "target": "es2022", "module": "esnext", "moduleResolution": "bundler", "lib": []string{"es2022", "dom", "dom.iterable"}, "skipLibCheck": true, "jsx": "react-jsx", "jsxImportSource": "preact"}
	}
	files["tsconfig.json"] = append(mustJSON(ts), '\n')
	files["package.json"] = append(mustJSON(map[string]any{
		"name": id, "version": "0.1.0", "private": true, "type": "module",
		"scripts": map[string]string{"build": "nebula ext build .", "validate": "nebula ext validate .", "test": "nebula ext test ."},
	}), '\n')
	return files, nil
}

func mustJSON(v any) []byte {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		panic(err)
	}
	return b
}

// extNewUI is `nebula ext new <name>` without --kind viz: the guide's worked example as a starting point. It never overwrites.
func extNewUI(name string, publisher string, outDir string, out io.Writer) error {
	if outDir == "" {
		outDir = name
	}
	testkit, tsExtends := "@nebula/testkit", ""
	if root := repoRoot(outDir, outDir, "."); root != "" {
		abs, _ := filepath.Abs(outDir)
		if rel, err := filepath.Rel(abs, root); err == nil {
			tsExtends = filepath.ToSlash(filepath.Join(rel, "tsconfig.ext.json"))
			testkit = filepath.ToSlash(filepath.Join(rel, "packages/testkit/src/index.mjs"))
			if !strings.HasPrefix(testkit, ".") {
				testkit = "./" + testkit
			}
		}
	}
	files, err := scaffoldHello(publisher, name, testkit, tsExtends)
	if err != nil {
		return usageErr("%v", err)
	}
	if ents, err := os.ReadDir(outDir); err == nil && len(ents) > 0 {
		return usageErr("%s exists and is not empty; the scaffold never overwrites", outDir)
	}
	names := make([]string, 0, len(files))
	for p := range files {
		names = append(names, p)
	}
	sort.Strings(names)
	for _, p := range names {
		dst := filepath.Join(outDir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, files[p], 0o644); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "created extension %s.%s in %s (%d files)\nnext: cd %s && nebula ext build && nebula ext validate && nebula ext pack . --out %s.nebulaext\nguide: docs/EXTENSION-GUIDE.md\n", publisher, name, outDir, len(names), outDir, name)
	return nil
}

// ---- build ----

func nodePath() (string, error) {
	node, err := exec.LookPath("node")
	if err != nil {
		return "", fmt.Errorf("`nebula ext build` needs Node.js (22 or newer) on PATH: %w", err)
	}
	return node, nil
}

// extBuild is `nebula ext build [dir]`: the same esbuild path the repository uses (scripts/build.mjs ext), after the same preflight (the native esbuild
// binary exists and is the version package-lock.json names). It needs a Nebula checkout, found from NEBULA_REPO or by walking up from the directory; the
// Go binary carries no bundler. It only reads node_modules; it never repairs it.
func extBuild(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext build", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bundleKit := fs.Bool("bundle-kit", false, "inline Preact and the shared kit (about 25 KB gzip more; for an extension that must be self contained)")
	fallback := fs.Bool("with-fallback", false, "also write web/index.bundled.js, the self contained twin named by web.bundledEntry")
	pos, err := parseMixed(fs, args)
	if err != nil || len(pos) > 1 {
		return usageErr("usage: nebula ext build [dir] [--bundle-kit | --with-fallback]")
	}
	dir := "."
	if len(pos) == 1 {
		dir = pos[0]
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return usageErr("%v", err)
	}
	if _, err := os.Stat(filepath.Join(abs, manifest.FileName)); err != nil {
		return usageErr("%s has no nebula.json (nebula ext new <name> makes an extension)", dir)
	}
	if _, err := os.Stat(filepath.Join(abs, "web/src/index.ts")); err != nil {
		return usageErr("%s has no web/src/index.ts to build", dir)
	}
	root := repoRoot(abs, abs, ".")
	if root == "" {
		return usageErr("ext build needs a Nebula checkout outside the extension (it runs scripts/build.mjs with the repository's esbuild): run it from inside the checkout or set NEBULA_REPO to it")
	}
	fmt.Fprintf(out, "building with the esbuild of %s\n", root)
	node, err := nodePath()
	if err != nil {
		return usageErr("%v", err)
	}
	// preflight: the check of scripts/lib/esbuild-check.mjs, so a missing or wrong native binary is one plain line instead of a build failure
	pre := exec.Command(node, "--input-type=module", "-e", "const m = await import(process.argv[1]); m.requireEsbuild();", pathToFileURL(filepath.Join(root, "scripts/lib/esbuild-check.mjs")))
	pre.Dir, pre.Stderr = root, os.Stderr
	if err := pre.Run(); err != nil {
		return &exitError{code: 1, msg: ""}
	}
	argv := []string{filepath.Join(root, "scripts/build.mjs"), "ext", abs}
	if *bundleKit {
		argv = append(argv, "--bundle-kit")
	}
	if *fallback {
		argv = append(argv, "--with-fallback")
	}
	b := exec.Command(node, argv...)
	b.Dir, b.Stdout, b.Stderr = root, out, os.Stderr
	if err := b.Run(); err != nil {
		return &exitError{code: 1, msg: "the build failed"}
	}
	return nil
}

func pathToFileURL(p string) string {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(p)}
	return u.String()
}

// ---- dev ----

var extDevTmpPrefix = "nebula-extdev-"

// extDevBinary names the server binary for `ext dev` when a test needs one other than this process's own; extDevStarted tells a test the child's process id.
var (
	extDevBinary  string
	extDevStarted func(pid int)
)

// extDevEnv is the environment of the dev server: a few harmless variables of the parent and nothing else.
func extDevEnv(parent []string) []string {
	var out []string
	for _, kv := range parent {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "PATH", "LANG", "LC_ALL", "TZ", "TMPDIR":
			out = append(out, kv)
		}
	}
	return out
}

// removeOwnedTemp removes a directory this command made with os.MkdirTemp: only a path under the temp directory with the command's own prefix.
func removeOwnedTemp(dir string) error {
	if dir == "" || filepath.Dir(dir) != filepath.Clean(os.TempDir()) || !strings.HasPrefix(filepath.Base(dir), extDevTmpPrefix) {
		return fmt.Errorf("refusing to remove %q: not a directory this command made", dir)
	}
	return os.RemoveAll(dir)
}

// syncDir copies src to dst (regular files only, no node_modules or .git), replacing what changed and removing what vanished. It is the whole "hot load": the
// local server reads the copy.
func syncDir(src, dst string) error {
	seen := map[string]bool{}
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			if p != src && (d.Name() == ".git" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		seen[rel] = true
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if old, err := os.ReadFile(to); err == nil && bytes.Equal(old, b) {
			return nil
		}
		return os.WriteFile(to, b, 0o644)
	})
	if err != nil {
		return err
	}
	return filepath.WalkDir(dst, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if rel, _ := filepath.Rel(dst, p); !seen[rel] {
			return os.Remove(p)
		}
		return nil
	})
}

func newestMod(dir string) time.Time {
	var t time.Time
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil && fi.ModTime().After(t) {
				t = fi.ModTime()
			}
		}
		return nil
	})
	return t
}

// extDev is `nebula ext dev [dir]`: a throw away local server (this binary, `serve --dev --dev-local-only --allow-unsigned`, loopback only, a temp home that
// is removed on exit) with the extension installed, enabled and granted its own permissions, and the build run again when web/src changes. It runs in the
// foreground until interrupted and starts nothing that outlives it.
func extDev(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext dev", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addr := fs.String("addr", "", "loopback address to listen on (default a free port on 127.0.0.1)")
	noBuild := fs.Bool("no-build", false, "do not run the build at the start or when web/src changes")
	pos, err := parseMixed(fs, args)
	if err != nil || len(pos) > 1 {
		return usageErr("usage: nebula ext dev [dir] [--addr 127.0.0.1:port] [--no-build]")
	}
	dir := "."
	if len(pos) == 1 {
		dir = pos[0]
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return usageErr("%v", err)
	}
	if *addr == "" {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		*addr = l.Addr().String()
		l.Close()
	}
	if !isLoopback(*addr) {
		return usageErr("the dev server uses well-known tokens and must listen on loopback, not %s", *addr)
	}
	canBuild := !*noBuild
	if _, err := os.Stat(filepath.Join(abs, "web/src/index.ts")); err != nil {
		canBuild = false
	}
	if canBuild {
		if err := extBuild([]string{abs}, io.Discard); err != nil {
			fmt.Fprintf(out, "the first build did not run (%s); serving what is in %s\n", reasonOf(err), dir)
			canBuild = false
		}
	}
	m, problems, err := validateDir(abs)
	if err != nil {
		return usageErr("%v", err)
	}
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(out, "error:", p)
		}
		return &exitError{code: 1, msg: "fix these first (nebula ext validate shows them again)"}
	}
	exe := extDevBinary // only a test sets it; the environment never names the binary that is started (R130-01)
	if exe == "" {
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	runtime.LockOSThread() // Pdeathsig follows the thread that started the child; keep this goroutine on it until the child is gone
	defer runtime.UnlockOSThread()
	tmp, err := os.MkdirTemp("", extDevTmpPrefix)
	if err != nil {
		return err
	}
	defer removeOwnedTemp(tmp)
	extRoot := filepath.Join(tmp, "ext")
	copyDir := filepath.Join(extRoot, filepath.Base(abs))
	if err := syncDir(abs, copyDir); err != nil {
		return err
	}
	logFile, err := os.Create(filepath.Join(tmp, "server.log"))
	if err != nil {
		return err
	}
	defer logFile.Close()
	// R130-01: nothing of the developer's own server reaches the throw away one. The child gets a short allowlisted environment (no NEBULA_DB, NEBULA_CONFIG,
	// NEBULA_TOKENS_FILE, NEBULA_HOME, profile or auth settings), its own database file and an empty config file in the temp home, whatever the shell holds.
	if err := os.MkdirAll(filepath.Join(tmp, "home"), 0o700); err != nil {
		return err
	}
	cfgFile := filepath.Join(tmp, "config.json")
	if err := os.WriteFile(cfgFile, []byte("{}\n"), 0o600); err != nil {
		return err
	}
	srv := exec.Command(exe, "serve", "--dev", "--dev-local-only", "--allow-unsigned", "--addr", *addr, "--home", filepath.Join(tmp, "home"),
		"--db", filepath.Join(tmp, "home", "dev.db"), "--config", cfgFile, "--extensions", extRoot)
	srv.Env = extDevEnv(os.Environ())
	srv.Stdout, srv.Stderr = logFile, logFile
	confineChild(srv)
	if err := srv.Start(); err != nil {
		return err
	}
	if extDevStarted != nil {
		extDevStarted(srv.Process.Pid)
	}
	exited := make(chan struct{})
	go func() { _ = srv.Wait(); close(exited) }()
	stop := func() { // only the server this command started
		_ = srv.Process.Signal(os.Interrupt)
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			_ = srv.Process.Kill()
			<-exited
		}
	}
	defer stop()
	base := "http://" + *addr
	hc := &http.Client{Timeout: 10 * time.Second}
	api := func(method, p string, body any) (int, []byte) {
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(mustJSON(body))
		}
		req, _ := http.NewRequest(method, base+p, rd)
		req.Header.Set("Authorization", "Bearer dev-admin")
		req.Header.Set("Content-Type", "application/json")
		if method != http.MethodGet {
			req.Header.Set("Idempotency-Key", fmt.Sprintf("extdev-%d", time.Now().UnixNano()))
		}
		resp, err := hc.Do(req)
		if err != nil {
			return 0, nil
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return resp.StatusCode, b
	}
	ready := false
	for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline) && !ready; time.Sleep(100 * time.Millisecond) {
		select {
		case <-exited:
			b, _ := os.ReadFile(filepath.Join(tmp, "server.log"))
			return fmt.Errorf("the dev server exited early:\n%s", tailStr(string(b), 1500))
		case <-ctx.Done():
			return nil
		default:
		}
		if st, _ := api(http.MethodGet, "/v1/extensions", nil); st == 200 {
			ready = true
		}
	}
	if !ready {
		return fmt.Errorf("the dev server did not become ready")
	}
	if st, b := api(http.MethodPost, "/v1/extensions", map[string]any{"id": m.ID, "registry": "local", "allowUnsigned": true, "grantPermissions": m.Permissions}); st/100 != 2 {
		return fmt.Errorf("installing %s into the dev server: %s", m.ID, apiError(st, b))
	}
	if st, b := api(http.MethodPatch, "/v1/extensions/"+m.ID, map[string]any{"policy": "default-on", "grantPermissions": m.Permissions}); st/100 != 2 {
		return fmt.Errorf("enabling %s in the dev server: %s", m.ID, apiError(st, b))
	}
	route := ""
	var nav struct {
		Contributes struct {
			Nav []struct {
				Route string `json:"route"`
			} `json:"nav"`
		} `json:"contributes"`
	}
	if json.Unmarshal(m.Raw, &nav) == nil && len(nav.Contributes.Nav) > 0 {
		route = nav.Contributes.Nav[0].Route
	}
	fmt.Fprintf(out, "%s@%s is running at %s%s\ndev tokens dev-admin and dev-user are accepted from any program of any user on this machine (loopback is not private on a shared machine). Unsigned packages are accepted here. Ctrl-C stops the server and removes its temporary data; if this process is killed the server is stopped by the kernel (Linux) but its temporary data stays in %s.\n", m.ID, m.Version, base, route, tmp)
	last := newestMod(filepath.Join(abs, "web/src"))
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-exited:
			b, _ := os.ReadFile(filepath.Join(tmp, "server.log"))
			return fmt.Errorf("the dev server stopped:\n%s", tailStr(string(b), 1500))
		case <-tick.C:
			if canBuild {
				if t := newestMod(filepath.Join(abs, "web/src")); t.After(last) {
					last = t
					if err := extBuild([]string{abs}, io.Discard); err != nil {
						fmt.Fprintf(out, "build failed: %v\n", err)
					} else {
						fmt.Fprintln(out, "rebuilt")
					}
				}
			}
			if err := syncDir(abs, copyDir); err != nil {
				fmt.Fprintf(out, "sync: %v\n", err)
			}
		}
	}
}

func tailStr(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// ---- publish ----

// extPublish is `nebula ext publish <file.nebulaext> --to URL`: send a package to a server's upload registry for review (the same endpoint as `ext upload`).
// It sends nothing unless --yes is given: the default says what would be sent and where. The admin token comes from NEBULA_TOKEN, never from a flag, and
// is never printed. A package without a signature is refused unless --unsigned says it is meant, and a token is not sent over plain http to a remote host.
func extPublish(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext publish", flag.ContinueOnError)
	to := fs.String("to", "", "server URL to publish to (default $NEBULA_URL)")
	sig := fs.String("sig", "", "signature file (default <file>.minisig when present)")
	yes := fs.Bool("yes", false, "really send it (without this nothing leaves this machine)")
	unsigned := fs.Bool("unsigned", false, "publish a package that has no signature (the server's policy still decides)")
	pos, err := parseMixed(fs, args)
	if err != nil {
		return usageErr("%v", err)
	}
	if len(pos) != 1 {
		return usageErr("publish needs exactly one .nebulaext file\n%s", extUsage)
	}
	file := pos[0]
	archive, err := os.ReadFile(file)
	if err != nil {
		return usageErr("%v", err)
	}
	p, err := pkg.Read(archive, pkg.Limits{})
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(file), err)
	}
	sf := *sig
	if sf == "" {
		if _, err := os.Stat(file + ".minisig"); err == nil {
			sf = file + ".minisig"
		}
	}
	if sf == "" && !*unsigned {
		return usageErr("%s has no signature: sign it first (nebula ext sign %s --key <file>) or pass --unsigned", filepath.Base(file), file)
	}
	server := *to
	if server == "" {
		server = os.Getenv("NEBULA_URL")
	}
	if server == "" {
		return usageErr("say where to publish: --to <server URL> (or set NEBULA_URL)")
	}
	u, err := url.Parse(server)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return usageErr("--to must be an http(s) URL without credentials in it")
	}
	if u.Scheme == "http" && !isLoopback(net.JoinHostPort(u.Hostname(), "0")) {
		return usageErr("refusing to send a token over plain http to %s: use https", u.Host)
	}
	tokenState := "NOT set"
	if os.Getenv("NEBULA_TOKEN") != "" {
		tokenState = "set"
	}
	fmt.Fprintf(out, "%s@%s  %d bytes  sha256 %.16s  signature=%v\n  to %s://%s/v1/extensions/upload\n  token from NEBULA_TOKEN: %s\n", p.Manifest.ID, p.Manifest.Version, len(archive), p.Digest, sf != "", u.Scheme, u.Host, tokenState)
	if !*yes {
		fmt.Fprintln(out, "dry run: nothing was sent. Add --yes to publish.")
		return nil
	}
	r, err := newRemote(server)
	if err != nil {
		return usageErr("%v", err)
	}
	if _, err := r.upload(file, sf, false, out); err != nil {
		return err
	}
	fmt.Fprintln(out, "published for review (it does not run until an administrator approves it)")
	return nil
}

// reasonOf is the reason to print for a failed step: its message, or a pointer to the output the step already gave (the preflight prints its own).
func reasonOf(err error) string {
	if _, msg := errExit(err); msg != "" {
		return msg
	}
	return "see the error above"
}

// errExit turns an error from a subcommand into the process exit code.
func errExit(err error) (code int, msg string) {
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code, ee.msg
	}
	return 1, err.Error()
}
