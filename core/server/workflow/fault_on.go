//go:build workflowfault

package workflow

import "sync"

type FaultKind int

const (
	FaultNone FaultKind = iota
	FaultDie
	FaultSpin
	FaultStall
	FaultOOM
	FaultGarbage
	FaultHuge
)

// Fault is one injected fault with a size for the kinds that need one.
type Fault struct {
	Kind FaultKind
	N    int64
}

var (
	faultMu    sync.Mutex
	faultHooks = map[string]func(id string) Fault{}
)

// SetFault installs a hook for a point ("step.started", "query.begin", "write.accepted") and returns the function that removes it.
// Only the chaos tests call it; the file is not part of a release build.
func SetFault(point string, f func(id string) Fault) (remove func()) {
	faultMu.Lock()
	faultHooks[point] = f
	faultMu.Unlock()
	return func() { faultMu.Lock(); delete(faultHooks, point); faultMu.Unlock() }
}

func faultAt(point, id string) Fault {
	faultMu.Lock()
	f := faultHooks[point]
	faultMu.Unlock()
	if f == nil {
		return Fault{}
	}
	return f(id)
}
