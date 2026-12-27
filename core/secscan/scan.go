package secscan

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/pkg"
)

// Tool names this scanner in reports.
const Tool = "nebula-secscan"

// rulesEpoch is bumped by hand for changes the rule table hash cannot see (a changed check function). Any change to
// an id, a severity, a message or a pattern changes RulesVersion by itself.
const rulesEpoch = 1

// Rules returns every rule the scanner can report, sorted by id.
func Rules() []Rule {
	var out []Rule
	out = append(out, manifestRules...)
	out = append(out, goRules...)
	out = append(out, depRules...)
	out = append(out, extraRules...)
	for _, r := range jsRules {
		out = append(out, r.Rule)
	}
	for _, r := range cssRules {
		out = append(out, r.Rule)
	}
	for _, r := range secretRules {
		out = append(out, r.Rule)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

var extraRules = []Rule{
	{ID: "HTML-ACTIVE", Severity: High, Category: "xss", Message: "HTML or SVG file with script, frame, object, base, event-handler attributes or javascript: URLs", Fix: "Extensions ship ES modules and CSS, not documents."},
	{ID: "PKG-BINARY", Severity: High, Category: "supply-chain", Message: "native executable, shell script or library inside the package", Fix: "A package holds web assets and one WASM module only."},
	{ID: "PKG-SCRIPT", Severity: Low, Category: "supply-chain", Message: "shell script in the package (Nebula never runs it, but it does not belong in a package)", Fix: "Leave build scripts out of the package."},
	{ID: "PKG-WASM-INVALID", Severity: High, Category: "supply-chain", Message: ".wasm file without the WebAssembly magic header", Fix: "Ship a real WebAssembly module."},
	{ID: "PKG-SKIPPED", Severity: High, Category: "scan", Message: "text file too large to scan, or the scan limit was reached (padding a bundle is a way to dodge a scanner)", Fix: "Split or shrink the bundle (the limit is 8 MiB per file, 64 MiB per package); an operator can allowlist a reviewed package by digest."},
	{ID: "PKG-SOURCEMAP", Severity: Low, Category: "hygiene", Message: "source map shipped (reveals source paths and can double the package)", Fix: "Do not ship .map files."},
}

var rulesVersion string

// RulesVersion identifies the rule set: stored with every result so installed extensions can be scanned again
// when it changes.
func RulesVersion() string {
	if rulesVersion == "" {
		h := sha256.New()
		fmt.Fprintf(h, "epoch %d\n", rulesEpoch)
		for _, r := range Rules() {
			fmt.Fprintf(h, "%s|%d|%s|%s\n", r.ID, r.Severity, r.Message, r.Category)
		}
		for _, r := range jsRules {
			fmt.Fprintf(h, "%s=%s\n", r.ID, r.re)
		}
		for _, r := range cssRules {
			fmt.Fprintf(h, "%s=%s\n", r.ID, r.re)
		}
		for _, r := range secretRules {
			fmt.Fprintf(h, "%s=%s\n", r.ID, r.re)
		}
		rulesVersion = fmt.Sprintf("%d.%s", rulesEpoch, hex.EncodeToString(h.Sum(nil))[:10])
	}
	return rulesVersion
}

// Options configure a scan.
type Options struct {
	Allowlist  *Allowlist
	Advisories *AdvisoryDB
	// Extension is the extension id (allowlist entries can name one) and Ext applies the extension-only rules.
	Extension string
	// Digest is the sha256 of the package archive when known (admission); allowlist entries can pin it.
	Digest string
	Ext    bool
	// IncludeSources also scans web/src and server/src of an unpacked directory (they are not served, so the default skips them
	// exactly as admission does; the repository scan covers them).
	IncludeSources bool
	// SkipDevFiles leaves out test directories and spec files of an unpacked directory. Only for the operator's own catalog
	// (first-party source trees): a package from anywhere else is scanned whole, because the server serves any file of it.
	SkipDevFiles bool
	// SkipDeps leaves dependency files alone (an extension package has none that matter).
	SkipDeps bool
	// Source marks a source tree (the repository): the package hash list is written by `nebula ext pack`, so its absence is expected.
	Source bool
	// MaxFileBytes and MaxTotalBytes bound the work; defaults 8 MiB and 64 MiB. Beyond them PKG-SKIPPED is reported.
	MaxFileBytes, MaxTotalBytes int64
	Now                         func() time.Time
}

func (o Options) limits() (int64, int64) {
	f, t := o.MaxFileBytes, o.MaxTotalBytes
	if f <= 0 {
		f = 8 << 20
	}
	if t <= 0 {
		t = 64 << 20
	}
	return f, t
}

var (
	jsExt   = map[string]bool{".js": true, ".mjs": true, ".cjs": true, ".jsx": true, ".ts": true, ".tsx": true, ".mts": true, ".cts": true}
	htmlExt = map[string]bool{".html": true, ".htm": true, ".svg": true, ".xhtml": true}
	textExt = map[string]bool{".json": true, ".yml": true, ".yaml": true, ".toml": true, ".sh": true, ".env": true, ".ini": true, ".conf": true, ".txt": true, ".properties": true, ".md": false}
)

var htmlActive = regexp.MustCompile(`(?i)<\s*(?:script|iframe|frame|object|embed|base|applet)\b|\son[a-z]{3,}\s*=|javascript\s*:|<\s*meta[^>]+http-equiv\s*=\s*["']?refresh`)

// ScanFiles scans a set of files given by package-relative path. It is the core all other entry points use.
func ScanFiles(target string, files map[string][]byte, o Options) *Report {
	rep := &Report{Tool: Tool, RulesVersion: RulesVersion(), Target: target, Files: len(files)}
	maxFile, maxTotal := o.limits()
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	_, hasHashList := files[pkg.HashesName]
	var total int64
	for _, name := range names {
		b := files[name]
		ext := strings.ToLower(path.Ext(name))
		base := path.Base(name)
		if contentScanned(ext, base) {
			total += int64(len(b))
			if int64(len(b)) > maxFile || total > maxTotal {
				rep.Findings = append(rep.Findings, findingOf("PKG-SKIPPED", name, fmt.Sprintf("%d bytes", len(b))))
				continue
			}
		}
		src := string(b)
		binary := strings.IndexByte(src[:min(len(src), 8000)], 0) >= 0
		switch {
		case base == "nebula.json":
			rep.Findings = append(rep.Findings, scanManifest(name, b, hasHashList || o.Source, true)...)
			rep.Findings = append(rep.Findings, scanSecrets(name, src)...)
		case ext == ".wasm":
			if len(b) < 4 || string(b[:4]) != "\x00asm" {
				rep.Findings = append(rep.Findings, findingOf("PKG-WASM-INVALID", name, ""))
			}
		case ext == ".map":
			rep.Findings = append(rep.Findings, findingOf("PKG-SOURCEMAP", name, ""))
		case binary:
			if isExecutable(b) || ext == ".so" || ext == ".dll" || ext == ".exe" || ext == ".dylib" {
				rep.Findings = append(rep.Findings, findingOf("PKG-BINARY", name, ""))
			}
		case jsExt[ext] && !strings.HasSuffix(base, ".d.ts"):
			rep.Findings = append(rep.Findings, scanJS(name, src, o.Ext)...)
			rep.Findings = append(rep.Findings, scanSecrets(name, src)...)
			if strings.HasPrefix(src, "#!") {
				rep.Findings = append(rep.Findings, findingOf("PKG-SCRIPT", name, firstLine(src)))
			}
		case ext == ".css":
			rep.Findings = append(rep.Findings, scanCSS(name, src, o.Ext)...)
		case htmlExt[ext]:
			rep.Findings = append(rep.Findings, scanHTML(name, src)...)
			for _, m := range regexp.MustCompile(`(?is)<script[^>]*>(.*?)</script>`).FindAllStringSubmatch(src, 20) {
				rep.Findings = append(rep.Findings, scanJS(name, m[1], o.Ext)...)
			}
		case ext == ".go":
			if !strings.HasSuffix(name, "_test.go") {
				rep.Findings = append(rep.Findings, scanGo(name, src)...)
				rep.Findings = append(rep.Findings, scanSecrets(name, src)...)
			}
		case base == "go.mod" && !o.SkipDeps:
			sum := ""
			if s, ok := files[path.Join(path.Dir(name), "go.sum")]; ok {
				sum = string(s)
			}
			rep.Findings = append(rep.Findings, scanGoMod(name, src, path.Join(path.Dir(name), "go.sum"), sum, o.Advisories)...)
		case base == "package-lock.json" && !o.SkipDeps:
			rep.Findings = append(rep.Findings, scanPackageLock(name, src, o.Advisories)...)
		case base == "package.json" && !o.SkipDeps:
			_, lock := files[path.Join(path.Dir(name), "package-lock.json")]
			_, rootLock := files["package-lock.json"]
			rep.Findings = append(rep.Findings, scanPackageJSON(name, src, lock || rootLock)...)
		case base == "go.sum" || base == "hashes.json":
		case ext == "" && strings.HasPrefix(src, "#!") || ext == ".sh":
			rep.Findings = append(rep.Findings, scanSecrets(name, src)...)
			if o.Ext {
				rep.Findings = append(rep.Findings, findingOf("PKG-SCRIPT", name, firstLine(src)))
			}
		default:
			if textExt[ext] || base == ".env" || strings.HasPrefix(base, ".env.") {
				rep.Findings = append(rep.Findings, scanSecrets(name, src)...)
			}
		}
	}
	rep.finish(o)
	return rep
}

// contentScanned tells whether the scanner reads the text of a file (and so must refuse to skip it); binary assets are
// only checked for executable headers.
func contentScanned(ext, base string) bool {
	return jsExt[ext] || ext == ".css" || htmlExt[ext] || ext == ".go" || ext == ".json" || ext == ".sh" || textExt[ext] || base == "nebula.json"
}

func (r *Report) finish(o Options) {
	now := time.Now()
	if o.Now != nil {
		now = o.Now()
	}
	r.Warnings = append(r.Warnings, o.Allowlist.apply(r.Findings, o.Extension, o.Digest, now)...)
	r.sort()
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return clip(s)
}

func findingOf(id, file, snippet string) Finding {
	for _, r := range Rules() {
		if r.ID == id {
			return Finding{Rule: id, Severity: r.Severity, Category: r.Category, File: file, Message: r.Message, Fix: r.Fix, Snippet: snippet, Fingerprint: fingerprint(id, file, snippet)}
		}
	}
	return Finding{Rule: id, Severity: Medium, File: file, Fingerprint: fingerprint(id, file, snippet)}
}

func isExecutable(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	switch {
	case string(b[:4]) == "\x7fELF", string(b[:2]) == "MZ":
		return true
	case b[0] == 0xfe && b[1] == 0xed && b[2] == 0xfa, b[0] == 0xcf && b[1] == 0xfa && b[2] == 0xed, b[0] == 0xca && b[1] == 0xfe && b[2] == 0xba && b[3] == 0xbe:
		return true
	}
	return false
}

func scanHTML(name, src string) []Finding {
	var out []Finding
	for _, m := range htmlActive.FindAllStringIndex(src, 20) {
		f := findingOf("HTML-ACTIVE", name, snippetAt(src, m[0], m[1]))
		f.Line, f.Column = lineCol(src, m[0])
		out = append(out, f)
	}
	return out
}

// ScanDir scans an unpacked extension directory (every file, built output included).
func ScanDir(dir string, o Options) (*Report, error) {
	files := map[string][]byte{}
	maxFile, _ := o.limits()
	var skipped []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" {
				return fs.SkipDir
			}
			if o.SkipDevFiles && isDevDir(d.Name()) {
				return fs.SkipDir
			}
			if d.Name() == "src" && !o.IncludeSources {
				if pb := filepath.Base(filepath.Dir(p)); pb == "web" || pb == "server" {
					return fs.SkipDir
				}
			}
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if o.SkipDevFiles && (strings.Contains(d.Name(), ".spec.") || strings.Contains(d.Name(), ".test.")) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			skipped = append(skipped, rel)
			return nil
		}
		if info.Size() > maxFile {
			skipped = append(skipped, rel+" (large)")
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[rel] = b
		return nil
	})
	if err != nil {
		return nil, err
	}
	rep := ScanFiles(dir, files, o)
	if hb, ok := files[pkg.HashesName]; ok {
		var h pkg.Hashes
		if json.Unmarshal(hb, &h) == nil {
			for name := range files {
				if _, in := h.Files[name]; !in && name != pkg.HashesName {
					rep.Findings = append(rep.Findings, findingOf("MAN-HASH-UNCOVERED", name, ""))
				}
			}
		}
	}
	for _, s := range skipped {
		if strings.HasSuffix(s, " (large)") {
			rep.Findings = append(rep.Findings, findingOf("PKG-SKIPPED", strings.TrimSuffix(s, " (large)"), "larger than the scan limit"))
		} else {
			rep.Findings = append(rep.Findings, findingOf("PKG-BINARY", s, "not a regular file (symlink, device or socket)"))
		}
	}
	rep.Files = len(files) + len(skipped)
	rep.sort()
	return rep, nil
}

