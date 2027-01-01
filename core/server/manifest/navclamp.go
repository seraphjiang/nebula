package manifest

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
)

var clampLogged sync.Map // extension id -> struct{}: the clamp is logged once per id per process

// clampNav is the lenient reader's side of the nav caps (R197-01): a manifest that was valid when installed but is over a cap today must not stop the
// server or the extension from loading. Over-long nav strings are clipped, entries past MaxNavEntries are dropped, and the manifest bytes are rewritten
// (so the shell is sent the clamped form). Anything that does not parse as expected is returned unchanged for the normal error path. Logged once per id.
func clampNav(raw []byte) ([]byte, string) {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return raw, ""
	}
	var con map[string]json.RawMessage
	if json.Unmarshal(top["contributes"], &con) != nil || con["nav"] == nil {
		return raw, ""
	}
	var nav []map[string]any
	if json.Unmarshal(con["nav"], &nav) != nil {
		return raw, ""
	}
	changed := false
	over := "" // R198-03: the first cap the manifest was over, for the install gate (CheckInstallRules)
	if len(nav) > MaxNavEntries {
		nav, changed, over = nav[:MaxNavEntries], true, fmt.Sprintf("contributes.nav has %d entries, at most %d are allowed", len(nav), MaxNavEntries)
	}
	clip := func(e map[string]any, k string, max int) {
		if v, ok := e[k].(string); ok {
			if r := []rune(v); len(r) > max {
				e[k], changed = string(r[:max]), true
				if over == "" {
					over = fmt.Sprintf("a contributes.nav %s is %d characters, at most %d are allowed", k, len(r), max)
				}
			}
		}
	}
	for _, e := range nav {
		clip(e, "id", MaxNavID)
		clip(e, "title", MaxNavTitle)
		clip(e, "section", MaxNavSection)
		clip(e, "route", MaxNavRoute)
	}
	if !changed {
		return raw, ""
	}
	b1, e1 := json.Marshal(nav)
	if e1 != nil {
		return raw, ""
	}
	con["nav"] = b1
	b2, e2 := json.Marshal(con)
	if e2 != nil {
		return raw, ""
	}
	top["contributes"] = b2
	out, e3 := json.Marshal(top)
	if e3 != nil {
		return raw, ""
	}
	var id string
	_ = json.Unmarshal(top["id"], &id)
	if len(id) > 80 {
		id = id[:80]
	}
	if _, seen := clampLogged.LoadOrStore(id, struct{}{}); !seen {
		slog.Warn("manifest navigation is over the caps; it was clamped", "extension", id, "maxEntries", MaxNavEntries)
	}
	return out, over
}
