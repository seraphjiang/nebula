package secscan

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// RepoOptions add repository specific switches.
type RepoOptions struct {
	Options
	// IncludeBuilt also scans build output under extensions/ (web/*.js); `nebula ext scan <dir>` is the better way.
	IncludeBuilt bool
	// IncludeTests scans *_test.go, tests/ and spec files (off by default: fixtures contain deliberate attacks).
	IncludeTests bool
}

var skipDirs = map[string]bool{".git": true, "node_modules": true, "dist": true, "bin": true, "test-results": true, ".claude": true,
	"coverage": true, "playwright-report": true, "testdata": true, "reports": true, "_site": true, ".cache": true, "venv": true, "vendor": true}

func isTestPath(rel string) bool {
	base := path.Base(rel)
	if strings.HasSuffix(base, "_test.go") || strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") {
		return true
	}
	for _, seg := range strings.Split(path.Dir(rel), "/") {
		if seg == "tests" || seg == "test" || seg == "__tests__" || seg == "fixtures" {
			return true
		}
	}
	return false
}

// repoClass tells how a repository file is treated. ext marks extension code.
func repoClass(rel string, includeBuilt bool) (scan bool, ext bool) {
	parts := strings.Split(rel, "/")
	e := path.Ext(rel)
	switch {
	case parts[0] == "extensions":
		if len(parts) >= 3 && parts[2] == "web" && !includeBuilt && len(parts) == 4 && (e == ".js" || e == ".css" || e == ".map") {
			return false, true // build output
		}
		if len(parts) >= 3 && (parts[2] == "server") && e != ".go" && e != ".json" {
			return false, true
		}
		return true, true
	case parts[0] == "packages" && len(parts) > 1 && parts[1] == "testkit":
		return false, false // test tooling, not shipped
	case parts[0] == "shell" || parts[0] == "packages" && len(parts) > 2 && parts[2] == "src":
		return true, false
	case parts[0] == "packages":
		return e == ".json" || e == ".go", false
	case parts[0] == "scripts" || parts[0] == "docs":
		return e == ".json" || e == ".yml" || e == ".yaml" || e == ".sh", false
	}
	return true, false
}

// ScanRepo scans a repository checkout: Go with the AST rules, extension and shell sources with the JavaScript
// rules, manifests, dependency files and secrets everywhere.
func ScanRepo(root string, o RepoOptions) (*Report, error) {
	files := map[string][]byte{}
	maxFile, _ := o.limits()
	var big []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if skipDirs[d.Name()] && rel != "." {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if !o.IncludeTests && isTestPath(rel) {
			return nil
		}
		scan, _ := repoClass(rel, o.IncludeBuilt)
		if !scan {
			return nil
		}
		e := strings.ToLower(path.Ext(rel))
		base := path.Base(rel)
		wanted := jsExt[e] || e == ".css" || e == ".go" || e == ".json" || e == ".yml" || e == ".yaml" || e == ".sh" || htmlExt[e] || e == ".toml" || base == "go.mod" || base == "go.sum" || base == "Dockerfile" || strings.HasPrefix(base, ".env")
		if !wanted {
			return nil
		}
		if e == ".json" && base != "nebula.json" && base != "package.json" && base != "package-lock.json" && !strings.Contains(rel, "deploy/") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > maxFile {
			big = append(big, rel)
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
	// Extension code is scanned with the extension-only rules, everything else without: scan in two passes by path.
	extFiles, other := map[string][]byte{}, map[string][]byte{}
	for rel, b := range files {
		if _, ext := repoClass(rel, o.IncludeBuilt); ext {
			extFiles[rel] = b
		} else {
			other[rel] = b
		}
	}
	oo := o.Options
	oo.Source = true
	oo.Ext = true
	rep := ScanFiles(root, extFiles, oo)
	oo.Ext = false
	r2 := ScanFiles(root, other, oo)
	rep.Findings = append(rep.Findings, r2.Findings...)
	rep.Warnings = append(rep.Warnings, r2.Warnings...)
	rep.Files = len(files)
	for _, b := range big {
		rep.Findings = append(rep.Findings, findingOf("PKG-SKIPPED", b, "larger than the scan limit"))
	}
	// Findings of extension manifests get the extension id for allowlist entries that name one.
	rep.Findings = rep.Findings[:len(rep.Findings):len(rep.Findings)]
	rep.sort()
	return rep, nil
}
