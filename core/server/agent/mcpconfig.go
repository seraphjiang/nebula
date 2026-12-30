package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
)

func (d *db) listServers(ctx context.Context, tenantID string) ([]McpServer, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT name,url,token_env,approval,enabled,tool_allowlist,proxy_tools,updated_at FROM mcp_servers WHERE tenant_id=? ORDER BY name`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []McpServer
	for rows.Next() {
		var m McpServer
		var en int
		var al, pt, up string
		if err := rows.Scan(&m.Name, &m.URL, &m.TokenEnv, &m.Approval, &en, &al, &pt, &up); err != nil {
			return nil, err
		}
		m.Enabled = en == 1
		_ = json.Unmarshal([]byte(al), &m.ToolAllowlist)
		_ = json.Unmarshal([]byte(pt), &m.ProxyTools)
		m.UpdatedAt, _ = time.Parse(time.RFC3339Nano, up)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (d *db) putServer(ctx context.Context, tenantID string, m McpServer) error {
	al, _ := json.Marshal(m.ToolAllowlist)
	if m.ToolAllowlist == nil {
		al = []byte("[]")
	}
	pt, _ := json.Marshal(m.ProxyTools)
	if m.ProxyTools == nil {
		pt = []byte("[]")
	}
	en := 0
	if m.Enabled {
		en = 1
	}
	_, err := d.sql.ExecContext(ctx, `INSERT INTO mcp_servers(tenant_id,name,url,token_env,approval,enabled,tool_allowlist,proxy_tools,updated_at) VALUES(?,?,?,?,?,?,?,?,?)
ON CONFLICT(tenant_id,name) DO UPDATE SET url=excluded.url, token_env=excluded.token_env, approval=excluded.approval, enabled=excluded.enabled, tool_allowlist=excluded.tool_allowlist, proxy_tools=excluded.proxy_tools, updated_at=excluded.updated_at`,
		tenantID, m.Name, m.URL, m.TokenEnv, m.Approval, en, string(al), string(pt), ts(m.UpdatedAt))
	return err
}

func (d *db) deleteServer(ctx context.Context, tenantID, name string) (bool, error) {
	r, err := d.sql.ExecContext(ctx, `DELETE FROM mcp_servers WHERE tenant_id=? AND name=?`, tenantID, name)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}

type mcpInput struct {
	URL           string   `json:"url"`
	TokenEnv      string   `json:"tokenEnv"`
	Approval      string   `json:"approval"`
	Enabled       *bool    `json:"enabled"`
	ToolAllowlist []string `json:"toolAllowlist"`
	ProxyTools    []string `json:"proxyTools"`
}

func (s *Service) listServers(ctx context.Context, _ *httpapi.Request) (any, error) {
	tid, _, err := owner(ctx)
	if err != nil {
		return nil, apierr.Unauthorized("missing credentials")
	}
	items, err := s.db.listServers(ctx, tid)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []McpServer{}
	}
	return map[string]any{"items": items}, nil
}

func (s *Service) putServer(ctx context.Context, r *httpapi.Request) (any, error) {
	tid, uid, err := owner(ctx)
	if err != nil {
		return nil, apierr.Unauthorized("missing credentials")
	}
	var in mcpInput
	if err := json.Unmarshal(r.Body, &in); err != nil {
		return nil, apierr.Validation("the request body does not match the schema", err.Error())
	}
	name := r.Path["name"]
	if !nameRe.MatchString(name) {
		return nil, apierr.Validation("invalid server name", "Use lower case letters, digits and dashes, at most 31 characters.")
	}
	if _, err := checkMCPURL(in.URL, s.cfg.MCPAllowHosts); err != nil {
		return nil, apierr.New(http.StatusUnprocessableEntity, "mcp_url_refused", err.Error(),
			"Ask the operator to add the host to --agent-mcp-allow-hosts, and use https.")
	}
	if in.TokenEnv != "" {
		if !tokenEnvRe.MatchString(in.TokenEnv) {
			return nil, apierr.Validation("tokenEnv must name an environment variable starting with "+TokenEnvPrefix(tid), "Other variables are never readable by this setting.")
		}
		if err := s.checkTokenEnv(ctx, tid, in.TokenEnv); err != nil {
			return nil, apierr.Validation(err.Error(), "The environment is shared by all workspaces, so a token variable carries its workspace: "+TokenEnvPrefix(tid)+"<NAME>. Ask the operator to set it.")
		}
	}
	m := McpServer{Name: name, URL: in.URL, TokenEnv: in.TokenEnv, Approval: in.Approval, Enabled: true, ToolAllowlist: in.ToolAllowlist, ProxyTools: in.ProxyTools, UpdatedAt: s.cfg.Now()}
	if in.Enabled != nil {
		m.Enabled = *in.Enabled
	}
	if m.Approval == "" {
		m.Approval = "always"
	}
	if m.Approval != "always" && m.Approval != "readOnlyAnnotated" {
		return nil, apierr.Validation("approval must be always or readOnlyAnnotated", "")
	}
	if len(in.ProxyTools) > 100 {
		return nil, apierr.Validation("proxyTools has too many entries", "At most 100 tool names.")
	}
	for _, t := range in.ProxyTools {
		if !proxyToolRe.MatchString(t) {
			return nil, apierr.Validation("proxyTools holds an invalid tool name", "Names are 1 to 64 characters of letters, digits, dot, dash and underscore; there are no wildcards.")
		}
	}
	if r.DryRun {
		return m, nil
	}
	if err := s.auditStrict(ctx, tid, uid, "", "mcp_server_put", map[string]any{"name": name, "url": m.URL, "approval": m.Approval, "enabled": m.Enabled, "proxyTools": m.ProxyTools}); err != nil {
		return nil, err // R146-02: no row, no change
	}
	if err := s.db.putServer(ctx, tid, m); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *Service) deleteServer(ctx context.Context, r *httpapi.Request) (any, error) {
	tid, uid, err := owner(ctx)
	if err != nil {
		return nil, apierr.Unauthorized("missing credentials")
	}
	servers, err := s.db.listServers(ctx, tid)
	if err != nil {
		return nil, err
	}
	found := false
	for _, m := range servers {
		found = found || m.Name == r.Path["name"]
	}
	if !found {
		return nil, apierr.NotFound("no such MCP server", "List servers with listAgentMcpServers.")
	}
	if err := s.auditStrict(ctx, tid, uid, "", "mcp_server_delete", map[string]any{"name": r.Path["name"]}); err != nil {
		return nil, err // R146-02: no row, no change
	}
	if _, err := s.db.deleteServer(ctx, tid, r.Path["name"]); err != nil {
		return nil, err
	}
	return nil, nil
}
