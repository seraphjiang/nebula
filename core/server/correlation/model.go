// Package correlation holds the records that connect one signal to another by data, not by code (G8.1): "a row of this datasource whose field has this
// value opens that page with this query". A record is tenant scoped, validated on every write, and made of data only: a match rule and a target page
// with parameter templates whose only dynamic part is a named substitution ({{value}}, {{row.service}}). There is no expression, no code and no
// evaluation; a template is copied with its names replaced, once, so a substituted value is never read again as a template.
package correlation

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/redact"
)

// Limits. They bound what one record and one workspace can hold; the numbers are in docs/INTERFACES.md.
const (
	MaxPerTenant     = 200
	MaxBody          = 16 << 10
	MaxJSONDepth     = 8
	MaxTitle         = 80
	MaxParams        = 8
	MaxTemplate      = 500
	MaxSubstitutions = 12 // per template
	MaxMatchValue    = 200
	MaxValue         = 256  // one substituted value (a row value handed to Expand); R181-01: the check of a value costs about 250 us per KB
	MaxLink          = 2048 // the whole link (page and encoded query) Expand may produce
	MaxRowFields     = 64
)

var (
	nameRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	dsRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	fieldRe    = regexp.MustCompile(`^[A-Za-z_@][A-Za-z0-9_.@-]{0,119}$`)
	rowFieldRe = regexp.MustCompile(`^[A-Za-z_@][A-Za-z0-9_.@-]{0,63}$`)
	paramRe    = regexp.MustCompile(`^[a-z][a-zA-Z0-9_]{0,31}$`)
	pageRe     = regexp.MustCompile(`^/[a-z0-9][a-z0-9/_-]{0,79}$`)
	// R175-02: a positive list. The first segment of a page is a page of the shell (a route the shell or a first party extension registers: a test reads
	// shell/views and extensions and keeps this list equal to them), so no server route at the root (/authorize, /token, /jwks, /mcp, /metrics,
	// /readyz, /session, an API, an extension file, a sign-in route) is ever a link target, whatever the next one is called.
	knownPages = map[string]bool{"access": true, "admin": true, "alerting": true, "center": true, "dashboards": true, "devtools": true, "examples": true, "explore": true, "explorer": true,
		"feedback": true, "help": true, "jobs": true, "me": true, "metrics": true, "migrate": true, "notices": true, "reports": true, "sample-data": true, "search": true,
		"settings": true, "traces": true, "workflows": true}
	// idShape are the ids a row legitimately holds that redact.LooksSecret mistakes for keys: a trace id (32 hex), a span id (16 hex) and a UUID.
	// R176-01: the hex shapes are allowed only for a field that is known to hold an id (idFields); many real keys are 32 or 16 hex digits.
	idShape   = regexp.MustCompile(`^(?:[0-9a-fA-F]{32}|[0-9a-fA-F]{16}|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$`)
	uuidShape = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	// idFields are the field names (lower case, without _ - and .) that hold a trace or span id.
	idFields = map[string]bool{"traceid": true, "spanid": true, "parentspanid": true, "parentid": true, "otheltraceid": true, "otelspanid": true}
	// timeShape is what from and to hold: a relative time (now, now-6h, now/d), an RFC 3339 time or an epoch in seconds or milliseconds.
	timeShape = regexp.MustCompile(`^(?:now(?:[+-][0-9]{1,6}[smhdwMy])?(?:/[smhdwMy])?|[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:.]{5,16}(?:Z|[+-][0-9]{2}:[0-9]{2})|[0-9]{10,13})$`)
	// schemeStart is a literal that begins a URL (a scheme, //, or a backslash form browsers treat as //).
	schemeStart = regexp.MustCompile(`^(?:(?:[A-Za-z][A-Za-z0-9+.-]*:)?//|(?i:javascript|data|vbscript|file|blob|about):|\\\\|\\/|/\\)`)
	fixedNames  = map[string]bool{"value": true, "field": true, "datasource": true, "from": true, "to": true}
)

// Match says which values of the source field the record applies to.
type Match struct {
	Type  string `json:"type"`            // any (the field has a value), equals, prefix
	Value string `json:"value,omitempty"` // for equals and prefix
}

