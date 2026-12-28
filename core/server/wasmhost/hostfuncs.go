package wasmhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nebula.dev/nebula/core/server/corr"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
)

// DatasourceQuerier is what the host needs from the datasource service. The tenant comes from the context
// (tenant.PrincipalFrom), so an implementation must scope the lookup by it.
type DatasourceQuerier interface {
	Query(ctx context.Context, datasourceID string, req connector.Request) ([]connector.Frame, error)
}

// EventSink receives events an extension publishes. Tenant is the caller's, never guest-supplied.
type EventSink interface {
	Publish(ctx context.Context, tenant, topic string, payload json.RawMessage) error
}

const (
	maxKeyLen    = 256
	maxValueLen  = 64 << 10
	maxListItems = 100
	maxHostReq   = 1 << 20
)

type hostErr struct{ code, msg string }

func (e *hostErr) Error() string { return e.code + ": " + e.msg }

func denied(format string, a ...any) error {
	return &hostErr{"permission_denied", fmt.Sprintf(format, a...)}
}
func badArg(format string, a ...any) error {
	return &hostErr{"invalid_argument", fmt.Sprintf(format, a...)}
}

// dispatch runs one host operation. Every capability check lives here, driven only by the manifest-derived
// st.ext.perms and the trusted tenant in st; nothing in args can widen either.
func (h *Host) dispatch(ctx context.Context, st *callState, raw []byte) []byte {
	var req HostRequest
	var result any
	err := json.Unmarshal(raw, &req)
	if err != nil {
		err = badArg("host request is not valid JSON")
	} else if st.hostCalls++; st.hostCalls > st.ext.lim.MaxHostCalls {
		err = &hostErr{"quota_exceeded", "too many host calls in one request"}
	} else {
		// X43.2: one span per host call (extension id, call name, outcome); no arguments, no results
		sctx, sp := corr.Start(ctx, "wasm.host_call")
		sp.Set("extension.id", st.ext.id).Set("host.call", req.Op)
		result, err = h.runOp(sctx, st, req)
		sp.End(err)
	}
	var resp HostResponse
	if err != nil {
		var he *hostErr
		if !errors.As(err, &he) {
			he = &hostErr{"host_error", err.Error()}
			h.log.Warn("wasm host op failed", "ext", st.ext.id, "op", req.Op, "err", err)
		}
		resp.Error = &GuestError{Code: he.code, Message: he.msg}
	} else {
		resp.OK = true
		b, merr := json.Marshal(result)
		if merr != nil {
			resp = HostResponse{Error: &GuestError{Code: "host_error", Message: "could not encode result"}}
		} else {
			resp.Result = b
		}
	}
	b, _ := json.Marshal(resp)
	if len(b) > st.ext.lim.MaxResponseBytes*4 {
		b, _ = json.Marshal(HostResponse{Error: &GuestError{Code: "too_large", Message: "host result is too large"}})
	}
	return b
}

