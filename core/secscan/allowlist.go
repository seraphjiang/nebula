package secscan

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

var usedMu sync.Mutex

//go:embed allowlist.default.json
var defaultAllowlist []byte

// AllowEntry covers findings. Justification is required: an entry without a real reason is refused at load time.
type AllowEntry struct {
	Rule          string `json:"rule"`                // exact rule id, or a prefix ending in * (JS-*)
	Path          string `json:"path,omitempty"`      // glob over the finding's file; * matches any characters including /
	Extension     string `json:"extension,omitempty"` // only for the scan of this extension id
	Contains      string `json:"contains,omitempty"`  // the finding's snippet must contain this text
	Fingerprint   string `json:"fingerprint,omitempty"`
	Digest        string `json:"digest,omitempty"` // sha256 of the package the entry was reviewed for (admission); the entry applies to no other bytes
	Justification string `json:"justification"`
	Owner         string `json:"owner,omitempty"`
	Expires       string `json:"expires,omitempty"` // YYYY-MM-DD; an expired entry no longer applies
	used          int
	re            *regexp.Regexp
}

// Allowlist is a set of entries.
type Allowlist struct {
	Version int          `json:"version"`
	Entries []AllowEntry `json:"entries"`
	now     func() time.Time
}

const minJustification = 20

// ParseAllowlist validates and compiles an allowlist. It reports every problem at once.
func ParseAllowlist(b []byte) (*Allowlist, error) {
	var a Allowlist
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return nil, fmt.Errorf("allowlist: %w", err)
	}
	if a.Version != 1 {
		return nil, fmt.Errorf("allowlist: version must be 1")
	}
	var problems []string
	for i := range a.Entries {
		e := &a.Entries[i]
		at := fmt.Sprintf("entry %d (%s %s)", i+1, e.Rule, e.Path)
		switch {
		case e.Rule == "" || e.Rule == "*":
			problems = append(problems, at+": rule is required and must not be a bare *")
		case e.Path == "" && e.Extension == "" && e.Fingerprint == "":
			problems = append(problems, at+": needs a path, an extension or a fingerprint (an entry for a whole rule everywhere is refused)")
		}
		if len(strings.TrimSpace(e.Justification)) < minJustification {
			problems = append(problems, at+": justification is required (at least 20 characters saying why this is safe)")
		}
		if e.Expires != "" {
			if _, err := time.Parse("2006-01-02", e.Expires); err != nil {
				problems = append(problems, at+": expires must be YYYY-MM-DD")
			}
		}
		if e.Path != "" {
			parts := strings.Split(e.Path, "*")
			for j := range parts {
				parts[j] = regexp.QuoteMeta(parts[j])
			}
			e.re = regexp.MustCompile("^" + strings.Join(parts, ".*") + "$")
		}
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("allowlist: %s", strings.Join(problems, "; "))
	}
	return &a, nil
}

// LoadAllowlist reads a file; an empty path gives an empty allowlist.
func LoadAllowlist(path string) (*Allowlist, error) {
	if path == "" {
		return &Allowlist{Version: 1}, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseAllowlist(b)
}

// DefaultAllowlist is the allowlist compiled into the binary. Its entries all name an extension id and cover the
// first-party extensions that ship with the repository; Admission applies it only to extensions from the operator's
// local catalog, never to uploads or registry packages.
func DefaultAllowlist() *Allowlist {
	a, err := ParseAllowlist(defaultAllowlist)
	if err != nil {
		panic("secscan: embedded allowlist: " + err.Error())
	}
	return a
}

// RequireDigests refuses an allowlist in which an entry does not pin the reviewed package: the admission allowlist is
// matched against attacker chosen extension ids and paths, so an entry must cover exactly the bytes someone reviewed.
func (a *Allowlist) RequireDigests() error {
	var bad []string
	for i, e := range a.Entries {
		if e.Digest == "" || len(e.Digest) != 64 {
			bad = append(bad, fmt.Sprintf("entry %d (%s %s)", i+1, e.Rule, e.Path))
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("every entry of the extension admission allowlist must carry the sha256 \"digest\" of the reviewed package (a 64 character hex string): %s", strings.Join(bad, "; "))
	}
	return nil
}

// Merge returns an allowlist with the entries of both.
func (a *Allowlist) Merge(b *Allowlist) *Allowlist {
	out := &Allowlist{Version: 1}
	for _, x := range []*Allowlist{a, b} {
		if x != nil {
			out.Entries = append(out.Entries, x.Entries...)
		}
	}
	return out
}

func ruleMatches(pat, id string) bool {
	if strings.HasSuffix(pat, "*") {
		return strings.HasPrefix(id, strings.TrimSuffix(pat, "*"))
	}
	return pat == id
}

// apply marks the findings an entry covers and returns warnings for expired entries.
func (a *Allowlist) apply(findings []Finding, extension, digest string, now time.Time) []string {
	if a == nil {
		return nil
	}
	var warn []string
	for i := range a.Entries {
		e := &a.Entries[i]
		if e.Expires != "" {
			if t, _ := time.Parse("2006-01-02", e.Expires); now.After(t.Add(24 * time.Hour)) {
				warn = append(warn, fmt.Sprintf("allowlist entry for %s %s expired on %s and no longer applies", e.Rule, e.Path, e.Expires))
				continue
			}
		}
		if e.Extension != "" && e.Extension != extension {
			continue
		}
		if e.Digest != "" && e.Digest != digest {
			continue
		}
		for j := range findings {
			f := &findings[j]
			if f.Allowlisted || !ruleMatches(e.Rule, f.Rule) {
				continue
			}
			if e.re != nil && !e.re.MatchString(f.File) {
				continue
			}
			if e.Contains != "" && !strings.Contains(f.Snippet, e.Contains) {
				continue
			}
			if e.Fingerprint != "" && e.Fingerprint != f.Fingerprint {
				continue
			}
			f.Allowlisted, f.Justification = true, e.Justification
			usedMu.Lock()
			e.used++
			usedMu.Unlock()
		}
	}
	return warn
}

// Stale lists entries that matched nothing in the scans since the allowlist was loaded.
func (a *Allowlist) Stale() []string {
	var out []string
	if a == nil {
		return out
	}
	for _, e := range a.Entries {
		if e.used == 0 {
			out = append(out, fmt.Sprintf("allowlist entry %s %s %s matched no finding (remove it)", e.Rule, e.Path, e.Extension))
		}
	}
	return out
}
