package datasource

import (
	"testing"
	"time"
)

// R146-01: one principal's refusals are bounded per minute, and the next minute's first row says how many were left out.
func TestHiddenDenialsAreBoundedAndCounted(t *testing.T) {
	var h hiddenDenials
	t0 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	wrote := 0
	for i := 0; i < 25; i++ {
		if w, c := h.take("tok-a", t0.Add(time.Duration(i)*time.Second)); w {
			wrote++
			if c != 0 {
				t.Fatal("a carried count in the first window")
			}
		}
	}
	if wrote != hiddenDenialRows {
		t.Fatalf("%d rows in a minute, want %d", wrote, hiddenDenialRows)
	}
	if w, _ := h.take("tok-b", t0.Add(30*time.Second)); !w {
		t.Error("another principal shares the bound")
	}
	w, carried := h.take("tok-a", t0.Add(61*time.Second))
	if !w || carried != 5 {
		t.Errorf("next window: write=%v carried=%d, want true and 5", w, carried)
	}
}
