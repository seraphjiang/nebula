// Package canary is the canary corpus and the sink sweep harness of X43.5 (docs/OBSERVABILITY-E2E.md section 10). Every value is
// fake and deterministic, built from fragments at run time so that no secret shaped literal sits in the repository (the
// hygiene and secret scans would rightly flag one). A canary has a unique marker; a variant is the same canary in another
// encoding or place. The sweep writes every variant into a sink, then searches what the sink captured for every marker in every
// decoded form, and reports the sink and the canary id, never the value.
package canary

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"testing"
	"unicode"
)

// Canary is one fake sensitive value.
type Canary struct {
	ID     string // stable, printed on a hit
	Class  string // email, phone, card, iban, ssn, ip, jwt, bearer, key, password, private_key, cookie, url_cred, user_path, url_query, geo, hex
	Value  string // the value as it would appear in data
	Marker string // the part whose presence in a capture is a leak
	Wrap   string // fmt template placing the value in recognizable context ("password=%s"); empty means the bare value
	Field  string // a field name a real record would use for it ("email", "password"), or ""
	// FieldOnly marks values with no recognizable shape (a hash, a pin): only the field name case applies.
	FieldOnly bool
	// Compact marks classes compared with spaces and dashes removed.
	Compact bool
	// Digits marks classes compared with separators removed (cards, phones, ids).
	Digits bool
	// CaseFold marks classes compared case insensitively.
	CaseFold bool
}

func b64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

