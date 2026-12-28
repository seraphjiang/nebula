//go:build workflowfault

package workflow

import (
	"encoding/json"
	"os"
	"os/exec"
	"sync"
)

type FaultKind int

const (
	FaultNone FaultKind = iota
	FaultDie
	FaultSpin
	FaultStall
	FaultOOM
	FaultGarbage
	FaultHuge
	FaultAlloc
	FaultFDs
	FaultFork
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

var faultPoints = []string{"step.started", "query.begin", "write.accepted"}

// faultPlan evaluates the installed hooks once per step and point in the control plane, so a separate worker process (which has no
// access to the test's closures) receives the answers in its envelope.
func faultPlan(raw []byte) json.RawMessage {
	d, err := ParseDefinition(raw)
	if err != nil {
		return nil
	}
	plan := map[string]Fault{}
	Walk(d.Steps, 1, func(st Step, _ int) {
		for _, p := range faultPoints {
			if p == "query.begin" && st.Type != "query" || p == "write.accepted" && st.Type != "write" {
				continue // the point is only reached by that step type, so stateful hooks count the same calls as inproc
			}
			if f := faultAt(p, st.ID); f.Kind != FaultNone {
				plan[p+"/"+st.ID] = f
			}
		}
	})
	if len(plan) == 0 {
		return nil
	}
	b, _ := json.Marshal(plan)
	return b
}

// installFaultPlan runs in the worker process and turns the plan back into hooks.
func installFaultPlan(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var plan map[string]Fault
	if json.Unmarshal(raw, &plan) != nil {
		return
	}
	for _, p := range faultPoints {
		SetFault(p, func(id string) Fault { return plan[p+"/"+id] })
	}
}

// heavyFault holds the faults that touch the operating system; they exist only in the chaos build.
func (r *runner) heavyFault(f Fault) error {
	switch f.Kind {
	case FaultAlloc:
		held := make([][]byte, 0, 16)
		for {
			b := make([]byte, 64<<20)
			for i := 0; i < len(b); i += 4096 {
				b[i] = 1
			}
			held = append(held, b)
			if int64(len(held))*(64<<20) > f.N {
				return nil
			}
		}
	case FaultFDs:
		var files []*os.File
		for i := 0; i < 100000; i++ {
			fh, err := os.Open(os.DevNull)
			if err != nil {
				break
			}
			files = append(files, fh)
		}
		n := len(files)
		for _, fh := range files {
			_ = fh.Close()
		}
		if n > 4096 {
			os.Exit(9) // the limit did not hold
		}
		return nil
	case FaultFork:
		for i := 0; i < 10; i++ {
			_ = exec.Command(os.Args[0], "workflow-sleep").Start()
		}
		for {
			select {
			case <-r.kill:
				r.dead.Store(true)
				return errDied
			default:
			}
		}
	}
	return nil
}
