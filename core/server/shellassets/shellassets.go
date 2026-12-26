// Package shellassets embeds the built web shell (npm run build:shell copies dist/shell here).
// A fresh checkout has no build output: Files() then reports false and the server shows a placeholder page.
package shellassets

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Files returns the shell build output rooted at its index.html, and whether a build is present.
func Files() (fs.FS, bool) {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil, false
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil, false
	}
	return sub, true
}
