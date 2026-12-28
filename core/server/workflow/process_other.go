//go:build !linux

package workflow

import (
	"os"
	"syscall"
)

const processSupported = false

func workerSysProcAttr(bool) *syscall.SysProcAttr { return &syscall.SysProcAttr{} }
func signalWorker(_ int, p *os.Process) {
	if p != nil {
		_ = p.Kill()
	}
}
func killLeftovers(int)                     {}
func probeHost([]string) (bool, bool, bool) { return false, false, false }
func applyRlimits(int, int64, uint64, bool) {}
func restrictFilesystem(string) bool        { return false }

const (
	probeLandlockMissing = 10
	probeSeccompMissing  = 11
	probeBothMissing     = 12
)

func waitNoReap(int) {}
