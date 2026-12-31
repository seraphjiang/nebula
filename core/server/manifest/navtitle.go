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
// longer limit, and refuses a name that claims to be the product or a certification (NameClaimsAuthority) or that is a first-party name.
func ValidFrameName(name string) error {
	if err := validFrameText(name, MaxFramePageName); err != nil {
		return err
	}
	if err := NameClaimsAuthority(name); err != nil {
		return err
	}
	if ReservedNavTitle(name) {
		return errors.New("a name may not be the name of a first-party page")
	}
	return nil
}

// R171-01, R171-02: a name or title is refused only for words and phrases that impersonate the product or a checked publisher, matched as whole words (or
// as a run of adjacent pieces that spell the word, "Neb ula"), never as a substring and never for ordinary words such as system, admin, core, settings or
// security: "System Monitor", "Core Web Vitals", "Trust Fund", "Nebulae Atlas" and "Rebuilt inventory" are honest names. The shell's own names are still
// guarded by the reserved-title comparison; this check is about claiming to be the product.
var (
	nameBrandWords  = []string{"nebula", "official", "certified", "verified", "trusted"}
	nameBrandPhrase = []string{"verified by", "trusted by", "verified publisher", "trusted publisher", "official publisher"}
)

const claimMsg = "may not claim to be Nebula, official, certified or verified by Nebula"

// NameClaimsAuthority refuses a name that claims to be Nebula, official, certified or verified/trusted by someone. It is applied when an extension is
// installed (never when a server restarts over an extension that is already there, R171-01).
func NameClaimsAuthority(name string) error {
	if claimsBrand(name, nameBrandWords, nameBrandPhrase) {
		return errors.New("a name " + claimMsg)
	}
	return nil
}

// TitleClaimsAuthority is the same check for the title of a framed page, (R171-02: titles were not held to it).
func TitleClaimsAuthority(title string) error {
	if claimsBrand(title, nameBrandWords, nameBrandPhrase) {
		return errors.New("a title " + claimMsg)
	}
	return nil
}

// skeletonTokens splits text into its words (letters, digits and their marks) and gives each one's confusable skeleton; empty ones are left out.
func skeletonTokens(text string) []string {
	var toks []string
	for _, tok := range strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me)
	}) {
		if k := titleSkeleton(tok); k != "" {
			toks = append(toks, k)
		}
	}
	return toks
}

func claimsBrand(text string, words, phrases []string) bool {
	toks := skeletonTokens(text)
	targets := map[string]bool{}
	for _, w := range words {
		targets[titleSkeleton(w)] = true
	}
	for _, ph := range phrases {
		targets[titleSkeleton(ph)] = true
	}
	nebula := titleSkeleton("nebula")
	for i := range toks {
		k := toks[i]
		if strings.Contains(k, nebula) {
			if rest := k[strings.Index(k, nebula)+len(nebula):]; rest != "e" { // Nebulae (the plural) is the one word that holds the name; Nebulas Tools is not
				return true
			}
		}
		// a run of adjacent pieces that spell a target ("Sec ur ity" style splitting)
		joined := ""
		for j := i; j < len(toks) && j < i+8; j++ {
			joined += toks[j]
			if targets[joined] {
				return true
			}
			// R173-05: a split word with one letter wrong ("Neb ulo", "N e b u l o") is a near miss of the joined pieces, not only of a single word
			if j > i && !honestNearWords[joined] {
				for _, w := range words {
					if wk := titleSkeleton(w); len(wk) >= 6 && joined != wk && editDistanceAtMostOne(joined, wk) {
						return true
					}
				}
			}
			if len(joined) > 14 {
				break
			}
		}
		// one letter wrong, added or missing in a six-letter or longer word (Verifed, Trvsted, Nebulo, Officiak, Trustd), unless the token is one of the
		// ordinary words that sit one edit away (R172-04: a list of honest words, not a guard on how the word ends)
		if honestNearWords[k] {
			continue
		}
		for _, w := range words {
			wk := titleSkeleton(w)
			if len(wk) >= 6 && k != wk && editDistanceAtMostOne(k, wk) {
				return true
			}
		}
	}
	return false
}

// honestNearWords are real words one edit from a brand word, as skeletons.
var honestNearWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range []string{"nebulae", "trustee", "trustees", "trussed", "rusted", "crusted", "verifier", "verify", "verifies", "versified", "certify", "certifies", "certifier", "officials", "officially"} {
		m[titleSkeleton(w)] = true
	}
	return m
}()