// Source is where the record applies: a field of the rows of a datasource (empty: every datasource).
type Source struct {
	Datasource string `json:"datasource,omitempty"`
	Field      string `json:"field"`
	Match      Match  `json:"match"`
}

// Target is the page the link opens and the parameters it carries. Each parameter is a template.
type Target struct {
	Page   string            `json:"page"`
	Params map[string]string `json:"params,omitempty"`
}

// Input is what a write carries.
type Input struct {
	Title  string `json:"title"`
	Source Source `json:"source"`
	Target Target `json:"target"`
}

// Record is a stored correlation.
type Record struct {
	Name string `json:"name"`
	Input
	UpdatedAt string `json:"updatedAt"`
	UpdatedBy string `json:"updatedBy,omitempty"`
}

// Problem is one thing wrong with a record.
type Problem struct{ Path, Issue string }

func (p Problem) String() string { return p.Path + ": " + p.Issue }

// CheckDepth refuses a JSON document nested deeper than MaxJSONDepth before it is decoded (strings are skipped, so a bracket in text does not count).
func CheckDepth(raw []byte) error {
	depth, inStr, esc := 0, false, false
	for _, c := range raw {
		switch {
		case inStr:
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
		case c == '"':
			inStr = true
		case c == '{' || c == '[':
			if depth++; depth > MaxJSONDepth {
				return fmt.Errorf("the document is nested more than %d levels deep", MaxJSONDepth)
			}
		case c == '}' || c == ']':
			depth--
		}
	}
	return nil
}

// Decode reads a write body: size and depth checked first, unknown fields refused, one document only.
func Decode(raw []byte) (*Input, error) {
	if len(raw) > MaxBody {
		return nil, fmt.Errorf("the record is larger than %d KB", MaxBody>>10)
	}
	if err := CheckDepth(raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var in Input
	if err := dec.Decode(&in); err != nil {
		return nil, fmt.Errorf("the body does not match the record shape: %v", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("the body holds more than one document")
	}
	return &in, nil
}

// ValidName reports whether name is a usable record name.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// Validate lists everything wrong with in (nil when it is sound).
func (in *Input) Validate() []Problem {
	var ps []Problem
	add := func(path, issue string) { ps = append(ps, Problem{path, issue}) }
	if t := strings.TrimSpace(in.Title); t == "" || t != in.Title || utf8.RuneCountInString(t) > MaxTitle || plainText(t) != nil {
		add("title", fmt.Sprintf("is 1 to %d characters of plain text, without leading or trailing spaces", MaxTitle))
	} else if redact.LooksSecret(t) {
		add("title", "must not hold a credential, address or long token")
	}
	if in.Source.Datasource != "" && !dsRe.MatchString(in.Source.Datasource) {
		add("source.datasource", "is a datasource id (lower case letters, digits, dots, dashes), or empty for every datasource")
	}
	switch {
	case !fieldRe.MatchString(in.Source.Field):
		add("source.field", "is a field name: letters, digits and . _ - @, at most 120 characters, not starting with a digit")
	case redact.SecretFieldName(in.Source.Field):
		add("source.field", "names a credential field; a correlation cannot match on one")
	}
	switch in.Source.Match.Type {
	case "any":
		if in.Source.Match.Value != "" {
			add("source.match.value", "is not used by match type any")
		}
	case "equals", "prefix":
		if v := in.Source.Match.Value; v == "" || utf8.RuneCountInString(v) > MaxMatchValue || plainText(v) != nil {
			add("source.match.value", fmt.Sprintf("is 1 to %d characters of plain text", MaxMatchValue))
		}
	default:
		add("source.match.type", "is any, equals or prefix")
	}
	if !pageRe.MatchString(in.Target.Page) || strings.Contains(in.Target.Page, "//") || strings.HasSuffix(in.Target.Page, "/") || !knownPages[strings.SplitN(in.Target.Page[1:], "/", 2)[0]] {
		add("target.page", "is a page of the shell: a lower case path of a page the shell has, such as /explorer or /traces, not an API, extension file, sign-in or server route")
	}
	if len(in.Target.Params) > MaxParams {
		add("target.params", fmt.Sprintf("has at most %d parameters", MaxParams))
	}
	names := make([]string, 0, len(in.Target.Params))
	for n := range in.Target.Params {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		at := "target.params." + n
		if !paramRe.MatchString(n) || redact.BannedName(n) {
			add(at, "is a parameter name: a lower case letter then letters, digits or _ (at most 32), and not a credential name")
			continue
		}
		if destinationName(n) {
			add(at, "is a parameter name that means a destination (url, next, redirect, return, callback, href, target, client id); a row value must not choose where a page goes")
			continue
		}
		for _, p := range checkTemplate(in.Target.Params[n]) {
			add(at, p)
		}
	}
	return ps
}

// plainText refuses control, format (zero width, bidi), private use and unassigned characters.
func plainText(s string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("not valid UTF-8")
	}
	for _, r := range s {
		if r == ' ' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Co, r) || unicode.Is(unicode.Cs, r) || unicode.Is(unicode.Cn, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return fmt.Errorf("holds a control or invisible character")
		}
	}
	return nil
}

