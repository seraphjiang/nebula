package queryengine

import "strings"

// A small conservative lexer and three position checkers for the restriction rule (R54-06, S-076). They answer one question: does
// a restricted field appear anywhere except as a plain column of the projection? Unterminated strings, unknown constructs and
// anything the checker cannot place make the answer "no" (the request is refused).

type tkind int

const (
	kWord  tkind = iota // identifier, keyword or number (lower cased)
	kIdent              // quoted identifier (inner text, lower cased)
	kStr                // string literal (inner text, lower cased)
	kPunct              // operator or punctuation
	kBad                // unterminated string or comment
)

type tok struct {
	kind tkind
	text string
}

type lexCfg struct {
	word     func(b byte) bool
	dqIdent  bool     // "x" is an identifier (SQL), else a string
	comments []string // line comment starters
}

func isWordByte(extra string) func(byte) bool {
	return func(b byte) bool {
		return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80 || strings.IndexByte(extra, b) >= 0
	}
}

func lexText(text string, c lexCfg) []tok {
	var out []tok
	for i := 0; i < len(text); {
		b := text[i]
		switch {
		case b == ' ' || b == '\t' || b == '\n' || b == '\r':
			i++
			continue
		}
		skipped := false
		for _, lc := range c.comments {
			if strings.HasPrefix(text[i:], lc) {
				j := strings.IndexByte(text[i:], '\n')
				if j < 0 {
					i = len(text)
				} else {
					i += j
				}
				skipped = true
				break
			}
		}
		if skipped {
			continue
		}
		if strings.HasPrefix(text[i:], "/*") {
			j := strings.Index(text[i+2:], "*/")
			if j < 0 {
				return append(out, tok{kBad, ""})
			}
			i += j + 4
			continue
		}
		switch {
		case b == '\'' || b == '"' || b == '`':
			j, closed := i+1, false
			for j < len(text) {
				if text[j] == '\\' && b != '`' {
					j += 2
					continue
				}
				if text[j] == b {
					if j+1 < len(text) && text[j+1] == b {
						j += 2
						continue
					}
					closed = true
					break
				}
				j++
			}
			if !closed || j >= len(text) {
				return append(out, tok{kBad, ""})
			}
			inner := strings.ToLower(text[i+1 : j])
			k := kStr
			if b == '`' || (b == '"' && c.dqIdent) {
				k = kIdent
			}
			out = append(out, tok{k, inner})
			i = j + 1
		case c.word(b):
			j := i + 1
			for j < len(text) && c.word(text[j]) {
				j++
			}
			out = append(out, tok{kWord, strings.ToLower(text[i:j])})
			i = j
		default:
			out = append(out, tok{kPunct, string(b)})
			i++
		}
	}
	return out
}

// normName is the comparison form of a field name: trimmed, unquoted, lower case, last dotted component, no leading @.
func normName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "`\"'[]")
	s = strings.ToLower(s)
	if i := strings.LastIndexByte(s, '.'); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimPrefix(s, "@")
}

// mentions reports whether a token names a restricted field or a restricted alias.
func mentions(t tok, rules, aliases map[string]string) bool {
	if t.kind == kPunct || t.kind == kBad {
		return false
	}
	n := normName(t.text)
	if n == "" {
		return false
	}
	if _, ok := rules[n]; ok {
		return true
	}
	_, ok := aliases[n]
	return ok
}

// nameNeedsRaw reports a restricted name with characters the lexers split on: such a name is searched for in the raw text instead
// and any hit refuses the query.
func rawHit(text string, rules map[string]string) bool {
	low := strings.ToLower(text)
	for n := range rules {
		for i := 0; i < len(n); i++ {
			if !isWordByte("")(n[i]) {
				if strings.Contains(low, n) {
					return true
				}
				break
			}
		}
	}
	return false
}

func anyBad(ts []tok) bool {
	for _, t := range ts {
		if t.kind == kBad {
			return true
		}
	}
	return false
}

