// Package redact is the one redaction library for every sink of Nebula itself (ADR 0008, docs/OBSERVABILITY-E2E.md section 5):
// logs, trace attributes, audit text, telemetry, journeys, agent egress and the debug ring. Values reach a sink only through an
// Engine. The floor rules (credentials) are not configurable and not allow-listable; every failure (panic, budget, oversize,
// unknown type) drops the value instead of writing it (fail closed). RE2 only, no dependencies.
package redact

import (
	"regexp"
	"strings"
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
}

const secretWords = `password|passwd|passphrase|pass|pwd|secret|token|api[_\-]?key|apikey|authorization|credential|private[_\-]?key|cookie|session`

// floorPatterns match credentials that must never be written anywhere (any mode, any sink). The list is the one that lived in
// agent/egress.go, moved unchanged (golden tests in testdata/golden_egress.json prove it). It is about recognizable credential
// shapes, not about sensitive data in general (that is the pattern rule set and the AI gateway data classes).
var floorPatterns = []floorPattern{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`), markTpl, true},
	{regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=\-]{8,}`), markTpl, true},
	{regexp.MustCompile(`(?i)\bBasic\s+[A-Za-z0-9+/=]{12,}`), markTpl, true},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]*`), markTpl, true},  // JWT
	{regexp.MustCompile(`\b(?:sk|pk|rk)-[A-Za-z0-9_\-]{16,}`), markTpl, true},                            // vendor style API keys
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`), markTpl, true},                                 // AWS access key id
	{regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`), markTpl, true}, // GitHub
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9\-]{10,}`), markTpl, true},                               // Slack
	{regexp.MustCompile(`\bnbl_[A-Za-z0-9_\-]{12,}`), markTpl, true},                                     // Nebula tokens
	// R48-12: the whole Authorization / Proxy-Authorization header value (Digest and Negotiate values hold spaces, commas and quotes).
	{regexp.MustCompile(`(?i)\b((?:proxy-)?authorization\s*:[ \t]*)[^\r\n]+`), "${1}" + markTpl, true},
	{regexp.MustCompile(`(?i)("(?:proxy-)?authorization"\s*:\s*")(?:[^"\\]|\\.)*"`), "${1}" + markTpl + `"`, true},
	// R47-03: whole Cookie / Set-Cookie header lines and JSON header members (values hold spaces and semicolons).
	{regexp.MustCompile(`(?i)\b((?:set-)?cookie\s*:[ \t]*)[^\r\n"]+`), "${1}" + markTpl, true},
	{regexp.MustCompile(`(?i)("(?:set-)?cookie"\s*:\s*")[^"]*"`), "${1}" + markTpl + `"`, true},
	// quoted values may contain spaces: take everything up to the closing quote
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]*(?:` + secretWords + `)[A-Za-z0-9_.\-]*["']?\s*[:=]\s*)(?:"[^"\r\n]*"|'[^'\r\n]*')`), `${1}"` + markTpl + `"`, true},
	// JSON text inside a JSON string (escaped quotes): the value ends at the next escaped quote (found by the canary sweep, X43.5)
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]*(?:` + secretWords + `)[A-Za-z0-9_.\-]*\\+"\s*:\s*\\+")(?:[^\\"]|\\[^"])*\\+"`), "${1}" + markTpl + `\"`, true},
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]*(?:` + secretWords + `)[A-Za-z0-9_.\-]*["']?\s*[:=]\s*["']?)[^\s"',;&}\[][^\s"',;&}]{2,}`), "${1}" + markTpl, true},
	// short generic names need a word boundary (auth, sid) or a long high entropy value (key)
	{regexp.MustCompile(`(?i)(\b(?:auth|sid)["']?\s*[:=]\s*["']?)[^\s"',;&}\[][^\s"',;&}]{2,}`), "${1}" + markTpl, false},
	{regexp.MustCompile(`(?i)(\bkey["']?\s*[:=]\s*["']?)[A-Za-z0-9+/_\-]{20,}`), "${1}" + markTpl, true},
	// OAuth style callback parameters
	{regexp.MustCompile(`(?i)([?&](?:code|state|sid|session[_\-]?id)=)[^\s&"'#]+`), "${1}" + markTpl, true},
	// a 40 character base64 string close to the word "secret" (AWS secret access key)
	{regexp.MustCompile(`(?i)(secret[^\r\n]{0,40}?[\s:="']+)[A-Za-z0-9/+]{40}\b`), "${1}" + markTpl, true},
	{regexp.MustCompile(`(?i)(://[^/\s:@]*:)[^@\s/\[][^@\s/]{2,}@`), "${1}" + markTpl + "@", true}, // password inside a URL
}

// Floor removes credential shaped text from s with mark as the replacement and returns the cleaned text and the number of
// replacements. Shape based and best effort: it cannot know a secret it does not recognize.
func Floor(s, mark string) (string, int) { return floor(s, mark, false) }

// FloorShapes is Floor without the loose "auth: <word>" rule; used for log messages, which are constant text where a phrase
// such as "proxy auth: not set" must stay readable. Every other rule applies, so a secret concatenated into a message is masked.
func FloorShapes(s, mark string) (string, int) { return floor(s, mark, true) }

func floor(s, mark string, shapesOnly bool) (string, int) {
	n := 0
	for _, p := range floorPatterns {
		if shapesOnly && !p.shape {
			continue
		}
		repl := strings.ReplaceAll(p.repl, markTpl, mark)
		s = p.re.ReplaceAllStringFunc(s, func(m string) string {
			r := p.re.ReplaceAllString(m, repl)
			if r != m { // already redacted text is left alone and not counted again
				n++
			}
			return r
		})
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
