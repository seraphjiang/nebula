package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/tenant"
)

// ApproveAuto is a scope an admin can give a service token so its MCP tool calls skip the human approval gate.
const ApproveAuto = "approve:auto"

var supportedProtocols = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

type tool struct {
	op  *spec.Operation
	def map[string]any
}

func buildTools(sp *spec.Spec) ([]tool, error) {
	var out []tool
	for _, op := range sp.Ops {
		if op.MCP == nil {
			continue
		}
		schema, err := op.InputSchema()
		if err != nil {
			return nil, err
		}
		desc := op.Summary
		if desc == "" {
			desc = op.ID
		}
		if op.Description != "" {
			desc += ". " + op.Description
		}
		if op.MCP.RequiresApproval {
			desc += " Requires human approval before it runs."
		}
		desc += " (scope: " + op.Scope + ")"
		out = append(out, tool{op: op, def: map[string]any{
			"name":        op.ID,
			"description": desc,
			"inputSchema": schema,
			"annotations": map[string]any{
				"readOnlyHint":    op.MCP.ReadOnly,
				"destructiveHint": !op.MCP.ReadOnly && op.Method == http.MethodDelete,
				"idempotentHint":  op.Method == http.MethodGet || op.Method == http.MethodPut || op.Method == http.MethodDelete,
			},
			"_meta": map[string]any{"nebula/scope": op.Scope, "nebula/requiresApproval": op.MCP.RequiresApproval},
		}})
	}
	return out, nil
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (s *Server) rpc(w http.ResponseWriter, id json.RawMessage, result any, e *rpcError) {
	resp := map[string]any{"jsonrpc": "2.0", "id": json.RawMessage("null")}
	if len(id) > 0 {
		resp["id"] = id
	}
	if e != nil {
		resp["error"] = e
	} else {
		resp["result"] = result
	}
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) serveMCP(w http.ResponseWriter, r *http.Request, p tenant.Principal) {
	b, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(b) > maxBody {
		s.rpc(w, nil, nil, &rpcError{-32600, "request too large or unreadable"})
		return
	}
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '[' {
		s.rpc(w, nil, nil, &rpcError{-32600, "batch requests are not supported"})
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(b, &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		s.rpc(w, nil, nil, &rpcError{-32700, "invalid JSON-RPC request"})
		return
	}
	if len(req.ID) == 0 { // notification
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &params)
		ver := supportedProtocols[0]
		if slices.Contains(supportedProtocols, params.ProtocolVersion) {
			ver = params.ProtocolVersion
		}
		s.rpc(w, req.ID, map[string]any{
			"protocolVersion": ver,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "nebula", "version": s.cfg.Version},
			"instructions": "Nebula tools mirror the REST API. Tools marked as requiring approval will not run until a human approves them. " +
				"Writes accept dryRun=true to preview. Lists use cursor and limit.",
		}, nil)
	case "ping":
		s.rpc(w, req.ID, map[string]any{}, nil)
	case "tools/list":
		tools := []map[string]any{}
		for _, t := range s.tools {
			if p.HasScope(t.op.Scope) {
				tools = append(tools, t.def)
			}
		}
		s.rpc(w, req.ID, map[string]any{"tools": tools}, nil)
	case "tools/call":
		s.callTool(r.Context(), w, r, req, p)
	default:
		s.rpc(w, req.ID, nil, &rpcError{-32601, "method not found: " + req.Method})
	}
}

func (s *Server) callTool(ctx context.Context, w http.ResponseWriter, r *http.Request, req rpcRequest, p tenant.Principal) {
	var params struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
		s.rpc(w, req.ID, nil, &rpcError{-32602, "params must be {name, arguments}"})
		return
	}
	var t *tool
	for i := range s.tools {
		if s.tools[i].op.ID == params.Name && p.HasScope(s.tools[i].op.Scope) {
			t = &s.tools[i]
		}
	}
	if t == nil {
		s.rpc(w, req.ID, nil, &rpcError{-32602, "unknown tool: " + params.Name})
		return
	}
	if t.op.MCP.RequiresApproval && !p.HasScope(ApproveAuto) {
		s.toolResult(w, req.ID, r, nil, apierr.New(http.StatusConflict, "approval_required",
			params.Name+" changes state and needs human approval",
			"Ask the user to approve this action. Interactive approval arrives with the agent gateway (M2b); until then use a token with the "+ApproveAuto+" scope, or preview with dryRun=true."))
		return
	}
	path, query, body := t.op.SplitArgs(params.Arguments)
	rq := &Request{Path: path, Query: url.Values(query)}
	rq.DryRun = rq.Query.Get("dryRun") == "true"
	if t.op.Body != nil && len(body) > 0 {
		rq.Body, _ = json.Marshal(body)
	}
	out, err := s.execute(ctx, t.op, rq)
	s.toolResult(w, req.ID, r, out, err)
}

func (s *Server) toolResult(w http.ResponseWriter, id json.RawMessage, r *http.Request, out any, err error) {
	if err != nil {
		e := *apierr.From(err)
		e.RequestID = requestID(r.Context())
		b, _ := json.Marshal(e)
		s.rpc(w, id, map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": string(b)}}, "structuredContent": e}, nil)
		return
	}
	if out == nil {
		s.rpc(w, id, map[string]any{"content": []any{map[string]any{"type": "text", "text": "done"}}}, nil)
		return
	}
	b, _ := json.Marshal(out)
	s.rpc(w, id, map[string]any{"content": []any{map[string]any{"type": "text", "text": string(b)}}, "structuredContent": json.RawMessage(b)}, nil)
}

// ---- authentication ----

// LocalOnly wraps an authenticator for well-known credentials (the dev tokens): it refuses a request that carries
// a forwarding header (Forwarded, X-Forwarded-*, X-Real-Ip, Via) or whose peer is not a loopback address, so a reverse
// proxy on the same machine cannot hand them to a remote client (R56-01).
func LocalOnly(a Authenticator) Authenticator { return localOnly{a} }

type localOnly struct{ Authenticator }

func (l localOnly) Authenticate(r *http.Request) (tenant.Principal, bool) {
	for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip", "Via"} {
		if r.Header.Get(h) != "" {
			return tenant.Principal{}, false
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return tenant.Principal{}, false
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return tenant.Principal{}, false
	}
	return l.Authenticator.Authenticate(r)
}

// TokenAuth maps static bearer tokens to principals. It is for development and service tokens until M3 (real login).
type TokenAuth map[string]tenant.Principal

func (t TokenAuth) Authenticate(r *http.Request) (tenant.Principal, bool) {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return tenant.Principal{}, false
	}
	p, ok := t[strings.TrimSpace(h[7:])]
	return p, ok
}
