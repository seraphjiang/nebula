package agent

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// RetryPolicy controls retries of failed model calls. Only retryable ProviderErrors are retried, and only while
// nothing has been streamed to the caller yet (a retry after output started would duplicate text in the panel).
type RetryPolicy struct {
	Max     int           // retries after the first attempt (0: none)
	Base    time.Duration // first backoff (default 500ms), doubled each retry with jitter
	MaxWait time.Duration // upper bound for one wait, including Retry-After (default 20s)
	Sleep   func(ctx context.Context, d time.Duration) error
}

func (p RetryPolicy) wait(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		return p.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Backoff returns the wait before retry number n (1-based): exponential from Base with up to 50 percent jitter,
// never below the server's Retry-After and never above MaxWait.
func (p RetryPolicy) Backoff(n int, retryAfter time.Duration) time.Duration {
	base, max := p.Base, p.MaxWait
	if base <= 0 {
		base = 500 * time.Millisecond
	}
	if max <= 0 {
		max = 20 * time.Second
	}
	d := base << min(n-1, 10)
	d += time.Duration(rand.Int64N(int64(d)/2 + 1))
	if retryAfter > d {
		d = retryAfter
	}
	return min(d, max)
}

type retrying struct {
	inner Provider
	pol   RetryPolicy
}

// WithRetry wraps a provider with the retry policy.
func WithRetry(p Provider, pol RetryPolicy) Provider {
	if pol.Max <= 0 {
		return p
	}
	return &retrying{inner: p, pol: pol}
}

func (r *retrying) Name() string { return r.inner.Name() }

func (r *retrying) Chat(ctx context.Context, req ChatRequest, onDelta func(string)) (*Turn, error) {
	var sent atomic.Bool
	wrapped := func(t string) {
		sent.Store(true)
		onDelta(t)
	}
	for attempt := 0; ; attempt++ {
		turn, err := r.inner.Chat(ctx, req, wrapped)
		if err == nil {
			return turn, nil
		}
		var pe *ProviderError
		if ctx.Err() != nil || !errors.As(err, &pe) || !pe.Retryable || sent.Load() || attempt >= r.pol.Max {
			return nil, err
		}
		if werr := r.pol.wait(ctx, r.pol.Backoff(attempt+1, pe.RetryAfter)); werr != nil {
			return nil, werr
		}
	}
}

// retryAfter parses a Retry-After header given in seconds (the HTTP-date form is ignored).
func retryAfter(h http.Header) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 3600 {
		return time.Duration(n) * time.Second
	}
	return 0
}
