// Package redact is the one redaction library for every sink of Nebula itself (ADR 0008, docs/OBSERVABILITY-E2E.md section 5):
// logs, trace attributes, audit text, telemetry, journeys, agent egress and the debug ring. Values reach a sink only through an
// Engine. The floor rules (credentials) are not configurable and not allow-listable; every failure (panic, budget, oversize,
// unknown type) drops the value instead of writing it (fail closed). RE2 only, no dependencies.
package redact

import (
	"regexp"
	"strings"
	"sync/atomic"
)

// MarkEgress is the replacement text the agent egress sink has always used; other sinks use "[redacted:<class>]".
const MarkEgress = "[redacted]"

// markTpl stands for the replacement text inside the floor templates.
const markTpl = "\x01M\x01"

type floorPattern struct {
	re   *regexp.Regexp
	repl string // expand template; ${1} keeps a leading group such as the key name
	// shape is false only for the loose rule ("auth: <word>") that reads ordinary sentences such as "proxy auth: not set" as an
	// assignment. FloorShapes (log messages, which are constant text) skips it; attributes and prompts get every rule.
	shape bool
	trig  []string // see floorTriggers
}

const secretWords = `password|passwd|passphrase|pass|pwd|secret|token|api[_\-]?key|apikey|authorization|credential|private[_\-]?key|cookie|session`