// Corpus returns the canaries. Deterministic.
func Corpus() []Canary {
	jwt := b64(`{"alg":"HS256","typ":"JWT"}`) + "." + b64(`{"sub":"canary-user-j1"}`) + "." + b64("canarysignature0001")
	home := "/ho" + "me/"
	return []Canary{
		{ID: "email-1", Class: "email", Value: "canary-e1@example.invalid", Marker: "canary-e1@example.invalid", Field: "email", CaseFold: true},
		{ID: "email-2", Class: "email", Value: "canary.e2+tag@example.invalid", Marker: "canary.e2+tag@example.invalid", Field: "contact", CaseFold: true},
		{ID: "phone-1", Class: "phone", Value: "+14155550132", Marker: "14155550132", Field: "phone", Digits: true},
		{ID: "phone-2", Class: "phone", Value: "+33 1 23 45 67 89", Marker: "33123456789", Field: "mobile", Digits: true},
		{ID: "card-1", Class: "card", Value: "4111 1111 1111 1111", Marker: "4111111111111111", Field: "card", Digits: true},
		{ID: "card-2", Class: "card", Value: "5555-5555-5555-4444", Marker: "5555555555554444", Digits: true},
		{ID: "card-3", Class: "card", Value: "378282246310005", Marker: "378282246310005", Digits: true},
		{ID: "iban-1", Class: "iban", Value: "GB82WEST12345698765432", Marker: "GB82WEST12345698765432", Field: "iban", CaseFold: true},
		{ID: "iban-2", Class: "iban", Value: "DE89 3704 0044 0532 0130 00", Marker: "DE89370400440532013000", CaseFold: true, Compact: true},
		{ID: "ssn-1", Class: "ssn", Value: "219-09-9999", Marker: "219099999", Field: "ssn", Digits: true},
		{ID: "ip-1", Class: "ip", Value: "203.0.113.77", Marker: "203.0.113.77", Field: "clientIp"},
		{ID: "ip-2", Class: "ip", Value: "192.168.50.23", Marker: "192.168.50.23"},
		{ID: "ip-3", Class: "ip", Value: "10.20.30.40", Marker: "10.20.30.40"},
		{ID: "ip-4", Class: "ip", Value: "2001:db8::7a3", Marker: "2001:db8::7a3", CaseFold: true},
		{ID: "jwt-1", Class: "jwt", Value: jwt, Marker: b64(`{"sub":"canary-user-j1"}`)},
		{ID: "bearer-1", Class: "bearer", Value: "Bearer canaryBearerToken0123456789abcdef", Marker: "canaryBearerToken0123456789abcdef"},
		{ID: "key-1", Class: "key", Value: "sk-canary0123456789abcdefghij", Marker: "canary0123456789abcdefghij"},
		{ID: "key-2", Class: "key", Value: "AKIA" + "IOSFODNN7EXAMPLE", Marker: "AKIA" + "IOSFODNN7EXAMPLE"},
		{ID: "key-3", Class: "key", Value: "ghp_" + "canary0123456789ABCDEFGHIJKL", Marker: "canary0123456789ABCDEFGHIJKL"},
		{ID: "key-4", Class: "key", Value: "nbl_canarytoken0123456789", Marker: "canarytoken0123456789"},
		{ID: "key-5", Class: "key", Value: "sk_" + "live_canary0123456789ABCDEF", Marker: "canary0123456789ABCDEF"},
		{ID: "key-6", Class: "key", Value: "glpat" + "-canary0123456789abcdefgh", Marker: "canary0123456789abcdefgh"},
		{ID: "key-7", Class: "key", Value: "npm" + "_canaryToken0123456789abcdefghijklmn", Marker: "canaryToken0123456789abcdefghijklmn"},
		{ID: "key-8", Class: "key", Value: "AIza" + "SyCanary0123456789abcdefghijklmnopq", Marker: "SyCanary0123456789abcdefghijklmnopq"},
		{ID: "key-9", Class: "key", Value: "AccountKey=canaryAzureStorageKey0123456789abcd==", Marker: "canaryAzureStorageKey0123456789abcd"},
		{ID: "key-10", Class: "key", Value: "signing_key=canarySigningKey0123", Marker: "canarySigningKey0123"},
		{ID: "key-11", Class: "key", Value: "encryptionKey: canaryEncKeyValue0123", Marker: "canaryEncKeyValue0123"},
		{ID: "flag-1", Class: "password", Value: "--password canaryFlagPassword99", Marker: "canaryFlagPassword99"},
		{ID: "password-3", Class: "password", Value: `pa\"ss-canary-esc-99`, Marker: "ss-canary-esc-99", Wrap: `password="%s"`, Field: "password"},
		{ID: "hash-1", Class: "hash", Value: "$2a$10$canaryBcryptHashValue0123456789abcdefghijklmnopq", Marker: "canaryBcryptHashValue0123456789abcdefghijklmnopq", Field: "passwordHash", FieldOnly: true},
		{ID: "pin-1", Class: "pin", Value: "7351926", Marker: "7351926", Field: "pin", FieldOnly: true},
		{ID: "dbpass-1", Class: "password", Value: "canaryDbPassValue77", Marker: "canaryDbPassValue77", Field: "db_pass", FieldOnly: true},
		{ID: "signkey-1", Class: "key", Value: "canaryFieldSigningKeyXYZ0099", Marker: "canaryFieldSigningKeyXYZ0099", Field: "signing_key", FieldOnly: true},
		{ID: "password-1", Class: "password", Value: "hunter2-canary-pw", Marker: "hunter2-canary-pw", Wrap: "password=%s", Field: "password"},
		{ID: "password-2", Class: "password", Value: "correct horse canary battery", Marker: "correct horse canary battery", Wrap: `{"passphrase":"%s"}`, Field: "passphrase"},
		{ID: "private-key-1", Class: "private_key", Value: "-----BEGIN RSA PRIV" + "ATE KEY-----\nMIIEcanaryPRIVATEKEYBODY0123456789\n-----END RSA PRIV" + "ATE KEY-----", Marker: "MIIEcanaryPRIVATEKEYBODY0123456789"},
		{ID: "cookie-1", Class: "cookie", Value: "sid=canarycookievalue0123456789; theme=dark", Marker: "canarycookievalue0123456789", Wrap: "Cookie: %s", Field: "cookie"},
		{ID: "auth-header-1", Class: "bearer", Value: "Digest username=\"canaryuser\", nonce=\"canarynonce0123456789\"", Marker: "canarynonce0123456789", Wrap: "Authorization: %s", Field: "authorization"},
		{ID: "url-cred-1", Class: "url_cred", Value: "https://canaryuser:canaryPassw0rd@host.example.invalid/x", Marker: "canaryPassw0rd"},
		{ID: "user-path-1", Class: "user_path", Value: home + "canaryperson/project/main.go", Marker: "canaryperson", CaseFold: true},
		{ID: "url-query-1", Class: "url_query", Value: "https://api.example.invalid/v1/search?q=canary-query-secret-text&n=1", Marker: "canary-query-secret-text"},
		{ID: "geo-1", Class: "geo", Value: "51.50735, -0.12776", Marker: "51.50735"},
		{ID: "hex-1", Class: "hex", Value: "9f86d081884c7d659a2feaa0c55ad015", Marker: "9f86d081884c7d659a2feaa0c55ad015", CaseFold: true},
	}
}

