//go:build race

package extkv

// raceDetector is true when the tests run under -race, which slows timing checks by ten times or more.
const raceDetector = true
