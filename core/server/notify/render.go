package notify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/redact"
)

// Message is the closed message model (NOTIFICATIONS 5): the only fields a template or an adapter ever sees.
type Message struct {
	ID        string `json:"id"`
	Class     Class  `json:"class"`
	Tenant    string `json:"tenant"`
	Title     string `json:"title"`
	Summary   string `json:"summary"`
	State     string `json:"state,omitempty"`
	Severity  string `json:"severity,omitempty"`
	At        string `json:"at"`
	Link      string `json:"link"`
	Count     int64  `json:"count,omitempty"`
	DedupeKey string `json:"dedupeKey"`
}

var slotRe = regexp.MustCompile(`\{\{([A-Za-z][A-Za-z0-9]*)\}\}`)

// Rendered is a message after the pipeline: filled, redacted, size limited and escaped for the target format.
type Rendered struct {
	Msg       Message
	Body      []byte // the request body built from the channel type's body map (http-post)
	BodyHash  string // sha256 of Body: the proof of what was sent, kept instead of the body (NOTIFICATIONS 7.4)
	Redacted  int    // replacements and drops the redaction made
	Truncated bool
}

// Pipeline carries what rendering needs. Origin is the tenant's own origin: a link is always Origin + a checked path, never data.
type Pipeline struct {
	Redact *redact.Engine
	Origin string
}

// Fill fills the closed template with checked variables. Slot values are replaced by their text, once, in one pass (a value that holds
// "{{x}}" is not filled again). Variables must already have passed CheckVars.
func Fill(tp Template, vars map[string]any) (title, summary string) {
	f := func(s string) string {
		return slotRe.ReplaceAllStringFunc(s, func(m string) string {
			v, ok := vars[m[2:len(m)-2]]
			if !ok {
				return ""
			}
			switch x := v.(type) {
			case string:
				return x
			default:
				n, _ := asInt(v)
				return strconv.FormatInt(n, 10)
			}
		})
	}
	return f(tp.Title), f(tp.Summary)
}

// Render runs the pipeline of NOTIFICATIONS 13 for one message: check variables, fill the template, content cap (the caller removed what the
// content principal may not read: `vars` holds only allowed data), redaction profile `notify`, length caps, then escaping for the format,
// then the body map of the channel type. Never escape before redacting (section 7).
func (p Pipeline) Render(ct ChannelType, template string, vars map[string]any, id, tenantID, dedupe, at string) (Rendered, error) {
	if err := CheckVars(template, vars); err != nil {
		return Rendered{}, err
	}
	tp := Templates[template]
	clean := make(map[string]any, len(vars))
	var red int
	for k, v := range vars {
		if s, ok := v.(string); ok && tp.Vars[k].Type != VLink {
			s2, n := p.scrub(s)
			red += n
			clean[k] = s2
			continue
		}
		clean[k] = v
	}
	title, summary := Fill(tp, clean)
	title, summary = clip(title, 120), clip(summary, 300)
	m := Message{ID: id, Class: tp.Class, Tenant: tenantID, Title: title, Summary: summary, At: at, DedupeKey: dedupe}
	if s, ok := clean["state"].(string); ok {
		m.State = s
	}
	if s, ok := clean["severity"].(string); ok {
		m.Severity = s
	}
	if n, ok := asInt(clean["count"]); ok {
		m.Count = n
	}
	if l, ok := clean["link"].(string); ok {
		m.Link = strings.TrimRight(p.Origin, "/") + l // built by core from a checked own path
	}
	r := Rendered{Msg: m, Redacted: red}
	body, err := ct.buildBody(m)
	if err != nil {
		return Rendered{}, err
	}
	if max := ct.maxBody(); len(body) > max {
		return Rendered{}, fmt.Errorf("the message is larger than the channel allows (%d bytes)", max)
	}
	r.Body = body
	sum := sha256.Sum256(body)
	r.BodyHash = hex.EncodeToString(sum[:])
	return r, nil
}

// scrub applies the redaction profile `notify` to one value and strips what no format may carry.
func (p Pipeline) scrub(s string) (string, int) {
	n := 0
	if p.Redact != nil {
		out, rep := p.Redact.Apply(context.Background(), redact.SinkNotify, s)
		if o, ok := out.(string); ok {
			s = o
		} else {
			s = ""
		}
		n = rep.Total()
	}
	return s, n
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "\u2026"
}

// ---- channel types and body building ----

// ChannelType is a channel type as the core uses it (built from a validated manifest entry of `contributes.notifications`).
type ChannelType struct {
	ID          string
	Title       string
	Extension   string // the extension that provides it
	Protocol    string // http-post | smtp
	Method      string
	ContentType string
	BodyMap     map[string]string
	CredSlot    string // the slot holding the secret
	Inject      string // url | header | smtp-auth
	Hosts       []string
	Format      string
	MaxBody     int
	PerMinute   int
	TimeoutMs   int
	Recipients  string
	Slots       []string // credential slot names
	Config      []ConfigField
}

