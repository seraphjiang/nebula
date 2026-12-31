package datadog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector/netguard"
)

const (
	maxResponseBytes = 32 << 20
	maxRetries       = 3
	maxRetryWait     = 30 * time.Second
)

// sites is the strict allowlist of Datadog regions. Config carries a site id, never a host, so a
// stored datasource cannot redirect credentials or requests to an arbitrary address (SSRF).
var sites = map[string]string{
	"datadoghq.com":     "api.datadoghq.com",
	"us3.datadoghq.com": "api.us3.datadoghq.com",
	"us5.datadoghq.com": "api.us5.datadoghq.com",
	"datadoghq.eu":      "api.datadoghq.eu",
	"ap1.datadoghq.com": "api.ap1.datadoghq.com",
	"ap2.datadoghq.com": "api.ap2.datadoghq.com",
	"ddog-gov.com":      "api.ddog-gov.com",
}

var (
	// baseURL is replaced only by tests.
	baseURL = func(host string) string { return "https://" + host }
	sleeper = sleepCtx
	now     = time.Now

	httpClient = &http.Client{
		// Keys are sent as headers: never follow a redirect to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

type instanceCfg struct {
	Site           string `json:"site"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

type session struct {
	base    string
	apiKey  string
	appKey  string
	timeout time.Duration
}

func vErr(msg, hint string) error { return apierr.Validation(msg, hint) }

func newSession(raw json.RawMessage, secrets map[string]string) (*session, error) {
	c := instanceCfg{Site: "datadoghq.com"}
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c); err != nil {
			return nil, vErr("invalid datadog config: "+err.Error(), "See the connector config schema.")
		}
	}
	host, ok := sites[c.Site]
	if !ok {
		return nil, vErr("unknown Datadog site "+strconv.Quote(truncate(c.Site, 40)), "Allowed: datadoghq.com, us3.datadoghq.com, us5.datadoghq.com, datadoghq.eu, ap1.datadoghq.com, ap2.datadoghq.com, ddog-gov.com.")
	}
	if c.TimeoutSeconds < 0 || c.TimeoutSeconds > 300 {
		return nil, vErr("timeoutSeconds must be between 1 and 300", "")
	}
	if c.TimeoutSeconds == 0 {
		c.TimeoutSeconds = 60
	}
	s := &session{base: baseURL(host), apiKey: secrets["apiKey"], appKey: secrets["appKey"], timeout: time.Duration(c.TimeoutSeconds) * time.Second}
	if s.apiKey == "" || s.appKey == "" {
		return nil, vErr("secrets apiKey and appKey are required", "Store both Datadog keys in the vault.")
	}
	return s, nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// do sends one request, retrying on 429 while the advertised wait is short enough.
func (s *session) do(ctx context.Context, method, path string, q url.Values, body any) ([]byte, error) {
	var payload []byte
	if body != nil {
		payload, _ = json.Marshal(body)
	}
	u := s.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(payload))
		if err != nil {
			return nil, apierr.Internal()
		}
		req.Header.Set("DD-API-KEY", s.apiKey)
		req.Header.Set("DD-APPLICATION-KEY", s.appKey)
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			plain, class := netguard.PlainDialError(err)
			slog.Warn("datasource transport error", "class", string(class), "detail", err.Error())
			return nil, apierr.New(http.StatusBadGateway, "upstream_unreachable", plain, "Check the site and network egress.")
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
		resp.Body.Close()
		if rerr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, apierr.New(http.StatusBadGateway, "upstream_error", "failed reading Datadog response", "")
		}
		if len(data) > maxResponseBytes {
			return nil, apierr.New(http.StatusBadGateway, "upstream_too_large", "response exceeds size limit", "Narrow the query or time range.")
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			wait := retryAfter(resp.Header)
			if attempt < maxRetries && wait <= maxRetryWait {
				if err := sleeper(ctx, wait); err != nil {
					return nil, err
				}
				continue
			}
			e := apierr.New(http.StatusTooManyRequests, "upstream_rate_limited", "Datadog rate limit hit", fmt.Sprintf("Retry after %d seconds.", int(wait.Seconds())))
			return nil, e
		}
		if resp.StatusCode/100 != 2 {
			return nil, mapStatus(resp.StatusCode, data)
		}
		return data, nil
	}
}

// retryAfter reads Retry-After (seconds), falling back to X-RateLimit-Reset, else 1s.
func retryAfter(h http.Header) time.Duration {
	for _, k := range []string{"Retry-After", "X-RateLimit-Reset"} {
		if v := strings.TrimSpace(h.Get(k)); v != "" {
			if n, err := strconv.ParseFloat(v, 64); err == nil && n >= 0 {
				return time.Duration(n * float64(time.Second))
			}
			if t, err := http.ParseTime(v); err == nil && k == "Retry-After" {
				if d := t.Sub(now()); d > 0 {
					return d
				}
				return 0
			}
		}
	}
	return time.Second
}

func mapStatus(status int, body []byte) error {
	msg := ""
	var j struct {
		Errors []any  `json:"errors"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(body, &j) == nil {
		parts := make([]string, 0, len(j.Errors)+1)
		for _, e := range j.Errors {
			switch v := e.(type) {
			case string:
				parts = append(parts, v)
			case map[string]any:
				if d, ok := v["detail"].(string); ok {
					parts = append(parts, d)
				}
			}
		}
		if j.Error != "" {
			parts = append(parts, j.Error)
		}
		msg = truncate(strings.Join(parts, "; "), 300)
	}
	switch {
	case status == 401 || status == 403:
		return apierr.New(http.StatusBadGateway, "upstream_unauthorized", "Datadog rejected the API/application key ("+strconv.Itoa(status)+")", "Check both keys, their scopes (timeseries_query, logs_read_data) and the site.")
	case status == 404:
		return apierr.New(http.StatusNotFound, "upstream_not_found", "Datadog endpoint or resource not found", "Check the site.")
	case status == 400 || status == 422:
		return apierr.Validation("Datadog rejected the query: "+msg, "Fix the query and retry.")
	case status >= 500:
		return apierr.New(http.StatusBadGateway, "upstream_error", fmt.Sprintf("Datadog returned %d", status), "Retry later.")
	}
	return apierr.New(http.StatusBadGateway, "upstream_error", fmt.Sprintf("Datadog returned %d", status), "")
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func timeoutErr(parent context.Context, err error, what string) error {
	if err == nil {
		return nil
	}
	if parent.Err() != nil {
		return parent.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return apierr.New(http.StatusGatewayTimeout, "upstream_timeout", what+" did not finish before the timeout", "Narrow the time range or raise timeoutSeconds.")
	}
	return err
}
