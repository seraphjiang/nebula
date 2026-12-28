//go:build !linux

package workflow

import (
	"os"
	"syscall"
)

const processSupported = false

func workerSysProcAttr(bool) *syscall.SysProcAttr { return &syscall.SysProcAttr{} }
func killGroup(_ int, p *os.Process) {
	if p != nil {
		_ = p.Kill()
	}
}
func probeNamespaces([]string) bool { return false }
func setRlimits(int64, uint64)      {}
