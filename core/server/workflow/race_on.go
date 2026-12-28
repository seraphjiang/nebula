//go:build race

package workflow

// The race detector reserves terabytes of address space, so the worker cannot run under an address space limit in a -race test binary.
const raceEnabled = true
