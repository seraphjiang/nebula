package secscan

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"nebula.dev/nebula/core/server/semver"
)

//go:embed advisories.json
var embeddedAdvisories []byte

// Advisory is one entry of the offline advisory file (format version 1). A package is affected in a range when
// introduced <= version < fixed ("" fixed means no fix is known, "" or "0" introduced means from the start).
type Advisory struct {
	ID        string     `json:"id"`
	Aliases   []string   `json:"aliases,omitempty"`
	Ecosystem string     `json:"ecosystem"` // "go" or "npm"
	Package   string     `json:"package"`
	Ranges    []AdvRange `json:"ranges"`
	Severity  string     `json:"severity"`
	Summary   string     `json:"summary"`
	URL       string     `json:"url,omitempty"`
}

type AdvRange struct {
	Introduced string `json:"introduced,omitempty"`
	Fixed      string `json:"fixed,omitempty"`
}

// AdvisoryDB is the parsed advisory file.
type AdvisoryDB struct {
	Version    int        `json:"version"`
	Updated    string     `json:"updated"`
	Source     string     `json:"source"`
	Advisories []Advisory `json:"advisories"`
}

// LoadAdvisories reads the embedded seed and, when path is not empty, merges the file. A malformed file is an error:
// a scanner that silently ignores its data would report a clean result it did not earn.
func LoadAdvisories(path string) (*AdvisoryDB, error) {
	db := &AdvisoryDB{}
	if err := json.Unmarshal(embeddedAdvisories, db); err != nil {
		return nil, fmt.Errorf("embedded advisories: %w", err)
	}
	if path == "" {
		return db, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var extra AdvisoryDB
	if err := json.Unmarshal(b, &extra); err != nil {
		return nil, fmt.Errorf("advisories %s: %w", path, err)
	}
	if extra.Version != 1 {
		return nil, fmt.Errorf("advisories %s: unsupported format version %d", path, extra.Version)
	}
	for _, a := range extra.Advisories {
		if a.ID == "" || a.Package == "" || (a.Ecosystem != "go" && a.Ecosystem != "npm") {
			return nil, fmt.Errorf("advisories %s: entry %q needs id, package and ecosystem go|npm", path, a.ID)
		}
	}
	db.Advisories = append(db.Advisories, extra.Advisories...)
	if extra.Updated > db.Updated {
		db.Updated = extra.Updated
	}
	return db, nil
}

func normVersion(v string) string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.Index(v, "+"); i >= 0 {
		v = v[:i] // +incompatible and build metadata
	}
	return v
}

func affected(a Advisory, version string) bool {
	v := normVersion(version)
	if _, err := semver.Parse(v); err != nil {
		return false
	}
	for _, r := range a.Ranges {
		in := normVersion(r.Introduced)
		if in != "" && in != "0" && semver.CompareStrings(v, in) < 0 {
			continue
		}
		if f := normVersion(r.Fixed); f != "" && semver.CompareStrings(v, f) >= 0 {
			continue
		}
		return true
	}
	return false
}

func (db *AdvisoryDB) match(eco, pkg, version string) []Advisory {
	if db == nil {
		return nil
	}
	var out []Advisory
	for _, a := range db.Advisories {
		if a.Ecosystem == eco && a.Package == pkg && affected(a, version) {
			out = append(out, a)
		}
	}
	return out
}

