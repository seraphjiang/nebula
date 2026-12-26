// Package s3fake is an in-process S3 compatible server for tests (path style, ListObjectsV2 with paging, ETag and
// If-None-Match, SigV4 verification). It is not a conformance target for S3 itself, only enough of it for the
// registry and package store clients, and it checks signatures the same way a real store would so a wrong secret fails.
package s3fake

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/connector/s3"
)

// Server stores objects as "bucket/key".
type Server struct {
	*httptest.Server
	mu      sync.Mutex
	objects map[string][]byte
	// Access and Secret, when set, make every request require a valid SigV4 signature for them.
	Access, Secret string
	Region         string
	// PageSize is the ListObjectsV2 page size (default 1000); tests set it low to exercise paging.
	PageSize int
	// Requests counts requests by "METHOD /path" for cache assertions.
	reqs map[string]int
	// Hook, when set, may rewrite or reject a request before it is served (return true when it wrote a response).
	Hook func(w http.ResponseWriter, r *http.Request) bool
}

func New() *Server {
	s := &Server{objects: map[string][]byte{}, reqs: map[string]int{}, Region: "us-east-1"}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Seed stores an object directly (bucket/key).
func (s *Server) Seed(bucket, key string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[bucket+"/"+key] = append([]byte(nil), body...)
}

func (s *Server) Object(bucket, key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objects[bucket+"/"+key]
	return append([]byte(nil), b...), ok
}

func (s *Server) Keys(bucket string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k := range s.objects {
		if rest, ok := strings.CutPrefix(k, bucket+"/"); ok {
			out = append(out, rest)
		}
	}
	sort.Strings(out)
	return out
}

func (s *Server) Count(method, path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reqs[method+" "+path]
}

func etag(b []byte) string {
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

func deny(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0"?><Error><Code>%s</Code></Error>`, code)
}

func (s *Server) authorized(r *http.Request, body []byte) bool {
	if s.Access == "" {
		return true
	}
	got := r.Header.Get("Authorization")
	if !strings.HasPrefix(got, "AWS4-HMAC-SHA256 Credential="+s.Access+"/") {
		return false
	}
	ts, err := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
	if err != nil {
		return false
	}
	payload := r.Header.Get("X-Amz-Content-Sha256")
	sum := sha256.Sum256(body)
	if payload != hex.EncodeToString(sum[:]) {
		return false
	}
	// Re-sign a copy of the request the way the client did and compare.
	c := r.Clone(r.Context())
	c.Header = r.Header.Clone()
	c.Header.Del("Authorization")
	c.Host = r.Host
	s3.SignRequest(c, s3.Credentials{AccessKeyID: s.Access, SecretAccessKey: s.Secret, SessionToken: r.Header.Get("X-Amz-Security-Token")}, s.Region, payload, ts)
	return c.Header.Get("Authorization") == got
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.reqs[r.Method+" "+r.URL.Path]++
	s.mu.Unlock()
	if s.Hook != nil && s.Hook(w, r) {
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 256<<20))
	if !s.authorized(r, body) {
		deny(w, http.StatusForbidden, "SignatureDoesNotMatch")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	bucket, key, _ := strings.Cut(path, "/")
	switch {
	case r.Method == http.MethodGet && key == "":
		s.list(w, r, bucket)
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		b, ok := s.Object(bucket, key)
		if !ok {
			deny(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		w.Header().Set("ETag", etag(b))
		if r.Header.Get("If-None-Match") == etag(b) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(b)
		}
	case r.Method == http.MethodPut:
		s.Seed(bucket, key, body)
		w.Header().Set("ETag", etag(body))
	case r.Method == http.MethodDelete:
		s.mu.Lock()
		delete(s.objects, bucket+"/"+key)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		deny(w, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func (s *Server) list(w http.ResponseWriter, r *http.Request, bucket string) {
	q := r.URL.Query()
	prefix := q.Get("prefix")
	after := q.Get("continuation-token")
	size := s.PageSize
	if size <= 0 {
		size = 1000
	}
	var keys []string
	for _, k := range s.Keys(bucket) {
		if strings.HasPrefix(k, prefix) && k > after {
			keys = append(keys, k)
		}
	}
	type content struct {
		Key  string `xml:"Key"`
		Size int    `xml:"Size"`
	}
	var res struct {
		XMLName     xml.Name  `xml:"ListBucketResult"`
		IsTruncated bool      `xml:"IsTruncated"`
		Next        string    `xml:"NextContinuationToken,omitempty"`
		Contents    []content `xml:"Contents"`
	}
	if len(keys) > size {
		keys = keys[:size]
		res.IsTruncated, res.Next = true, keys[len(keys)-1]
	}
	for _, k := range keys {
		b, _ := s.Object(bucket, k)
		res.Contents = append(res.Contents, content{Key: k, Size: len(b)})
	}
	w.Header().Set("Content-Type", "application/xml")
	_ = xml.NewEncoder(w).Encode(res)
}