// ConfigField is one property of a channel type's configSchema (strings only in this version: nothing in a config can hold a secret or a host).
type ConfigField struct {
	Key      string
	Required bool
	Max      int
}

func (c ChannelType) maxBody() int {
	if c.MaxBody > 0 && c.MaxBody <= 16<<10 {
		return c.MaxBody
	}
	return 16 << 10
}

// Escape applies the escaping profile of the format to one variable value (NOTIFICATIONS 6). Control characters, direction controls and zero
// width characters never survive any profile.
func Escape(format, s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == '\u2028', r == '\u2029':
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	switch format {
	case "markdown-lite":
		s = mentionRe.ReplaceAllString(s, "$1\u2024$2") // neutralized: "@channel" is shown, it does not notify anyone
		s = strings.NewReplacer("\\", "\\\\", "`", "\\`", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]", "(", "\\(", ")", "\\)", "<", "&lt;", ">", "&gt;", "!", "\\!", "#", "\\#", "|", "\\|", "~", "\\~").Replace(s)
		s = schemeRe.ReplaceAllString(s, "$1\u2024")
	case "html-email":
		s = html.EscapeString(s)
	}
	return s
}

var (
	mentionRe = regexp.MustCompile(`(?i)(^|[\s<!])(@|!)(channel|here|everyone|all)\b`)
	schemeRe  = regexp.MustCompile(`(?i)\b(javascript|data|vbscript|file|ftp|http):`)
)

// buildBody fills the body map of the type with message fields. Values are escaped for the format, then the body is built by a serializer
// (JSON) or by form encoding, never by concatenating into markup.
func (c ChannelType) buildBody(m Message) ([]byte, error) {
	if c.Protocol != "http-post" && c.Protocol != "smtp" {
		return nil, fmt.Errorf("the protocol %s is not available", c.Protocol)
	}
	if c.Protocol == "smtp" {
		return c.mailBody(m)
	}
	field := func(name string) string {
		switch name {
		case "title":
			return m.Title
		case "summary":
			return m.Summary
		case "state":
			return m.State
		case "severity":
			return m.Severity
		case "at":
			return m.At
		case "link":
			return m.Link
		case "count":
			return strconv.FormatInt(m.Count, 10)
		case "class":
			return string(m.Class)
		case "id":
			return m.ID
		}
		return ""
	}
	fill := func(t string) string {
		return slotRe.ReplaceAllStringFunc(t, func(s string) string {
			name := s[2 : len(s)-2]
			v := field(name)
			if name == "link" {
				return v // a link is built by core from an own path; escaping would break it
			}
			return Escape(c.Format, v)
		})
	}
	out := map[string]string{}
	for k, t := range c.BodyMap {
		out[k] = fill(t)
	}
	switch c.ContentType {
	case "application/x-www-form-urlencoded":
		v := url.Values{}
		for k, s := range out {
			v.Set(k, s)
		}
		return []byte(v.Encode()), nil
	case "text/plain":
		keys := make([]string, 0, len(out))
		for k := range out {
			keys = append(keys, k)
		}
		sortStrings(keys)
		var b strings.Builder
		for _, k := range keys {
			b.WriteString(out[k])
			b.WriteByte('\n')
		}
		return []byte(b.String()), nil
	}
	return json.Marshal(out)
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// mailBody is the body of an smtp channel type: a fixed layout, never a template of the type. The subject is one line of plain text; the body
// is plain text or HTML where every value is escaped (the link is built by core from an own path and is escaped as an attribute). The result is
// the JSON the sender reads back; enqueue adds the recipients to it.
func (c ChannelType) mailBody(m Message) ([]byte, error) {
	out := map[string]string{"subject": Escape("text", m.Title)}
	if c.Format == "html-email" {
		h := "<p><strong>" + Escape("html-email", m.Title) + "</strong></p>"
		if m.Summary != "" {
			h += "<p>" + Escape("html-email", m.Summary) + "</p>"
		}
		if m.Link != "" {
			h += "<p><a href=\"" + html.EscapeString(m.Link) + "\">" + html.EscapeString(m.Link) + "</a></p>"
		}
		out["html"] = h
	} else {
		t := Escape("text", m.Title)
		if m.Summary != "" {
			t += "\r\n\r\n" + Escape("text", m.Summary)
		}
		if m.Link != "" {
			t += "\r\n\r\n" + m.Link
		}
		out["text"] = t
	}
	return json.Marshal(out)
}