var depRules = []Rule{
	{ID: "DEP-VULN", Severity: High, Category: "dependencies", Message: "dependency version has a known advisory (offline advisory file)", Fix: "Upgrade to the fixed version, rebuild, and republish; revoke versions built with the vulnerable one."},
	{ID: "DEP-GO-NOSUM", Severity: High, Category: "supply-chain", Message: "go.mod requires a module version that go.sum has no hash for", Fix: "Run go mod tidy and commit go.sum."},
	{ID: "DEP-GO-SUM-CONFLICT", Severity: Critical, Category: "supply-chain", Message: "go.sum lists two different hashes for one module version", Fix: "Investigate: the same version must always have the same bytes."},
	{ID: "DEP-GO-PSEUDO", Severity: Low, Category: "supply-chain", Message: "dependency pinned to a pseudo-version (an untagged commit)", Fix: "Prefer a tagged release."},
	{ID: "DEP-NPM-RESOLVED", Severity: High, Category: "supply-chain", Message: "lock entry resolves to a git, file or plain http source", Fix: "Install from the registry over https so integrity hashes apply."},
	{ID: "DEP-NPM-NOINTEGRITY", Severity: Medium, Category: "supply-chain", Message: "lock entry has no integrity hash", Fix: "Regenerate the lock file."},
	{ID: "DEP-NPM-SCRIPT", Severity: Low, Category: "supply-chain", Message: "package runs an install script", Fix: "Review the script; install with --ignore-scripts where possible."},
	{ID: "DEP-NPM-REGISTRY", Severity: Info, Category: "supply-chain", Message: "lock entry resolves outside registry.npmjs.org", Fix: "Fine for a private registry; confirm it is intended."},
	{ID: "DEP-NPM-RANGE", Severity: Medium, Category: "supply-chain", Message: "package.json depends on latest, *, a git URL or a tarball URL", Fix: "Pin a version range and let the lock file hold the exact version."},
	{ID: "DEP-NPM-NOLOCK", Severity: Medium, Category: "supply-chain", Message: "package.json has dependencies and there is no package-lock.json next to it", Fix: "Commit a lock file."},
}

func depFinding(id string, sev Severity, file, msg, snippet string) Finding {
	var r Rule
	for _, x := range depRules {
		if x.ID == id {
			r = x
		}
	}
	if sev < 0 {
		sev = r.Severity
	}
	if msg == "" {
		msg = r.Message
	}
	return Finding{Rule: id, Severity: sev, Category: r.Category, File: file, Message: msg, Fix: r.Fix, Snippet: snippet, Fingerprint: fingerprint(id, file, snippet)}
}

func advSeverity(a Advisory) Severity {
	s, err := ParseSeverity(a.Severity)
	if err != nil {
		return High
	}
	return s
}

var goReq = regexp.MustCompile(`^\s*(?:require\s+)?([A-Za-z0-9._~/-]+\.[A-Za-z0-9._~/-]+)\s+(v[0-9][^\s]*)`)

// scanGoMod checks go.mod against go.sum and the advisories.
func scanGoMod(modFile, modSrc, sumFile, sumSrc string, db *AdvisoryDB) []Finding {
	var out []Finding
	sums := map[string]map[string]bool{} // "mod ver" -> hashes ; "mod ver/go.mod" separately
	sc := bufio.NewScanner(strings.NewReader(sumSrc))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 3 {
			continue
		}
		k := f[0] + " " + f[1]
		if sums[k] == nil {
			sums[k] = map[string]bool{}
		}
		sums[k][f[2]] = true
	}
	for k, h := range sums {
		if len(h) > 1 {
			out = append(out, depFinding("DEP-GO-SUM-CONFLICT", -1, sumFile, "", k))
		}
	}
	inReq, inReplace := false, false
	sc = bufio.NewScanner(strings.NewReader(modSrc))
	line := 0
	for sc.Scan() {
		line++
		t := strings.TrimSpace(sc.Text())
		switch {
		case t == "require (":
			inReq = true
			continue
		case t == "replace (":
			inReplace = true
			continue
		case t == ")":
			inReq, inReplace = false, false
			continue
		}
		if strings.HasPrefix(t, "replace ") || inReplace && strings.Contains(t, "=>") {
			f := out
			x := depFinding("DEP-GO-REPLACE", Medium, modFile, "go.mod replace directive redirects a module", t)
			x.Rule = "GO-REPLACE"
			x.Category = "supply-chain"
			x.Fix = "Replace points builds at code that is not the checked module; justify in the allowlist."
			x.Line = line
			x.Fingerprint = fingerprint("GO-REPLACE", modFile, t)
			out = append(f, x)
			continue
		}
		if !(inReq || strings.HasPrefix(t, "require ")) {
			continue
		}
		m := goReq.FindStringSubmatch(t)
		if m == nil {
			continue
		}
		mod, ver := m[1], m[2]
		if sums[mod+" "+ver] == nil {
			x := depFinding("DEP-GO-NOSUM", -1, modFile, "", mod+" "+ver)
			x.Line = line
			out = append(out, x)
		}
		if regexp.MustCompile(`-\d{14}-[0-9a-f]{12}$`).MatchString(ver) {
			x := depFinding("DEP-GO-PSEUDO", -1, modFile, "", mod+" "+ver)
			x.Line = line
			out = append(out, x)
		}
		for _, a := range db.match("go", mod, ver) {
			x := depFinding("DEP-VULN", advSeverity(a), modFile, a.ID+": "+a.Summary+" ("+mod+" "+ver+")", mod+" "+ver+" "+a.ID)
			x.Line = line
			out = append(out, x)
		}
	}
	return out
}

