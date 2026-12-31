// Package shellassets embeds the built web shell (npm run build:shell copies dist/shell here).
// A fresh checkout has no build output: Files() then reports false and the server shows a placeholder page.
package shellassets

import (
	"embed"
	"errors"
	"io/fs"
	"strings"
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

// Marker is the empty rule scripts/build.mjs puts between the design system's rules and the shell's own in shell.css;
// shell/kit/pagecss.ts copies the sheet up to it into shadow roots.
const Marker = ".nb-shell-rules{}"

// Check says whether a shell build is complete enough to be served: it must carry shell.css with the kit rules before Marker and the
// shell rules after it. A build without them would ship unstyled views.
func Check(fsys fs.FS) error {
	b, err := fs.ReadFile(fsys, "shell.css")
	if err != nil {
		return errors.New("the shell build has no shell.css: views would be unstyled")
	}
	css := string(b)
	i := strings.Index(css, Marker)
	if i < 0 {
		return errors.New("shell.css lacks the " + Marker + " marker: views in shadow roots would be unstyled")
	}
	if strings.TrimSpace(css[:i]) == "" || strings.TrimSpace(css[i+len(Marker):]) == "" {
		return errors.New("shell.css has nothing before or after the " + Marker + " marker")
	}
	return nil
}
