package manifest

import (
	"fmt"
	"path"
	"strings"
)

// The only file types /ext/ will serve from an extension's web/ tree (docs/SECURITY-DESIGN-REVIEW.md S-001). Every one is
// a subresource type: none is a document that a browser renders with the origin's authority when it is navigated to.
// The map value is the Content-Type the server sends, whatever the file holds (no sniffing, ever).
var servableWebTypes = map[string]string{
	".js":    "text/javascript; charset=utf-8",
	".mjs":   "text/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".json":  "application/json",
	".map":   "application/json",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".webp":  "image/webp",
	".gif":   "image/gif",
	".woff2": "font/woff2",
	".wasm":  "application/wasm",
	".txt":   "text/plain; charset=utf-8",
	// Inert media and text the help extension ships (X30): a browser never runs these, and nosniff plus the sandbox CSP apply.
	".md":   "text/markdown; charset=utf-8",
	".vtt":  "text/vtt; charset=utf-8",
	".webm": "video/webm",
}

// Document-like types that run or load active content when navigated to. Refused at install and never served.
var activeWebTypes = map[string]bool{".html": true, ".htm": true, ".xhtml": true, ".shtml": true, ".svg": true, ".svgz": true, ".xml": true, ".xsl": true, ".xslt": true, ".pdf": true, ".mht": true, ".mhtml": true}

// Source and documentation types that may sit in a package next to the build output (they are never served, see ServableWebType).
var inertWebTypes = map[string]bool{".ts": true, ".tsx": true, ".jsx": true, ".mts": true}

// ServableWebType returns the fixed Content-Type for a file name, or false when /ext/ must not serve it.
func ServableWebType(name string) (string, bool) {
	ct, ok := servableWebTypes[strings.ToLower(path.Ext(name))]
	return ct, ok
}

// CheckWebFile is the package reader rule: a file under web/ must be a servable type, or an inert source type that is never served.
// html, svg, xml and pdf are named in the error so an author knows what to change. Paths outside web/ are not checked here.
func CheckWebFile(name string) error {
	if !strings.HasPrefix(strings.ToLower(name), "web/") {
		return nil
	}
	ext := strings.ToLower(path.Ext(name))
	switch {
	case activeWebTypes[ext]:
		return fmt.Errorf("%s: %s files cannot be shipped in web/ (they run as documents with the server's authority when opened); put the markup in the JavaScript bundle and use a png, webp or data: URL for images", name, ext)
	case servableWebTypes[ext] != "" || inertWebTypes[ext]:
		return nil
	}
	return fmt.Errorf("%s: files of type %q cannot be shipped in web/; allowed: .js .mjs .css .json .map .png .jpg .webp .gif .woff2 .wasm .txt .md .vtt .webm (and .ts .tsx .jsx .mts sources, which are never served)", name, ext)
}
