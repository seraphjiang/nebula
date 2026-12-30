//go:build windows

package main

import (
	"errors"
	"io"
)

var errServerRunning = errors.New("a server is running on this data directory: stop it first, then run this command again")

// lockDataDir is not available on this platform: the operator must stop the server first (docs/AUDIT.md).
func lockDataDir(dir string, exclusive bool) (io.Closer, error) { return nopCloser{}, nil }

type nopCloser struct{}

func (nopCloser) Close() error { return nil }