func strNames(ts []tok, rules map[string]string) bool {
	for _, t := range ts {
		if t.kind == kStr {
			if _, ok := rules[normName(t.text)]; ok {
				return true
			}
		}
	}
	return false
}

var sqlCfg = lexCfg{word: isWordByte("."), dqIdent: true, comments: []string{"--", "#"}}

var sqlBanned = map[string]bool{"union": true, "intersect": true, "except": true, "with": true, "join": true, "over": true, "window": true,
	"lateral": true, "columns": true, "apply": true, "qualify": true, "array": true, "unnest": true, "partition": true}

// sqlProjectionOnly: SELECT [DISTINCT] item, ... [FROM ...] where a restricted field is only a bare item.
func sqlProjectionOnly(text string, rules map[string]string) (bool, map[string]string) {
	aliases := map[string]string{}
	ts := lexText(text, sqlCfg)
	if len(ts) == 0 || anyBad(ts) || strNames(ts, rules) || rawHit(text, rules) {
		return false, nil
	}
	if ts[0].kind != kWord || ts[0].text != "select" {
		return false, nil
	}
	depth, from := 0, -1
	for i, t := range ts {
		if t.kind == kWord && sqlBanned[t.text] {
			return false, nil
		}
		if t.kind == kPunct {
			switch t.text {
			case "(":
				depth++
				if i+1 < len(ts) && ts[i+1].kind == kWord && ts[i+1].text == "select" {
					return false, nil
				}
			case ")":
				depth--
			}
		}
		if depth == 0 && from < 0 && t.kind == kWord && t.text == "from" {
			from = i
		}
	}
	if depth != 0 {
		return false, nil
	}
	end := len(ts)
	if from >= 0 {
		end = from
	}
	list := ts[1:end]
	distinct := false
	for len(list) > 0 && list[0].kind == kWord && (list[0].text == "distinct" || list[0].text == "all") {
		distinct = distinct || list[0].text == "distinct"
		list = list[1:]
	}
	restrictedSelected, star := false, false
	var items [][]tok
	d, cur := 0, []tok{}
	for _, t := range list {
		if t.kind == kPunct && t.text == "(" {
			d++
		}
		if t.kind == kPunct && t.text == ")" {
			d--
		}
		if t.kind == kPunct && t.text == "," && d == 0 {
			items = append(items, cur)
			cur = nil
			continue
		}
		cur = append(cur, t)
	}
	items = append(items, cur)
	for _, it := range items {
		if len(it) == 0 {
			return false, nil
		}
		// plain star
		if len(it) == 1 && it[0].kind == kPunct && it[0].text == "*" {
			star = true
			continue
		}
		if len(it) == 2 && it[0].kind == kWord && strings.HasSuffix(it[0].text, ".") && it[1].text == "*" {
			star = true
			continue
		}
		for i, t := range it { // any other star form (tuple(*), * with a modifier): not a plain projection; count(*) selects no column
			if t.kind == kPunct && t.text == "*" && !isCountStar(it, i) {
				return false, nil
			}
		}
		isName := func(t tok) bool { return t.kind == kWord || t.kind == kIdent }
		var name, alias string
		bare := false
		switch {
		case len(it) == 1 && isName(it[0]):
			name, bare = it[0].text, true
		case len(it) == 2 && isName(it[0]) && isName(it[1]) && !(it[1].kind == kWord && sqlBanned[it[1].text]):
			name, alias, bare = it[0].text, it[1].text, true
		case len(it) == 3 && isName(it[0]) && it[1].kind == kWord && it[1].text == "as" && isName(it[2]):
			name, alias, bare = it[0].text, it[2].text, true
		}
		if bare {
			if act, hit := rules[normName(name)]; hit {
				restrictedSelected = true
				if distinct {
					return false, nil
				}
				if alias != "" {
					aliases[normName(alias)] = act
				}
			} else if act, hit := aliases[normName(name)]; hit {
				restrictedSelected = true
				if distinct {
					return false, nil
				}
				if alias != "" {
					aliases[normName(alias)] = act
				}
			}
			continue
		}
		for _, t := range it { // a calculation, function or cast over a restricted field: derived data
			if mentions(t, rules, aliases) {
				return false, nil
			}
		}
	}
	if star {
		// R63-02: a star projects columns the query never names, so a position, ALL or a tuple of the star reaches the restricted one
		if distinct {
			return false, nil
		}
		for i, t := range ts {
			if t.kind == kWord && (t.text == "tuple" || t.text == "replace" || t.text == "exclude" || t.text == "rename" || t.text == "transform") {
				return false, nil
			}
			if t.kind == kPunct && t.text == "*" && i > end && !isCountStar(ts, i) { // outside the select list only count(*) is a star that selects no column
				return false, nil
			}
		}
	}
	if from >= 0 {
		ordinals := false
		byAfterLimit := false
		for _, t := range ts[from:] {
			if mentions(t, rules, aliases) {
				return false, nil
			}
			if t.kind == kWord {
				switch t.text {
				case "order", "group":
					ordinals = true
				case "limit", "offset", "settings", "format", "having":
					ordinals = false
					byAfterLimit = t.text == "limit"
				case "by":
					if byAfterLimit { // LIMIT n BY 2
						ordinals = true
					}
				default:
					if ordinals && (restrictedSelected || star) {
						if t.text != "" && t.text[0] >= '0' && t.text[0] <= '9' || t.text == "all" {
							return false, nil // ORDER BY 1, GROUP BY 1, ORDER BY ALL name a hidden select item by position
						}
					}
				}
			}
		}
	}
	return true, aliases
}

