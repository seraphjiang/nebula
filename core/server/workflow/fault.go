//go:build !workflowfault

package workflow

// FaultKind is a fault the chaos suite (WORKFLOWS 8.1, X41.7) injects into the worker. In a release build the hook is compiled out:
// faultAt always answers "none" and the compiler removes the calls. The injection code lives in fault_on.go behind the build tag
// workflowfault, which no release build sets.
type FaultKind int

const (
	FaultNone    FaultKind = iota
	FaultDie               // the worker vanishes: no more messages, no heartbeats (a SIGKILL)
	FaultSpin              // the worker burns CPU and ignores cancellation, still heartbeating (an infinite loop)
	FaultStall             // the worker stops all I/O and ignores cancellation (a hang)
	FaultOOM               // the worker tries to hold far more memory than its limit
	FaultGarbage           // the worker sends malformed, replayed and foreign frames
	FaultHuge              // the worker sends one oversized message
)

// Fault is one injected fault with a size for the kinds that need one.
type Fault struct {
	Kind FaultKind
	N    int64
}

func faultAt(point, id string) Fault { return Fault{} }
