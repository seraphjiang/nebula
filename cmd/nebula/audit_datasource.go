package main

import (
	"context"
	"errors"
	"log/slog"
	"net/url"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/queryengine"
	"nebula.dev/nebula/core/server/tenant"
)

// R142-01: datasource changes and queries go to the hash-chained, tenant-filtered audit log that GET /v1/audit reads, next to the old log
// lines (which stay). The log is looked up per call because the module that opens it is built after the datasource module.
//
//   - create, update, delete: RecordStrict is called before the change commits; a failure refuses the change (fail closed).
//   - queries and denials: one row per query call, never dropped. A row carries a digest and the length of the query, never its text (a
//     query may hold a secret or personal data) and never a credential. Shadow runs, health refreshes and the engine's second row for a
//     query a person already made as a shadow are left to the log line only: they are not a person's action and would double the volume.
//
// Retention: these rows are ordinary audit rows, so audit retention (docs/AUDIT.md) applies to them. A dashboard that refreshes many panels
// writes one row per panel query; the guard's rate budget bounds that per tenant and token.
type auditLogAuditor struct {
	log  *slog.Logger
	next datasource.Auditor // the old log line
	get  func() *audit.Log
}

func newAuditLogAuditor(log *slog.Logger, get func() *audit.Log) auditLogAuditor {
	return auditLogAuditor{log: log, next: logAuditor{log}, get: get}
}

var errNoAuditLog = errors.New("audit log is not available")

func dsActor(ctx context.Context, e datasource.AuditEvent) map[string]any {
	d := map[string]any{"datasourceId": e.DatasourceID, "type": e.Type, "source": sourceOr(e.Source)}
	if p, ok := tenant.PrincipalFrom(ctx); ok {
		d["authMethod"] = string(p.AuthMethod)
		if p.TokenID != "" {
			d["tokenId"] = p.TokenID
		}
	}
	return d
}

func sourceOr(s string) string {
	if s == "" {
		return "rest"
	}
	return s
}

func (a auditLogAuditor) entry(ctx context.Context, e datasource.AuditEvent) (audit.Entry, bool) {
	d := dsActor(ctx, e)
	out := e.Outcome
	switch out {
	case "ok", "denied":
	default:
		out = "failed"
	}
	if e.Identity != "" {
		d["awsIdentity"] = e.Identity // the role the server lent to this datasource (connectors.aws_environment_identity)
	}
	en := audit.Entry{Target: e.DatasourceID, Outcome: out, Detail: d}
	switch e.Action {
	case "create", "update", "delete":
		en.Action = "datasource." + e.Action
	case "test":
		en.Action = "datasource.test"
	case "query":
		en.Action = "datasource.query"
		if e.Outcome == "denied" {
			en.Action = "datasource.query.denied"
		}
		d["queryHash"], d["queryLen"] = e.QueryHash, e.QueryLen
		d["rows"], d["truncated"], d["ms"] = e.Rows, e.Truncated, e.Duration.Milliseconds()
		if e.Error != "" {
			d["error"] = e.Error
		}
	default: // health_refresh and anything else: the log line only
		return en, false
	}
	return en, e.Source != "shadow"
}

func (a auditLogAuditor) Record(ctx context.Context, e datasource.AuditEvent) {
	a.next.Record(ctx, e)
	en, ok := a.entry(ctx, e)
	if !ok {
		return
	}
	l := a.get()
	if l == nil {
		a.log.Error("datasource audit row lost: no audit log", "action", en.Action, "target", en.Target)
		return
	}
	if err := l.Record(ctx, en); err != nil {
		a.log.Error("datasource audit row lost", "action", en.Action, "target", en.Target, "err", err)
	}
}

func (a auditLogAuditor) RecordStrict(ctx context.Context, e datasource.AuditEvent) error {
	a.next.Record(ctx, e)
	en, _ := a.entry(ctx, e)
	l := a.get()
	if l == nil {
		return errNoAuditLog
	}
	return l.Record(ctx, en)
}

// engineAuditLogAuditor writes the query engine's rows (queryengine.query) to the audit log.
type engineAuditLogAuditor struct {
	log  *slog.Logger
	next logEngineAuditor
	get  func() *audit.Log
}

func (a engineAuditLogAuditor) Record(ctx context.Context, e queryengine.AuditEvent) {
	a.next.Record(ctx, e)
	if e.Shadow {
		return
	}
	out := "failed"
	switch e.Outcome {
	case "ok":
		out = "ok"
	case "denied":
		out = "denied"
	}
	d := map[string]any{"datasourceId": e.Datasource, "type": e.DatasourceType, "language": e.Language, "queryHash": e.QueryHash, "queryLen": e.QueryLen,
		"caller": e.Caller.Kind, "mode": e.Mode, "rows": e.Rows, "bytes": e.Bytes, "ms": e.Duration.Milliseconds(), "outcome": e.Outcome}
	if e.Code != "" {
		d["code"] = e.Code
	}
	if e.RestrictionFP != "" {
		d["restriction"] = e.RestrictionFP
	}
	if p, ok := tenant.PrincipalFrom(ctx); ok {
		d["authMethod"] = string(p.AuthMethod)
		if p.TokenID != "" {
			d["tokenId"] = p.TokenID
		}
	}
	l := a.get()
	if l == nil {
		a.log.Error("engine audit row lost: no audit log")
		return
	}
	en := audit.Entry{Action: "queryengine.query", Target: e.Datasource, Outcome: out, Detail: d}
	if err := l.Record(ctx, en); err != nil {
		a.log.Error("engine audit row lost", "err", err)
	}
}

// agentAuditMirror copies the agent's security-relevant audit rows (model egress, provider key set and delete, approvals, MCP server changes
// and proxy calls) into the platform audit log as agent.<kind> (R142-02), so a tenant administrator reads them at GET /v1/audit with the same
// tenant filter. The detail already holds digests, names and counts only; an MCP server URL is cut to scheme, host and path because a query
// string or userinfo could hold a credential. The error is returned so model_egress, which is gated on its row, still fails closed.
func agentAuditMirror(get func() *audit.Log) func(ctx context.Context, tenantID, userID, sessionID, kind string, detail map[string]any) error {
	return func(ctx context.Context, tenantID, userID, sessionID, kind string, detail map[string]any) error {
		l := get()
		if l == nil {
			return errNoAuditLog
		}
		d := make(map[string]any, len(detail)+1)
		for k, v := range detail {
			d[k] = v
		}
		if u, ok := d["url"].(string); ok {
			d["url"] = redactURL(u)
		}
		if sessionID != "" {
			d["sessionId"] = sessionID
		}
		out, target := "ok", sessionID
		if o, _ := d["outcome"].(string); o == "denied" {
			out = "denied"
		} else if o != "" && o != "ok" {
			out = "failed"
		}
		for _, k := range []string{"keySecret", "server", "name", "tool"} {
			if v, ok := d[k].(string); ok && v != "" {
				target = v
				break
			}
		}
		return l.Record(context.WithoutCancel(ctx), audit.Entry{Action: "agent." + kind, Target: target, Outcome: out, Detail: d, Tenant: tenantID, Actor: userID})
	}
}

func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(unparsed)"
	}
	return u.Scheme + "://" + u.Host + u.Path
}
