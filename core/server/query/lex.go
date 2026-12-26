package query

import "strings"

type tokKind int

const (
	tWord   tokKind = iota // identifier, keyword, number, duration
	tStr                   // quoted string, text includes the quotes
	tQuoted                // `quoted identifier`
	tPunct                 // operator or punctuation
	tBad                   // unterminated string or comment
)

type token struct {
	kind tokKind
	text string
	off  int
}

type lexOpts struct {
	word        func(b byte) bool // bytes that may be part of a word
	lineComment []string          // e.g. "--", "#"
	blockComm   bool              // /* ... */
	backtick    bool              // `ident`
	dquoteIdent bool              // "ident" is an identifier (SQL); else a string
}

// lex splits text into tokens. Comments are dropped. It never fails: unterminated constructs become tBad tokens.
func lex(text string, o lexOpts) []token {
	var out []token
	i := 0
	for i < len(text) {
		c := text[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
			continue
		}
		matched := false
		for _, lc := range o.lineComment {
			if strings.HasPrefix(text[i:], lc) {
				j := strings.IndexByte(text[i:], '\n')
				if j < 0 {
					i = len(text)
				} else {
					i += j
				}
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		if o.blockComm && strings.HasPrefix(text[i:], "/*") {
			j := strings.Index(text[i+2:], "*/")
			if j < 0 {
				out = append(out, token{tBad, text[i:], i})
				return out
			}
			i += j + 4
			continue
		}
		switch {
		case c == '\'' || c == '"' || (c == '`' && o.backtick):
			j := i + 1
			closed := false
			for j < len(text) {
				if text[j] == '\\' && c != '`' {
					j += 2
					continue
				}
				if text[j] == c {
					if j+1 < len(text) && text[j+1] == c && c != '`' { // doubled quote
						j += 2
						continue
					}
					closed = true
					j++
					break
				}
				j++
			}
			j = min(j, len(text))
			switch {
			case !closed:
				out = append(out, token{tBad, text[i:j], i})
			case c == '`' || (c == '"' && o.dquoteIdent):
				out = append(out, token{tQuoted, text[i:j], i})
			default:
				out = append(out, token{tStr, text[i:j], i})
			}
			i = j
		case o.word(c):
			j := i + 1
			for j < len(text) && o.word(text[j]) {
				j++
			}
			out = append(out, token{tWord, text[i:j], i})
			i = j
		default:
			n := 1
			if i+1 < len(text) {
				switch text[i : i+2] {
				case "<=", ">=", "!=", "==", "<>", "=~", "!~", "||", "::", "->":
					n = 2
				}
			}
			out = append(out, token{tPunct, text[i : i+n], i})
			i += n
		}
	}
	return out
}

// balanced checks ( ) [ ] { } nesting and returns diagnostics for stray or unclosed brackets.
func balanced(text string, toks []token) []Diagnostic {
	var ds []Diagnostic
	var stack []token
	pair := map[string]string{")": "(", "]": "[", "}": "{"}
	for _, t := range toks {
		if t.kind != tPunct {
			continue
		}
		switch t.text {
		case "(", "[", "{":
			stack = append(stack, t)
		case ")", "]", "}":
			if len(stack) == 0 || stack[len(stack)-1].text != pair[t.text] {
				ds = append(ds, errAt(text, t.off, 1, "unexpected %q", t.text))
				continue
			}
			stack = stack[:len(stack)-1]
		}
	}
	for _, t := range stack {
		ds = append(ds, errAt(text, t.off, 1, "%q is never closed", t.text))
	}
	return ds
}

func badTokens(text string, toks []token) []Diagnostic {
	var ds []Diagnostic
	for _, t := range toks {
		if t.kind == tBad {
			what := "string"
			if strings.HasPrefix(t.text, "/*") {
				what = "comment"
			}
			ds = append(ds, errAt(text, t.off, len(t.text), "unterminated %s", what))
		}
	}
	return ds
}

func isIdentByte(b byte) bool {
	return b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b >= 0x80
}
