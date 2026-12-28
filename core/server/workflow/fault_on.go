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
	FaultOpenFiles
)

// Fault is one injected fault with a size for the kinds that need one.
type Fault struct {
	Kind  FaultKind
	N     int64
	Paths []string // FaultOpenFiles: paths the worker tries to open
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
			rd, wr, err := os.Pipe() // no path: the filesystem rules do not matter for descriptor exhaustion
			if err != nil {
				break
			}
			files = append(files, rd, wr)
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
		started := 0
		for i := 0; i < int(max(f.N, 10)); i++ {
			if exec.Command(os.Args[0], "workflow-sleep").Start() == nil {
				started++
			}
		}
		if started > 400 {
			os.Exit(9) // the process limit did not hold
		}
		for {
			select {
			case <-r.kill:
				r.dead.Store(true)
				return errDied
			default:
			}
		}
	case FaultOpenFiles:
		// a path that opens is a hole in the filesystem rules; the private temp dir must stay usable
		for _, p := range f.Paths {
			for _, flag := range []int{os.O_RDONLY, os.O_RDWR} {
				if fh, err := os.OpenFile(p, flag, 0); err == nil {
					_ = fh.Close()
					os.Exit(77)
				}
			}
		}
		if fh, err := os.CreateTemp(os.Getenv("TMPDIR"), "ok-"); err != nil {
			os.Exit(78)
		} else {
			_ = fh.Close()
		}
		return nil
	}
	return nil
}
