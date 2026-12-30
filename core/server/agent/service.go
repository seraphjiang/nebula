package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/store"
)

// Config holds the guardrails and wiring of the gateway. Zero values get safe defaults.
type Config struct {
	// SessionRetention is how long a conversation (its messages and approvals) is kept after its last activity; zero or less keeps it. Read on every
	// sweep, so a hot configuration change applies. Nil keeps conversations (tests).
	SessionRetention func() time.Duration
	// AuditMirror, when set, is called for the security-relevant audit rows (model egress, provider key changes, approvals, MCP server
	// changes, MCP proxy calls) so they also reach the platform audit log. It must not be given anything secret: the detail maps hold
	// digests, names and counts only.
	AuditMirror func(ctx context.Context, tenantID, userID, sessionID, kind string, detail map[string]any) error
	Provider    Provider // nil: sendAgentMessage answers 503 until one is configured
	// Resolver, when set, picks the provider per tenant from configuration and takes precedence over Provider.
	Resolver *Resolver
	// Admit reserves budget for one model call (the cost guard). tokens is a pre-call estimate; the returned
	// release runs when the call ends. A refusal is a 429 apierr and ends the run.
	Admit func(ctx context.Context, tenantID, tokenID string, tokens int) (release func(), err error)
	// KeyStore holds provider keys for putAgentProviderKey. Nil disables the endpoint (501).
	KeyStore func() SecretStore
	// ProviderSpec reports the tenant's effective provider settings for getAgentProvider.
	ProviderSpec func(ctx context.Context) ProviderSpec
	// SendPageContext reports whether the view context (page state the browser sent) may be put in the model prompt.
	// Nil means no: off by default (S-025).
	SendPageContext    func(ctx context.Context) bool
	Log                *slog.Logger
	MaxSteps           int           // model calls per message (default 8)
	MaxTokens          int           // max output tokens per model call (default 2048)
	SessionTokenBudget int           // input+output tokens per session over its lifetime (default 200000)
	MaxToolOutputBytes int           // tool output kept per call (default 32768)
	MaxMessageBytes    int           // user message size (default 16384)
	ApprovalTTL        time.Duration // how long a human has to answer (default 5m)
	KeepAlive          time.Duration // SSE comment interval while waiting (default 15s)
	ResumeGrace        time.Duration // how long a run goes on after its stream is lost, for a resume stream to attach (0: cancel at once)
	MCPAllowHosts      []string      // operator allowlist for external MCP servers
	// Limits, when set, supplies the step, token and session budget limits per call so they can follow a hot
	// reloaded configuration and a tenant's tightened overrides. Non positive fields fall back to the static values.
	Limits     func(ctx context.Context) Limits
	Now        func() time.Time
	Getenv     func(string) string
	HTTPClient *http.Client // for external MCP servers (the agent's own tool path)
	// The permissioned MCP proxy (M6.2). Zero values select the defaults: 15 s, 64 KiB of result text, 4 concurrent calls per tenant.
	MCPProxyTimeout       time.Duration
	MCPProxyMaxResult     int
	MCPProxyConcurrency   int
	MCPProxyRatePerMinute int // list and call requests per person per minute (default 30)
	// MCPProxyHTTPClient replaces the guarded client (tests only; never set from configuration). Nil: netguard.NewClient.
	MCPProxyHTTPClient *http.Client
}

