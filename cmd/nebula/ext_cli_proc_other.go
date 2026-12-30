//go:build !linux

package main

import "os/exec"

// confineChild has no kernel support off Linux: the dev server then stops only when `nebula ext dev` ends normally or is interrupted.
func confineChild(*exec.Cmd) {}
