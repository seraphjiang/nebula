package journey

import (
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/redact/canary"
)

// X43.5: the journey sink in the canary sweep. The scrubber keeps a short text only when it has no secret shape; what it keeps
// is what the sink writes.
func TestJourneyCanarySweep(t *testing.T) {
	covered := map[string]bool{"email": true, "card": true, "jwt": true, "bearer": true, "key": true, "hex": true}
	var out strings.Builder
	canary.Sweep(t, "journey", func(c canary.Case) bool {
		if strings.HasPrefix(c.Variant, "field:") {
			return false
		}
		for _, k := range canary.Corpus() {
			if k.ID == c.CanaryID {
				return covered[k.Class] && k.ID != "auth-header-1" && (c.Variant == "plain" || c.Variant == "header" || c.Variant == "stack-trace")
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
