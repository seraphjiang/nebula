package manifest

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// R177-05: the title and description of a setting are drawn by the shell in its own Settings hub, so they get the text rules of a framed page title
// (title) and of the shell's page text allowlist (description) when the manifest is read, not only when they are drawn.

// ValidSettingTitle holds a setting's title to the allowlist of a framed page title (letters, digits, single spaces and a few punctuation marks; no
// zero width, bidi, filler or look-alike letters) and refuses one that claims to be Nebula, official, certified or verified.
func ValidSettingTitle(title string) error {
	if err := validFrameText(title, 120); err != nil {
		return err
	}
	return TitleClaimsAuthority(title)
}

// ValidSettingDescription holds a description to the shell's page text allowlist: letters, numbers, punctuation and symbols and the plain space; no
// control, format, separator or invisible-letter characters, no object replacement character; a combining mark only after a base and at most two on
// one; no leading, trailing or doubled spaces. It may be a sentence or two, not a claim check: honest text says "official API".
func ValidSettingDescription(s string) error {
	if s == "" {
		return nil
	}
	if !utf8.ValidString(s) {
		return errors.New("must be valid UTF-8 text")
	}
	if s != strings.TrimSpace(s) || strings.Contains(s, "  ") {
		return errors.New("has no leading, trailing or doubled spaces")
	}
	marks := 0
	prevBase := false
	for _, r := range s {
		switch {
		case r == 0xFFFC || invisibleLetter(r):
			return errors.New("has a character that draws nothing or a box (a filler or the object replacement character)")
		case r == ' ':
			marks, prevBase = 0, false
		case unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me):
			if !prevBase {
				return errors.New("has a combining mark that follows no letter, number, punctuation or symbol")
			}
			if marks++; marks > MaxTitleMarks {
				return fmt.Errorf("has more than %d combining marks on one character", MaxTitleMarks)
			}
		case unicode.IsLetter(r), unicode.IsNumber(r), unicode.IsPunct(r), unicode.IsSymbol(r):
			marks, prevBase = 0, true
		default:
			return errors.New("has a control, format (zero width, bidi), separator or other character that is not text")
		}
	}
	return nil
}

// titleKey is what two titles of one extension are compared by: their confusable skeletons, so "Allow sharing" and "Аllow sharing" (Cyrillic A) are one.
func titleKey(title string) string { return strings.Join(skeletonTokens(title), " ") }
