package redact

import (
	"math"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// ---- field name rules (rule 2) ----

// Class names a kind of sensitive data. The class is the text in the mask: [redacted:<class>].
type Class string

const (
	ClassSecret    Class = "secret"
	ClassIdentity  Class = "pii.identity"
	ClassNetwork   Class = "pii.network"
	ClassFinancial Class = "pii.financial"
	ClassFreeText  Class = "free_text"
	ClassQueryText Class = "query_text"
)

// words splits a field name into lower case words: case changes, digits and any non alphanumeric character separate.
func words(name string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(name)
	for i, r := range rs {
		switch {
		case unicode.IsUpper(r):
			if len(cur) > 0 && (unicode.IsLower(rs[i-1]) || unicode.IsDigit(rs[i-1]) || (i+1 < len(rs) && unicode.IsLower(rs[i+1]) && unicode.IsUpper(rs[i-1]))) {
				flush()
			}
			cur = append(cur, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			cur = append(cur, r)
		default:
			flush()
		}
	}
	flush()
	return out
}

var (
	secretWord = set("password", "passwd", "passphrase", "pwd", "pass", "passcode", "pin", "seed", "mnemonic", "secret", "secrets", "token", "apikey", "authorization", "auth", "session", "cookie", "signature",
		"jwt", "bearer", "credential", "credentials", "sid", "otp", "csrf", "xsrf", "privatekey", "accesskey", "secretkey", "signingkey", "encryptionkey", "hmackey", "masterkey", "sharedkey")
	// a trailing word that says the value is a measure or a label of a secret, not the secret
	secretSuffixOK = set("count", "total", "size", "length", "len", "max", "min", "limit", "type", "kind", "ttl", "ms", "bytes", "present", "set", "configured",
		"enabled", "ok", "status", "expires", "expiry", "age", "scheme", "name", "source", "kinds", "required", "ratio", "rate")
	identityWord = set("email", "emails", "phone", "mobile", "street", "zip", "zipcode", "postcode", "dob", "birthdate", "birthday", "ssn", "nationalid", "passport",
		"license", "licence", "firstname", "lastname", "fullname", "surname", "givenname", "familyname", "displayname", "username", "login", "address", "addr1", "addr2")
	networkWord   = set("ip", "ips", "ipaddress", "ipaddr", "remoteaddr", "remoteip", "clientip", "useragent", "ua", "deviceid", "xforwardedfor", "forwardedfor", "realip")
	financialWord = set("card", "cardnumber", "ccnum", "pan", "iban", "routing", "routingnumber", "accountnumber", "bankaccount", "cvv", "cvc")
	freeTextWord  = set("message", "msg", "body", "prompt", "content", "comment", "comments", "note", "notes", "description", "text", "feedback", "reply", "answer")
	queryWord     = set("query", "sql", "statement", "querytext", "expr", "expression", "promql", "dsl")
)

func set(v ...string) map[string]bool {
	m := make(map[string]bool, len(v))
	for _, s := range v {
		m[s] = true
	}
	return m
}

// SecretFieldName reports whether a field name says its value is a credential (class secret). Whole words only: "tokenizer"
// and "keyboard" do not match, "api_key", "sessionId", "X-Auth-Token" and "client.secret" do; a measure suffix ("tokenCount",
// "passwordSet") says the value is not the secret.
func SecretFieldName(name string) bool {
	return fieldClass(name) == ClassSecret
}

func secretFieldName(name string) bool {
	w := words(name)
	if len(w) == 0 {
		return false
	}
	hit := false
	for i, x := range w {
		if secretWord[x] {
			hit = true
		}
		if i+1 < len(w) {
			switch x + w[i+1] {
			case "apikey", "privatekey", "accesskey", "secretkey", "clientsecret", "signingkey", "encryptionkey", "hmackey", "masterkey", "sharedkey", "authkey", "sessionkey", "jwtkey", "accountkey", "sharedaccesskey":
				hit = true
			}
		}
	}
	// a sequence like "api key" or "private key": the second word alone ("key") is not a secret word
	if !hit {
		return false
	}
	if len(w) > 1 && secretSuffixOK[w[len(w)-1]] && !secretWord[w[len(w)-1]] {
		return false
	}
	if len(w) > 1 && w[len(w)-1] == "id" {
		// "tokenId" names a token, "sessionId" is the session credential itself
		for _, x := range w {
			if x == "session" || x == "sid" {
				return true
			}
		}
		return false
	}
	return true
}

// fieldClass returns the class of a field name, or "".
// maxFieldName bounds the work a name can cause. A longer name is not classified word by word: it is treated as a secret (fail
// closed), because a name of that size is generated or hostile, never a column of a sink record.
const maxFieldName = 1024

func fieldClass(name string) Class {
	// Classify the name as it reads: invisible and format characters removed, look-alikes folded (R62-01).
	if !isASCII(name) && len(name) <= maxFieldName {
		name = Hygiene(name)
		name, _ = fold(name)
	}
	if len(name) > maxFieldName {
		return ClassSecret
	}
	if len(name) > 64 { // classified every time, not cached: the cache holds code constants only
		return computeFieldClass(name)
	}
	classCache.mu.RLock()
	c, ok := classCache.m[name]
	classCache.mu.RUnlock()
	if ok {
		return c
	}
	c = computeFieldClass(name)
	classCache.mu.Lock()
	if len(classCache.m) >= 4096 { // evict everything instead of going slow for good: names of data keys cannot pin the cache
		classCache.m = make(map[string]Class, 256)
	}
	classCache.m[name] = c
	classCache.mu.Unlock()
	return c
}

var classCache = struct {
	mu sync.RWMutex
	m  map[string]Class
}{m: make(map[string]Class, 256)}

func computeFieldClass(name string) Class {
	if secretFieldName(name) {
		return ClassSecret
	}
	w := words(name)
	if len(w) == 0 {
		return ""
	}
	joined := strings.Join(w, "")
	last := w[len(w)-1]
	if len(w) > 1 && secretSuffixOK[last] && last != "name" {
		// "emailCount", "phoneType": a measure of the thing, not the thing
		switch last {
		case "count", "total", "size", "length", "len", "max", "min", "limit", "type", "kind", "ttl", "ms", "bytes", "present", "set", "configured", "enabled", "ok", "status", "required", "ratio", "rate":
			return ""
		}
	}
	has := func(m map[string]bool) bool {
		if m[joined] {
			return true
		}
		for _, x := range w {
			if m[x] {
				return true
			}
		}
		for i := 0; i+1 < len(w); i++ {
			if m[w[i]+w[i+1]] {
				return true
			}
		}
		return false
	}
	switch {
	case has(identityWord):
		return ClassIdentity
	case len(w) > 1 && last == "name" && (w[0] == "first" || w[0] == "last" || w[0] == "full" || w[0] == "user" || w[0] == "display" || w[0] == "given" || w[0] == "family" || w[0] == "customer" || w[0] == "person"):
		return ClassIdentity
	case has(networkWord):
		return ClassNetwork
	case has(financialWord):
		return ClassFinancial
	case has(queryWord):
		return ClassQueryText
	case has(freeTextWord):
		return ClassFreeText
	}
	return ""
}

// ---- pattern rules (rule 3) ----

type patternRule struct {
	class    string
	re       *regexp.Regexp
	validate func(string) bool // nil: every match counts
	// keepPrefix: replace only from this submatch group on (path user names, url queries)
	group int
	// strictOnly: rule runs only in the strict profile
	strictOnly bool
}

func luhnValid(m string) bool { return Luhn(m) }

func ibanValid(m string) bool {
	s := strings.ToUpper(strings.ReplaceAll(m, " ", ""))
	if len(s) < 15 || len(s) > 34 {
		return false
	}
	s = s[4:] + s[:4]
	rem := 0
	for _, r := range s {
		var v int
		switch {
		case r >= '0' && r <= '9':
			v = int(r - '0')
			rem = (rem*10 + v) % 97
		case r >= 'A' && r <= 'Z':
			v = int(r-'A') + 10
			rem = (rem*100 + v) % 97
		default:
			return false
		}
	}
	return rem == 1
}

func ssnValid(m string) bool {
	if len(m) != 11 {
		return false
	}
	a, _ := strconv.Atoi(m[0:3])
	g, _ := strconv.Atoi(m[4:6])
	s, _ := strconv.Atoi(m[7:11])
	return a != 0 && a != 666 && a < 900 && g != 0 && s != 0
}

func ipv4Valid(m string) bool {
	if strings.HasPrefix(m, "127.") || m == "0.0.0.0" { // loopback and unspecified say nothing about a person
		return false
	}
	parts := strings.Split(m, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if len(p) > 1 && p[0] == '0' {
			return false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n > 255 {
			return false
		}
	}
	return true
}

func ipv6Valid(m string) bool {
	m = strings.Trim(m, "[]")
	if strings.Count(m, ":") < 2 {
		return false
	}
	ip := net.ParseIP(m)
	return ip != nil && !ip.IsLoopback() && !ip.IsUnspecified()
}

func phoneValid(m string) bool {
	d := 0
	for _, r := range m {
		if r >= '0' && r <= '9' {
			d++
		}
	}
	if d < 8 || d > 15 {
		return false
	}
	return !strings.HasPrefix(strings.TrimSpace(m), "0000")
}

func geoValid(m string) bool {
	parts := strings.Split(m, ",")
	if len(parts) != 2 {
		return false
	}
	la, e1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	lo, e2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	return e1 == nil && e2 == nil && math.Abs(la) <= 90 && math.Abs(lo) <= 180
}

var reHexOnly = regexp.MustCompile(`^[0-9a-fA-F]+$`)

func entropyValid(m string) bool {
	if len(m) < 32 {
		return false
	}
	freq := map[rune]int{}
	for _, r := range m {
		freq[r]++
	}
	h := 0.0
	n := float64(len(m))
	for _, c := range freq {
		p := float64(c) / n
		h -= p * math.Log2(p)
	}
	if reHexOnly.MatchString(m) {
		return h >= 3.0 // 32 or more hex characters: hashes, keys
	}
	// base64 style keys mix letter cases and digits; a long identifier made of words (a test directory name) does not
	digit, upper, lower := strings.ContainsAny(m, "0123456789"), strings.ContainsAny(m, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"), strings.ContainsAny(m, "abcdefghijklmnopqrstuvwxyz")
	return len(m) >= 40 && h >= 4.5 && digit && upper && lower
}

var patternRules = []patternRule{
	{class: "url_query", re: regexp.MustCompile(`(?i)\b(?:https?|wss?|ftp)://[^\s"'<>?#]*(\?[^\s"'<>#]*)`), group: 1},
	{class: "url_query", re: regexp.MustCompile(`(?:^|[\s"'=(])/[A-Za-z0-9._~/%-]*(\?[A-Za-z0-9._~%-]+=[^\s"'<>#]*)`), group: 1},
	{class: "email", re: regexp.MustCompile(`[A-Za-z0-9._%+'\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,}`)},
	{class: "iban", re: regexp.MustCompile(`(?i)\b[A-Z]{2}\d{2}(?: ?[A-Z0-9]{4}){2,7}(?: ?[A-Z0-9]{1,3})?\b`), validate: ibanValid},
	{class: "card", re: regexp.MustCompile(`\d(?:[ -]?\d){12,18}`), validate: luhnValid},
	{class: "national_id", re: regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`), validate: ssnValid},
	{class: "ip", re: regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`), validate: ipv4Valid},
	{class: "ip", re: regexp.MustCompile(`(?i)\[?(?:[0-9a-f]{0,4}:){2,7}[0-9a-f]{0,4}\]?`), validate: ipv6Valid},
	{class: "phone", re: regexp.MustCompile(`\+\d{1,3}[ .\-]?(?:\(?\d{1,4}\)?[ .\-]?){1,5}\d{2,4}`), validate: phoneValid},
	{class: "phone", re: regexp.MustCompile(`\(?\b\d{3}\)?[ .\-]\d{3}[ .\-]\d{4}\b`), validate: phoneValid},
	{class: "geo", re: regexp.MustCompile(`-?\d{1,3}\.\d{4,}\s*,\s*-?\d{1,3}\.\d{4,}`), validate: geoValid},
	{class: "user_path", re: regexp.MustCompile(`(?i)(?:/home/|/Users/|[A-Z]:\\Users\\)([^/\\\s"']+)`), group: 1},
	{class: "token", re: regexp.MustCompile(`[A-Za-z0-9_\-]{32,}`), validate: entropyValid},
}

// scanPatterns applies the pattern rules to s and returns the cleaned text and the number of hits per class. The mark has the
// class name filled in by the caller through mark(class).
func scanPatterns(rules []patternRule, s string, mark func(class string) string, counts map[string]int, strict bool) string {
	f := features(s)
	for _, p := range rules {
		if p.strictOnly && !strict {
			continue
		}
		if !gatesOff.Load() && !f.gate(p.class) {
			continue
		}
		idx := p.re.FindAllStringSubmatchIndex(s, -1)
		if len(idx) == 0 {
			continue
		}
		var b strings.Builder
		last := 0
		for _, m := range idx {
			a, z := m[0], m[1]
			if p.group > 0 {
				a, z = m[2*p.group], m[2*p.group+1]
			}
			if a < 0 || a < last {
				continue
			}
			if p.validate != nil && !p.validate(s[m[0]:m[1]]) {
				continue
			}
			if p.class == "ip" && !ipBoundary(s, m[0], m[1]) {
				continue
			}
			b.WriteString(s[last:a])
			b.WriteString(mark(p.class))
			last = z
			counts[p.class]++
		}
		if last > 0 {
			b.WriteString(s[last:])
			s = b.String()
		}
	}
	return s
}

// ipBoundary rejects an address that is part of a longer dotted number (a version such as 1.2.3.4.5).
func ipBoundary(s string, a, z int) bool {
	// an IPv6 shaped match glued to letters is a C++ style name such as ClickHouse's "DB::Exception", not an address (S-078)
	if strings.Contains(s[a:z], ":") {
		isW := func(c byte) bool {
			return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		}
		if a > 0 && isW(s[a-1]) || z < len(s) && isW(s[z]) {
			return false
		}
	}
	if a > 0 && (s[a-1] == '.' || s[a-1] >= '0' && s[a-1] <= '9') && !strings.HasPrefix(s[a:z], ":") {
		return false
	}
	if z < len(s) && s[z] == '.' && z+1 < len(s) && s[z+1] >= '0' && s[z+1] <= '9' {
		return false
	}
	return true
}

// feat is what one byte pass over a string says about it; rules whose pattern cannot match are skipped (R60-05).
type feat struct {
	digits, run, b64run              int
	at, q, dot, colon, comma         bool
	dash, slash, backslash, nonASCII bool
	long                             int
}

func features(s string) feat {
	var f feat
	run, brun := 0, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			f.digits++
			run++
			brun++
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_':
			run++
			brun++
		case c == '-':
			f.dash = true
			run++
			brun++
		case c == '+' || c == '/' || c == '=':
			run = 0
			brun++
			if c == '/' {
				f.slash = true
			}
		default:
			run, brun = 0, 0
			switch c {
			case '@':
				f.at = true
			case '?':
				f.q = true
			case '.':
				f.dot = true
			case ':':
				f.colon = true
			case ',':
				f.comma = true
			case '\\':
				f.backslash = true
			default:
				if c >= 0x80 {
					f.nonASCII = true
				}
			}
		}
		if run > f.run {
			f.run = run
		}
		if brun > f.b64run {
			f.b64run = brun
		}
	}
	return f
}

// gate says whether a rule class can match at all.
func (f feat) gate(class string) bool {
	if f.nonASCII {
		return true // (?i) and look alike folding make the byte features unreliable: run the rule
	}
	switch class {
	case "url_query":
		return f.q
	case "email":
		return f.at
	case "iban":
		return f.digits >= 2
	case "card":
		return f.digits >= 13
	case "national_id":
		return f.dash && f.digits >= 9
	case "ip":
		// IPv4 needs four digits and a dot; IPv6 needs colons and may have no decimal digit at all (dead:beef::face)
		return (f.dot && f.digits >= 4) || f.colon
	case "phone":
		return f.digits >= 8
	case "geo":
		return f.comma && f.dot && f.digits >= 8
	case "user_path":
		return f.slash || f.backslash
	case "token":
		return f.run >= 32
	}
	return true
}
