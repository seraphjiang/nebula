package secscan

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"regexp"
	"strconv"
	"strings"
)

// goRules documents the Go checks (built in scanGo).
var goRules = []Rule{
	{ID: "GO-PARSE", Severity: Low, Category: "hygiene", Message: "Go file does not parse", Fix: "Fix the syntax."},
	{ID: "GO-CMD-INJECTION", Severity: High, Category: "command-injection", Message: "os/exec with a non-constant command, or a shell (-c) with a non-constant script", Fix: "Run a fixed binary with an argument list; never build a shell line from input."},
	{ID: "GO-CMD-EXEC", Severity: Low, Category: "command-injection", Message: "os/exec with a constant command", Fix: "Check that arguments cannot start with '-' and that the binary path is fixed."},
	{ID: "GO-SQL-INJECTION", Severity: High, Category: "sql-injection", Message: "SQL text built with string concatenation or fmt.Sprintf", Fix: "Use placeholders (?) for values; build identifiers only from a fixed allowlist."},
	{ID: "GO-SQL-DYNAMIC", Severity: Low, Category: "sql-injection", Message: "SQL text is a variable (check how it was built)", Fix: "Prefer a constant query."},
	{ID: "GO-PATH-TRAVERSAL", Severity: High, Category: "path-traversal", Message: "file path derived from request data or an archive entry name", Fix: "Reject .. and absolute paths, join to a root, and check the result with filepath.Rel or os.Root."},
	{ID: "GO-PATH-VARIABLE", Severity: Low, Category: "path-traversal", Message: "file system call with a non-constant path", Fix: "Make sure the path comes from configuration, not from a request."},
	{ID: "GO-SSRF-REQUEST", Severity: High, Category: "ssrf", Message: "outbound HTTP to a URL derived from request data", Fix: "Send it through the operator's network guard (core/server/connector/netguard) and validate the destination."},
	{ID: "GO-SSRF-UNGUARDED", Severity: Medium, Category: "ssrf", Message: "outbound HTTP with the default client or an unguarded client in a file that does not use netguard", Fix: "Use netguard.NewClient; loopback and private ranges are refused there by default."},
	{ID: "GO-TLS-INSECURE", Severity: High, Category: "crypto", Message: "InsecureSkipVerify: true", Fix: "Verify certificates; pin a CA through configuration if needed."},
	{ID: "GO-UNSAFE", Severity: Medium, Category: "memory", Message: "uses package unsafe, go:linkname or cgo", Fix: "Nebula core is pure Go; remove it or justify in the allowlist."},
	{ID: "GO-WEAK-RAND", Severity: Medium, Category: "crypto", Message: "math/rand in a file that handles tokens, secrets, keys, nonces or sessions", Fix: "Use crypto/rand."},
	{ID: "GO-WEAK-HASH", Severity: Low, Category: "crypto", Message: "md5/sha1/des/rc4 import", Fix: "Fine for non-security checksums; otherwise use sha256 and AES-GCM."},
	{ID: "GO-HTML-TRUSTED", Severity: High, Category: "xss", Message: "template.HTML/JS/URL conversion of a non-constant value", Fix: "Let html/template escape; sanitise explicitly if markup is required."},
	{ID: "GO-REDIRECT", Severity: Medium, Category: "open-redirect", Message: "http.Redirect to a URL derived from request data", Fix: "Redirect only to relative paths you validated."},
	{ID: "GO-PERM-WIDE", Severity: Medium, Category: "hygiene", Message: "file or directory created with world-writable mode", Fix: "Use 0o600 / 0o750."},
	{ID: "GO-REPLACE", Severity: Medium, Category: "supply-chain", Message: "go.mod replace directive", Fix: "Replace points builds at code that is not the checked module; justify in the allowlist."},
}

var requestTok = regexp.MustCompile(`\b(?:r|req|request|rq)\.(?:URL|FormValue|PostFormValue|Form|PostForm|Header|Body|Host|RequestURI|Referer|Cookie|PathValue)\b|\.Query\(\)\.Get|\.PathValue\(|\bmux\.Vars\b|chi\.URLParam|\bc\.(?:Param|Query)\(`)
var archiveTok = regexp.MustCompile(`\b(?:hdr|header|h|f|file|zf|zipFile|th)\.Name\b`)

