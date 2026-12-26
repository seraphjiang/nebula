package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/tenant"
)

// ToolInfo describes one MCP tool for in-process callers such as the agent gateway.
type ToolInfo struct {
	Name             string
	Description      string
	InputSchema      map[string]any
	Scope            string
	ReadOnly         bool
	RequiresApproval bool
	SupportsDryRun   bool
}

// ToolHost gives modules in-process access to the same tools /mcp serves.
// Calls go through the same dispatch as REST and MCP (scope check, validation, handler) under the principal in ctx,
// so scopes and tenant isolation apply and there are no extra rights.
// CallTool does NOT enforce the human approval gate: the caller (the agent gateway) owns that decision.
type ToolHost interface {
	// ListTools returns the tools the principal's scopes allow.
	ListTools(p tenant.Principal) []ToolInfo
	// CallTool runs a tool. With dryRun it adds dryRun=true (only meaningful for tools with SupportsDryRun).
	CallTool(ctx context.Context, name string, args map[string]any, dryRun bool) (any, error)
}

var _ ToolHost = (*Server)(nil)

func (s *Server) ListTools(p tenant.Principal) []ToolInfo {
	var out []ToolInfo
	for _, t := range s.tools {
		if !p.HasScope(t.op.Scope) {
			continue
		}
		dry := false
		for _, pr := range t.op.Params {
			if pr.Name == "dryRun" && pr.In == "query" {
				dry = true
			}
		}
		schema, _ := t.def["inputSchema"].(map[string]any)
		desc, _ := t.def["description"].(string)
		out = append(out, ToolInfo{Name: t.op.ID, Description: desc, InputSchema: schema, Scope: t.op.Scope,
			ReadOnly: t.op.MCP.ReadOnly, RequiresApproval: t.op.MCP.RequiresApproval, SupportsDryRun: dry})
	}
	return out
}

func (s *Server) CallTool(ctx context.Context, name string, args map[string]any, dryRun bool) (any, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	for i := range s.tools {
		t := &s.tools[i]
		if t.op.ID != name {
			continue
		}
		if !p.HasScope(t.op.Scope) {
			return nil, apierr.Forbidden("insufficient_scope", "this tool needs the '"+t.op.Scope+"' scope", "Use a token that has the "+t.op.Scope+" scope.")
		}
		path, query, body := t.op.SplitArgs(args)
		rq := &Request{Path: path, Query: url.Values(query)}
		if dryRun {
			rq.Query.Set("dryRun", "true")
		}
		rq.DryRun = rq.Query.Get("dryRun") == "true"
		if t.op.Body != nil && len(body) > 0 {
			rq.Body, _ = json.Marshal(body)
		}
		return s.execute(ctx, t.op, rq)
	}
	return nil, apierr.New(http.StatusNotFound, "unknown_tool", "unknown tool: "+name, "List tools first.")
}
