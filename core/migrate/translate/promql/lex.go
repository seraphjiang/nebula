package promql

import (
	"regexp"
	"strings"
)

type kind int

const (
	tEOF kind = iota
	tIdent
	tNum
	tDur
	tStr
	tOp
)

type token struct {
	k        kind
	s        string // text as written (strings include quotes)
	off, end int
}

type lexError struct {
	off int
	msg string
}

var durRe = regexp.MustCompile(`^([0-9]+(ms|s|m|h|d|w|y))+$`)
var numRe = regexp.MustCompile(`^([0-9]+\.?[0-9]*|\.[0-9]+)([eE][+-]?[0-9]+)?$|^0[xX][0-9a-fA-F]+$`)

func isIdentStart(c byte) bool {
	return c == '_' || c == ':' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}
func isIdentByte(c byte) bool { return isIdentStart(c) || c >= '0' && c <= '9' }

func lex(s string) ([]token, *lexError) {
	var out []token
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '#':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '"' || c == '\'' || c == '`':
			j := i + 1
			for j < len(s) && s[j] != c {
				if s[j] == '\\' && c != '`' {
					j++
				}
				j++
			}
			if j >= len(s) {
				return out, &lexError{i, "unterminated string"}
			}
			out = append(out, token{tStr, s[i : j+1], i, j + 1})
			i = j + 1
		case c >= '0' && c <= '9' || c == '.' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9':
			j := i
			for j < len(s) && (s[j] >= '0' && s[j] <= '9' || s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z' || s[j] == '.' ||
				(s[j] == '+' || s[j] == '-') && j > i && (s[j-1] == 'e' || s[j-1] == 'E') && !strings.HasPrefix(s[i:], "0x")) {
				j++
			}
			t := s[i:j]
			switch {
			case durRe.MatchString(t):
				out = append(out, token{tDur, t, i, j})
			case numRe.MatchString(t):
				out = append(out, token{tNum, t, i, j})
			default:
				return out, &lexError{i, "bad number or duration " + t}
			}
			i = j
		case c == ':' && !(i+1 < len(s) && (isIdentStart(s[i+1]) || s[i+1] == ':')):
			out = append(out, token{tOp, ":", i, i + 1})
			i++
		case isIdentStart(c):
			j := i + 1
			for j < len(s) && isIdentByte(s[j]) {
				j++
			}
			out = append(out, token{tIdent, s[i:j], i, j})
			i = j
		default:
			n := 1
			if i+1 < len(s) {
				switch s[i : i+2] {
				case "==", "!=", "<=", ">=", "=~", "!~":
					n = 2
				}
			}
			if strings.IndexByte("+-*/%^=<>!(){}[],@:", c) < 0 {
				return out, &lexError{i, "unexpected character " + string(c)}
			}
			out = append(out, token{tOp, s[i : i+n], i, i + n})
			i += n
		}
	}
	return out, nil
}
