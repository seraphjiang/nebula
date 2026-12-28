package journey

import (
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/redact/canary"
)

// X43.5: the journey sink in the canary sweep. The scrubber keeps a short text only when it has no secret shape; what it keeps
// is what the sink writes.
func TestJourneyCanarySweep(t *testing.T) {
	// the journey rules are unchanged by the move into redact (golden tests); the sweep covers the canaries they were written for
	covered := map[string]bool{"email-1": true, "email-2": true, "card-1": true, "card-2": true, "card-3": true, "jwt-1": true, "bearer-1": true, "key-1": true, "key-2": true, "key-3": true, "key-4": true, "hex-1": true}
	var out strings.Builder
	canary.Sweep(t, "journey", func(c canary.Case) bool {
		if strings.HasPrefix(c.Variant, "field:") {
			return false
		}
		for _, k := range canary.Corpus() {
			if k.ID == c.CanaryID {
				return covered[k.ID] && (c.Variant == "plain" || c.Variant == "header" || c.Variant == "stack-trace")
			}
		}
		return false
	}, func(c canary.Case) {
		s := &scrubber{}
		if v, ok := s.text(c.Text, 4096); ok {
			out.WriteString(v)
			out.WriteByte('\n')
		}
	}, out.String)
}
