package center

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ServePath is where the signed tree is served, read only and without credentials: it holds only what was approved and published (EC13).
const ServePath = "/center/v1/"

var (
	reServeIndex = regexp.MustCompile(`^/(index\.json|index\.json\.minisig)$`)
	reServePkg   = regexp.MustCompile(`^/([a-z0-9]+(?:\.[a-z0-9-]+)+)/([0-9][0-9A-Za-z.+-]{0,63})/([a-z0-9.-]+)-([0-9][0-9A-Za-z.+-]{0,63})\.nebulaext(\.minisig|\.attest)?$`)
)

// serve answers GET and HEAD for exactly the files of the current tree: index.json, its signature, and per published version the package, the
// publisher's signature and the attestation. Everything else is 404; there is no directory listing and no path outside the current directory.
// The files are checked against a pattern before the file system is touched, so no `..`, encoded separator or odd name reaches it.
func (s *Service) serve(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	if s.o.Public == nil || !s.o.Public(r.Context()) || s.o.PublicTenant == nil {
		http.NotFound(w, r)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, strings.TrimSuffix(ServePath, "/"))
	var kind string
	switch {
	case reServeIndex.MatchString(rel):
		kind = "index"
	case func() bool {
		m := reServePkg.FindStringSubmatch(rel)
		return m != nil && m[1] == m[3] && m[2] == m[4]
	}():
		kind = "package"
	default:
		http.NotFound(w, r)
		return
	}
	cur := s.TreeDir(s.o.PublicTenant())
	full := filepath.Join(cur, filepath.FromSlash(rel))
	// the tree links published packages from the object store; whatever a link points at must still be inside this tenant's tree
	root, rerr1 := filepath.EvalSymlinks(s.root(s.o.PublicTenant()))
	real, rerr2 := filepath.EvalSymlinks(full)
	if rerr1 != nil || rerr2 != nil || !strings.HasPrefix(real, root+string(filepath.Separator)) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(real)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	switch {
	case strings.HasSuffix(rel, ".json"):
		h.Set("Content-Type", "application/json")
	case strings.HasSuffix(rel, ".nebulaext"):
		h.Set("Content-Type", "application/gzip")
	default:
		h.Set("Content-Type", "text/plain; charset=utf-8")
	}
	if kind == "index" { // changes with every publish: revalidate, with an ETag of the bytes
		h.Set("Cache-Control", "public, max-age=60, must-revalidate")
		sum := sha256.New()
		b := make([]byte, 0, st.Size())
		buf := make([]byte, 32<<10)
		for {
			n, rerr := f.Read(buf)
			b = append(b, buf[:n]...)
			sum.Write(buf[:n])
			if rerr != nil {
				break
			}
		}
		et := `"` + hex.EncodeToString(sum.Sum(nil))[:32] + `"`
		h.Set("ETag", et)
		if r.Header.Get("If-None-Match") == et {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		h.Set("Content-Length", fmtInt(int64(len(b))))
		if r.Method != http.MethodHead {
			_, _ = w.Write(b)
		}
		return
	}
	// a published version never changes: its bytes are named by the digest in the index
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, "", time.Time{}, f)
}

// Routes mounts the read only tree. Only GET (and HEAD) exist for the pattern; other methods get 405 from the mux.
func (s *Service) Routes(mux *http.ServeMux, _ string) {
	mux.HandleFunc("GET "+ServePath, s.serve)
}