func exprString(fset *token.FileSet, e ast.Expr) string {
	var b bytes.Buffer
	_ = printer.Fprint(&b, fset, e)
	return b.String()
}

func isConst(e ast.Expr) bool {
	switch t := e.(type) {
	case *ast.BasicLit:
		return true
	case *ast.ParenExpr:
		return isConst(t.X)
	case *ast.BinaryExpr:
		return isConst(t.X) && isConst(t.Y)
	case *ast.Ident:
		// an exported or local constant name cannot be told from a variable without type info; the parser marks
		// identifiers declared as const in the file through Obj.
		return t.Obj != nil && t.Obj.Kind == ast.Con
	}
	return false
}

func hasConcatWithNonConst(e ast.Expr) bool {
	b, ok := e.(*ast.BinaryExpr)
	if !ok || b.Op != token.ADD {
		return false
	}
	return !isConst(b)
}

func isSprintf(e ast.Expr) bool {
	c, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	s, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, _ := s.X.(*ast.Ident)
	return x != nil && x.Name == "fmt" && s.Sel.Name == "Sprintf"
}

// sprintfIsDynamicSQL: fmt.Sprintf only matters when it interpolates strings (%s, %v); %d of an int is not an injection.
func sprintfInterpolatesString(e ast.Expr) bool {
	c := e.(*ast.CallExpr)
	if len(c.Args) == 0 {
		return false
	}
	lit, ok := c.Args[0].(*ast.BasicLit)
	if !ok {
		return true
	}
	return regexp.MustCompile(`%[-+# 0-9.]*[sv]|%q`).MatchString(lit.Value)
}

var sqlMethods = map[string]int{"Query": 0, "QueryRow": 0, "Exec": 0, "Prepare": 0, "QueryContext": 1, "QueryRowContext": 1, "ExecContext": 1, "PrepareContext": 1}
var fsFuncs = map[string]map[string]bool{
	"os":       {"Open": true, "OpenFile": true, "ReadFile": true, "WriteFile": true, "Create": true, "Remove": true, "RemoveAll": true, "MkdirAll": true, "Mkdir": true, "Rename": true, "Stat": true, "Lstat": true, "ReadDir": true, "Symlink": true, "Chmod": true, "Truncate": true},
	"filepath": {"Join": true, "Walk": true, "WalkDir": true},
	"http":     {"ServeFile": true, "Dir": true},
	"ioutil":   {"ReadFile": true, "WriteFile": true},
}

