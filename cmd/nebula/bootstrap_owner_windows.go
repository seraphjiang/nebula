//go:build windows

package main

import "os"

func statOwner(string, os.FileInfo) (int, bool) { return 0, false }
