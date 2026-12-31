package query

import "strings"

type TokKind int

const (
	TWord   TokKind = iota // identifier, keyword, number, duration
	TStr                   // quoted string, text includes the quotes
	TQuoted                // `quoted identifier`
	TPunct                 // operator or punctuation
	TBad                   // unterminated string or comment
)

type Token struct {
	Kind TokKind
	Text string
	Off  int
}

type lexOpts struct {
	word        func(b byte) bool // bytes that may be part of a word
	lineComment []string          // e.g. "--", "#"
	blockComm   bool              // /* ... */
	backtick    bool              // `ident`
	dquoteIdent bool              // "ident" is an identifier (SQL); else a string
}

// lex splits text into tokens. Comments are dropped. It never fails: unterminated constructs become TBad tokens.
func lex(text string, o lexOpts) []Token {
	var out []Token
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
				out = append(out, Token{TBad, text[i:], i})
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
				out = append(out, Token{TBad, text[i:j], i})
			case c == '`' || (c == '"' && o.dquoteIdent):
				out = append(out, Token{TQuoted, text[i:j], i})
			default:
				out = append(out, Token{TStr, text[i:j], i})
			}
			i = j
		case o.word(c):
			j := i + 1
			for j < len(text) && o.word(text[j]) {
				j++
			}
			out = append(out, Token{TWord, text[i:j], i})
			i = j
		default:
			n := 1
			if i+1 < len(text) {
				switch text[i : i+2] {
				case "<=", ">=", "!=", "==", "<>", "=~", "!~", "||", "::", "->":
					n = 2
				}
			}
			out = append(out, Token{TPunct, text[i : i+n], i})
			i += n
		}
	}
	return out
}

// balanced checks ( ) [ ] { } nesting and returns diagnostics for stray or unclosed brackets.
func Balanced(text string, toks []Token) []Diagnostic {
	var ds []Diagnostic
	var stack []Token
	pair := map[string]string{")": "(", "]": "[", "}": "{"}
	for _, t := range toks {
		if t.Kind != TPunct {
			continue
		}
		switch t.Text {
		case "(", "[", "{":
			stack = append(stack, t)
		case ")", "]", "}":
			if len(stack) == 0 || stack[len(stack)-1].Text != pair[t.Text] {
				ds = append(ds, ErrAt(text, t.Off, 1, "unexpected %q", t.Text))
				continue
			}
			stack = stack[:len(stack)-1]
		}
	}
	for _, t := range stack {
		ds = append(ds, ErrAt(text, t.Off, 1, "%q is never closed", t.Text))
	}
	return ds
}

func BadTokens(text string, toks []Token) []Diagnostic {
	var ds []Diagnostic
	for _, t := range toks {
		if t.Kind == TBad {
			what := "string"
			if strings.HasPrefix(t.Text, "/*") {
				what = "comment"
			}
			ds = append(ds, ErrAt(text, t.Off, len(t.Text), "unterminated %s", what))
		}
	}
	return ds
}

func IsIdentByte(b byte) bool {
	return b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b >= 0x80
}

// JoinTokens rebuilds text from tokens, keeping one space where the original had any whitespace.
func JoinTokens(text string, c []Token) string {
	var sb strings.Builder
	for i, t := range c {
		if i > 0 {
			prev := c[i-1]
			if prev.Off+len(prev.Text) < t.Off {
				sb.WriteByte(' ')
			}
		}
		sb.WriteString(t.Text)
	}
	return sb.String()
}

// Tokens lexes text the way the named built in language lexes it (ppl, promql, any other: sql). One definition serves the grammars
// (core/server/query/builtin), which call it, and variable binding (checkBound), which must see literals exactly as the datasource will:
// quotes, comments and identifier bytes decide what a substituted value can escape from.
func Tokens(lang, text string) []Token {
	switch lang {
	case "ppl":
		return lex(text, lexOpts{backtick: true, word: func(b byte) bool {
			return IsIdentByte(b) || b == '.' || b == '@' || b == '*' || b == ':' || b == '-' || b == '$' || b == '?'
		}})
	case "promql":
		return lex(text, lexOpts{backtick: true, lineComment: []string{"#"}, word: func(b byte) bool {
			return IsIdentByte(b) || b == ':' || b == '.'
		}})
	}
	return lex(text, lexOpts{backtick: true, dquoteIdent: true, lineComment: []string{"--"}, blockComm: true, word: func(b byte) bool {
		return IsIdentByte(b) || b == '.' || b == '$'
	}})
}
