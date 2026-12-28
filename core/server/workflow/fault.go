//go:build !workflowfault

package workflow

import "encoding/json"

// FaultKind is a fault the chaos suite (WORKFLOWS 8.1, X41.7) injects into the worker. In a release build the hook is compiled out:
// faultAt always answers "none" and the compiler removes the calls. The injection code lives in fault_on.go behind the build tag
// workflowfault, which no release build sets.
type FaultKind int

const (
	FaultNone      FaultKind = iota
	FaultDie                 // the worker vanishes: no more messages, no heartbeats (a SIGKILL)
	FaultSpin                // the worker burns CPU and ignores cancellation, still heartbeating (an infinite loop)
	FaultStall               // the worker stops all I/O and ignores cancellation (a hang)
	FaultOOM                 // the worker tries to hold far more memory than its limit
	FaultGarbage             // the worker sends malformed, replayed and foreign frames
	FaultHuge                // the worker sends one oversized message
	FaultAlloc               // the worker really allocates N bytes (process executor: the address space limit stops it)
	FaultFDs                 // the worker opens files until the descriptor limit stops it
	FaultFork                // the worker starts N helper processes and then spins
	FaultOpenFiles           // the worker tries to open the given paths and exits with 77 when one opens
)

// Fault is one injected fault with a size for the kinds that need one.
type Fault struct {
	Kind  FaultKind
	N     int64
	Paths []string // FaultOpenFiles: paths the worker tries to open, truncate, chmod, retime, label, rename and remove
	Socks []string // FaultOpenFiles: unix socket paths the worker tries to connect to
}

func faultAt(point, id string) Fault { return Fault{} }

// faultPlan and installFaultPlan carry the injected faults into a separate worker process; both are empty in a release build.
func faultPlan(def []byte) json.RawMessage { return nil }
func installFaultPlan(raw json.RawMessage) {}

func (r *runner) heavyFault(Fault) error { return nil }
