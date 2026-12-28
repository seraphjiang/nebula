package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	rdc "nebula.dev/nebula/core/server/redact"
)

// Egress hardening for model calls (S-025, X32.19). Every ChatRequest passes through prepareEgress exactly once,
// immediately before the provider adapter sees it: one redaction pass over the system prompt, every message
// (including tool results and tool call arguments), then a hash and size of the final payload for the audit row.

// The credential rules live in core/server/redact (X43.3a, the one redaction library); this sink is the "agent.egress" sink
// (floor only, "[redacted]" mark, no size cap, no time budget), proven unchanged by redact/testdata/golden_egress.json.
var egressEngine = rdc.NewEngine(rdc.Options{})

// Redact removes credential shaped text from s and returns the cleaned text and the number of replacements.
// It is shape based and best effort: it cannot know a secret it does not recognise. The real control for what may
// leave the tenant is the data class work of the AI gateway (ADR 0003), not this pass.
func Redact(s string) (string, int) {
	out, rep := egressEngine.Text(rdc.SinkAgentEgress, s)
	return out, rep.Total()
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
				// Canary sweep finding (X43.5): a credential inside a JSON string inside the arguments hides behind escaped quotes
				// from the text rules. Redact every string of the decoded arguments too, and keys that name a secret.
				var g any
				if json.Unmarshal(c.Input, &g) == nil {
					if b, err := json.Marshal(redactJSON(g, red)); err == nil {
						c.Input = b
					}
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

// redactJSON redacts every string leaf of decoded tool arguments and masks the value of a member whose name says it is a secret.
func redactJSON(v any, red func(string) string) any {
	switch x := v.(type) {
	case string:
		return red(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = redactJSON(e, red)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if _, isStr := e.(string); isStr && rdc.SecretFieldName(k) {
				out[k] = rdc.MarkEgress
				continue
			}
			out[k] = redactJSON(e, red)
		}
		return out
	}
	return v
}
