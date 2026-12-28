//go:build schedulerfault

package scheduler

import (
	"errors"
	"sync"
)

// ErrFaultDie is what a fault point answers for "the process was killed here": the code that sees it stops at once and writes nothing
// more, exactly as a SIGKILL would leave things.
var ErrFaultDie = errors.New("scheduler: fault injected (process died)")

var faults = struct {
	sync.Mutex
	m map[string]func() error
}{m: map[string]func() error{}}

// SetFault installs f for a point (nil removes it). Points: "run_started" (the run row is Running, the kind has not begun), "after_effect"
// (the kind returned, the result is not stored), "db.write" (every write of a job or a run).
func SetFault(point string, f func() error) {
	faults.Lock()
	defer faults.Unlock()
	if f == nil {
		delete(faults.m, point)
		return
	}
	faults.m[point] = f
}

// ClearFaults removes every fault.
func ClearFaults() { faults.Lock(); faults.m = map[string]func() error{}; faults.Unlock() }

func faultAt(point string) error {
	faults.Lock()
	f := faults.m[point]
	faults.Unlock()
	if f == nil {
		return nil
	}
	return f()
}
