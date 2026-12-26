package provision

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// APIError is an error answer from the server (the apierr shape).
type APIError struct {
	Status  int
	Code    string
	Message string
	Hint    string
}

func (e *APIError) Error() string {
	s := fmt.Sprintf("%s (%d %s)", e.Message, e.Status, e.Code)
	if e.Hint != "" {
		s += ": " + e.Hint
	}
	return s
}

// Client talks to one Nebula server with one bearer token.
type Client struct {
	base  string
	token string
	http  *http.Client
}

// NewClient validates the base URL (scheme, no credentials) and refuses to send a token over plain HTTP to a non-loopback host unless allowInsecure.
func NewClient(base, token string, allowInsecure bool) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("--url must be an http(s) base URL such as https://host/base, got %q", base)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("--url must not contain credentials, a query or a fragment")
	}
	if u.Scheme == "http" && !allowInsecure && !loopback(u.Hostname()) {
		return nil, errors.New("refusing to send the token over plain http to a non-loopback host; use https or --allow-insecure-http")
	}
	if token == "" {
		return nil, errors.New("the token is empty")
	}
	return &Client{base: strings.TrimRight(u.String(), "/"), token: token, http: &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("the server redirected; the token is not forwarded (check --url and the base path)")
		},
	}}, nil
}

func loopback(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// Do sends one request; a non-2xx answer becomes an *APIError. out may be nil.
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Nebula-Source", "provision")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL is known to the caller; never echo query strings
		}
		return fmt.Errorf("cannot reach the server: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode/100 != 2 {
		ae := &APIError{Status: resp.StatusCode, Code: "http_error", Message: http.StatusText(resp.StatusCode)}
		var e struct{ Code, Message, Hint string }
		if json.Unmarshal(raw, &e) == nil && e.Code != "" {
			ae.Code, ae.Message, ae.Hint = e.Code, e.Message, e.Hint
		} else if resp.StatusCode == 404 {
			ae.Hint = "is --url the right base path?"
		}
		return ae
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("unexpected answer from %s %s: %v", method, path, err)
		}
	}
	return nil
}

// list reads every page of a list operation (bounded).
func list[T any](ctx context.Context, c *Client, path string, q url.Values) ([]T, error) {
	var all []T
	cursor := ""
	for i := 0; i < 100; i++ {
		qq := url.Values{"limit": {"200"}}
		for k, v := range q {
			qq[k] = v
		}
		if cursor != "" {
			qq.Set("cursor", cursor)
		}
		var p struct {
			Items      []T     `json:"items"`
			NextCursor *string `json:"nextCursor"`
		}
		if err := c.Do(ctx, "GET", path, qq, nil, &p); err != nil {
			return nil, err
		}
		all = append(all, p.Items...)
		if p.NextCursor == nil || *p.NextCursor == "" {
			return all, nil
		}
		cursor = *p.NextCursor
	}
	return nil, errors.New("too many pages")
}
