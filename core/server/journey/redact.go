package journey

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// bannedNames are never recorded as a parameter, whatever is registered (REPLAY.md 2.4). Matched case insensitively as
// the whole name or as a word inside it.
var bannedNames = []string{"token", "access_token", "id_token", "code", "state", "secret", "password", "pass", "key", "apikey",
	"auth", "session", "cookie", "sig", "signature", "jwt", "bearer", "authorization"}

func bannedName(n string) bool {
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
	reEmail  = regexp.MustCompile(`[^\s@/]+@[^\s@/]+\.[A-Za-z]{2,}`)
	reKey    = regexp.MustCompile(`(?i)(nbl_[a-z0-9]{8,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|\b(?:sk|pk|ghp|gho|xox[bap])[-_][A-Za-z0-9_-]{16,})`)
	reDigits = regexp.MustCompile(`\d[\d -]{11,22}\d`)
)

// looksSecret reports whether a value has the shape of a credential, an email address or a card number.
func looksSecret(s string) bool {
	if reBearer.MatchString(s) || reJWT.MatchString(s) || reAWS.MatchString(s) || reLong.MatchString(s) || reHex.MatchString(s) ||
		reEmail.MatchString(s) || reKey.MatchString(s) {
		return true
	}
	for _, m := range reDigits.FindAllString(s, -1) {
		if luhn(m) {
			return true
		}
	}
	return false
}

func luhn(s string) bool {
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

var (
	reIdent = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,40}$`)
	reCode  = regexp.MustCompile(`^[a-z0-9/][a-z0-9/:_.-]{0,63}$`)
	reEnum  = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,39}$`)
	// reTarget is a code: command id, route template, "nav:<extension id>", dialog id. No spaces, no free text (S-026).
	reTarget = regexp.MustCompile(`^[A-Za-z0-9/:][A-Za-z0-9/:_.-]{0,127}$`)
	reApp    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,39}$`)
	reRoute  = regexp.MustCompile(`^/[A-Za-z0-9/:_.-]{0,127}$`)
)

const redacted = "redacted"

// scrubber counts what it removed.
type scrubber struct{ dropped int }

// text keeps a short string only when it is valid UTF-8 without control characters, within max bytes and without a
// secret shape; otherwise it returns "" and counts.
func (c *scrubber) text(s string, max int) (string, bool) {
	if len(s) > max || !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) || looksSecret(s) {
		c.dropped++
		return "", false
	}
	return s, true
}

// ident keeps a name made of safe characters only.
func (c *scrubber) ident(s string) (string, bool) {
	if !reIdent.MatchString(s) || looksSecret(s) {
		c.dropped++
		return "", false
	}
	return s, true
}

// code keeps a lower case code, route template or status (the only shape allowed for expected and observed values).
func (c *scrubber) code(s string) (string, bool) {
	if !reCode.MatchString(s) || looksSecret(s) {
		c.dropped++
		return "", false
	}
	return s, true
}

// target keeps an action or expectation target only when it is a code (R48-02).
func (c *scrubber) target(s string) (string, bool) {
	if !reTarget.MatchString(s) || looksSecret(s) {
		c.dropped++
		return "", false
	}
	return s, true
}
