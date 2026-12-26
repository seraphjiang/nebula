// Package semver is a small semantic version and range matcher (npm style ranges) used for extension
// dependencies. The TypeScript twin is packages/sdk/src/semver.ts; tests/unit/semver-parity.test.mjs runs the
// same case table against both, so they cannot drift.
//
// Supported ranges: exact ("1.2.3", "=1.2.3"), comparators (">=1.2.0 <2.0.0", "<1", ">1.2"), caret ("^1.2.3",
// "^0.2.3" is >=0.2.3 <0.3.0), tilde ("~1.2.3"), x-ranges ("1.x", "1.2.*", "*", ""), hyphen ranges
// ("1.2.3 - 2.3.4") and unions ("^1.0.0 || ^2.0.0"). Pre-release versions only satisfy a range when a comparator
// of the same major.minor.patch carries a pre-release tag (the npm rule), so "^1.0.0" never selects "2.0.0-rc.1".
package semver

import (
	"fmt"
	"strconv"
	"strings"
)

// Version is a parsed MAJOR.MINOR.PATCH[-pre][+build] version. Build metadata is ignored for precedence.
type Version struct {
	Major, Minor, Patch uint64
	Pre                 []string
}

// Parse reads a strict version. A leading "v" is accepted.
func Parse(s string) (Version, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	core, pre, hasPre := strings.Cut(s, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return Version{}, fmt.Errorf("semver: %q is not MAJOR.MINOR.PATCH", s)
	}
	var v Version
	nums := [3]*uint64{&v.Major, &v.Minor, &v.Patch}
	for i, p := range parts {
		n, err := num(p)
		if err != nil {
			return Version{}, fmt.Errorf("semver: %q: %w", s, err)
		}
		*nums[i] = n
	}
	if hasPre {
		if pre == "" {
			return Version{}, fmt.Errorf("semver: %q has an empty pre-release", s)
		}
		v.Pre = strings.Split(pre, ".")
		for _, id := range v.Pre {
			if id == "" || !alnum(id) {
				return Version{}, fmt.Errorf("semver: %q has a bad pre-release identifier", s)
			}
			if isNum(id) && len(id) > 1 && id[0] == '0' {
				return Version{}, fmt.Errorf("semver: %q has a numeric pre-release identifier with a leading zero", s)
			}
		}
	}
	return v, nil
}

func num(p string) (uint64, error) {
	if p == "" || !isNum(p) || (len(p) > 1 && p[0] == '0') {
		return 0, fmt.Errorf("%q is not a number without leading zeros", p)
	}
	return strconv.ParseUint(p, 10, 64)
}

func isNum(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func alnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-') {
			return false
		}
	}
	return true
}

func (v Version) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if len(v.Pre) > 0 {
		s += "-" + strings.Join(v.Pre, ".")
	}
	return s
}

