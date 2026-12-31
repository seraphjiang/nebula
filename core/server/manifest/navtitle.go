package manifest

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// R168-04, R169-01, R169-06: the title of a framed page is shown in the shell's own navigation, so it must not be able to pass for a first-party entry. A
// denylist of names is open ended (look-alike letters, invisible characters, punctuation), so the title is first held to an allowlist and then compared
// as a confusable skeleton against the first-party names.
//
// Allowed: letters, digits, single spaces and . _ & ' ( ) - , : / + # % ? ! . No control, format (zero width, bidi), private use or symbol characters; the
// text must already be in NFKC form (a fullwidth letter is refused, not folded); Latin letters are the everyday blocks only (no IPA, small capitals or
// click letters); a word is written in one script, except that Latin may sit next to Japanese or Korean (Docker镜像, iOS设置); no combining marks on
// the scripts that have precomposed letters, and at most two on any other base; digits are 0 to 9 or the native digits of one numbering system.
const framePunct = "._&'()-,:/+#%?!"

// MaxTitleMarks is how many combining marks one base letter may carry.
const MaxTitleMarks = 2

// ValidFrameTitle returns a plain error naming the first thing wrong with a framed page's title, or nil.
func ValidFrameTitle(title string) error { return validFrameText(title, MaxFramePageTitle) }

// MaxFramePageName is the longest name a framed page may have.
const MaxFramePageName = 60

// ValidFrameName holds the `name` of a framed page, which the shell shows in the third-party bar (R169-03), to the same allowlist as a title with a
// longer limit, and refuses a name that claims to be the product or a certification: its skeleton may not contain nebula, official, verified or
// trusted, nor equal a first-party name.
func ValidFrameName(name string) error {
	if err := validFrameText(name, MaxFramePageName); err != nil {
		return err
	}
	k := titleSkeleton(name)
	for _, w := range []string{"nebula", "official", "verified", "trusted"} {
		if strings.Contains(k, titleSkeleton(w)) {
			return errors.New("a name may not claim to be Nebula, official, verified or trusted")
		}
	}
	if ReservedNavTitle(name) {
		return errors.New("a name may not be the name of a first-party page")
	}
	return nil
}

func validFrameText(title string, max int) error {
	if strings.TrimSpace(title) == "" || title != strings.TrimSpace(title) || strings.Contains(title, "  ") {
		return errors.New("text here has no leading, trailing or doubled spaces")
	}
	if n := len([]rune(title)); n < 1 || n > max {
		return fmt.Errorf("it is 1 to %d characters", max)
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
		scripts := map[string]bool{}
		var ascii, native bool
		marks := 0
		for _, r := range word {
			switch {
			case unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me):
				if marks++; marks > MaxTitleMarks {
					return errors.New("a letter may carry at most 2 combining marks")
				}
				continue
			case unicode.IsDigit(r):
				if r >= '0' && r <= '9' {
					ascii = true
				} else {
					native = true
				}
			case unicode.IsLetter(r):
				sc := scriptGroup(r)
				if sc == "" {
					return errors.New("a title may use letters of a known script only")
				}
				if sc == "Latin" && !commonLatin(r) {
					return errors.New("a title may use the everyday Latin letters only (no phonetic, small capital or click letters)")
				}
				scripts[sc] = true
			}
			marks = 0
		}
		if ascii && native {
			return errors.New("a word does not mix 0 to 9 with native digits")
		}
		if len(scripts) > 1 {
			for sc := range scripts {
				if sc != "Latin" && sc != "Japanese" && sc != "Hangul" {
					return errors.New("each word of a title is written in one script (Latin may sit next to Japanese or Korean)")
				}
			}
		}
		if scripts["Latin"] || scripts["Cyrillic"] || scripts["Greek"] {
			for _, r := range word {
				if unicode.In(r, unicode.Mn, unicode.Me) {
					return errors.New("a title may not use combining marks on Latin, Cyrillic or Greek letters")
				}
			}
		}
		return nil
	}
	prevMark := false
	for _, r := range title {
		switch {
		case r == ' ' || strings.ContainsRune(framePunct, r):
			if err := flush(); err != nil {
				return err
			}
			prevMark = false
		case unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me):
			if len(word) == 0 && !prevMark {
				return errors.New("a combining mark needs a letter before it")
			}
			word = append(word, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			word = append(word, r)
		default:
			return errors.New("a title may use letters, digits, spaces and . _ & ' ( ) - , : / + # % ? ! only")
		}
	}
	return flush()
}

// commonLatin is the everyday part of the Latin script: Basic Latin, Latin-1, Extended A and B (without the click letters) and Latin Extended Additional.
func commonLatin(r rune) bool {
	return r < 0x250 && !(r >= 0x1c0 && r <= 0x1c3) || r >= 0x1e00 && r <= 0x1eff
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
	'0': 'o', '1': 'l', '5': 's', '3': 'e', '4': 'a', '8': 'b', 'ı': 'i', 'ß': 's', '|': 'l', 'ǀ': 'l', 'ɩ': 'l', 'ǃ': 'l',
	// small capitals and click letters (refused by the allowlist; folded here so the skeleton is complete by itself)
	'ꜱ': 's', 'ᴇ': 'e', 'ᴛ': 't', 'ɪ': 'i', 'ɴ': 'n', 'ɢ': 'g', 'ᴀ': 'a', 'ʙ': 'b', 'ᴄ': 'c', 'ᴅ': 'd', 'ʜ': 'h', 'ᴊ': 'j', 'ᴋ': 'k', 'ʟ': 'l', 'ᴍ': 'm', 'ᴏ': 'o', 'ᴘ': 'p', 'ʀ': 'r', 'ᴜ': 'u', 'ᴠ': 'v', 'ᴡ': 'w', 'ʏ': 'y', 'ᴢ': 'z', 'ɑ': 'a',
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
		if r == 'i' { // i, l, I, 1, |, ı, ǀ and ɩ are one class: they read alike in a sans serif face
			r = 'l'
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	// two letters that read as one (R169-01): rn is m, vv is w, cl is d
	return skeletonPairs.Replace(b.String())
}

var skeletonPairs = strings.NewReplacer("rn", "m", "vv", "w", "cl", "d")
