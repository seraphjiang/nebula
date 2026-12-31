//go:build !allinone

package main

import "io/fs"

// edition names the build: the vanilla core carries no extension packages (DIST-1, docs/RELEASING.md).
const edition = "core"

// embeddedTree is the extension tree compiled into the binary; the core build has none.
func embeddedTree() (fs.FS, []byte) { return nil, nil }
