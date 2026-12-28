package httpapi

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/shellassets"
)

// shellFS is where the shell build comes from; tests replace it.
var shellFS = shellassets.Files

// shell returns the shell files: the directory configured with ShellDir (development: `nebula dev` serves the
// freshly built dist/shell so a shell change needs no server rebuild), otherwise the build embedded in the binary.
func (s *Server) shell() (fs.FS, bool) {
	if s.cfg.ShellDir != "" {
		d := os.DirFS(s.cfg.ShellDir)
		if _, err := fs.Stat(d, "index.html"); err != nil {
			return nil, false
		}
		return d, true
	}
	return shellFS()
}

// shellCSP confines everything running in the shell page, extensions included: no connection, image, font, frame,
// worker, form post or script to another origin, no plugins, no <base> rewriting, no framing by others.
// script-src needs 'unsafe-inline' only because the import map the shell builds from /v1/boot is an inline script
// (import maps cannot be loaded from a URL); style-src needs it for the styles the shell and extensions set.
// worker-src blob: keeps any script under /ext/ (or the shell) from being registered as a worker or service worker (R43-08); only host-made blob workers run.
// What this cannot stop (navigation, window.open, link clicks) is listed in docs/ISOLATION.md.
const shellCSP = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; media-src 'self'; " +
	"connect-src 'self'; frame-src 'none'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'; worker-src blob:; manifest-src 'self'"

// shellCSPFor is shellCSP with frame-src opened to the sandbox frame host and nothing else, when a module configured one (X32.2). The
// source is an origin plus the /_sbx/frame/ path, so even with the host equal to the shell origin no other same-origin document is frameable.
func (s *Server) shellCSPFor(r *http.Request) string {
	if s.frameSrc == nil {
		return shellCSP
	}
	src := strings.TrimSpace(s.frameSrc(r))
	if src == "" || strings.ContainsAny(src, ";, '\"") || src == "*" {
		return shellCSP
	}
	return strings.Replace(shellCSP, "frame-src 'none'", "frame-src "+src, 1)
}

// serveShell serves index.html with the base path filled in. Without a build it shows a placeholder.
func (s *Server) serveShell(w http.ResponseWriter, r *http.Request) {
	files, ok := s.shell()
	if !ok {
		s.servePlaceholder(w)
		return
	}
	raw, err := fs.ReadFile(files, "index.html")
	if err != nil {
		s.servePlaceholder(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", s.shellCSPFor(r))
	serveAssetBytes(w, r, "index.html", bytes.ReplaceAll(raw, []byte("__NEBULA_BASE__"), []byte(htmlAttrEscape(s.cfg.BasePath))), s.cfg.ShellDir == "", true, true)
}

func htmlAttrEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// serveShellAsset serves /_shell/<file> (never index.html, which goes through serveShell).
func (s *Server) serveShellAsset(w http.ResponseWriter, r *http.Request) {
	files, ok := s.shell()
	name := r.PathValue("path")
	if !ok || name == "" || name == "index.html" || strings.Contains(name, "..") || path.Clean(name) != name {
		s.writeErr(w, r, apierr.NotFound("no such shell asset", ""))
		return
	}
	fi, err := fs.Stat(files, name)
	if err != nil || fi.IsDir() {
		s.writeErr(w, r, apierr.NotFound("no such shell asset", ""))
		return
	}
	if fi.Size() > compressMaxSize {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, files, name)
		return
	}
	data, err := fs.ReadFile(files, name)
	if err != nil {
		s.writeErr(w, r, apierr.NotFound("no such shell asset", ""))
		return
	}
	// The development server (ShellDir) serves the freshly built files as they are: no encoder cost per rebuild.
	serveAssetBytes(w, r, name, data, s.cfg.ShellDir == "", true, false)
}

// shellFallback serves the shell for browser navigations to client-side routes (e.g. /hello).
// API, extension and asset prefixes are excluded so typos there still get a JSON 404.
func (s *Server) shellFallback(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		return false
	}
	for _, p := range []string{"/v1/", "/x/", "/ext/", "/_sbx/", "/_shell/", "/_dev/", "/__dev/"} {
		if strings.HasPrefix(r.URL.Path, p) {
			return false
		}
	}
	if _, ok := s.shell(); !ok {
		return false
	}
	s.serveShell(w, r)
	return true
}

func (s *Server) servePlaceholder(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width,initial-scale=1">
<title>Nebula</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1rem;color:#222}code{background:#eee;padding:.1em .3em;border-radius:3px}@media(prefers-color-scheme:dark){body{background:#111;color:#ddd}code{background:#333}}</style>
<h1>Nebula</h1>
<p>The API is running. The web shell is not built in this binary: run npm run build:shell, then npm run build.</p>
<ul><li><a href="%s/openapi.json">openapi.json</a></li><li><a href="%s/llms.txt">llms.txt</a></li><li><code>POST %s/mcp</code> (MCP)</li><li><code>GET %s/healthz</code></li></ul>`,
		s.cfg.BasePath, s.cfg.BasePath, s.cfg.BasePath, s.cfg.BasePath)
}