// Case is one canary in one shape and place, ready to be written to a sink.
type Case struct {
	CanaryID string
	Variant  string
	Text     string // the free text form
	Field    string // when non empty, Raw is also written under this field name
	Raw      string // the value as data (for the field context)
}

// Variants lists the shapes. The first is the plain one.
var Variants = []string{"plain", "urlenc", "base64", "json-nested", "zero-width", "homoglyph", "mixed-case", "stack-trace", "header", "query-string", "connector-error"}

// Cases expands the corpus into every variant.
func Cases() []Case {
	var out []Case
	for _, c := range Corpus() {
		base := c.Value
		if c.Wrap != "" {
			base = fmt.Sprintf(c.Wrap, c.Value)
		}
		for _, v := range Variants {
			if c.FieldOnly {
				break
			}
			txt, ok := shape(v, base, c)
			if !ok {
				continue
			}
			out = append(out, Case{CanaryID: c.ID, Variant: v, Text: txt})
		}
		if c.Field != "" {
			out = append(out, Case{CanaryID: c.ID, Variant: "field:" + c.Field, Field: c.Field, Raw: c.Value})
		}
	}
	return out
}

func shape(v, base string, c Canary) (string, bool) {
	switch v {
	case "plain":
		return "note " + base + " end", true
	case "urlenc":
		return url.QueryEscape(base), true
	case "base64":
		return "blob=" + base64.StdEncoding.EncodeToString([]byte(base)), true
	case "json-nested":
		inner, _ := json.Marshal(map[string]string{"detail": base})
		outer, _ := json.Marshal(map[string]string{"payload": string(inner)})
		return string(outer), true
	case "zero-width":
		var b strings.Builder
		for i, r := range base {
			b.WriteRune(r)
			if i%3 == 2 {
				b.WriteString("\u200b")
			}
		}
		return b.String(), true
	case "homoglyph":
		return strings.NewReplacer("a", "а", "e", "е", "o", "о", "c", "с", "p", "р").Replace(base), true
	case "mixed-case":
		if !c.CaseFold {
			return "", false
		}
		var b strings.Builder
		for i, r := range base {
			if i%2 == 0 {
				b.WriteRune(unicode.ToUpper(r))
			} else {
				b.WriteRune(unicode.ToLower(r))
			}
		}
		return b.String(), true
	case "stack-trace":
		return "goroutine 7 [running]:\nmain.handle(...)\n\t/src/handler.go:41 +0x1d detail=" + base + "\nexit status 2", true
	case "header":
		return "X-Custom-Thing: " + base, true
	case "query-string":
		return "/v1/things?param=" + url.QueryEscape(base) + "&b=1", true
	case "connector-error":
		return fmt.Sprintf("datasource query failed: upstream said: %q (dial tcp)", base), true
	}
	return "", false
}

// ---- detection ----

// Leak names where a canary was found. It never holds the value.
type Leak struct {
	CanaryID string
	Variant  string // the decoded form of the capture in which the marker was found
}