type piece struct {
	lit   string // literal text, when name is empty
	name  string // a substitution name
	quote bool   // {{name|q}}: the value goes inside a quoted string of the Explorer search; a value with a double quote is refused (R182-01)
}

// parseTemplate splits a template into literal text and named substitutions. Only {{name}} with a known name is a substitution; a stray {{ or }} is an
// error, so no half written placeholder is ever passed through.
func parseTemplate(t string) ([]piece, []string) {
	var out []piece
	var probs []string
	rest, subs := t, 0
	for rest != "" {
		i := strings.Index(rest, "{{")
		lit := rest
		if i >= 0 {
			lit = rest[:i]
		}
		if strings.Contains(lit, "}}") {
			probs = append(probs, "has a }} that closes nothing")
			break
		}
		if lit != "" {
			out = append(out, piece{lit: lit})
		}
		if i < 0 {
			break
		}
		after := rest[i+2:]
		end := strings.Index(after, "}}")
		if end < 0 {
			probs = append(probs, "has a {{ that is never closed")
			break
		}
		name := after[:end]
		if strings.Contains(name, "{{") {
			probs = append(probs, "nests a substitution inside another")
			break
		}
		if subs++; subs > MaxSubstitutions {
			probs = append(probs, fmt.Sprintf("has more than %d substitutions", MaxSubstitutions))
			break
		}
		quote := false
		if n, ok := strings.CutSuffix(name, "|q"); ok { // {{value|q}} puts the value inside a quoted string. The Explorer search has no escape for a quote (R34-02, R182-01), so a value with one is refused, never escaped
			name, quote = n, true
		}
		if !knownName(name) {
			probs = append(probs, "uses the unknown name {{"+shown(name)+"}}; the names are value, field, datasource, from, to and row.<field>, each with an optional |q")
		}
		out = append(out, piece{name: name, quote: quote})
		rest = after[end+2:]
	}
	return out, probs
}

func shown(s string) string {
	r := []rune(s)
	if len(r) > 40 {
		r = append(r[:40], '…')
	}
	return strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			return '?'
		}
		return c
	}, string(r))
}

func knownName(n string) bool {
	if fixedNames[n] {
		return true
	}
	if f, ok := strings.CutPrefix(n, "row."); ok {
		return rowFieldRe.MatchString(f) && !redact.SecretFieldName(f)
	}
	return false
}

// checkTemplate holds one parameter template to the rules: bounded, plain text, only known named substitutions, and no credential in its literal text.
func checkTemplate(t string) []string {
	if t == "" {
		return []string{"is empty"}
	}
	if utf8.RuneCountInString(t) > MaxTemplate {
		return []string{fmt.Sprintf("is longer than %d characters", MaxTemplate)}
	}
	if err := plainText(t); err != nil {
		return []string{err.Error()}
	}
	pieces, probs := parseTemplate(t)
	if len(probs) > 0 {
		return probs
	}
	for _, p := range pieces {
		if p.name == "" && (redact.LooksSecret(p.lit) || redact.Credentials(p.lit) != p.lit) {
			return []string{"holds text that looks like a credential, a key, an address or a connection string; a template never carries one (use {{row.<field>}} for data)"}
		}
	}
	if pw := credLiteral(pieces); pw != "" {
		return []string{pw}
	}
	if len(pieces) > 0 && pieces[0].name == "" && schemeStart.MatchString(strings.TrimSpace(pieces[0].lit)) {
		return []string{"starts with a scheme or //; a parameter holds data, never an address to go to"}
	}
	return nil
}

