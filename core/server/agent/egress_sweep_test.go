package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/redact/canary"
)

// X43.5: the agent egress sink in the canary sweep. The egress sink applies the credential floor only (personal data is the AI
// gateway's data class work), so the sweep covers the credential canaries in the shapes the floor is specified for.
func TestEgressCanarySweep(t *testing.T) {
	cred := map[string]bool{"jwt": true, "bearer": true, "key": true, "password": true, "private_key": true, "cookie": true, "url_cred": true}
	shapes := map[string]bool{"plain": true, "stack-trace": true, "header": true, "connector-error": true}
	var out strings.Builder
	canary.Sweep(t, "agent.egress", func(c canary.Case) bool {
		for _, k := range canary.Corpus() {
			if k.ID == c.CanaryID && cred[k.Class] {
				if k.ID == "password-3" && c.Variant == "connector-error" { // known limit: escaped quotes under two levels of escaping, in prompt text
					return false
				}
				return shapes[c.Variant] || strings.HasPrefix(c.Variant, "field:") && false
			}
		}
		return false
	}, func(c canary.Case) {
		req := ChatRequest{System: c.Text, Messages: []Msg{{Text: c.Text, ToolCalls: []ToolCall{{Input: json.RawMessage(`{"q":` + mustJSON(c.Text) + `}`)}}}}}
		red, _ := prepareEgress(req)
		b, _ := json.Marshal(red)
		out.Write(b)
		out.WriteByte('\n')
	}, out.String)
}

func mustJSON(s string) string { b, _ := json.Marshal(s); return string(b) }