// Compare returns -1, 0 or 1 by semver precedence.
func Compare(a, b Version) int {
	for _, p := range [][2]uint64{{a.Major, b.Major}, {a.Minor, b.Minor}, {a.Patch, b.Patch}} {
		if p[0] != p[1] {
			if p[0] < p[1] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(a.Pre) == 0 && len(b.Pre) == 0:
		return 0
	case len(a.Pre) == 0:
		return 1
	case len(b.Pre) == 0:
		return -1
	}
	for i := 0; i < len(a.Pre) && i < len(b.Pre); i++ {
		x, y := a.Pre[i], b.Pre[i]
		if x == y {
			continue
		}
		xn, yn := isNum(x), isNum(y)
		switch {
		case xn && yn:
			xv, _ := strconv.ParseUint(x, 10, 64)
			yv, _ := strconv.ParseUint(y, 10, 64)
			if xv < yv {
				return -1
			}
			return 1
		case xn:
			return -1
		case yn:
			return 1
		case x < y:
			return -1
		default:
			return 1
		}
	}
	switch {
	case len(a.Pre) < len(b.Pre):
		return -1
	case len(a.Pre) > len(b.Pre):
		return 1
	}
	return 0
}

// CompareStrings compares two version strings; unparsable input sorts before everything and equal to itself.
func CompareStrings(a, b string) int {
	va, ea := Parse(a)
	vb, eb := Parse(b)
	switch {
	case ea != nil && eb != nil:
		return strings.Compare(a, b)
	case ea != nil:
		return -1
	case eb != nil:
		return 1
	}
	return Compare(va, vb)
}

type op int

const (
	opEq op = iota
	opLt
	opLte
	opGt
	opGte
)

type comparator struct {
	op op
	v  Version
}

func (c comparator) test(v Version) bool {
	r := Compare(v, c.v)
	switch c.op {
	case opEq:
		return r == 0
	case opLt:
		return r < 0
	case opLte:
		return r <= 0
	case opGt:
		return r > 0
	default:
		return r >= 0
	}
}

// Range is a parsed range: a union of comparator sets, each set an intersection.
type Range struct {
	src  string
	sets [][]comparator
}

func (r Range) String() string { return r.src }

// ParseRange parses a range expression. The empty string and "*" match any release version.
func ParseRange(s string) (Range, error) {
	r := Range{src: strings.TrimSpace(s)}
	for _, alt := range strings.Split(r.src, "||") {
		set, err := parseSet(strings.TrimSpace(alt))
		if err != nil {
			return Range{}, fmt.Errorf("semver range %q: %w", s, err)
		}
		r.sets = append(r.sets, set)
	}
	return r, nil
}

func parseSet(s string) ([]comparator, error) {
	if s == "" {
		return nil, nil // matches everything
	}
	toks := strings.Fields(s)
	// Hyphen range: "A - B".
	if len(toks) == 3 && toks[1] == "-" {
		lo, err := partial(toks[0])
		if err != nil {
			return nil, err
		}
		hi, err := partial(toks[2])
		if err != nil {
			return nil, err
		}
		out := lo.lower()
		return append(out, hi.upperInclusive()...), nil
	}
	// Join operator tokens that were separated by a space (">= 1.2.0").
	var norm []string
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if isOp(t) && i+1 < len(toks) {
			t += toks[i+1]
			i++
		}
		norm = append(norm, t)
	}
	var out []comparator
	for _, t := range norm {
		cs, err := parseTerm(t)
		if err != nil {
			return nil, err
		}
		out = append(out, cs...)
	}
	return out, nil
}

func isOp(t string) bool {
	switch t {
	case "<", "<=", ">", ">=", "=", "^", "~":
		return true
	}
	return false
}

// pv is a partial version: missing parts are -1 (wildcards).
type pv struct {
	maj, min, pat int64
	pre           []string
}

func partial(s string) (pv, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	core, pre, hasPre := strings.Cut(s, "-")
	p := pv{-1, -1, -1, nil}
	if core == "" || core == "*" || core == "x" || core == "X" {
		if hasPre {
			return p, fmt.Errorf("%q: a pre-release needs a full version", s)
		}
		return p, nil
	}
	parts := strings.Split(core, ".")
	if len(parts) > 3 {
		return p, fmt.Errorf("%q has too many parts", s)
	}
	dst := []*int64{&p.maj, &p.min, &p.pat}
	wild := false
	for i, part := range parts {
		if part == "*" || part == "x" || part == "X" {
			wild = true
			continue
		}
		if wild {
			return p, fmt.Errorf("%q: a number follows a wildcard", s)
		}
		n, err := num(part)
		if err != nil {
			return p, fmt.Errorf("%q: %w", s, err)
		}
		*dst[i] = int64(n)
	}
	if hasPre {
		if p.pat < 0 {
			return p, fmt.Errorf("%q: a pre-release needs a full version", s)
		}
		v, err := Parse(core + "-" + pre)
		if err != nil {
			return p, err
		}
		p.pre = v.Pre
	}
	return p, nil
}

func (p pv) v(maj, min, pat int64) Version {
	return Version{Major: uint64(maj), Minor: uint64(min), Patch: uint64(pat)}
}

func (p pv) full() Version {
	return Version{Major: uint64(max(p.maj, 0)), Minor: uint64(max(p.min, 0)), Patch: uint64(max(p.pat, 0)), Pre: p.pre}
}

// lower is ">= the smallest version this partial can mean".
func (p pv) lower() []comparator {
	if p.maj < 0 {
		return nil
	}
	return []comparator{{opGte, p.full()}}
}