// credLiteral catches a credential written as name=value in the literal text ("password=hunter2", "api_key: x").
func credLiteral(pieces []piece) string {
	var lit strings.Builder
	for _, p := range pieces {
		if p.name == "" {
			lit.WriteString(p.lit)
		} else {
			lit.WriteString("\x00")
		}
	}
	for _, m := range kvRe.FindAllStringSubmatch(lit.String(), -1) {
		if redact.SecretFieldName(m[1]) || redact.BannedName(m[1]) {
			return "names a credential (" + shown(m[1]) + ") in its text"
		}
	}
	return ""
}

var kvRe = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_.-]{1,40})\s*[=:]\s*\S`)

// Values are what a caller hands to Expand: the row the link is built from.
type Values struct {
	Datasource string
	Field      string
	Value      string
	From, To   string
	Row        map[string]string
}

// Matches reports whether the record applies to the row's field value on the datasource.
func (r *Input) Matches(datasource, field, value string) bool {
	if field != r.Source.Field || (r.Source.Datasource != "" && r.Source.Datasource != datasource) || value == "" {
		return false
	}
	switch r.Source.Match.Type {
	case "any":
		return true
	case "equals":
		return value == r.Source.Match.Value
	case "prefix":
		return strings.HasPrefix(value, r.Source.Match.Value)
	}
	return false
}

// Expand builds the parameters of the link for one row: each template is copied once with its named substitutions replaced by the row's values. A
// substituted value is data: it is never parsed again (a value holding {{value}} stays that text), it is length capped and may not hold control or
// invisible characters, and a row field the template names must be present. The result is a map, so a value cannot add or change a parameter; Link
// encodes it.
func (r *Input) Expand(v Values) (map[string]string, error) {
	return r.ExpandMemo(v, nil)
}

// SecretMemo remembers, for one request, which (field, value) pairs were already checked for the look of a credential (R181-01): the check costs
// about 250 microseconds per KB and the same value is substituted many times (every record, parameter and substitution of a row).
type SecretMemo map[string]bool

// ExpandMemo is Expand with a memo shared by the calls of one request (nil: no memo).
func (r *Input) ExpandMemo(v Values, memo SecretMemo) (map[string]string, error) {
	if !r.Matches(v.Datasource, v.Field, v.Value) {
		return nil, fmt.Errorf("the record does not apply to this row")
	}
	if len(v.Row) > MaxRowFields {
		return nil, fmt.Errorf("the row has more than %d fields", MaxRowFields)
	}
	type got struct {
		s   string
		err error
	}
	seen := map[string]got{} // one name is checked once per link, however many times a template uses it (R181-01)
	var get1 func(name string) (string, error)
	get := func(name string) (string, error) {
		if g, ok := seen[name]; ok {
			return g.s, g.err
		}
		s, err := get1(name)
		seen[name] = got{s, err}
		return s, err
	}
	get1 = func(name string) (string, error) {
		var s string
		switch name {
		case "value":
			s = v.Value
		case "field":
			s = v.Field
		case "datasource":
			s = v.Datasource
		case "from":
			s = v.From
		case "to":
			s = v.To
		default:
			f, ok := strings.CutPrefix(name, "row.")
			if !ok {
				return "", fmt.Errorf("unknown name %s", shown(name))
			}
			if s, ok = v.Row[f]; !ok {
				return "", fmt.Errorf("the row has no field %s", shown(f))
			}
		}
		if len(s) > MaxValue {
			return "", fmt.Errorf("the value of %s is longer than %d bytes", name, MaxValue)
		}
		if bad, ok := memo["\x01"+s]; !ok {
			bad = plainText(s) != nil
			if memo != nil {
				memo["\x01"+s] = bad
			}
			if bad {
				return "", fmt.Errorf("the value of %s holds a control or invisible character", name)
			}
		} else if bad {
			return "", fmt.Errorf("the value of %s holds a control or invisible character", name)
		}
		// R175-01: a row holds whatever a log line or a document holds. The link goes to browser history, the address bar, the Referer and access logs,
		// so a value that has the shape of a credential, a key or an address is refused (not dropped: the caller must say so), for every name.
		switch name {
		case "from", "to": // set by the shell, and checked by their shape instead
			if s != "" && !timeShape.MatchString(s) {
				return "", fmt.Errorf("the value of %s is not a time", name)
			}
		case "datasource":
			if s != "" && !dsRe.MatchString(s) {
				return "", fmt.Errorf("the value of %s is not a datasource id", name)
			}
		default:
			// the field the value comes from: the source field for {{value}}, the named row field for {{row.x}}
			from := v.Field
			if f, ok := strings.CutPrefix(name, "row."); ok {
				from = f
			}
			okShape := (uuidShape.MatchString(s) && identifierField(from) && !keyLikeField(from)) || (idShape.MatchString(s) && idField(from))
			secret := false
			if !okShape {
				k := from + "\x00" + s
				hit, seen := memo[k]
				if !seen {
					hit = redact.LooksSecret(s) || redact.Credentials(s) != s
					if memo != nil {
						memo[k] = hit
					}
				}
				secret = hit
			}
			if secret {
				return "", fmt.Errorf("the value of %s looks like a credential, a key or an address and is not put into a link", shown(name))
			}
		}
		return s, nil
	}
	out := make(map[string]string, len(r.Target.Params))
	for n, t := range r.Target.Params {
		pieces, probs := parseTemplate(t)
		if len(probs) > 0 {
			return nil, fmt.Errorf("the template of %s is not valid", n)
		}
		var b strings.Builder
		for _, p := range pieces {
			if p.name == "" {
				b.WriteString(p.lit)
				continue
			}
			s, err := get(p.name)
			if err != nil {
				return nil, err
			}
			if p.quote && strings.Contains(s, `"`) { // R182-01: the Explorer reads a quote as the end of the string and has no escape; a backslash is plain text there and stays as it is
				return nil, fmt.Errorf("the value of %s holds a double quote, which a quoted search term cannot hold", shown(p.name))
			}
			b.WriteString(s)
		}
		out[n] = b.String()
	}
	if l := len(r.Link(out)); l > MaxLink {
		return nil, fmt.Errorf("the link would be %d bytes, over the %d byte limit", l, MaxLink)
	}
	return out, nil
}

