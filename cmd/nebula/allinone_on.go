//go:build allinone

package main

import (
	"embed"
	"io/fs"
)

// edition names the build: the all-in-one carries every shipped extension as a signed tree (DIST-1, docs/RELEASING.md).
const edition = "allinone"

// The tree is written by `make dist-allinone` (scripts/dist.sh) into allinone/tree before this file is compiled; the key that signed it
// is the index.pub inside it, and the binary itself is the trust anchor: check the binary against SHA256SUMS.
//
//go:embed all:allinone/tree
var treeFS embed.FS

func embeddedTree() (fs.FS, []byte) {
	sub, err := fs.Sub(treeFS, "allinone/tree")
	if err != nil {
		return nil, nil
	}
	key, err := fs.ReadFile(sub, "index.pub")
	if err != nil {
		return nil, nil
	}
	return sub, key
}
