package manifest

import (
	"errors"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// R168-04: the title of a framed page is shown in the shell's own navigation, so it must not be able to pass for a first-party entry. A denylist of
// names is open ended (look-alike letters, invisible characters, punctuation), so the title is first held to an allowlist and then compared as a
// confusable skeleton against the first-party names.
//
// Allowed: letters, digits, single spaces and . _ & ' ( ) - . No control, format (zero width, bidi), private use or symbol characters; the text must
// already be in NFKC form (a fullwidth letter is refused, not folded); a word is written in one script (a Cyrillic letter inside a Latin word is the
// classic look-alike); no combining marks in the scripts that have precomposed letters.
const framePunct = "._&'()-"

// ValidFrameTitle returns a plain error naming the first thing wrong with a framed page's title, or nil.
func ValidFrameTitle(title string) error {
	if strings.TrimSpace(title) == "" || title != strings.TrimSpace(title) || strings.Contains(title, "  ") {
		return errors.New("a title is text with no leading, trailing or doubled spaces")
	}
	if n := len([]rune(title)); n < 1 || n > MaxFramePageTitle {
		return errors.New("a title is 1 to 40 characters")
	}
	if norm.NFKC.String(title) != title {
		return errors.New("a title must be in NFKC form (no fullwidth or compatibility characters)")
	}
	var word []rune
	flush := func() error {
		if len(word) == 0 {
			return nil
		}
		defer func() { word = word[:0] }()
		first := ""
		for _, r := range word {
			if !unicode.IsLetter(r) {
				continue
			}
			sc := scriptGroup(r)
			if sc == "" {
				return errors.New("a title may use letters of a known script only")
			}
			if first == "" {
				first = sc
			} else if sc != first {
				return errors.New("each word of a title is written in one script")
			}
		}
		for _, r := range word {
			if unicode.In(r, unicode.Mn, unicode.Me) && (first == "Latin" || first == "Cyrillic" || first == "Greek") {
				return errors.New("a title may not use combining marks on Latin, Cyrillic or Greek letters")
			}
		}
		return nil
	}
	for _, r := range title {
		switch {
		case r == ' ' || strings.ContainsRune(framePunct, r):
			if err := flush(); err != nil {
				return err
			}
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me):
			if unicode.IsDigit(r) && (r < '0' || r > '9') {
				return errors.New("digits are 0 to 9")
			}
			word = append(word, r)
		default:
			return errors.New("a title may use letters, digits, spaces and . _ & ' ( ) - only")
		}
	}
	return flush()
}

// scriptGroup names the script of a letter; Han, Hiragana and Katakana are one group (they mix in Japanese words). "" for an unknown script.
func scriptGroup(r rune) string {
	for _, s := range []string{"Latin", "Cyrillic", "Greek", "Arabic", "Hebrew", "Devanagari", "Thai", "Hangul", "Armenian", "Georgian", "Bengali", "Tamil"} {
		if unicode.Is(unicode.Scripts[s], r) {
			return s
		}
	}
	if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) || r == '\u30fc' || r == '\u3005' { // the long vowel mark and the iteration mark are script Common
		return "Japanese"
	}
	return ""
}

// look-alikes of Latin letters in other scripts (lower case; the title is lower cased first). Not every confusable, the ones that read as a Latin
// letter in a sans serif font; a mixed script word is refused anyway, so this decides only words written wholly in Cyrillic or Greek.
var confusable = map[rune]rune{
	'а': 'a', 'е': 'e', 'о': 'o', 'р': 'p', 'с': 'c', 'у': 'y', 'х': 'x', 'і': 'i', 'ј': 'j', 'ѕ': 's', 'һ': 'h', 'ԁ': 'd', 'ԛ': 'q', 'ԝ': 'w', 'ɡ': 'g',
	'к': 'k', 'м': 'm', 'н': 'h', 'т': 't', 'в': 'b', 'ѵ': 'v', 'ӏ': 'l', 'ғ': 'f', 'ѡ': 'w', 'ь': 'b', 'ѐ': 'e', 'ё': 'e', 'ї': 'i', 'ў': 'y',
	'ο': 'o', 'α': 'a', 'ν': 'v', 'ρ': 'p', 'ι': 'i', 'τ': 't', 'κ': 'k', 'ε': 'e', 'η': 'n', 'υ': 'u', 'χ': 'x', 'ζ': 'z', 'β': 'b', 'γ': 'y', 'μ': 'u', 'ω': 'w',
	'0': 'o', '1': 'l', '5': 's', '3': 'e', '4': 'a', '8': 'b', 'ı': 'i', 'ß': 's',
}

var capitalConfusable = map[rune]rune{'Η': 'h', 'Μ': 'm', 'Ν': 'n', 'Ο': 'o', 'Ρ': 'p', 'Τ': 't', 'Χ': 'x', 'Ε': 'e', 'Ζ': 'z', 'Α': 'a', 'Β': 'b', 'Ι': 'i', 'Κ': 'k', 'Υ': 'y', 'Н': 'h', 'В': 'b', 'К': 'k', 'М': 'm', 'Т': 't'}

// titleSkeleton is what a title looks like with no case, accents, spacing, punctuation or look-alike letters: two titles with the same skeleton read
// as the same name.
func titleSkeleton(title string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(norm.NFKC.String(title)) {
		if c, ok := capitalConfusable[r]; ok { // a capital that looks like a Latin capital reads as that letter whatever its lower case form looks like (Greek Eta is H)
			r = c
		}
		r = unicode.ToLower(r)
		if c, ok := confusable[r]; ok {
			r = c
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}
