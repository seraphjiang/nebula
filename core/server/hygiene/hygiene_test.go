// Package hygiene holds the repository scan that keeps environment specific details out of git.
//
// Hostnames, account ids, absolute home directories and personal names belong in configuration (docs/CONFIG.md) or
// in private notes outside the repository, never in tracked files. This test fails the build when one appears.
package hygiene

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type rule struct {
	name string
	re   *regexp.Regexp
	// allowPaths are path prefixes where the pattern is legitimate (public API endpoint formats, protocol fixtures).
	allowPaths []string
	// allowMatch lists exact matches that are documentation placeholders.
	allowMatch []string
}

// Patterns are assembled from pieces so this file does not trip the scan it implements.
var rules = []rule{
	{
		name: "internal host name (*.aws" + ".dev)",
		re:   regexp.MustCompile(`[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.aws` + `\.dev\b`),
	},
	{
		name: "cloud provider host name (*.amazon" + "aws.com)",
		re:   regexp.MustCompile(`[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.amazon` + `aws\.com(\.cn)?\b|\bamazon` + `aws\.com\b`),
		// Public endpoint formats the AWS connectors must know, and the ALB key endpoint; plus their test fixtures.
		allowPaths: []string{"core/server/connector/", "core/server/httpapi/albjwt", "deploy/aws/"}, // deploy/aws: public AWS service principals such as ecs-tasks
	},
	{
		name:       "12 digit AWS account id",
		re:         regexp.MustCompile(`(?:^|[^0-9A-Za-z])([0-9]{12})(?:[^0-9A-Za-z]|$)`),
		allowMatch: []string{"123456789012", "000000000000"}, // the documented AWS example ids
	},
	{
		name: "absolute home directory",
		re:   regexp.MustCompile(`/home/[A-Za-z0-9_][A-Za-z0-9_.-]*`),
	},
	{
		name: "personal identifier",
		re:   regexp.MustCompile(`(?i)huan` + `ji`),
	},
}

// skip lists files the scan does not read.
func skip(path string) bool {
	switch {
	case strings.HasSuffix(path, "package-lock.json"), strings.HasSuffix(path, "go.sum"):
		return true
	case strings.HasPrefix(path, "core/server/hygiene/"): // the patterns themselves
		return true
	}
	return false
}

type finding struct {
	path string
	line int
	rule string
	text string
}

func (f finding) String() string {
	return fmt.Sprintf("%s:%d: %s: %q", f.path, f.line, f.rule, f.text)
}

func scan(path string, content []byte) []finding {
	if skip(path) || bytes.IndexByte(content, 0) >= 0 {
		return nil
	}
	var out []finding
	for i, line := range strings.Split(string(content), "\n") {
		for _, r := range rules {
			allowedPath := false
			for _, p := range r.allowPaths {
				if strings.HasPrefix(path, p) {
					allowedPath = true
				}
			}
			if allowedPath {
				continue
			}
			for _, m := range r.re.FindAllStringSubmatch(line, -1) {
				hit := m[0]
				if len(m) > 1 && m[1] != "" && !strings.Contains(r.name, "host") {
					hit = m[1]
				}
				ok := false
				for _, a := range r.allowMatch {
					if hit == a {
						ok = true
					}
				}
				if !ok {
					if len(hit) > 60 {
						hit = hit[:60] + "..."
					}
					out = append(out, finding{path, i + 1, r.name, strings.TrimSpace(hit)})
				}
			}
		}
	}
	return out
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d
		}
		if d == filepath.Dir(d) {
			t.Fatal("go.mod not found")
		}
	}
}

// trackedFiles lists files in git; outside a git checkout it walks the tree.
func trackedFiles(t *testing.T, root string) []string {
	t.Helper()
	cmd := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = root
	if out, err := cmd.Output(); err == nil && len(out) > 0 {
		var files []string
		for _, f := range strings.Split(string(out), "\x00") {
			if f != "" {
				files = append(files, f)
			}
		}
		return files
	}
	var files []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "dist", "bin":
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	return files
}

func TestNoEnvironmentSpecificDetailsInTrackedFiles(t *testing.T) {
	root := repoRoot(t)
	files := trackedFiles(t, root)
	if len(files) < 20 {
		t.Fatalf("only %d files found; the scan is not looking at the repository", len(files))
	}
	var all []finding
	for _, f := range files {
		fi, err := os.Lstat(filepath.Join(root, f))
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4<<20 {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			continue
		}
		all = append(all, scan(f, b)...)
	}
	if len(all) > 0 {
		var sb strings.Builder
		for _, f := range all {
			sb.WriteString("\n  " + f.String())
		}
		t.Fatalf("environment specific details found in tracked files; move them to configuration (docs/CONFIG.md) or private notes, and use placeholders such as <public-host> in docs:%s", sb.String())
	}
}

// The scan must actually detect what it claims to, and honour its allowlist.
func TestScannerDetectsEachClassAndHonoursAllowlist(t *testing.T) {
	bad := map[string]string{
		"internal host":    "see https://comfy.app.cloud.someone.profile.aws" + ".dev/x",
		"cloud host":       "endpoint: logs.us-east-1.amazon" + "aws.com",
		"account id":       "arn:aws:iam::210987654321:role/x",
		"home dir":         "WorkingDirectory=/home/" + "alice/proj",
		"personal":         "owner: Huan" + "ji",
		"account id alone": "account 210987654321",
	}
	for name, line := range bad {
		if len(scan("docs/x.md", []byte(line))) == 0 {
			t.Errorf("%s not detected in %q", name, line)
		}
	}
	good := []struct{ path, line string }{
		{"core/server/connector/s3/s3.go", `"s3." + region + ".amazon` + `aws.com"`},
		{"core/server/httpapi/albjwt.go", "keys at public-keys.auth.elb.<r>.amazon" + "aws.com"},
		{"docs/x.md", "arn:aws:elasticloadbalancing:us-west-2:123456789012:loadbalancer/app/n/1"},
		{"docs/x.md", "WorkingDirectory=<repo> and /home/<user>/x and timestamp 1766712345678 and sha 0123456789abcdef0123"},
		{"core/server/hygiene/hygiene_test.go", "huan" + "ji"},
		{"package-lock.json", "huan" + "ji"},
	}
	for _, g := range good {
		if f := scan(g.path, []byte(g.line)); len(f) > 0 {
			t.Errorf("false positive in %s %q: %v", g.path, g.line, f)
		}
	}
	if f := scan("docs/x.md", []byte("a\nb\nhost x.aws"+".dev")); len(f) != 1 || f[0].line != 3 {
		t.Errorf("line numbers: %v", f)
	}
	if f := scan("img.bin", []byte("x\x00/home/"+"alice")); len(f) != 0 {
		t.Error("binary files must be skipped")
	}
}
