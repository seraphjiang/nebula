//go:build race

package redact

// The race detector makes the differential corpus ten times slower; the shortcuts it checks have no concurrency.
const scale = 4