// floorPatterns match credentials that must never be written anywhere (any mode, any sink). The list is the one that lived in
// agent/egress.go, moved unchanged (golden tests in testdata/golden_egress.json prove it). It is about recognizable credential
// shapes, not about sensitive data in general (that is the pattern rule set and the AI gateway data classes).
var floorPatterns = []floorPattern{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`), markTpl, true, nil},
	{regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=\-]{8,}`), markTpl, true, nil},
	{regexp.MustCompile(`(?i)\bBasic\s+[A-Za-z0-9+/=]{12,}`), markTpl, true, nil},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]*`), markTpl, true, nil},  // JWT
	{regexp.MustCompile(`\b(?:sk|pk|rk)-[A-Za-z0-9_\-]{16,}`), markTpl, true, nil},                            // vendor style API keys
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`), markTpl, true, nil},                                 // AWS access key id
	{regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`), markTpl, true, nil}, // GitHub
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9\-]{10,}`), markTpl, true, nil},                               // Slack
	{regexp.MustCompile(`\bnbl_[A-Za-z0-9_\-]{12,}`), markTpl, true, nil},                                     // Nebula tokens
	{regexp.MustCompile(`\bnbsi_[A-Za-z0-9_\-]+(?:\.[A-Za-z0-9_\-]*){0,2}`), markTpl, true, nil},              // Nebula service identity credentials (X35.3b): kid.claims.secret, all of it
	// R60-06: more vendor tokens, key names with a prefix word, command line flags
	{regexp.MustCompile(`\b(?:sk|pk|rk)_(?:live|test)_[A-Za-z0-9]{10,}`), markTpl, true, nil}, // Stripe
	{regexp.MustCompile(`\bglpat-[A-Za-z0-9_\-]{20,}`), markTpl, true, nil},                   // GitLab
	{regexp.MustCompile(`\bnpm_[A-Za-z0-9]{30,}`), markTpl, true, nil},                        // npm
	{regexp.MustCompile(`\bAIza[A-Za-z0-9_\-]{30,}`), markTpl, true, nil},                     // Google API key
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]*(?:accountkey|accesskey|access[_\-]key|encryption[_\-]?key|signing[_\-]?key|hmac[_\-]?key|master[_\-]?key|secret[_\-]?key|auth[_\-]?key)["']?\s*[:=]\s*["']?)[^\s"',;&}\[]{3,}`), "${1}" + markTpl, true, nil},
	{regexp.MustCompile(`(?i)((?:^|[\s=("'])--?(?:password|passwd|pass|pwd|token|secret|api[_\-]?key|apikey|auth[_\-]?token|access[_\-]?token)[ \t]+)[^\s\-][^\s]*`), "${1}" + markTpl, true, nil},
	// R48-12: the whole Authorization / Proxy-Authorization header value (Digest and Negotiate values hold spaces, commas and quotes).
	{regexp.MustCompile(`(?i)\b((?:proxy-)?authorization\s*:[ \t]*)[^\r\n]+`), "${1}" + markTpl, true, nil},
	{regexp.MustCompile(`(?i)("(?:proxy-)?authorization"\s*:\s*")(?:[^"\\]|\\.)*"`), "${1}" + markTpl + `"`, true, nil},
	// R47-03: whole Cookie / Set-Cookie header lines and JSON header members (values hold spaces and semicolons).
	{regexp.MustCompile(`(?i)\b((?:set-)?cookie\s*:[ \t]*)[^\r\n"]+`), "${1}" + markTpl, true, nil},
	{regexp.MustCompile(`(?i)("(?:set-)?cookie"\s*:\s*")[^"]*"`), "${1}" + markTpl + `"`, true, nil},
	// quoted values may contain spaces: take everything up to the closing quote
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]*(?:` + secretWords + `)[A-Za-z0-9_.\-]*["']?\s*[:=]\s*)(?:"(?:[^"\\\r\n]|\\.)*"|'(?:[^'\\\r\n]|\\.)*')`), `${1}"` + markTpl + `"`, true, nil},
	// JSON text inside a JSON string (escaped quotes): the value ends at the next escaped quote (found by the canary sweep, X43.5)
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]*(?:` + secretWords + `)[A-Za-z0-9_.\-]*\\+"\s*:\s*\\+")(?:[^\\"]|\\[^"])*\\+"`), "${1}" + markTpl + `\"`, true, nil},
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]*(?:` + secretWords + `)[A-Za-z0-9_.\-]*["']?\s*[:=]\s*["']?)[^\s"',;&}\[][^\s"',;&}]{2,}`), "${1}" + markTpl, true, nil},
	// short generic names need a word boundary (auth, sid) or a long high entropy value (key)
	{regexp.MustCompile(`(?i)(\b(?:auth|sid)["']?\s*[:=]\s*["']?)[^\s"',;&}\[][^\s"',;&}]{2,}`), "${1}" + markTpl, false, nil},
	{regexp.MustCompile(`(?i)(\bkey["']?\s*[:=]\s*["']?)[A-Za-z0-9+/_\-]{20,}`), "${1}" + markTpl, true, nil},
	// OAuth style callback parameters
	{regexp.MustCompile(`(?i)([?&](?:code|state|sid|session[_\-]?id)=)[^\s&"'#]+`), "${1}" + markTpl, true, nil},
	// a 40 character base64 string close to the word "secret" (AWS secret access key)
	{regexp.MustCompile(`(?i)(secret[^\r\n]{0,40}?[\s:="']+)[A-Za-z0-9/+]{40}\b`), "${1}" + markTpl, true, nil},
	{regexp.MustCompile(`(?i)(://[^/\s:@]*:)[^@\s/\[][^\s/]{2,}@`), "${1}" + markTpl + "@", true, nil}, // password inside a URL
	// S-078: AWS request signatures and session tokens echoed by a signature error or a presigned URL
	{regexp.MustCompile(`(?i)(\b(?:x-amz-signature|x-amz-security-token|signature)\s*=\s*)[^\s&"',;]{12,}`), "${1}" + markTpl, true, nil},
	// S-078: the go-sql-driver (MySQL) DSN has no scheme: user:password@tcp(host:3306)/db
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]+:)[^\s@/()]{2,}(@(?:tcp|tcp4|tcp6|udp|unix)\()`), "${1}" + markTpl + "${2}", true, nil},
}

// Floor removes credential shaped text from s with mark as the replacement and returns the cleaned text and the number of
// replacements. Shape based and best effort: it cannot know a secret it does not recognize.
func Floor(s, mark string) (string, int) { return floor(s, mark, false) }

// FloorShapes is Floor without the loose "auth: <word>" rule; used for log messages, which are constant text where a phrase
// such as "proxy auth: not set" must stay readable. Every other rule applies, so a secret concatenated into a message is masked.
func FloorShapes(s, mark string) (string, int) { return floor(s, mark, true) }

// floorTriggers: a pattern can only match when one of its trigger words occurs (lower case, found with strings.Contains in a
// lower cased copy). A text with none of them (most log values) costs a handful of substring scans instead of 25 regex passes
// (R60-05). Keyed by a distinctive part of the pattern source; init checks that every pattern has one.
var floorTriggers = []struct {
	key  string
	trig []string
}{
	{"PRIVATE KEY-----", []string{"-----begin"}},
	{"Bearer", []string{"bearer"}},
	{"Basic", []string{"basic"}},
	{"eyJ", []string{"eyj"}},
	{`(?:sk|pk|rk)-`, []string{"sk-", "pk-", "rk-"}},
	{"AKIA|ASIA", []string{"akia", "asia"}},
	{"github_pat_", []string{"gh", "github_pat_"}},
	{"xox", []string{"xox"}},
	{"nbl_", []string{"nbl_"}},
	{"nbsi_", []string{"nbsi_"}},
	{"_(?:live|test)_", []string{"_live_", "_test_"}},
	{"glpat-", []string{"glpat-"}},
	{"npm_", []string{"npm_"}},
	{"AIza", []string{"aiza"}},
	{"accountkey", []string{"key"}},
	{"password|passwd|pass|pwd|token", []string{"-"}}, // one or two dashes: `-password x` is the Go flag style
	{"authorization", []string{"authorization"}},
	{"cookie", []string{"cookie"}},
	{"(?:auth|sid)", []string{"auth", "sid"}},
	{`(\bkey`, []string{"key"}},
	{"(?:code|state|sid|session", []string{"code=", "state=", "sid=", "session"}},
	{"(secret[^", []string{"secret"}},
	{"(://[^/", []string{"://"}},
	{"x-amz-signature", []string{"signature", "x-amz-security"}},
	{"(?:tcp|tcp4", []string{"@tcp", "@udp", "@unix"}},
}

var secretTrig = []string{"pass", "pwd", "secret", "token", "api", "key", "authorization", "credential", "private", "cookie", "session"}

func init() {
	for i := range floorPatterns {
		src := floorPatterns[i].re.String()
		if strings.Contains(src, "(?:"+secretWords+")") {
			floorPatterns[i].trig = secretTrig
			continue
		}
		for _, t := range floorTriggers {
			if strings.Contains(src, t.key) {
				floorPatterns[i].trig = t.trig
				break
			}
		}
		if floorPatterns[i].trig == nil {
			panic("redact: floor pattern without trigger: " + src)
		}
	}
}

func hasAny(low string, trig []string) bool {
	for _, t := range trig {
		if strings.Contains(low, t) {
			return true
		}
	}
	return false
}

func floor(s, mark string, shapesOnly bool) (string, int) {
	return floorWith(floorPatterns, s, mark, shapesOnly)
}

// gatesOff and capsOff switch the optimizations off for the differential tests (the result must be identical with them on).
var gatesOff, capsOff atomic.Bool

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func floorWith(patterns []floorPattern, s, mark string, shapesOnly bool) (string, int) {
	n := 0
	// The triggers are lower case ASCII words. They are a necessary condition only for ASCII text: Go's (?i) also folds U+017F
	// (long s) to s, which strings.ToLower does not, so any non ASCII text runs every rule (R61-01).
	prefilter := isASCII(s) && !gatesOff.Load()
	low := strings.ToLower(s)
	for _, p := range patterns {
		if shapesOnly && !p.shape {
			continue
		}
		if prefilter && !hasAny(low, p.trig) {
			continue
		}
		idx := p.re.FindAllStringSubmatchIndex(s, -1)
		if len(idx) == 0 {
			continue
		}
		repl := strings.ReplaceAll(p.repl, markTpl, mark)
		var b []byte
		last := 0
		changed := false
		for _, m := range idx {
			b = append(b, s[last:m[0]]...)
			start := len(b)
			b = p.re.ExpandString(b, repl, s, m)
			if string(b[start:]) != s[m[0]:m[1]] { // already redacted text is left alone and not counted again
				n++
				changed = true
			}
			last = m[1]
		}
		if changed {
			b = append(b, s[last:]...)
			s = string(b)
			low = strings.ToLower(s)
			prefilter = prefilter && isASCII(s) // a mask never adds non ASCII text, but a replacement mark might
		}
	}
	return s, n
}

// ---- journey rules (moved from core/server/journey/redact.go, behavior unchanged) ----

// bannedNames are never recorded as a parameter, whatever is registered (REPLAY.md 2.4).
var bannedNames = []string{"token", "access_token", "id_token", "code", "state", "secret", "password", "pass", "key", "apikey",
	"auth", "session", "cookie", "sig", "signature", "jwt", "bearer", "authorization"}

// BannedName reports whether a journey parameter name is never recordable: the whole name or a word inside it, case
// insensitive, or one of a few secret fragments anywhere in it.
func BannedName(n string) bool {
	l := strings.ToLower(n)
	for _, b := range bannedNames {
		if l == b {
			return true
		}
	}
	for _, part := range strings.FieldsFunc(l, func(r rune) bool { return r == '_' || r == '-' || r == '.' }) {
		for _, b := range bannedNames {
			if part == b {
				return true
			}
		}
	}
	for _, sub := range []string{"token", "secret", "passw", "apikey", "cookie", "bearer", "authoriz", "jwt", "session"} {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}

var (
	reBearer = regexp.MustCompile(`(?i)bearer\s+[a-z0-9._~+/=-]{8,}`)
	reJWT    = regexp.MustCompile(`eyJ[a-zA-Z0-9_-]{8,}\.[a-zA-Z0-9_-]{8,}\.[a-zA-Z0-9_-]*`)
	reAWS    = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	reLong   = regexp.MustCompile(`[A-Za-z0-9+/_=-]{33,}`)
	reHex    = regexp.MustCompile(`(?i)[0-9a-f]{32,}`)
	reEmailJ = regexp.MustCompile(`[^\s@/]+@[^\s@/]+\.[A-Za-z]{2,}`)
	reKey    = regexp.MustCompile(`(?i)(nbl_[a-z0-9]{8,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|\b(?:sk|pk|ghp|gho|xox[bap])[-_][A-Za-z0-9_-]{16,})`)
	reDigits = regexp.MustCompile(`\d[\d -]{11,22}\d`)
)

// LooksSecret reports whether a value has the shape of a credential, an email address or a card number (the journey sink
// drops such text whole).
func LooksSecret(s string) bool {
	if reBearer.MatchString(s) || reJWT.MatchString(s) || reAWS.MatchString(s) || reLong.MatchString(s) || reHex.MatchString(s) ||
		reEmailJ.MatchString(s) || reKey.MatchString(s) {
		return true
	}
	for _, m := range reDigits.FindAllString(s, -1) {
		if Luhn(m) {
			return true
		}
	}
	return false
}

// Luhn reports whether the digits in s (13 to 19 of them, other characters ignored) pass the Luhn check.
func Luhn(s string) bool {
	var digits []int
	for _, r := range s {
		if r >= '0' && r <= '9' {
			digits = append(digits, int(r-'0'))
		}
	}
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum, alt := 0, false
	for i := len(digits) - 1; i >= 0; i-- {
		d := digits[i]
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return sum%10 == 0
}

// CredentialMark replaces credential shaped text in Credentials.
const CredentialMark = "[redacted]"

// Credentials removes credential shaped text only (the floor): connection strings and DSNs with a password, basic-auth URLs, tokens,
// Authorization headers, key ids and signatures. It keeps addresses and names, so an administrator or an operator still gets a useful
// error. It is the rule set for connector error text in every mode of the query path (S-078, R63-01).
func Credentials(s string) string {
	out, _ := Floor(s, CredentialMark)
	return out
}
