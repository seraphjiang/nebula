package manifest

import "testing"

func TestIsReservedID(t *testing.T) {
	for _, id := range []string{"nebula.dashboards", "nebula.evil", "Nebula.Dashboards", "NEBULA.x", " nebula.x", "nebula.x ", "nebula", "nebula.", "nebula..x", "nebula.x.", "core.x", "Core.shell", "nebula\u200b.x", "n\u0435bula.x", "nebula\u2024x", "ｎebula.x", "neb\tula.x"} {
		if !IsReservedID(id) {
			t.Errorf("%q must be reserved", id)
		}
	}
	for _, id := range []string{"acme.hello", "nebulax.hello", "acme.nebula.x", "mynebula.x", "corex.y", "acme.core.x", ""} {
		if IsReservedID(id) {
			t.Errorf("%q must not be reserved", id)
		}
	}
}
