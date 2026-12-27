package httpapi

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andybalholm/brotli"
)

// The type table of the host may lack video and caption types (a minimal container has no /etc/mime.types). Help tours (X30) are
// .webm videos with .vtt captions served from an extension's web/ directory: give them a fixed type, never a sniffed one.
func init() {
	_ = mime.AddExtensionType(".webm", "video/webm")
	_ = mime.AddExtensionType(".vtt", "text/vtt; charset=utf-8")
}

// Static asset delivery for the shell and extension web bundles: content negotiation (br, gzip), strong ETags,
// Cache-Control, 304 and Range through http.ServeContent. Compression happens on the first request of a given
// content and the result is cached in memory (keyed by the content hash, so a changed file is a new entry and an
// unchanged one is never recompressed). Nothing is added to the embedded build or the binary beyond the encoder.
const (
	compressMinSize = 1024     // below this the header overhead and CPU are not worth it: sent as is
	compressMaxSize = 4 << 20  // larger files are streamed uncompressed (extension payloads, not bundles)
	compressCacheMB = 32 << 20 // total bytes of cached compressed variants; the cache is dropped when exceeded
	brotliMax       = 11       // embedded shell: one time cost per release, the smallest output
	brotliCheap     = 5        // on demand, extension assets: fast first response
	gzipCheap       = 6
	immutableMaxAge = 365 * 24 * 3600
)

// hashedChunk matches esbuild's content-hashed names: chunks (chunk-[hash].js) and the shared kit (kit-<name>-[hash].js, kit-chunk-[hash].js). The name changes with the content.
var hashedChunk = regexp.MustCompile(`(^|/)(chunk|kit)-[A-Za-z0-9_-]{6,}\.(js|css)$`)

type variants struct {
	etag     string // strong validator of the identity bytes, without quotes
	br, gzip []byte
}

type inflight struct {
	done chan struct{}
	v    *variants
}

var assetCache = struct {
	sync.Mutex
	m     map[string]*variants
	calls map[string]*inflight
	bytes int
}{m: map[string]*variants{}, calls: map[string]*inflight{}}

// compressible reports whether a file type shrinks usefully; images, fonts (woff2) and archives are left alone.
func compressible(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".js", ".mjs", ".css", ".html", ".htm", ".json", ".map", ".svg", ".txt", ".xml", ".wasm", ".md", ".csv":
		return true
	}
	return false
}

// negotiate picks br, gzip or "" from an Accept-Encoding header (q values honoured, q=0 refuses, "*" matches).
func negotiate(h string) string {
	q := map[string]float64{}
	for _, part := range strings.Split(h, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		name = strings.ToLower(strings.TrimSpace(name))
		v := 1.0
		if k, val, ok := strings.Cut(strings.TrimSpace(params), "="); ok && strings.EqualFold(strings.TrimSpace(k), "q") {
			if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
				v = f
			}
		}
		q[name] = v
	}
	get := func(n string) float64 {
		if v, ok := q[n]; ok {
			return v
		}
		return q["*"]
	}
	if get("br") > 0 && get("br") >= get("gzip") {
		return "br"
	}
	if get("gzip") > 0 {
		return "gzip"
	}
	if get("br") > 0 {
		return "br"
	}
	return ""
}

// variantsFor returns the compressed forms of data. The expensive work runs outside the cache lock, once per
// distinct content (concurrent requests for the same content wait for the one compression, all others proceed).
// max selects the smallest output (embedded shell, compressed once per release); otherwise cheaper levels keep a
// first request for a large extension asset fast.
func variantsFor(data []byte, max bool) *variants {
	sum := sha256.Sum256(data)
	key := hex.EncodeToString(sum[:16])
	ck := key + "/cheap"
	if max {
		ck = key + "/max"
	}
	assetCache.Lock()
	if v, ok := assetCache.m[ck]; ok {
		assetCache.Unlock()
		return v
	}
	if c, ok := assetCache.calls[ck]; ok {
		assetCache.Unlock()
		<-c.done
		return c.v
	}
	c := &inflight{done: make(chan struct{})}
	assetCache.calls[ck] = c
	assetCache.Unlock()

	bq, gl := brotliCheap, gzipCheap
	if max {
		bq, gl = brotliMax, gzip.BestCompression
	}
	v := &variants{etag: key}
	var b bytes.Buffer
	bw := brotli.NewWriterLevel(&b, bq)
	_, _ = bw.Write(data)
	_ = bw.Close()
	v.br = append([]byte(nil), b.Bytes()...)
	b.Reset()
	gw, _ := gzip.NewWriterLevel(&b, gl)
	_, _ = gw.Write(data)
	_ = gw.Close()
	v.gzip = append([]byte(nil), b.Bytes()...)

	assetCache.Lock()
	if assetCache.bytes+len(v.br)+len(v.gzip) > compressCacheMB {
		assetCache.m, assetCache.bytes = map[string]*variants{}, 0
	}
	assetCache.m[ck] = v
	assetCache.bytes += len(v.br) + len(v.gzip)
	delete(assetCache.calls, ck)
	assetCache.Unlock()
	c.v = v
	close(c.done)
	return v
}

// serveAssetBytes writes data as the response for name. compress=false (development) skips encoding but still sets
// validators. The caller has already set headers that are specific to it (CSP, framing); Cache-Control is set here.
func serveAssetBytes(w http.ResponseWriter, r *http.Request, name string, data []byte, compress, max, revalidateOnly bool) {
	h := w.Header()
	if h.Get("Content-Type") == "" {
		ct := mime.TypeByExtension(path.Ext(name))
		if ct == "" {
			ct = http.DetectContentType(data)
		}
		h.Set("Content-Type", ct)
	}
	if h.Get("Cache-Control") != "" {
		// the caller chose (authenticated, per-user responses such as /ext/ are "private")
	} else if !revalidateOnly && hashedChunk.MatchString(name) {
		h.Set("Cache-Control", "public, max-age="+strconv.Itoa(immutableMaxAge)+", immutable")
	} else {
		h.Set("Cache-Control", "no-cache") // always revalidate (cheap 304 through the ETag)
	}
	body, etag := data, ""
	if compress && len(data) >= compressMinSize && compressible(name) && h.Get("Content-Encoding") == "" {
		h.Add("Vary", "Accept-Encoding")
		v := variantsFor(data, max)
		etag = `"` + v.etag
		enc := ""
		if r.Header.Get("Range") == "" { // a byte range addresses the identity representation
			enc = negotiate(r.Header.Get("Accept-Encoding"))
		}
		switch enc {
		case "br":
			body, etag = v.br, etag+`-br"`
			h.Set("Content-Encoding", "br")
		case "gzip":
			body, etag = v.gzip, etag+`-gzip"`
			h.Set("Content-Encoding", "gzip")
		default:
			etag += `"`
		}
	} else {
		sum := sha256.Sum256(data)
		etag = `"` + hex.EncodeToString(sum[:16]) + `"`
	}
	h.Set("ETag", etag)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
}