func (c *Config) defaults() {
	if c.Log == nil {
		c.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if c.MaxSteps <= 0 {
		c.MaxSteps = 8
	}
	if c.MaxTokens <= 0 {
		c.MaxTokens = 2048
	}
	if c.SessionTokenBudget <= 0 {
		c.SessionTokenBudget = 200000
	}
	if c.MaxToolOutputBytes <= 0 {
		c.MaxToolOutputBytes = 32 << 10
	}
	if c.MaxMessageBytes <= 0 {
		c.MaxMessageBytes = 16 << 10
	}
	if c.ApprovalTTL <= 0 {
		c.ApprovalTTL = 5 * time.Minute
	}
	if c.KeepAlive <= 0 {
		c.KeepAlive = 15 * time.Second
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Getenv == nil {
		c.Getenv = os.Getenv
	}
}

// Service is the agent gateway.
type Service struct {
	cfg  Config
	db   *db
	log  *slog.Logger
	host httpapi.ToolHost

	mu      sync.Mutex
	running map[string]*runState // session id -> run
	lastID  map[string]int       // session id -> id of the last event of its latest turn (event ids never restart, R106-02); capped, see idBase
	idFloor int                  // no id of this process is below it: the boot epoch, raised when lastID entries are pruned (R107-03)
	waiters map[string]chan struct{}

	stopJanitor chan struct{}
	proxy       proxyLimiter
	lists       listCache
}

// New opens the module database in dir (empty: in-memory) and returns the service.
func New(dir string, cfg Config) (*Service, error) {
	cfg.defaults()
	sdb, err := store.OpenModuleDB(dir, "agent", migrations)
	if err != nil {
		return nil, err
	}
	d := &db{sql: sdb, mirror: cfg.AuditMirror, log: cfg.Log}
	if err := d.expireStale(context.Background(), cfg.Now()); err != nil {
		sdb.Close()
		return nil, err
	}
	svc := &Service{cfg: cfg, db: d, log: cfg.Log, idFloor: bootEpoch(cfg.Now()), running: map[string]*runState{}, lastID: map[string]int{}, waiters: map[string]chan struct{}{}, stopJanitor: make(chan struct{})}
	if cfg.SessionRetention != nil {
		go svc.janitor(svc.stopJanitor)
	}
	return svc, nil
}

func (s *Service) Close() error {
	select {
	case <-s.stopJanitor:
	default:
		close(s.stopJanitor)
	}
	return s.db.sql.Close()
}

// SetToolHost gives the service in-process access to Nebula's MCP tools (see httpapi.Module.Bind).
func (s *Service) SetToolHost(h httpapi.ToolHost) { s.host = h }

// SetProvider replaces the model provider (tests, hot reconfiguration).
func (s *Service) SetProvider(p Provider) { s.cfg.Provider = p }

// Audit returns the audit trail of a tenant, oldest first.
func (s *Service) Audit(ctx context.Context, tenantID string) ([]AuditEntry, error) {
	return s.db.auditList(ctx, tenantID)
}

// Module is the httpapi module for the agent operations (M2b) and the MCP server configuration (M6.1).
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{
		Name: "agent",
		Handlers: map[string]httpapi.Handler{
			"createAgentSession":     s.createSession,
			"getAgentSession":        s.getSession,
			"sendAgentMessage":       s.sendMessage,
			"cancelAgentRun":         s.cancelRun,
			"deleteAgentSession":     s.deleteSession,
			"resumeAgentRun":         s.resumeRun,
			"resolveApproval":        s.resolveApproval,
			"listAgentMcpServers":    s.listServers,
			"putAgentMcpServer":      s.putServer,
			"deleteAgentMcpServer":   s.deleteServer,
			"listAgentMcpTools":      s.listProxyTools,
			"callAgentMcpTool":       s.callProxyTool,
			"getAgentProvider":       s.getProvider,
			"putAgentProviderKey":    s.putProviderKey,
			"deleteAgentProviderKey": s.deleteProviderKey,
		},
		Bind: s.SetToolHost,
	}
}

func notFoundSession() error {
	return apierr.NotFound("no such agent session", "Create one with createAgentSession; sessions belong to the user who created them.")
}

func (s *Service) session(ctx context.Context, id string) (*sessionRow, error) {
	sess, err := s.db.getSession(ctx, id)
	if errors.Is(err, errNotFound) {
		return nil, notFoundSession()
	}
	return sess, err
}

func (s *Service) createSession(ctx context.Context, r *httpapi.Request) (any, error) {
	body, err := decodeBody[struct {
		Context json.RawMessage `json:"context"`
	}](r.Body)
	if err != nil {
		return nil, err
	}
	if len(body.Context) > 8<<10 {
		return nil, apierr.Validation("context is too large", "Keep the view context under 8 KiB.")
	}
	id := newRandID("ses_")
	now := s.cfg.Now()
	if r.DryRun {
		return map[string]any{"id": id, "createdAt": now}, nil
	}
	sess, err := s.db.createSession(ctx, id, now, body.Context)
	if err != nil {
		return nil, err
	}
	s.db.audit(ctx, now, sess.TenantID, sess.UserID, id, "session_created", nil)
	return map[string]any{"id": id, "createdAt": sess.CreatedAt}, nil
}

func decodeBody[T any](b json.RawMessage) (T, error) {
	var v T
	if len(b) == 0 {
		return v, nil
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return v, apierr.Validation("the request body does not match the schema", err.Error())
	}
	return v, nil
}

func (s *Service) getSession(ctx context.Context, r *httpapi.Request) (any, error) {
	sess, err := s.session(ctx, r.Path["id"])
	if err != nil {
		return nil, err
	}
	msgs, err := s.db.messages(ctx, sess)
	if err != nil {
		return nil, err
	}
	pend, err := s.db.pendingApprovals(ctx, sess)
	if err != nil {
		return nil, err
	}
	outMsgs := []map[string]any{}
	for _, m := range msgs {
		o := map[string]any{"role": m.Role}
		if m.Text != "" {
			o["text"] = m.Text
		}
		if len(m.ToolCalls) > 0 {
			o["toolCalls"] = m.ToolCalls
		}
		if m.ToolCallID != "" {
			o["toolCallId"] = m.ToolCallID
			o["isError"] = m.IsError
		}
		outMsgs = append(outMsgs, o)
	}
	pa := []map[string]any{}
	for _, a := range pend {
		pa = append(pa, map[string]any{"approvalId": a.ID, "action": a.Tool, "input": a.Input, "diff": a.Diff, "expiresAt": a.ExpiresAt})
	}
	s.mu.Lock()
	_, running := s.running[sess.ID]
	s.mu.Unlock()
	return map[string]any{"id": sess.ID, "createdAt": sess.CreatedAt, "tokensUsed": sess.TokensUsed, "tokenBudget": s.limits(ctx).SessionTokenBudget,
		"running": running, "messages": outMsgs, "pendingApprovals": pa}, nil
}

func (s *Service) cancelRun(ctx context.Context, r *httpapi.Request) (any, error) {
	sess, err := s.session(ctx, r.Path["id"])
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	run := s.running[sess.ID]
	s.mu.Unlock()
	if run != nil {
		s.db.audit(ctx, s.cfg.Now(), sess.TenantID, sess.UserID, sess.ID, "run_cancel_requested", nil)
		run.cancel()
	}
	return nil, nil
}

// ---- approvals ----

func (s *Service) resolveApproval(ctx context.Context, r *httpapi.Request) (any, error) {
	sess, err := s.session(ctx, r.Path["id"])
	if err != nil {
		return nil, err
	}
	body, err := decodeBody[struct {
		Decision string `json:"decision"`
		Scope    string `json:"scope"`
	}](r.Body)
	if err != nil {
		return nil, err
	}
	want := map[string]string{"approve": "approved", "deny": "denied"}[body.Decision]
	if want == "" {
		return nil, apierr.Validation("decision must be approve or deny", "")
	}
	scope := body.Scope
	if scope == "" {
		scope = "once"
	}
	for attempt := 0; attempt < 2; attempt++ {
		a, err := s.db.getApproval(ctx, sess, r.Path["approvalId"])
		if errors.Is(err, errNotFound) {
			return nil, apierr.NotFound("no such approval", "Approvals are listed in getAgentSession (pendingApprovals).")
		}
		if err != nil {
			return nil, err
		}
		if a.Status != "pending" {
			if a.Status == want {
				return nil, nil // idempotent: same decision again
			}
			code := "approval_already_resolved"
			if a.Status == "expired" || a.Status == "cancelled" {
				code = "approval_" + a.Status
			}
			return nil, apierr.Conflict(code, "this approval was already "+a.Status, "Ask the agent to try again; a new approval request will be created.")
		}
		now := s.cfg.Now()
		if !now.Before(a.ExpiresAt) {
			if ok, _ := s.db.transitionApproval(ctx, a.ID, a.TenantID, "expired", "once", "", now); ok {
				s.db.audit(ctx, now, a.TenantID, a.UserID, a.SessionID, "approval_expired", map[string]any{"approvalId": a.ID, "tool": a.Tool})
				s.wake(a.ID)
			}
			continue
		}
		// R146-02: a decision that lets a tool run is recorded first; no row, no decision (the approval stays pending and expires). A race lost
		// afterwards leaves one extra row of the same decision.
		if err := s.auditStrict(ctx, a.TenantID, a.UserID, a.SessionID, "approval_resolved", map[string]any{"approvalId": a.ID, "tool": a.Tool, "decision": want, "scope": scope}); err != nil {
			return nil, err
		}
		ok, err := s.db.transitionApproval(ctx, a.ID, a.TenantID, want, scope, a.UserID, now)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue // lost a race, re-read the winner
		}
		if want == "approved" && scope == "session" {
			if err := s.db.allowTool(ctx, sess, a.Tool); err != nil {
				return nil, err
			}
		}
		s.wake(a.ID)
		return nil, nil
	}
	return nil, apierr.Conflict("approval_expired", "this approval expired", "Ask the agent to try again.")
}

func (s *Service) wake(id string) {
	s.mu.Lock()
	ch := s.waiters[id]
	s.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Limits are the per message and per session guardrails.
type Limits struct {
	MaxSteps, MaxTokens, SessionTokenBudget int
}

func (s *Service) limits(ctx context.Context) Limits {
	l := Limits{s.cfg.MaxSteps, s.cfg.MaxTokens, s.cfg.SessionTokenBudget}
	if s.cfg.Limits != nil {
		o := s.cfg.Limits(ctx)
		if o.MaxSteps > 0 {
			l.MaxSteps = o.MaxSteps
		}
		if o.MaxTokens > 0 {
			l.MaxTokens = o.MaxTokens
		}
		if o.SessionTokenBudget > 0 {
			l.SessionTokenBudget = o.SessionTokenBudget
		}
	}
	return l
}
