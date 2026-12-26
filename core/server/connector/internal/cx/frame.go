package cx

import (
	"math"
	"time"
)

// FiniteOrNil converts non-finite floats (NaN, +-Inf), which JSON cannot carry, to nil.
func FiniteOrNil(f float64) any {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return f
}

// Clamp returns v bounded to [1,max], using def when v <= 0.
func Clamp(v, def, max int) int {
	if v <= 0 {
		v = def
	}
	if v > max {
		v = max
	}
	return v
}

func RFC3339(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