func editDistanceAtMostOne(a, b string) bool {
	x, y := []rune(a), []rune(b)
	if len(x) < len(y) {
		x, y = y, x
	}
	if len(x)-len(y) > 1 {
		return false
	}
	i, j, diff := 0, 0, 0
	for i < len(x) && j < len(y) {
		if x[i] == y[j] {
			i++
			j++
			continue
		}
		if diff++; diff > 1 {
			return false
		}
		if len(x) == len(y) {
			j++
		}
		i++
	}
	return diff+(len(x)-i)+(len(y)-j) <= 1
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
		if native { // R170-01: native digits belong to words of their own script (an Arabic-Indic five inside a Latin word is a look-alike of o)
			for sc := range scripts {
				if sc == "Latin" || sc == "Cyrillic" || sc == "Greek" || sc == "Japanese" || sc == "Hangul" {
					return errors.New("native digits go with letters of their own script only")
				}
			}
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
	rs := []rune(title)
	isAN := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me)
	}
	for i, r := range rs {
		if invisibleLetter(r) {
			return errors.New("a title may not use characters that draw nothing (fillers, joiners)")
		}
		switch {
		case r == ' ' || strings.ContainsRune(framePunct, r):
			// R170-01: a mark of punctuation between two letters or digits is how `!` becomes an i and `+` a t (Sett!ngs, Aler+ing). Only the marks that
			// belong inside a word may sit there: ' . - & , _ , a slash next to a digit (Q4/2026) and a colon between digits (12:30).
			if r != ' ' && i > 0 && i+1 < len(rs) && isAN(rs[i-1]) && isAN(rs[i+1]) {
				ok := strings.ContainsRune("'.-&,_", r) ||
					r == '/' && (unicode.IsDigit(rs[i-1]) || unicode.IsDigit(rs[i+1])) ||
					r == ':' && unicode.IsDigit(rs[i-1]) && unicode.IsDigit(rs[i+1])
				if !ok {
					return fmt.Errorf("%q may not sit between two letters or digits", string(r))
				}
			}
			if err := flush(); err != nil {
				return err
			}
		case unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me):
			if len(word) == 0 {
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

// A Latin letter is allowed when it is an ASCII letter, or an accented ASCII letter (its canonical decomposition starts with an ASCII letter, so the
// skeleton reads it as that letter), or one of the few honest letters that do not decompose (R170-01). Everything else Latin (phonetic, small capital,
// click, turned and barred letters) is refused as a class, not letter by letter.
var honestLatin = map[rune]string{'ß': "ss", 'ẞ': "ss", 'æ': "ae", 'œ': "oe", 'ø': "o", 'ł': "l", 'đ': "d", 'ð': "d", 'þ': "p", 'ħ': "h", 'ı': "l"}

func commonLatin(r rune) bool {
	l := unicode.ToLower(r)
	if _, ok := honestLatin[l]; ok {
		return true
	}
	if r < 0x80 {
		return true
	}
	d := []rune(norm.NFD.String(string(r)))
	return len(d) > 1 && d[0] < 0x80 && unicode.IsLetter(d[0])
}

// invisibleLetter reports a code point that is a letter (or a mark) by category but draws nothing: the Hangul fillers and the other default ignorable code points.
func invisibleLetter(r rune) bool {
	return unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || r == 0x115f || r == 0x1160 || r == 0x3164 || r == 0xffa0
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
	'ø': 'o', 'ł': 'l', 'đ': 'd', 'ð': 'd', 'þ': 'p', 'ħ': 'h', 'ǝ': 'e', 'ƫ': 't', 'ŧ': 't', 'ƀ': 'b', 'ɨ': 'l', 'ƶ': 'z', 'ɉ': 'j',
	'2': 'z', '6': 'b', '7': 't', '9': 'g',
	'ꜱ': 's', 'ᴇ': 'e', 'ᴛ': 't', 'ɪ': 'i', 'ɴ': 'n', 'ɢ': 'g', 'ᴀ': 'a', 'ʙ': 'b', 'ᴄ': 'c', 'ᴅ': 'd', 'ʜ': 'h', 'ᴊ': 'j', 'ᴋ': 'k', 'ʟ': 'l', 'ᴍ': 'm', 'ᴏ': 'o', 'ᴘ': 'p', 'ʀ': 'r', 'ᴜ': 'u', 'ᴠ': 'v', 'ᴡ': 'w', 'ʏ': 'y', 'ᴢ': 'z', 'ɑ': 'a',
}

var capitalConfusable = map[rune]rune{'Η': 'h', 'Μ': 'm', 'Ν': 'n', 'Ο': 'o', 'Ρ': 'p', 'Τ': 't', 'Χ': 'x', 'Ε': 'e', 'Ζ': 'z', 'Α': 'a', 'Β': 'b', 'Ι': 'i', 'Κ': 'k', 'Υ': 'y', 'Н': 'h', 'В': 'b', 'К': 'k', 'М': 'm', 'Т': 't'}

// titleSkeleton is what a title looks like with no case, accents, spacing, punctuation or look-alike letters: two titles with the same skeleton read
// as the same name.
func isInWordMark(r rune) bool { return strings.ContainsRune("._'&,-", r) }

func titleSkeleton(title string) string { return skeletonOf(title, false) }

// skeletonOf is titleSkeleton; with keepMarks a . _ ' & or , that sits between two letters or digits stays as a '.' so "Sett.ngs" is one edit from "Settings"
// instead of being folded onto "Settngs" (R171-03).
func skeletonOf(title string, keepMarks bool) string {
	var b strings.Builder
	rs := []rune(norm.NFKD.String(latinLigatures.Replace(norm.NFKC.String(title))))
	alnum := func(i int) bool { return i >= 0 && i < len(rs) && (unicode.IsLetter(rs[i]) || unicode.IsDigit(rs[i])) }
	for i, r := range rs {
		if keepMarks && isInWordMark(r) {
			// a run of marks ("Sett--ngs") counts as one when letters or digits sit on both sides of it (R173-05)
			j, k := i-1, i+1
			for j >= 0 && isInWordMark(rs[j]) {
				j--
			}
			for k < len(rs) && isInWordMark(rs[k]) {
				k++
			}
			if alnum(j) && alnum(k) {
				if s := b.String(); !strings.HasSuffix(s, ".") {
					b.WriteByte('.')
				}
				continue
			}
		}
		if c, ok := capitalConfusable[r]; ok { // a capital that looks like a Latin capital reads as that letter whatever its lower case form looks like (Greek Eta is H)
			r = c
		}
		r = unicode.ToLower(r)
		if c, ok := confusable[r]; ok {
			r = c
		}
		if r == 'q' { // q and g read alike at small sizes (Alertinq)
			r = 'g'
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

var latinLigatures = strings.NewReplacer("ß", "ss", "ẞ", "ss", "æ", "ae", "Æ", "ae", "œ", "oe", "Œ", "oe")

var skeletonPairs = strings.NewReplacer("rn", "m", "vv", "w", "cl", "d")

// R174-01: this is ADVICE and a guard against the plainest wording, not protection. A framed command runs the page's own code under the extension's
// permissions whatever it is called, so a title can say "Refresh" and do anything the extension may; synonyms ("Nuke", "Zap data") and other languages
// pass, and that is accepted. What protects the person is the shell: a first-run confirm per framed command that names the extension and its permissions,
// the confirm every agent or script run needs, the third-party marker, and the permissions themselves. The list is kept short on purpose so an honest
// title ("Clear filters", "Reset view", "Format JSON", "Drop zone", "Disable dark mode", "Remove tag") is not refused.
//
// destructiveVerbs are the verbs that are destructive on their own. Each entry gives the forms to match (the verb, its third person, its past and its -ing form).
var destructiveVerbs = [][]string{
	{"delete", "deletes", "deleted", "deleting"}, {"erase", "erases", "erased", "erasing"}, {"wipe", "wipes", "wiped", "wiping"},
	{"purge", "purges", "purged", "purging"}, {"destroy", "destroys", "destroyed", "destroying"}, {"truncate", "truncates", "truncated", "truncating"},
	{"uninstall", "uninstalls", "uninstalled", "uninstalling"}, {"revoke", "revokes", "revoked", "revoking"}, {"overwrite", "overwrites", "overwriting"}, {"shutdown", "shutdowns"},
}

// destructiveSoftVerbs are everyday UI verbs; they count only when the words right after them name the person's data or the whole workspace.
var destructiveSoftVerbs = []string{"remove", "removes", "removing", "drop", "drops", "dropping", "reset", "resets", "resetting", "clear", "clears", "clearing", "disable", "disables", "disabling", "format", "formats", "formatting"}
var destructiveObjects = map[string]bool{"all": true, "everything": true, "data": true, "database": true, "databases": true, "table": true, "tables": true, "workspace": true, "dashboards": true, "history": true, "logs": true, "users": true, "tokens": true}

// DestructiveCommandTitle reports whether the title of a framed command is worded as one of the clearest destructive actions: a word of it, or a few
// adjacent pieces joined ("De lete"), is a form of one of the verbs above, or an everyday verb is followed by an object that names the person's data.
func DestructiveCommandTitle(title string) bool {
	forms := map[string]bool{}
	for _, v := range destructiveVerbs {
		for _, f := range v {
			forms[titleSkeleton(f)] = true
		}
	}
	soft := map[string]bool{}
	for _, f := range destructiveSoftVerbs {
		soft[titleSkeleton(f)] = true
	}
	objs := map[string]bool{}
	for o := range destructiveObjects {
		objs[titleSkeleton(o)] = true
	}
	toks := skeletonTokens(title)
	for i := range toks {
		joined := ""
		for j := i; j < len(toks) && j < i+6; j++ {
			joined += toks[j]
			if forms[joined] {
				return true
			}
		}
		if soft[toks[i]] {
			for j := i + 1; j < len(toks) && j <= i+2; j++ {
				if objs[toks[j]] {
					return true
				}
			}
		}
	}
	return false
}
