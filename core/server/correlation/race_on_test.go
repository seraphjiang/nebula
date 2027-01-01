//go:build race

package correlation

// raceDetector is true under -race, which slows a timing check ten times or more.
const raceDetector = true
