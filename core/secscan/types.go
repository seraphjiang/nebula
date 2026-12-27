// Package secscan is Nebula's static security scanner (X29.2). It reads extension manifests, JavaScript and CSS
// bundles, Go source and dependency lists and reports findings with a severity, a stable rule id and a fix hint.
// It needs no network: dependency checks use go.sum, package-lock.json and an advisory file (embedded or supplied).
//
// The scanner is one input of a defence in depth, not a proof: it is a regex and AST screen that finds the
// patterns docs/ISOLATION.md and docs/SECURITY-SCANNING.md name. A clean scan never means "safe"; a high finding
// blocks admission unless an operator allowlist entry with a justification covers it.
package secscan

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// Severity orders findings. Admission blocks on High and above and warns on Medium.
type Severity int

const (
	Info Severity = iota
	Low
	Medium
	High
	Critical
)

var sevNames = [...]string{"info", "low", "medium", "high", "critical"}

func (s Severity) String() string {
	if s < 0 || int(s) >= len(sevNames) {
		return "unknown"
	}
	return sevNames[s]
}

func (s Severity) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

func (s *Severity) UnmarshalText(b []byte) error {
	v, err := ParseSeverity(string(b))
	*s = v
	return err
}

// ParseSeverity accepts the lower case names.
func ParseSeverity(v string) (Severity, error) {
	for i, n := range sevNames {
		if strings.EqualFold(n, strings.TrimSpace(v)) {
			return Severity(i), nil
		}
	}
	return Info, fmt.Errorf("unknown severity %q (info, low, medium, high, critical)", v)
}

// Finding is one result. Snippet is a short excerpt (never a secret in clear: the secret rules mask it).
type Finding struct {
	Rule        string   `json:"rule"`
	Severity    Severity `json:"severity"`
	Category    string   `json:"category"`
	File        string   `json:"file"`
	Line        int      `json:"line,omitempty"`
	Column      int      `json:"column,omitempty"`
	Message     string   `json:"message"`
	Fix         string   `json:"fix,omitempty"`
	Snippet     string   `json:"snippet,omitempty"`
	Fingerprint string   `json:"fingerprint"`
	// Allowlisted is set when an allowlist entry covers the finding; Justification is that entry's reason.
	Allowlisted   bool   `json:"allowlisted,omitempty"`
	Justification string `json:"justification,omitempty"`
}

// Report is the result of one scan.
type Report struct {
	Tool         string    `json:"tool"`
	RulesVersion string    `json:"rulesVersion"`
	Target       string    `json:"target"`
	Files        int       `json:"files"`
	Findings     []Finding `json:"findings"`
	// Warnings are problems with the scan itself (an unreadable file, a stale or expired allowlist entry).
	Warnings []string `json:"warnings,omitempty"`
}

// Counts returns the number of active (not allowlisted) findings per severity name.
func (r *Report) Counts() map[string]int {
	c := map[string]int{}
	for _, f := range r.Findings {
		if !f.Allowlisted {
			c[f.Severity.String()]++
		}
	}
	return c
}

// Max is the highest active severity, or -1 when there is none.
func (r *Report) Max() Severity {
	m := Severity(-1)
	for _, f := range r.Findings {
		if !f.Allowlisted && f.Severity > m {
			m = f.Severity
		}
	}
	return m
}

// Active returns the findings no allowlist entry covers.
func (r *Report) Active() []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if !f.Allowlisted {
			out = append(out, f)
		}
	}
	return out
}

// Fails reports whether any active finding is at or above the threshold.
func (r *Report) Fails(at Severity) bool { return r.Max() >= at }

func (r *Report) sort() {
	sort.SliceStable(r.Findings, func(i, j int) bool {
		a, b := r.Findings[i], r.Findings[j]
		if a.Severity != b.Severity {
			return a.Severity > b.Severity
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Rule < b.Rule
	})
}

func fingerprint(rule, file, snippet string) string {
	h := sha256.Sum256([]byte(rule + "\x00" + file + "\x00" + strings.Join(strings.Fields(snippet), " ")))
	return hex.EncodeToString(h[:8])
}

// lineCol converts a byte offset to a 1-based line and column.
func lineCol(src string, off int) (int, int) {
	if off > len(src) {
		off = len(src)
	}
	line, last := 1, -1
	for i := 0; i < off; i++ {
		if src[i] == '\n' {
			line++
			last = i
		}
	}
	return line, off - last
}

// snippetAt returns a single-line excerpt around [start, end), at most about 110 bytes.
func snippetAt(src string, start, end int) string {
	const pad = 36
	a, b := start-pad, end+pad
	if a < 0 {
		a = 0
	}
	if b > len(src) {
		b = len(src)
	}
	if b-a > 160 {
		b = a + 160
	}
	s := strings.Join(strings.Fields(strings.ToValidUTF8(src[a:b], "?")), " ")
	if a > 0 {
		s = "…" + s
	}
	if b < len(src) {
		s += "…"
	}
	return s
}
