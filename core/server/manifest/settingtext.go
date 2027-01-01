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
	if phishing(s) {
		return errors.New("must not ask the person to enter a password, secret or other credential (a setting is not a sign-in form)")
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

var (
	askVerbs  = map[string]bool{"enter": true, "type": true, "paste": true, "provide": true, "submit": true, "send": true, "share": true, "give": true, "confirm": true, "verify": true, "reenter": true, "input": true, "supply": true, "fill": true}
	credWords = map[string]bool{"password": true, "passwords": true, "passcode": true, "passphrase": true, "pin": true, "secret": true, "token": true, "credentials": true, "credential": true, "login": true, "otp": true, "seed": true, "cvv": true}
)

// phishing reports a description that tells the person to hand over a credential: an asking verb followed within five words by a credential word,
// when the sentence points at a link or says "your" (R178-08). "The API token is read from the vault" and "Token lifetime in minutes" are fine: no
// asking verb comes first. It is a floor against the plain form, not a language filter; a setting never holds a secret and the shell draws the
// text as plain text.
func phishing(s string) bool {
	low := strings.ToLower(s)
	link := strings.Contains(low, "://") || strings.Contains(low, "www.")
	words := strings.FieldsFunc(low, func(r rune) bool { return !unicode.IsLetter(r) })
	your := hasWord(words, "your") || hasWord(words, "you")
	for i, w := range words {
		if !askVerbs[w] {
			continue
		}
		for j := i + 1; j < len(words) && j <= i+5; j++ {
			if credWords[words[j]] && (link || your) {
				return true
			}
		}
	}
	return false
}

func hasWord(ws []string, w string) bool {
	for _, x := range ws {
		if x == w {
			return true
		}
	}
	return false
}
