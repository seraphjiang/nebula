package agent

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
	"regexp"
	"strings"
	"time"
)

// McpServer is an admin-configured external MCP server (streamable HTTP) the agent of one tenant may use.
// Only the NAME of the environment variable that holds the bearer token is stored, never the token.
type McpServer struct {
	Name          string   `json:"name"`
	URL           string   `json:"url"`
	TokenEnv      string   `json:"tokenEnv,omitempty"`
	Approval      string   `json:"approval"` // always | readOnlyAnnotated
	Enabled       bool     `json:"enabled"`
	ToolAllowlist []string `json:"toolAllowlist,omitempty"`
	// ProxyTools are the tools the permissioned proxy (M6.2, mcp:call) may list and call. Exact names, no wildcard; empty denies every tool.
	ProxyTools []string  `json:"proxyTools,omitempty"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

var (
	nameRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)
	tokenEnvRe = regexp.MustCompile(`^NEBULA_MCP_TOKEN_[A-Z0-9_]+$`)
)

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// checkMCPURL enforces the operator host allowlist. An entry is "host" (the scheme's default port only) or "host:port" (exactly that port), the same rule as CheckBaseURL (R27-05).
// https is required except for loopback. Credentials in the URL are refused. Runs on save and again on every connect.
func checkMCPURL(raw string, allow []string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, errors.New("url is not a valid absolute URL")
	}
	if u.User != nil {
		return nil, errors.New("url must not contain credentials")
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(host)) {
		return nil, errors.New("url must use https (http is only allowed for loopback)")
	}
	ok := hostAllowed(u, allow)
	if !ok {
		return nil, fmt.Errorf("host %q is not on the operator allowlist (--agent-mcp-allow-hosts)", host)
	}
	return u, nil
}

type mcpClient struct {
	url     string
	token   string
	http    *http.Client
	session string
	proto   string
	id      int
}

const mcpMaxBody = 4 << 20

func newMCPClient(u, token string, hc *http.Client) *mcpClient {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	c := *hc
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse } // an allowlisted host must not bounce us elsewhere
	return &mcpClient{url: u, token: token, http: &c}
}

type rpcMsg struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *mcpClient) post(ctx context.Context, body map[string]any, wantID int) (json.RawMessage, error) {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	if c.proto != "" {
		req.Header.Set("MCP-Protocol-Version", c.proto)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, &mcpNetErr{msg: "mcp request failed: " + redact(err.Error(), c.token), err: err}
	}
	defer resp.Body.Close()
	if wantID == 0 { // notification
		io.Copy(io.Discard, io.LimitReader(resp.Body, mcpMaxBody))
		if resp.StatusCode/100 != 2 {
			return nil, fmt.Errorf("mcp server answered HTTP %d", resp.StatusCode)
		}
		return nil, nil
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("mcp server answered HTTP %d", resp.StatusCode)
	}
	if s := resp.Header.Get("Mcp-Session-Id"); s != "" {
		c.session = s
	}
	body2 := io.LimitReader(resp.Body, mcpMaxBody)
	want := fmt.Sprint(wantID)
	match := func(raw []byte) (json.RawMessage, bool, error) {
		var m rpcMsg
		if json.Unmarshal(raw, &m) != nil || strings.TrimSpace(string(m.ID)) != want {
			return nil, false, nil
		}
		if m.Error != nil {
			return nil, true, fmt.Errorf("mcp error %d: %s", m.Error.Code, redact(m.Error.Message, c.token))
		}
		return m.Result, true, nil
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		sr := newSSEReader(body2)
		for {
			_, data, ok := sr.next()
			if !ok {
				return nil, errors.New("mcp stream ended without a response")
			}
			if r, found, err := match([]byte(data)); found {
				return r, err
			}
		}
	}
	raw, err := io.ReadAll(body2)
	if err != nil {
		return nil, err
	}
	r, found, err := match(raw)
	if !found {
		return nil, errors.New("mcp response did not match the request")
	}
	return r, err
}

func (c *mcpClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.id++
	return c.post(ctx, map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params}, c.id)
}

func (c *mcpClient) connect(ctx context.Context) error {
	res, err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "nebula-agent", "version": "0.1"}})
	if err != nil {
		return err
	}
	var r struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(res, &r)
	c.proto = r.ProtocolVersion
	_, err = c.post(ctx, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, 0)
	return err
}

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations struct {
		ReadOnly bool `json:"readOnlyHint"`
	} `json:"annotations"`
}

func (c *mcpClient) listTools(ctx context.Context) ([]mcpTool, error) {
	res, err := c.call(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var r struct {
		Tools []mcpTool `json:"tools"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return nil, err
	}
	return r.Tools, nil
}

// callTool returns the tool result as data; an isError result becomes an error.
func (c *mcpClient) callTool(ctx context.Context, name string, args map[string]any) (any, error) {
	res, err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return nil, err
	}
	var r struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return nil, err
	}
	var texts []string
	for _, c := range r.Content {
		if c.Type == "text" {
			texts = append(texts, c.Text)
		}
	}
	if r.IsError {
		return nil, errors.New(strings.Join(texts, "\n"))
	}
	if len(r.Structured) > 0 {
		return r.Structured, nil
	}
	return strings.Join(texts, "\n"), nil
}

// mcpNetErr keeps the cause (for errors.Is on netguard.ErrBlocked and timeouts) while its text carries no token.
type mcpNetErr struct {
	msg string
	err error
}

func (e *mcpNetErr) Error() string { return e.msg }
func (e *mcpNetErr) Unwrap() error { return e.err }
