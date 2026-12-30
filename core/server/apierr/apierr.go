// Package apierr is the single error shape of the public API (see components/schemas/Error).
package apierr

import (
	"errors"
	"net/http"
	"time"
)

type Detail struct {
	Path  string `json:"path,omitempty"`
	Issue string `json:"issue"`
}

// Error is returned by every operation. Code is stable and machine-readable; Hint says how to fix it.
type Error struct {
	Code      string   `json:"code"`
	Message   string   `json:"message"`
	Hint      string   `json:"hint,omitempty"`
	Details   []Detail `json:"details,omitempty"`
	RequestID string   `json:"requestId,omitempty"`
	// CorrelationID is the id of the user action that caused the call (X43.2); server minted or validated, never client text.
	CorrelationID string `json:"correlationId,omitempty"`
	// TriesLeft, when set, says how many wrong tries remain before a lock (the confirmation step of removing a person); a number only.
	TriesLeft *int `json:"triesLeft,omitempty"`
	Status    int  `json:"-"`
	// RetryAfter, when positive, is sent as the Retry-After header (whole seconds, rounded up).
	RetryAfter time.Duration `json:"-"`
}

// Cleaned returns a copy whose message, hint and details are passed through clean (text of a remote system must not reach a model or a person
// uncleaned and unbounded: R133-01, R134-02). max bounds message, hint and each detail issue; a path is bounded at 256.
func (e *Error) Cleaned(clean func(string, int) string, max int) *Error {
	c := *e
	c.Message, c.Hint = clean(e.Message, max), clean(e.Hint, max)
	if len(e.Details) > 0 {
		c.Details = make([]Detail, len(e.Details))
		for i, d := range e.Details {
			c.Details[i] = Detail{Path: clean(d.Path, 256), Issue: clean(d.Issue, max)}
		}
	}
	return &c
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func New(status int, code, msg, hint string) *Error {
	return &Error{Status: status, Code: code, Message: msg, Hint: hint}
}

func Unauthorized(msg string) *Error {
	return New(http.StatusUnauthorized, "unauthenticated", msg, "Send 'Authorization: Bearer <token>'.")
}
func Forbidden(code, msg, hint string) *Error { return New(http.StatusForbidden, code, msg, hint) }
func NotFound(msg, hint string) *Error        { return New(http.StatusNotFound, "not_found", msg, hint) }
func Conflict(code, msg, hint string) *Error  { return New(http.StatusConflict, code, msg, hint) }
func Validation(msg, hint string, d ...Detail) *Error {
	e := New(http.StatusUnprocessableEntity, "validation_failed", msg, hint)
	e.Details = d
	return e
}
func NotImplemented(op, milestone string) *Error {
	return New(http.StatusNotImplemented, "not_implemented",
		"operation "+op+" is defined in the API but not implemented yet",
		"This server does not offer it yet. Ask your administrator.") // the milestone stays in the Planned table, not in text a person reads
}

// RateLimited is a 429 telling the client when to retry.
func RateLimited(msg, hint string, retryAfter time.Duration) *Error {
	e := New(http.StatusTooManyRequests, "rate_limited", msg, hint)
	e.RetryAfter = retryAfter
	return e
}

func Internal() *Error {
	return New(http.StatusInternalServerError, "internal", "internal error", "Retry; if it persists report the requestId.")
}

// From converts any error into an *Error. Unknown errors become opaque internal errors.
func From(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return Internal()
}
