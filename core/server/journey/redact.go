package journey

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/redact"
)

// bannedName and looksSecret are the journey sink's rules; they live in core/server/redact (X43.3a, golden tests in
// redact/testdata/golden_journey.json prove the move changed nothing).
func bannedName(n string) bool { return redact.BannedName(n) }

// looksSecret reports whether a value has the shape of a credential, an email address or a card number.
func looksSecret(s string) bool { return redact.LooksSecret(s) }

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