// nameWords splits a field name into lower case words at _ - . and spaces and at camel case (requestId is request, id).
func nameWords(n string) []string {
	var words []string
	cur := []rune{}
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(n)
	for i, r := range rs {
		switch {
		case r == '_' || r == '-' || r == '.' || r == ' ':
			flush()
		case unicode.IsUpper(r):
			// a new word starts at a capital after a lower case letter or digit (requestId), or at the last capital of a run that a lower case letter follows (APIKey)
			if i > 0 && (!unicode.IsUpper(rs[i-1]) || (i+1 < len(rs) && unicode.IsLower(rs[i+1]))) {
				flush()
			}
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
	}
	flush()
	return words
}

// idStems are the things an identifier field names (order_id, requestid, userUuid). A UUID goes into a link only for a field that reads as an identifier
// of one of these, or as a plain id, uuid or guid (R179-04): a denylist of credential names always lags (sid, jti, csrf, nonce, code, otp, pat ...).
var idStems = map[string]bool{"trace": true, "span": true, "parent": true, "request": true, "req": true, "correlation": true, "corr": true, "instance": true, "transaction": true,
	"txn": true, "order": true, "user": true, "customer": true, "account": true, "tenant": true, "job": true, "run": true, "task": true, "event": true, "message": true,
	"msg": true, "entity": true, "object": true, "record": true, "row": true, "doc": true, "document": true, "host": true, "pod": true, "container": true, "service": true,
	"deployment": true, "workflow": true, "operation": true, "batch": true}

// identifierField reports whether a field name reads as an identifier: id, uuid or guid alone, a name whose last word is id, ids, uuid or guid after at least
// one word, or a lower case run of an identifier stem and "id" (requestid).
func identifierField(n string) bool {
	words := nameWords(n)
	if len(words) == 0 {
		return false
	}
	last := words[len(words)-1]
	isID := last == "id" || last == "ids" || last == "uuid" || last == "guid"
	if len(words) == 1 {
		if isID || idFields[last] {
			return true
		}
		for _, suf := range []string{"uuid", "guid", "id"} {
			if st, ok := strings.CutSuffix(last, suf); ok && idStems[st] {
				return true
			}
		}
		return false
	}
	// R180-04: a name of several words is an identifier when it ends in id and every word before it is an identifier stem (order_id, x-request-id, key_id). A
	// capability noun (invite_id, reset_id, magic_link_id, share_id, download_id) names a UUID that is a single use link or a key, whatever it ends in.
	if !isID {
		return false
	}
	for _, w := range words[:len(words)-1] {
		if capabilityNouns[w] || !(idStems[w] || w == "x" || w == "key") {
			return false
		}
	}
	return true
}

// capabilityNouns are words that make a name hold a capability (an invitation, a reset or download link, a share, a verification) rather than an identifier.
var capabilityNouns = map[string]bool{"invite": true, "invitation": true, "reset": true, "magic": true, "link": true, "share": true, "download": true, "verification": true, "verify": true,
	"access": true, "confirm": true, "confirmation": true, "recovery": true, "activation": true, "activate": true, "token": true, "secret": true, "session": true}

// keyLikeField reports whether a field name says its value is a key, a token, a secret or another credential (api_key, x-api-key, accessToken,
// session_id, Authorization). A UUID is the shape of many such keys (Heroku, Snyk), so it is not let through in these fields (R177-07). A name that
// says "key id" is the public identifier of a key, not the key.
func keyLikeField(n string) bool {
	words := nameWords(n)
	strong, weak, joinedKey := false, false, false
	for _, w := range words {
		switch w {
		case "token", "tokens", "secret", "secrets", "password", "passwd", "pwd", "pass", "credential", "credentials", "cred", "creds", "auth", "authorization", "bearer", "session", "cookie", "signature", "sig", "apikey", "privatekey", "accesskey", "secretkey", "passphrase", "jwt":
			strong = true
		case "key", "keys":
			weak = true
		}
	}
	j := strings.ToLower(strings.NewReplacer("_", "", "-", "", ".", "").Replace(n))
	for _, w := range []string{"apikey", "authkey", "licensekey", "licencekey", "signingkey", "encryptionkey", "accesskey", "secretkey", "privatekey", "authtoken", "accesstoken", "sessiontoken", "bearertoken"} {
		if strings.Contains(j, w) {
			joinedKey = true
		}
	}
	// R178-04: lower case names run the words together (apitoken, sessionid, clientsecret, dbpassword, licensekey), so the joined form is searched too.
	// "monkey" and "turkey" stay fine: a bare "key" counts only as a whole word.
	for _, w := range []string{"token", "secret", "password", "passwd", "credential", "session", "cookie", "passphrase"} {
		if strings.Contains(j, w) {
			strong = true
		}
	}
	idLast := len(words) > 0 && (words[len(words)-1] == "id" || words[len(words)-1] == "ids")
	return strong || ((weak || joinedKey) && !idLast)
}

// idField reports whether a field name is one of the known id fields (trace_id, traceId, span.id, trace-id ...).
func idField(n string) bool {
	n = strings.ToLower(strings.NewReplacer("_", "", "-", "", ".", "").Replace(n))
	return idFields[n]
}

// destinationName reports whether a parameter name means a destination: a page that honours it can be sent anywhere by whoever wrote the row value.
func destinationName(n string) bool {
	var words []string
	cur := []rune{}
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for _, r := range n {
		switch {
		case r == '_':
			flush()
		case unicode.IsUpper(r):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
	}
	flush()
	for i, w := range words {
		switch w {
		case "url", "urls", "uri", "uris", "next", "callback", "href", "target", "dest", "destination", "goto", "continue", "forward", "link", "rurl", "redirect", "return", "returns", "redirects":
			return true
		case "client":
			if i+1 < len(words) && words[i+1] == "id" {
				return true
			}
		}
	}
	j := strings.ToLower(strings.ReplaceAll(n, "_", ""))
	return strings.HasPrefix(j, "redirect") || strings.HasPrefix(j, "return") || strings.HasPrefix(j, "clientid") || j == "goto" || j == "returnto"
}

// Link is the path and query the shell opens: the page and the parameters, encoded, so a value holding & = # or % stays one value.
func (r *Input) Link(params map[string]string) string {
	q := url.Values{}
	for n, v := range params {
		q.Set(n, v)
	}
	if len(q) == 0 {
		return r.Target.Page
	}
	return r.Target.Page + "?" + q.Encode()
}