// ScanArchive scans a .nebulaext package: the archive is read with the package limits and its hash list, then
// every file is scanned. The hash list must cover every file (pkg.Read refuses an archive where it does not).
func ScanArchive(file string, o Options) (*Report, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	p, err := pkg.Read(b, pkg.Limits{})
	if err != nil {
		return nil, fmt.Errorf("package rejected: %w", err)
	}
	files := p.Files
	files[pkg.HashesName] = nil // marks the hash list as present
	if o.Extension == "" {
		o.Extension = p.Manifest.ID
	}
	rep := ScanFiles(file, files, o)
	rep.Files = len(p.Files) - 1
	return rep, nil
}

// ScanExtensionFiles scans the files of an extension package already read and verified by pkg (admission).
// The map is not modified.
func ScanExtensionFiles(target, extID string, in map[string][]byte, o Options) *Report {
	files := make(map[string][]byte, len(in)+1)
	for k, v := range in {
		files[k] = v
	}
	files[pkg.HashesName] = nil
	o.Extension, o.Ext, o.SkipDeps = extID, true, true
	rep := ScanFiles(target, files, o)
	rep.Files = len(in)
	return rep
}

// ScanTarget picks ScanDir or ScanArchive by what target is.
func ScanTarget(target string, o Options) (*Report, error) {
	st, err := os.Stat(target)
	if err != nil {
		return nil, err
	}
	o.Ext, o.SkipDeps = true, true
	if st.IsDir() {
		if o.Extension == "" {
			if b, err := os.ReadFile(filepath.Join(target, "nebula.json")); err == nil {
				var m struct {
					ID string `json:"id"`
				}
				_ = json.Unmarshal(b, &m)
				o.Extension = m.ID
			}
		}
		return ScanDir(target, o)
	}
	return ScanArchive(target, o)
}

func isDevDir(name string) bool {
	return name == "test" || name == "tests" || name == "__tests__" || name == "fixtures"
}
