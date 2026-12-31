//go:build !windows

package main

import (
	"os"
	"syscall"
)

func statOwner(_ string, fi os.FileInfo) (int, bool) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int(st.Uid), true
	}
	return 0, false
}
