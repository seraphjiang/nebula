package extensions

import "testing"

// journey:emit (X33.2) is implicit: requesting it needs no approval, anything else still does.
func TestImplicitPermissionNeedsNoApproval(t *testing.T) {
	if got := missing([]string{"kv", "journey:emit"}, []string{"kv"}); len(got) != 0 {
		t.Errorf("journey:emit must not be pending: %v", got)
	}
	if got := missing([]string{"kv", "journey:emit", "datasource:*"}, []string{"kv"}); len(got) != 1 || got[0] != "datasource:*" {
		t.Errorf("other permissions still need approval: %v", got)
	}
}
