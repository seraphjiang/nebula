//go:build !schedulerfault

package scheduler

// faultAt is the hook of the chaos suite (SCHEDULER 13, CH-S1 to CH-S12, X35.2e). In a release build it answers "no fault" and the compiler
// removes the calls; the injection code is in fault_on.go behind the build tag schedulerfault, which no release build sets.
func faultAt(point string) error { return nil }