type lockEntry struct {
	Version          string `json:"version"`
	Resolved         string `json:"resolved"`
	Integrity        string `json:"integrity"`
	HasInstallScript bool   `json:"hasInstallScript"`
	Link             bool   `json:"link"`
	Name             string `json:"name"`
}

// scanPackageLock checks a lockfileVersion 2/3 file (and the legacy "dependencies" tree of version 1).
func scanPackageLock(file, src string, db *AdvisoryDB) []Finding {
	var lock struct {
		Packages     map[string]lockEntry `json:"packages"`
		Dependencies map[string]lockEntry `json:"dependencies"`
	}
	if err := json.Unmarshal([]byte(src), &lock); err != nil {
		return []Finding{depFinding("DEP-NPM-RESOLVED", Low, file, "package-lock.json does not parse: "+clip(err.Error()), "")}
	}
	entries := map[string]lockEntry{}
	for k, e := range lock.Packages {
		if k == "" || e.Link {
			continue
		}
		name := e.Name
		if i := strings.LastIndex(k, "node_modules/"); i >= 0 {
			name = k[i+len("node_modules/"):]
		} else if name == "" {
			continue // a workspace member
		}
		entries[name+"@"+e.Version+"\x00"+k] = e
	}
	for n, e := range lock.Dependencies {
		entries[n+"@"+e.Version+"\x00"+n] = e
	}
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []Finding
	for _, k := range keys {
		e := entries[k]
		nv := strings.SplitN(k, "\x00", 2)[0]
		name := nv[:strings.LastIndex(nv, "@")]
		res := strings.ToLower(e.Resolved)
		switch {
		case res == "":
		case strings.HasPrefix(res, "git") || strings.HasPrefix(res, "http://") || strings.HasPrefix(res, "file:") || strings.HasPrefix(res, "github:"):
			out = append(out, depFinding("DEP-NPM-RESOLVED", -1, file, "", nv+" "+clip(e.Resolved)))
		case !strings.HasPrefix(res, "https://registry.npmjs.org/"):
			out = append(out, depFinding("DEP-NPM-REGISTRY", -1, file, "", nv+" "+clip(e.Resolved)))
		}
		if e.Resolved != "" && e.Integrity == "" {
			out = append(out, depFinding("DEP-NPM-NOINTEGRITY", -1, file, "", nv))
		}
		if e.HasInstallScript {
			out = append(out, depFinding("DEP-NPM-SCRIPT", -1, file, "", nv))
		}
		for _, a := range db.match("npm", name, e.Version) {
			out = append(out, depFinding("DEP-VULN", advSeverity(a), file, a.ID+": "+a.Summary+" ("+nv+")", nv+" "+a.ID))
		}
	}
	return out
}

// scanPackageJSON flags unpinned or non-registry dependency specifiers.
func scanPackageJSON(file, src string, hasLock bool) []Finding {
	var pj struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
		Optional        map[string]string `json:"optionalDependencies"`
	}
	if json.Unmarshal([]byte(src), &pj) != nil {
		return nil
	}
	var out []Finding
	n := 0
	for _, set := range []map[string]string{pj.Dependencies, pj.DevDependencies, pj.Optional} {
		for name, spec := range set {
			n++
			s := strings.ToLower(strings.TrimSpace(spec))
			if s == "latest" || s == "*" || s == "" || strings.Contains(s, "://") || strings.HasPrefix(s, "git") || strings.HasPrefix(s, "github:") || strings.HasPrefix(s, "file:") && false {
				out = append(out, depFinding("DEP-NPM-RANGE", -1, file, "", name+": "+spec))
			}
		}
	}
	if n > 0 && !hasLock {
		out = append(out, depFinding("DEP-NPM-NOLOCK", -1, file, "", ""))
	}
	return out
}