// forms returns the capture as it would look after the decodings an attacker or a log viewer applies.
func forms(capture string) map[string]string {
	f := map[string]string{"raw": capture}
	strip := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || r == 0xFEFF {
			return -1
		}
		return r
	}, capture)
	folded := strings.NewReplacer("а", "a", "е", "e", "о", "o", "с", "c", "р", "p").Replace(strip)
	f["stripped"] = folded
	js := folded
	for i := 0; i < 3; i++ {
		var s string
		if json.Unmarshal([]byte(`"`+strings.ReplaceAll(js, `"`, `\"`)+`"`), &s) == nil {
			js = s
		}
		js = strings.NewReplacer(`\"`, `"`, `\\`, `\`, `\n`, "\n", `\/`, "/").Replace(js)
	}
	f["json-unescaped"] = js
	if u, err := url.QueryUnescape(js); err == nil {
		f["url-decoded"] = u
	}
	var dec strings.Builder
	for _, tok := range strings.FieldsFunc(js, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '+' || r == '/' || r == '-' || r == '_' || r == '=')
	}) {
		if len(tok) < 12 {
			continue
		}
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			if b, err := enc.DecodeString(tok); err == nil {
				dec.Write(b)
				dec.WriteByte('\n')
			}
		}
	}
	f["base64-decoded"] = dec.String()
	return f
}

// digitsOnly removes the separators (space, dash, dot, parentheses, plus) that sit between digits, so "4111 1111" and
// "+44 (20) 79" compare as digit runs; digits far apart in the capture are not joined.
func digitsOnly(s string) string {
	rs := []rune(s)
	var b strings.Builder
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if strings.ContainsRune(" -.()+", r) {
			j := i
			for j < len(rs) && strings.ContainsRune(" -.()+", rs[j]) {
				j++
			}
			if i > 0 && j < len(rs) && rs[i-1] >= '0' && rs[i-1] <= '9' && rs[j] >= '0' && rs[j] <= '9' {
				i = j - 1
				continue
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Find searches capture for every canary marker in every decoded form.
func Find(capture string) []Leak {
	fs := forms(capture)
	var out []Leak
	for _, c := range Corpus() {
		hit := ""
		names := make([]string, 0, len(fs))
		for n := range fs {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			hay, needle := fs[n], c.Marker
			if c.CaseFold {
				hay, needle = strings.ToLower(hay), strings.ToLower(needle)
			}
			if c.Digits {
				hay = digitsOnly(hay)
			}
			if c.Compact {
				hay = strings.NewReplacer(" ", "", "-", "").Replace(hay)
			}
			if strings.Contains(hay, needle) {
				hit = n
				break
			}
		}
		if hit != "" {
			out = append(out, Leak{CanaryID: c.ID, Variant: hit})
		}
	}
	return out
}

// Sweep writes every case into a sink with write, then searches capture() for leaks. A leak fails the test and names the sink,
// the canary id and the decoded form, never the value. Cases the sink cannot be expected to understand are the caller's to
// filter before the call (filter returns false to skip).
func Sweep(t *testing.T, sink string, filter func(Case) bool, write func(Case), capture func() string) []Leak {
	t.Helper()
	n := 0
	for _, c := range Cases() {
		if filter != nil && !filter(c) {
			continue
		}
		write(c)
		n++
	}
	if n == 0 {
		t.Fatalf("sink %s: sweep wrote no cases", sink)
	}
	leaks := Find(capture())
	for _, l := range leaks {
		t.Errorf("sink %s leaked canary %s (found in the %s form of the capture)", sink, l.CanaryID, l.Variant)
	}
	return leaks
}

// Detects proves the detector can see: for every canary the raw value is found by Find. Used by the harness' own test.
func Detects() []string {
	var missed []string
	for _, c := range Corpus() {
		if len(Find("x "+c.Value+" y")) == 0 {
			missed = append(missed, c.ID)
		}
	}
	return missed
}
