package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
)

// Egress hardening for model calls (S-025, X32.19). Every ChatRequest passes through prepareEgress exactly once,
// immediately before the provider adapter sees it: one redaction pass over the system prompt, every message
// (including tool results and tool call arguments), then a hash and size of the final payload for the audit row.

const redactedMark = "[redacted]"

// secretPatterns match credentials that must never reach a model provider. The list is deliberately about
// recognisable credential shapes, not about "sensitive data" in general (that is the data class work of the AI gateway).
type secretPattern struct {
	re   *regexp.Regexp
	repl string // expand template; $1 keeps a leading group such as the key name
}

const secretWords = `password|passwd|passphrase|pass|pwd|secret|token|api[_\-]?key|apikey|authorization|credential|private[_\-]?key|cookie|session`

var secretPatterns = []secretPattern{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`), redactedMark},
	{regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=\-]{8,}`), redactedMark},
	{regexp.MustCompile(`(?i)\bBasic\s+[A-Za-z0-9+/=]{12,}`), redactedMark},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]*`), redactedMark},  // JWT
	{regexp.MustCompile(`\b(?:sk|pk|rk)-[A-Za-z0-9_\-]{16,}`), redactedMark},                            // vendor style API keys
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`), redactedMark},                                 // AWS access key id
	{regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`), redactedMark}, // GitHub
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9\-]{10,}`), redactedMark},                               // Slack
	{regexp.MustCompile(`\bnbl_[A-Za-z0-9_\-]{12,}`), redactedMark},                                     // Nebula tokens
	// R48-12: the whole Authorization / Proxy-Authorization header value (Digest and Negotiate values hold spaces, commas and quotes).
	{regexp.MustCompile(`(?i)\b((?:proxy-)?authorization\s*:[ \t]*)[^\r\n]+`), "${1}" + redactedMark},
	{regexp.MustCompile(`(?i)("(?:proxy-)?authorization"\s*:\s*")(?:[^"\\]|\\.)*"`), "${1}" + redactedMark + `"`},
	// R47-03: whole Cookie / Set-Cookie header lines and JSON header members (values hold spaces and semicolons).
	{regexp.MustCompile(`(?i)\b((?:set-)?cookie\s*:[ \t]*)[^\r\n"]+`), "${1}" + redactedMark},
	{regexp.MustCompile(`(?i)("(?:set-)?cookie"\s*:\s*")[^"]*"`), "${1}" + redactedMark + `"`},
	// quoted values may contain spaces: take everything up to the closing quote
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]*(?:` + secretWords + `)[A-Za-z0-9_.\-]*["']?\s*[:=]\s*)(?:"[^"\r\n]*"|'[^'\r\n]*')`), `${1}"` + redactedMark + `"`},
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]*(?:` + secretWords + `)[A-Za-z0-9_.\-]*["']?\s*[:=]\s*["']?)[^\s"',;&}\[][^\s"',;&}]{2,}`), "${1}" + redactedMark},
	// short generic names need a word boundary (auth, sid) or a long high entropy value (key)
	{regexp.MustCompile(`(?i)(\b(?:auth|sid)["']?\s*[:=]\s*["']?)[^\s"',;&}\[][^\s"',;&}]{2,}`), "${1}" + redactedMark},
	{regexp.MustCompile(`(?i)(\bkey["']?\s*[:=]\s*["']?)[A-Za-z0-9+/_\-]{20,}`), "${1}" + redactedMark},
	// OAuth style callback parameters
	{regexp.MustCompile(`(?i)([?&](?:code|state|sid|session[_\-]?id)=)[^\s&"'#]+`), "${1}" + redactedMark},
	// a 40 character base64 string close to the word "secret" (AWS secret access key)
	{regexp.MustCompile(`(?i)(secret[^\r\n]{0,40}?[\s:="']+)[A-Za-z0-9/+]{40}\b`), "${1}" + redactedMark},
	{regexp.MustCompile(`(?i)(://[^/\s:@]*:)[^@\s/\[][^@\s/]{2,}@`), "${1}" + redactedMark + "@"}, // password inside a URL
}

// Redact removes credential shaped text from s and returns the cleaned text and the number of replacements.
// It is shape based and best effort: it cannot know a secret it does not recognise. The real control for what may
// leave the tenant is the data class work of the AI gateway (ADR 0003), not this pass.
func Redact(s string) (string, int) {
	n := 0
	for _, p := range secretPatterns {
		s = p.re.ReplaceAllStringFunc(s, func(m string) string {
			r := p.re.ReplaceAllString(m, p.repl)
			if r != m { // already redacted text is left alone and not counted again
				n++
			}
			return r
		})
	}
	return s, n
}

// egressInfo describes one outbound payload for the audit row. It never holds the text.
type egressInfo struct {
	Hash       string // sha256 of the final payload
	Bytes      int
	Redactions int
}

// prepareEgress returns a redacted copy of req (the stored history is not changed) and what to audit about it.
func prepareEgress(req ChatRequest) (ChatRequest, egressInfo) {
	var info egressInfo
	red := func(s string) string {
		out, n := Redact(s)
		info.Redactions += n
		return out
	}
	out := req
	out.System = red(req.System)
	out.Messages = make([]Msg, len(req.Messages))
	for i, m := range req.Messages {
		m.Text = red(m.Text)
		if len(m.ToolCalls) > 0 {
			calls := make([]ToolCall, len(m.ToolCalls))
			for j, c := range m.ToolCalls {
				c.Input = json.RawMessage(red(string(c.Input)))
				if !json.Valid(c.Input) {
					c.Input = json.RawMessage(`{}`)
				}
				calls[j] = c
			}
			m.ToolCalls = calls
		}
		out.Messages[i] = m
	}
	b, _ := json.Marshal(out)
	sum := sha256.Sum256(b)
	info.Hash, info.Bytes = hex.EncodeToString(sum[:]), len(b)
	return out, info
}
