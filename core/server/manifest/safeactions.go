package manifest

import (
	"encoding/json"
	"regexp"
)

var safeActionIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// SafeActions returns the ids listed in contributes.agent.safeActions: the agent actions the extension may run without a click once it holds
// agent:contribute (R115-02). The install review and the center review show them (R116-04). Ids of another form and more than 100 are ignored;
// the result is never nil.
func (m *Manifest) SafeActions() []string {
	out := []string{}
	if m == nil {
		return out
	}
	var v struct {
		Contributes struct {
			Agent struct {
				SafeActions []string `json:"safeActions"`
			} `json:"agent"`
		} `json:"contributes"`
	}
	if json.Unmarshal(m.Raw, &v) != nil {
		return out
	}
	for _, id := range v.Contributes.Agent.SafeActions {
		if len(out) < 100 && safeActionIDRe.MatchString(id) {
			out = append(out, id)
		}
	}
	return out
}