func (h *Host) runOp(ctx context.Context, st *callState, req HostRequest) (any, error) {
	perms := st.ext.perms
	switch req.Op {
	case "log":
		var a struct{ Level, Msg string }
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return nil, badArg("log args")
		}
		if len(a.Msg) > 1024 {
			a.Msg = a.Msg[:1024]
		}
		h.log.Info("extension log", "ext", st.ext.id, "tenant", st.tenant, "level", a.Level, "msg", a.Msg)
		return struct{}{}, nil

	case "kv.get", "kv.set", "kv.delete", "kv.list":
		if !perms.KV {
			return nil, denied("this extension has no 'kv' permission")
		}
		if h.opt.KV == nil {
			return nil, &hostErr{"unavailable", "kv storage is not configured"}
		}
		var a struct{ Key, Value, Prefix string }
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return nil, badArg("kv args")
		}
		kv, t, e := h.opt.KV, st.tenant, st.ext.id
		if req.Op != "kv.list" && (a.Key == "" || len(a.Key) > maxKeyLen) {
			return nil, badArg("key must be 1..%d bytes", maxKeyLen)
		}
		switch req.Op {
		case "kv.get":
			v, ok, err := kv.Get(ctx, t, e, a.Key)
			return map[string]any{"found": ok, "value": v}, err
		case "kv.set":
			if len(a.Value) > maxValueLen {
				return nil, badArg("value exceeds %d bytes", maxValueLen)
			}
			if q, ok := kv.(QuotaKV); ok {
				if err := q.SetLimited(ctx, t, e, a.Key, a.Value, st.ext.lim.MaxKVKeys); err != nil {
					if errors.Is(err, ErrKVQuota) {
						return nil, &hostErr{"quota_exceeded", fmt.Sprintf("this extension already stores %d keys", st.ext.lim.MaxKVKeys)}
					}
					return nil, err
				}
				return struct{}{}, nil
			}
			return struct{}{}, kv.Set(ctx, t, e, a.Key, a.Value)
		case "kv.delete":
			return struct{}{}, kv.Delete(ctx, t, e, a.Key)
		default:
			keys, err := kv.List(ctx, t, e, a.Prefix, maxListItems)
			if keys == nil {
				keys = []string{}
			}
			return map[string]any{"keys": keys}, err
		}

	case "http.fetch":
		return h.httpFetch(ctx, st, req.Args)

	case "datasource.query":
		var a struct {
			ID      string          `json:"id"`
			Query   json.RawMessage `json:"query"`
			MaxRows int             `json:"maxRows"`
		}
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return nil, badArg("datasource.query args")
		}
		if !perms.Datasources[a.ID] {
			return nil, denied("this extension has no 'datasource:%s' permission", a.ID)
		}
		if h.opt.Datasources == nil {
			return nil, &hostErr{"unavailable", "datasource service is not configured"}
		}
		frames, err := h.opt.Datasources.Query(ctx, a.ID, connector.Request{Query: a.Query, MaxRows: a.MaxRows})
		if err != nil {
			// keep the service's own code (datasource_not_allowed, insufficient_scope, rate_limited, ...) so the
			// guest can tell a denial from a failure; messages come from the service and are already redacted
			var ae *apierr.Error
			if errors.As(err, &ae) {
				return nil, &hostErr{ae.Code, ae.Message}
			}
			return nil, &hostErr{"query_failed", "the query failed"}
		}
		return map[string]any{"frames": frames}, nil

	case "events.publish":
		var a struct {
			Topic   string          `json:"topic"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return nil, badArg("events.publish args")
		}
		if len(a.Topic) > 128 {
			return nil, badArg("topic too long")
		}
		if !perms.Events[a.Topic] {
			return nil, denied("this extension has no 'events:%s' permission", a.Topic)
		}
		if h.opt.Events == nil {
			return nil, &hostErr{"unavailable", "event bus is not configured"}
		}
		if len(a.Payload) > maxValueLen {
			return nil, badArg("payload exceeds %d bytes", maxValueLen)
		}
		return struct{}{}, h.opt.Events.Publish(ctx, st.tenant, a.Topic, a.Payload)
	}
	return nil, badArg("unknown host operation %q", req.Op)
}

func (h *Host) httpFetch(ctx context.Context, st *callState, args json.RawMessage) (any, error) {
	var a struct {
		Method  string            `json:"method"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
		Body    string            `json:"body"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, badArg("http.fetch args")
	}
	u, err := url.Parse(a.URL)
	if err != nil || u.Host == "" {
		return nil, badArg("invalid url")
	}
	if !st.ext.perms.AllowsURL(u) {
		return nil, denied("this extension may not call %s (manifest needs http:%s)", u.Host, u.Host)
	}
	method := strings.ToUpper(a.Method)
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE":
	default:
		return nil, badArg("method %q not allowed", a.Method)
	}
	if len(a.Body) > st.ext.lim.MaxHTTPBytes {
		return nil, badArg("request body too large")
	}
	hr, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader([]byte(a.Body)))
	if err != nil {
		return nil, badArg("invalid request")
	}
	for k, v := range a.Headers {
		switch strings.ToLower(k) {
		case "host", "authorization", "cookie", "proxy-authorization":
			continue // credentials come from the vault, never from guest code
		}
		hr.Header.Set(k, v)
	}
	hr.Header.Set("User-Agent", "nebula-extension/"+st.ext.id)
	res, err := h.client.Do(hr)
	if err != nil {
		var he *hostErr
		if errors.As(err, &he) {
			return nil, he
		}
		return nil, &hostErr{"fetch_failed", "request failed"}
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, int64(st.ext.lim.MaxHTTPBytes)+1))
	if err != nil {
		return nil, &hostErr{"fetch_failed", "reading the response failed"}
	}
	if len(body) > st.ext.lim.MaxHTTPBytes {
		return nil, &hostErr{"too_large", "response exceeds the http limit"}
	}
	hdr := map[string]string{}
	for k := range res.Header {
		hdr[strings.ToLower(k)] = res.Header.Get(k)
	}
	return map[string]any{"status": res.StatusCode, "headers": hdr, "body": string(body)}, nil
}

// newHTTPClient builds the outbound client. It refuses redirects (a redirect could leave the allowlist) and,
// unless allowPrivate, refuses to connect to loopback, private, link-local and metadata addresses even when
// the allowlisted name resolves to one (SSRF and DNS rebinding), checked at dial time on the real address.
func newHTTPClient(allowPrivate bool) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	if !allowPrivate {
		d.Control = func(network, address string, c syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if ip := net.ParseIP(host); ip == nil || isPrivateIP(ip) {
				return &hostErr{"permission_denied", "connections to private or loopback addresses are blocked"}
			}
			return nil
		}
	}
	return &http.Client{
		Transport: &http.Transport{Proxy: nil, DialContext: d.DialContext, DisableKeepAlives: true,
			ResponseHeaderTimeout: 10 * time.Second, MaxResponseHeaderBytes: 64 << 10},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       30 * time.Second,
	}
}

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

func isPrivateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || cgnat.Contains(ip) || (ip.To4() != nil && ip.To4()[0] == 0)
}