var pplCfg = lexCfg{word: isWordByte(".@*?"), comments: nil}

var pplBanned = map[string]bool{"join": true, "lookup": true, "append": true, "appendcols": true, "appendpipe": true, "multisearch": true,
	"union": true, "subquery": true}

// pplProjectionOnly: a restricted field may appear only in a fields or table command.
func pplProjectionOnly(text string, rules map[string]string) (bool, map[string]string) {
	ts := lexText(text, pplCfg)
	if len(ts) == 0 || anyBad(ts) || strNames(ts, rules) || rawHit(text, rules) {
		return false, nil
	}
	depth := 0
	var cmds [][]tok
	cur := []tok{}
	for _, t := range ts {
		if t.kind == kPunct {
			switch t.text {
			case "[", "]":
				return false, nil // a subsearch can read another source
			case "(":
				depth++
			case ")":
				depth--
			case "|":
				if depth == 0 {
					cmds = append(cmds, cur)
					cur = nil
					continue
				}
			}
		}
		cur = append(cur, t)
	}
	cmds = append(cmds, cur)
	if depth != 0 {
		return false, nil
	}
	for i, c := range cmds {
		if len(c) == 0 {
			return false, nil
		}
		head := ""
		if c[0].kind == kWord {
			head = c[0].text
		}
		if pplBanned[head] {
			return false, nil
		}
		if i > 0 && (head == "fields" || head == "table") {
			continue
		}
		for _, t := range c {
			if mentions(t, rules, nil) {
				return false, nil
			}
		}
	}
	return true, map[string]string{}
}

var promCfg = lexCfg{word: isWordByte(".:"), comments: []string{"#"}}

// promqlNoMention: PromQL has no projection, every position of a label is a filter, a grouping or a rewrite.
func promqlNoMention(text string, rules map[string]string) (bool, map[string]string) {
	ts := lexText(text, promCfg)
	if anyBad(ts) || strNames(ts, rules) || rawHit(text, rules) {
		return false, nil
	}
	for _, t := range ts {
		if mentions(t, rules, nil) {
			return false, nil
		}
	}
	return true, map[string]string{}
}

func isCountStar(ts []tok, i int) bool {
	return i >= 2 && i+1 < len(ts) && ts[i-1].text == "(" && ts[i-2].kind == kWord && ts[i-2].text == "count" && ts[i+1].text == ")"
}
