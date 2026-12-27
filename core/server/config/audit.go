package config

import (
	"context"
	"time"
)

// AuditEvent describes one configuration or feature flag change. Before and After are redacted renderings
// (tenant overridable keys are never secret, but flag rules are summarised, not copied).
type AuditEvent struct {
	Time    time.Time
	Tenant  string
	User    string
	Action  string // config.set, config.unset, flag.upsert, flag.delete
	Target  string // key name or flag key
	Before  string
	After   string
	Outcome string // ok, denied, error
	Source  string // "automation" for a scripted UI command, "" otherwise
}

// Auditor receives change history. The extension store / audit module supplies the real implementation.
type Auditor interface {
	Record(ctx context.Context, e AuditEvent)
}

// NopAuditor discards events.
type NopAuditor struct{}

func (NopAuditor) Record(context.Context, AuditEvent) {}

// SetAuditor installs the auditor used for tenant override changes.
func (c *Config) SetAuditor(a Auditor) {
	if a == nil {
		a = NopAuditor{}
	}
	c.smu.Lock()
	c.aud = a
	c.smu.Unlock()
	c.flushAudit(context.Background())
}
