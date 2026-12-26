package httpapi

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/shellassets"
)

// shellFS is where the shell build comes from; tests replace it.
var shellFS = shellassets.Files

// serveShell serves index.html with the base path filled in. Without a build it shows a placeholder.
func (s *Server) serveShell(w http.ResponseWriter, r *http.Request) {
	files, ok := shellFS()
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
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write(bytes.ReplaceAll(raw, []byte("__NEBULA_BASE__"), []byte(htmlAttrEscape(s.cfg.BasePath))))
}

func htmlAttrEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// serveShellAsset serves /_shell/<file> (never index.html, which goes through serveShell).
func (s *Server) serveShellAsset(w http.ResponseWriter, r *http.Request) {
	files, ok := shellFS()
	name := r.PathValue("path")
	if !ok || name == "" || name == "index.html" || strings.Contains(name, "..") || path.Clean(name) != name {
		s.writeErr(w, r, apierr.NotFound("no such shell asset", ""))
		return
	}
	if fi, err := fs.Stat(files, name); err != nil || fi.IsDir() {
		s.writeErr(w, r, apierr.NotFound("no such shell asset", ""))
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFileFS(w, r, files, name)
}

// shellFallback serves the shell for browser navigations to client-side routes (e.g. /hello).
// API, extension and asset prefixes are excluded so typos there still get a JSON 404.
func (s *Server) shellFallback(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		return false
	}
	for _, p := range []string{"/v1/", "/x/", "/ext/", "/_shell/", "/_dev/", "/__dev/"} {
		if strings.HasPrefix(r.URL.Path, p) {
			return false
		}
	}
	if _, ok := shellFS(); !ok {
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
<p>The API is running (version %s). The web shell is not built in this binary: run npm run build:shell, then npm run build.</p>
<ul><li><a href="%s/openapi.json">openapi.json</a></li><li><a href="%s/llms.txt">llms.txt</a></li><li><code>POST %s/mcp</code> (MCP)</li><li><code>GET %s/healthz</code></li></ul>`,
		s.cfg.Version, s.cfg.BasePath, s.cfg.BasePath, s.cfg.BasePath, s.cfg.BasePath)
}