func scanGo(path, src string) []Finding {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return []Finding{{Rule: "GO-PARSE", Severity: Low, Category: "hygiene", File: path, Message: "Go file does not parse: " + clip(err.Error()), Fingerprint: fingerprint("GO-PARSE", path, err.Error())}}
	}
	var out []Finding
	add := func(id string, sev Severity, pos token.Pos, snippet string) {
		var r Rule
		for _, x := range goRules {
			if x.ID == id {
				r = x
			}
		}
		if sev < 0 {
			sev = r.Severity
		}
		p := fset.Position(pos)
		snippet = clip200(snippet)
		out = append(out, Finding{Rule: id, Severity: sev, Category: r.Category, File: path, Line: p.Line, Column: p.Column, Message: r.Message, Fix: r.Fix, Snippet: snippet, Fingerprint: fingerprint(id, path, snippet)})
	}
	imports := map[string]string{} // local name -> import path
	usesNetguard, usesArchive := false, false
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		name := p[strings.LastIndex(p, "/")+1:]
		if im.Name != nil {
			name = im.Name.Name
		}
		imports[name] = p
		switch p {
		case "unsafe":
			add("GO-UNSAFE", -1, im.Pos(), "import \"unsafe\"")
		case "C":
			add("GO-UNSAFE", High, im.Pos(), "import \"C\" (cgo)")
		case "crypto/md5", "crypto/sha1", "crypto/des", "crypto/rc4":
			add("GO-WEAK-HASH", -1, im.Pos(), "import "+im.Path.Value)
		}
		if p == "archive/tar" || p == "archive/zip" {
			usesArchive = true
		}
		if strings.HasSuffix(p, "/netguard") {
			usesNetguard = true
		}
	}
	if p, ok := imports["rand"]; ok && p == "math/rand" || imports["rand"] == "math/rand/v2" {
		if regexp.MustCompile(`(?i)\b(token|secret|nonce|session|apikey|password|salt)\w*\b`).MatchString(src) {
			for _, im := range f.Imports {
				if v, _ := strconv.Unquote(im.Path.Value); v == "math/rand" || v == "math/rand/v2" {
					add("GO-WEAK-RAND", -1, im.Pos(), "import "+im.Path.Value)
				}
			}
		}
	}
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			if strings.HasPrefix(c.Text, "//go:linkname") {
				add("GO-UNSAFE", High, c.Pos(), c.Text)
			}
		}
	}
	pkgOf := func(x ast.Expr) string {
		if id, ok := x.(*ast.Ident); ok {
			if p, ok := imports[id.Name]; ok && id.Obj == nil {
				return p
			}
		}
		return ""
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch t := n.(type) {
		case *ast.KeyValueExpr:
			if k, ok := t.Key.(*ast.Ident); ok && k.Name == "InsecureSkipVerify" {
				if v, ok := t.Value.(*ast.Ident); ok && v.Name == "true" {
					add("GO-TLS-INSECURE", -1, t.Pos(), "InsecureSkipVerify: true")
				}
			}
		case *ast.SelectorExpr:
			if pkgOf(t.X) == "net/http" && (t.Sel.Name == "DefaultClient" || t.Sel.Name == "DefaultTransport") && !usesNetguard {
				add("GO-SSRF-UNGUARDED", -1, t.Pos(), "http."+t.Sel.Name)
			}
		case *ast.CompositeLit:
			if s, ok := t.Type.(*ast.SelectorExpr); ok && pkgOf(s.X) == "net/http" && s.Sel.Name == "Client" && !usesNetguard {
				add("GO-SSRF-UNGUARDED", -1, t.Pos(), "http.Client{...}")
			}
		case *ast.CallExpr:
			sel, ok := t.Fun.(*ast.SelectorExpr)
			if !ok {
				// template.HTML(x) conversion handled below
				return true
			}
			pk := pkgOf(sel.X)
			name := sel.Sel.Name
			full := exprString(fset, t)
			switch {
			case pk == "os/exec" && (name == "Command" || name == "CommandContext"):
				ai := 0
				if name == "CommandContext" {
					ai = 1
				}
				if len(t.Args) > ai {
					shellC := false
					if lit, ok := t.Args[ai].(*ast.BasicLit); ok {
						v, _ := strconv.Unquote(lit.Value)
						if regexp.MustCompile(`(?:^|/)(?:sh|bash|zsh|dash|cmd|cmd\.exe|powershell|pwsh)$`).MatchString(v) {
							for _, a := range t.Args[ai+1:] {
								if l, ok := a.(*ast.BasicLit); ok && (l.Value == `"-c"` || l.Value == `"/c"` || l.Value == `"-Command"`) {
									shellC = true
								}
							}
						}
					}
					switch {
					case !isConst(t.Args[ai]):
						add("GO-CMD-INJECTION", -1, t.Pos(), full)
					case shellC && func() bool {
						for _, a := range t.Args[ai+1:] {
							if !isConst(a) {
								return true
							}
						}
						return false
					}():
						add("GO-CMD-INJECTION", Critical, t.Pos(), full)
					default:
						add("GO-CMD-EXEC", -1, t.Pos(), full)
					}
				}
			case sqlMethods != nil && func() bool { _, ok := sqlMethods[name]; return ok }() && pk == "":
				ai := sqlMethods[name]
				if len(t.Args) > ai {
					q := t.Args[ai]
					switch {
					case hasConcatWithNonConst(q) && onlyNames(q):
						add("GO-SQL-INJECTION", Medium, t.Pos(), full+"  (concatenates names: confirm they are constants or fixed lists)")
					case hasConcatWithNonConst(q) || (isSprintf(q) && sprintfInterpolatesString(q)):
						add("GO-SQL-INJECTION", -1, t.Pos(), full)
					case !isConst(q) && !isSprintf(q):
						if _, isCall := q.(*ast.CallExpr); !isCall {
							if id, ok := q.(*ast.Ident); ok && id.Obj != nil && id.Obj.Kind != ast.Con {
								add("GO-SQL-DYNAMIC", -1, t.Pos(), full)
							}
						}
					}
				}
			case pk != "" && fsFuncs[lastElem(pk)][name] && lastElem(pk) != "":
				if (pk == "os" || pk == "path/filepath" || pk == "net/http" || pk == "io/ioutil") && len(t.Args) > 0 {
					argText := full
					switch {
					case requestTok.MatchString(argText) || usesArchive && archiveTok.MatchString(argText):
						add("GO-PATH-TRAVERSAL", -1, t.Pos(), full)
					case name != "Join" && name != "Walk" && name != "WalkDir" && !isConst(t.Args[0]):
						add("GO-PATH-VARIABLE", -1, t.Pos(), full)
					}
				}
			case pk == "net/http" && (name == "Get" || name == "Post" || name == "Head" || name == "PostForm" || name == "NewRequest" || name == "NewRequestWithContext"):
				ai := 0
				if name == "NewRequest" {
					ai = 1
				} else if name == "NewRequestWithContext" {
					ai = 2
				}
				if len(t.Args) > ai {
					switch {
					case requestTok.MatchString(exprString(fset, t.Args[ai])):
						add("GO-SSRF-REQUEST", -1, t.Pos(), full)
					case (name == "Get" || name == "Post" || name == "Head" || name == "PostForm") && !usesNetguard:
						add("GO-SSRF-UNGUARDED", -1, t.Pos(), full)
					}
				}
			case pk == "net/http" && name == "Redirect" && len(t.Args) >= 3:
				if requestTok.MatchString(exprString(fset, t.Args[2])) {
					add("GO-REDIRECT", -1, t.Pos(), full)
				}
			}
			if pk == "os" && (name == "WriteFile" || name == "OpenFile" || name == "MkdirAll" || name == "Mkdir" || name == "Chmod") {
				for _, a := range t.Args {
					if l, ok := a.(*ast.BasicLit); ok && l.Kind == token.INT {
						if v, err := strconv.ParseInt(strings.Replace(l.Value, "0o", "0", 1), 0, 64); err == nil && v&0o002 != 0 && v <= 0o777 && v > 0o100 {
							add("GO-PERM-WIDE", -1, t.Pos(), full)
						}
					}
				}
			}
		}
		if c, ok := n.(*ast.CallExpr); ok && len(c.Args) == 1 {
			if s, ok := c.Fun.(*ast.SelectorExpr); ok {
				if pkgOf(s.X) == "html/template" && (s.Sel.Name == "HTML" || s.Sel.Name == "JS" || s.Sel.Name == "URL" || s.Sel.Name == "HTMLAttr" || s.Sel.Name == "CSS") && !isConst(c.Args[0]) {
					add("GO-HTML-TRUSTED", -1, c.Pos(), exprString(fset, c))
				}
			}
		}
		return true
	})
	return out
}

func lastElem(p string) string { return p[strings.LastIndex(p, "/")+1:] }

func clip200(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 160 {
		return s[:160] + "…"
	}
	return s
}

// onlyNames reports whether every non-literal operand of a + chain is a plain identifier or a selector of identifiers:
// the usual shape of "SELECT "+cols+" FROM t". A call (strings.Join, fmt.Sprintf, a function result) is not.
func onlyNames(e ast.Expr) bool {
	switch t := e.(type) {
	case *ast.BinaryExpr:
		return onlyNames(t.X) && onlyNames(t.Y)
	case *ast.BasicLit, *ast.Ident:
		return true
	case *ast.ParenExpr:
		return onlyNames(t.X)
	case *ast.SelectorExpr:
		return onlyNames(t.X)
	}
	return false
}