// upperInclusive is "<= the largest version this partial can mean" (hyphen range upper bound).
func (p pv) upperInclusive() []comparator {
	switch {
	case p.maj < 0:
		return nil
	case p.min < 0:
		return []comparator{{opLt, p.v(p.maj+1, 0, 0)}}
	case p.pat < 0:
		return []comparator{{opLt, p.v(p.maj, p.min+1, 0)}}
	}
	return []comparator{{opLte, p.full()}}
}

func parseTerm(t string) ([]comparator, error) {
	if strings.Trim(t, "^~<>=") == "" {
		return nil, fmt.Errorf("operator %q has no version", t)
	}
	switch {
	case strings.HasPrefix(t, "^"):
		p, err := partial(t[1:])
		if err != nil {
			return nil, err
		}
		return caret(p), nil
	case strings.HasPrefix(t, "~"):
		p, err := partial(strings.TrimPrefix(t[1:], ">"))
		if err != nil {
			return nil, err
		}
		return tilde(p), nil
	}
	o, rest := opEq, t
	switch {
	case strings.HasPrefix(t, ">="):
		o, rest = opGte, t[2:]
	case strings.HasPrefix(t, "<="):
		o, rest = opLte, t[2:]
	case strings.HasPrefix(t, ">"):
		o, rest = opGt, t[1:]
	case strings.HasPrefix(t, "<"):
		o, rest = opLt, t[1:]
	case strings.HasPrefix(t, "="):
		rest = t[1:]
	}
	p, err := partial(rest)
	if err != nil {
		return nil, err
	}
	return primitive(o, p), nil
}

func primitive(o op, p pv) []comparator {
	if p.maj < 0 { // any
		switch o {
		case opLt, opGt:
			return []comparator{{opLt, Version{}}} // matches nothing
		}
		return nil
	}
	full := p.min >= 0 && p.pat >= 0
	if full {
		return []comparator{{o, p.full()}}
	}
	lo := p.v(p.maj, max(p.min, 0), 0)
	var hi Version
	if p.min < 0 {
		hi = p.v(p.maj+1, 0, 0)
	} else {
		hi = p.v(p.maj, p.min+1, 0)
	}
	switch o {
	case opEq:
		return []comparator{{opGte, lo}, {opLt, hi}}
	case opGt:
		return []comparator{{opGte, hi}}
	case opGte:
		return []comparator{{opGte, lo}}
	case opLt:
		return []comparator{{opLt, lo}}
	default: // opLte
		return []comparator{{opLt, hi}}
	}
}

func caret(p pv) []comparator {
	if p.maj < 0 {
		return nil
	}
	lo := []comparator{{opGte, p.full()}}
	switch {
	case p.maj > 0 || p.min < 0:
		return append(lo, comparator{opLt, p.v(p.maj+1, 0, 0)})
	case p.min > 0 || p.pat < 0:
		return append(lo, comparator{opLt, p.v(0, p.min+1, 0)})
	}
	return append(lo, comparator{opLt, p.v(0, 0, p.pat+1)})
}

func tilde(p pv) []comparator {
	if p.maj < 0 {
		return nil
	}
	lo := []comparator{{opGte, p.full()}}
	if p.min < 0 {
		return append(lo, comparator{opLt, p.v(p.maj+1, 0, 0)})
	}
	return append(lo, comparator{opLt, p.v(p.maj, p.min+1, 0)})
}

// Test reports whether v satisfies the range.
func (r Range) Test(v Version) bool {
	for _, set := range r.sets {
		if setTest(set, v) {
			return true
		}
	}
	return false
}

func setTest(set []comparator, v Version) bool {
	for _, c := range set {
		if !c.test(v) {
			return false
		}
	}
	if len(v.Pre) == 0 {
		return true
	}
	// A pre-release only satisfies a set that names the same major.minor.patch with a pre-release tag.
	for _, c := range set {
		if len(c.v.Pre) > 0 && c.v.Major == v.Major && c.v.Minor == v.Minor && c.v.Patch == v.Patch {
			return true
		}
	}
	return false
}

// Satisfies parses both arguments and reports whether version satisfies rng.
func Satisfies(version, rng string) (bool, error) {
	v, err := Parse(version)
	if err != nil {
		return false, err
	}
	r, err := ParseRange(rng)
	if err != nil {
		return false, err
	}
	return r.Test(v), nil
}

// ValidRange reports whether s parses as a range.
func ValidRange(s string) error { _, err := ParseRange(s); return err }
