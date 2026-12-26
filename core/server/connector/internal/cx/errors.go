// Package cx holds helpers shared by the built-in connectors: an SSRF-guarded HTTP client,
// error mapping, JSON Schema validation and Frame helpers. It is internal to the connector tree.
package cx

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Kind classifies a connector failure so the datasource service can map it to an apierr code.
type Kind string

const (
	KindBadRequest   Kind = "bad_request"  // invalid query/config, or upstream 400/422
	KindUnauthorized Kind = "unauthorized" // upstream 401: credentials rejected
	KindForbidden    Kind = "forbidden"    // upstream 403
	KindNotFound     Kind = "not_found"    // upstream 404
	KindRateLimited  Kind = "rate_limited" // upstream 429 (RetryAfter may be set)
	KindTimeout      Kind = "timeout"      // deadline, upstream 408/504
	KindUpstream     Kind = "upstream"     // upstream 5xx or unusable response
	KindTruncated    Kind = "truncated"    // body ended early or is not complete JSON
	KindTooLarge     Kind = "too_large"    // response exceeded the byte cap
	KindBlocked      Kind = "blocked"      // SSRF policy refused the destination
	KindUnsupported  Kind = "unsupported"  // feature not available for this flavor
)

// Error is the error type every connector returns. It never carries secrets.
type Error struct {
	Kind       Kind
	Status     int // upstream HTTP status, 0 if none
	Msg        string
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("%s: %s (upstream status %d)", e.Kind, e.Msg, e.Status)
	}
	return fmt.Sprintf("%s: %s", e.Kind, e.Msg)
}

// Is lets errors.Is(err, cx.ErrTimeout) match on Kind.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Msg == "" && t.Kind == e.Kind
}

// Sentinels for errors.Is.
var (
	ErrBadRequest   = &Error{Kind: KindBadRequest}
	ErrUnauthorized = &Error{Kind: KindUnauthorized}
	ErrForbidden    = &Error{Kind: KindForbidden}
	ErrNotFound     = &Error{Kind: KindNotFound}
	ErrRateLimited  = &Error{Kind: KindRateLimited}
	ErrTimeout      = &Error{Kind: KindTimeout}
	ErrUpstream     = &Error{Kind: KindUpstream}
	ErrTruncated    = &Error{Kind: KindTruncated}
	ErrTooLarge     = &Error{Kind: KindTooLarge}
	ErrBlocked      = &Error{Kind: KindBlocked}
	ErrUnsupported  = &Error{Kind: KindUnsupported}
)

func Errf(k Kind, format string, a ...any) *Error {
	return &Error{Kind: k, Msg: fmt.Sprintf(format, a...)}
}

// KindOf returns the Kind of err, or "" if it is not a cx.Error.
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}

// StatusError maps a non-2xx upstream response to an Error. detail is the upstream's own message
// (already extracted by the caller); it is truncated. Returns nil for 2xx.
func StatusError(r *Response, detail string) error {
	if r.Status >= 200 && r.Status < 300 {
		return nil
	}
	k := KindUpstream
	switch {
	case r.Status == 400 || r.Status == 422:
		k = KindBadRequest
	case r.Status == 401:
		k = KindUnauthorized
	case r.Status == 403:
		k = KindForbidden
	case r.Status == 404:
		k = KindNotFound
	case r.Status == 408 || r.Status == 504:
		k = KindTimeout
	case r.Status == 429:
		k = KindRateLimited
	}
	detail = strings.TrimSpace(detail)
	if detail == "" {
		detail = strings.ToLower(http.StatusText(r.Status))
	}
	if len(detail) > 300 {
		detail = detail[:300] + "..."
	}
	e := &Error{Kind: k, Status: r.Status, Msg: detail}
	if ra := r.Header.Get("Retry-After"); ra != "" {
		if s, err := strconv.Atoi(ra); err == nil && s >= 0 {
			e.RetryAfter = time.Duration(s) * time.Second
		}
	}
	return e
}
