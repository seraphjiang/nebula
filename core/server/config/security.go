package config

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/tenant"
)

// Interim security ratchet (X37.3a, S-049). A small explicit list of security relevant keys, each with a direction that says
// which value is stricter. A registered key only moves toward stricter:
//
//   - patchConfig (REST and the MCP tool, both end in PatchTenant) refuses a change that loosens the value the tenant has now;
//   - the platform value (file, environment, flag, SIGHUP reload) can never fall below the floor stored on disk: a lower value is
//     IGNORED, the stricter of (stored, requested) stays in force, the server keeps running, an audit row is written and the
//     status is degraded (SecurityStatus) until the cause is removed;
//   - a tenant override restored from a backup that is looser than the platform value is ignored the same way.
//
// There is no break glass: the interim has no step-up, so loosening is refused outright (the levels of docs/SECURITY-LEVELS.md
// replace this list). Development and test mode (server.dev, testmode.enabled) do not ratchet, so fixtures keep working.

// Strictness says how two values of one key compare.
type Strictness struct {
	name    string
	atLeast func(a, b any) bool // a is at least as strict as b
	// tenantOnly keys are guarded where a tenant admin changes them (patchConfig, restored overrides) but the operator's platform
	// value has no floor: they are feature switches that are off by default, and a floor would make them impossible to enable.
	tenantOnly bool
	// enableGated keys (R49-02) have no one-way floor: an operator may move them toward looser (enable a feature, add a provider host)
	// by changing the platform value, but never silently. The change is recorded (audit row config.security.enable, the stored value
	// follows) and tenants still cannot loosen them. Tighten-only keys, the default, stay locked.
	enableGated bool
}

// EnableGated marks a key the operator must be able to turn on after the first start (agent.send_page_context, the provider host list).
func (s Strictness) EnableGated() Strictness { s.enableGated = true; return s }

// TenantOnly limits the ratchet to tenant overrides (no platform floor).
func (s Strictness) TenantOnly() Strictness { s.tenantOnly = true; return s }

// FalseIsStricter is for switches that turn a risky behaviour on (false is stricter).
func FalseIsStricter() Strictness {
	return Strictness{name: "false is stricter", atLeast: func(a, b any) bool { x, _ := a.(bool); y, _ := b.(bool); return !x || x == y }}
}

// LowerIsStricter is for limits and ceilings (int and duration): a lower value is stricter.
func LowerIsStricter() Strictness {
	return Strictness{name: "lower is stricter", atLeast: func(a, b any) bool { return num(a) <= num(b) }}
}

// OrderedStrictest is for enums: the listed values run from strictest to loosest.
func OrderedStrictest(order ...string) Strictness {
	idx := func(v any) int {
		s, _ := v.(string)
		for i, o := range order {
			if o == s {
				return i
			}
		}
		return len(order) // unknown counts as the loosest
	}
	return Strictness{name: "order " + strings.Join(order, " < "), atLeast: func(a, b any) bool { return idx(a) <= idx(b) }}
}

// SubsetIsStricter is for allowlists (list): fewer entries is stricter; a value that is not a subset counts as looser.
func SubsetIsStricter() Strictness {
	return Strictness{name: "fewer entries is stricter", atLeast: func(a, b any) bool {
		x, _ := a.([]string)
		y, _ := b.([]string)
		have := map[string]bool{}
		for _, s := range y {
			have[s] = true
		}
		for _, s := range x {
			if !have[s] {
				return false
			}
		}
		return true
	}}
}

func num(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case time.Duration:
		return int64(x)
	}
	return 0
}

// RegisterSecurity puts a key on the ratchet list. The key must be declared (checked by Load) and not secret.
func (r *Registry) RegisterSecurity(name string, s Strictness) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.security == nil {
		r.security = map[string]Strictness{}
	}
	if _, dup := r.security[name]; dup {
		panic("config: security key registered twice: " + name)
	}
	r.security[name] = s
}

// SecurityKeys returns the registered names, sorted.
func (r *Registry) SecurityKeys() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.security))
	for k := range r.security {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (r *Registry) strictness(name string) (Strictness, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.security[name]
	return s, ok
}

func (r *Registry) checkSecurity() error {
	for _, n := range r.SecurityKeys() {
		k, ok := r.Lookup(n)
		if !ok {
			return fmt.Errorf("config: security key %s is not declared", n)
		}
		if k.Secret {
			return fmt.Errorf("config: security key %s is secret", n)
		}
	}
	return nil
}

// Looser reports whether value a of a registered key is looser than b. Unregistered keys are never looser.
func (c *Config) Looser(name string, a, b any) bool {
	s, ok := c.reg.strictness(name)
	return ok && !s.atLeast(a, b)
}

// SecurityAlarm is one ignored attempt to loosen a registered key.
type SecurityAlarm struct {
	Key       string    `json:"key"`
	Tenant    string    `json:"tenant,omitempty"` // set for a tenant override (restore); empty for the platform value
	Requested any       `json:"requested"`
	Kept      any       `json:"kept"`
	Source    Layer     `json:"source"`
	Since     time.Time `json:"since"`
}

// SecurityStatus is what an authenticated admin sees; the public health answer carries only Degraded.
type SecurityStatus struct {
	Enforced bool            `json:"enforced"` // false in development and test mode
	Degraded bool            `json:"degraded"`
	Floors   map[string]any  `json:"floors"`
	Alarms   []SecurityAlarm `json:"alarms"`
}

func (c *Config) boolKey(name string) bool {
	if _, ok := c.reg.Lookup(name); !ok {
		return false
	}
	e, _ := c.entry(name)
	b, _ := e.val.(bool)
	return b
}

// securityEnforced is false in development and test mode.
func (c *Config) securityEnforced() bool {
	return !(c.boolKey("server.dev") || c.boolKey("testmode.enabled"))
}

// Degraded is true while an ignored loosening attempt is on record (platform level; tenant alarms do not degrade the site).
func (c *Config) Degraded() bool {
	c.smu.Lock()
	defer c.smu.Unlock()
	for _, a := range c.alarms {
		if a.Tenant == "" {
			return true
		}
	}
	return false
}

// SecurityStatus returns the floors and alarms visible to the tenant in ctx: platform alarms and that tenant's own.
func (c *Config) SecurityStatus(ctx context.Context) SecurityStatus {
	tn := ""
	if p, ok := tenant.PrincipalFrom(ctx); ok {
		tn = p.TenantID
	}
	c.smu.Lock()
	defer c.smu.Unlock()
	st := SecurityStatus{Enforced: c.securityEnforced(), Floors: map[string]any{}, Alarms: []SecurityAlarm{}}
	for k, v := range c.floors {
		st.Floors[k] = jsonOf(v)
	}
	for _, a := range c.alarms {
		if a.Tenant == "" || a.Tenant == tn {
			st.Alarms = append(st.Alarms, a)
			if a.Tenant == "" {
				st.Degraded = true
			}
		}
	}
	sort.Slice(st.Alarms, func(i, j int) bool {
		if st.Alarms[i].Key != st.Alarms[j].Key {
			return st.Alarms[i].Key < st.Alarms[j].Key
		}
		return st.Alarms[i].Tenant < st.Alarms[j].Tenant
	})
	return st
}

// ErrLoosensSecurity is returned (wrapped in *LoosenError) when a change would loosen a registered key.
var ErrLoosensSecurity = errors.New("config: the change loosens a security setting")

// LoosenError lists the refused keys.
type LoosenError struct{ Keys []string }

func (e *LoosenError) Error() string {
	return "refused: " + strings.Join(e.Keys, ", ") + " is a security setting and can only move toward stricter; this change loosens it. " +
		"There is no step-up or break glass in this build, so the next step is to leave it as is, or to rebuild the site from a new install if it must be looser"
}
func (e *LoosenError) Unwrap() error { return ErrLoosensSecurity }

// ApplySecurityFloor starts the ratchet: it reads the floor file (created on first start from the values now in force), raises
// the floor where the platform value is stricter, and overrides any platform value that is looser than the floor, with an alarm.
// Call it right after Load, before any module reads a value. A file that cannot be written is an error: a ratchet that cannot
// remember is not a ratchet.
func (c *Config) ApplySecurityFloor(path string) error {
	c.smu.Lock()
	c.floorPath = path
	c.floors = map[string]any{}
	c.smu.Unlock()
	if !c.securityEnforced() || len(c.reg.SecurityKeys()) == 0 {
		return nil
	}
	if err := c.reg.checkSecurity(); err != nil {
		return err
	}
	raw := map[string]json.RawMessage{}
	resave := false
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &raw); err != nil {
			return fmt.Errorf("config: security floor file %s is damaged (%v); refusing to start rather than forget the floor", path, err)
		}
		// R49-03: authenticate the file with a key kept elsewhere (the vault master key). A file that fails the check is not trusted.
		if key := c.floorKeyBytes(); len(key) > 0 {
			var mac string
			if m, ok := raw[floorMACName]; ok {
				_ = json.Unmarshal(m, &mac)
			}
			delete(raw, floorMACName)
			switch {
			case mac == "":
				resave = true // a file written before authentication existed (or with the MAC removed): accepted once and sealed
				c.smu.Lock()
				c.pend(AuditEvent{Action: "config.security.floor_sealed", Target: path, Outcome: "ok"})
				c.smu.Unlock()
			case !hmac.Equal([]byte(mac), []byte(floorMAC(key, raw))):
				c.smu.Lock()
				c.setAlarm(SecurityAlarm{Key: "security-floor.json", Requested: "file failed its integrity check", Kept: "floors rebuilt from the values in force", Source: LayerFile})
				c.pend(AuditEvent{Action: "config.security.floor_reset", Target: path, After: "integrity check failed", Outcome: "denied"})
				c.smu.Unlock()
				raw = map[string]json.RawMessage{}
				resave = true
			}
		}
	} else if os.IsNotExist(err) {
		// R49-03: a missing file on a site that already holds data is not a first start. Start (the operator can recover) but degraded and audited.
		if c.hasHistory != nil && c.hasHistory() {
			c.smu.Lock()
			c.setAlarm(SecurityAlarm{Key: "security-floor.json", Requested: "file missing on a site with history", Kept: "floors rebuilt from the values in force", Source: LayerFile})
			c.pend(AuditEvent{Action: "config.security.floor_reset", Target: path, After: "file missing", Outcome: "denied"})
			c.smu.Unlock()
		}
	} else {
		return err
	}
	c.smu.Lock()
	for name, rv := range raw {
		k, ok := c.reg.Lookup(name)
		if !ok {
			continue
		}
		var in any
		if json.Unmarshal(rv, &in) == nil {
			if v, err := parseValue(k, in); err == nil {
				c.floors[name] = v
			}
		}
	}
	c.smu.Unlock()
	c.mu.Lock()
	changed := c.ratchet(c.vals, true)
	c.mu.Unlock()
	var err error
	if changed || resave {
		err = c.saveFloors()
	}
	c.flushAudit(context.Background())
	return err
}

// ratchet adjusts vals against the floors and returns true when a floor was created or raised. It must not call c.entry (the
// caller may hold c.mu); enforced is decided by the caller.
func (c *Config) ratchet(vals map[string]entry, enforced bool) bool {
	c.smu.Lock()
	if c.floors == nil || !enforced {
		c.smu.Unlock()
		return false
	}
	defer c.smu.Unlock()
	raised := false
	for _, name := range c.reg.SecurityKeys() {
		e, ok := vals[name]
		if !ok {
			continue
		}
		s, _ := c.reg.strictness(name)
		if s.tenantOnly {
			continue
		}
		f, have := c.floors[name]
		switch {
		case have && s.enableGated && !valuesEqual(e.val, f):
			// R49-02: a deliberate, audited change by the operator (config file, environment, flag or reload), in either direction.
			action := "config.security.enable"
			if s.atLeast(e.val, f) {
				action = "config.security.raise"
			}
			c.floors[name] = e.val
			raised = true
			c.pend(AuditEvent{Action: action, Target: name, Before: format(f), After: format(e.val), Outcome: "ok"})
		case !have:
			c.floors[name] = e.val
			raised = true
			c.pend(AuditEvent{Action: "config.security.floor", Target: name, After: format(e.val), Outcome: "ok"})
		case !s.atLeast(e.val, f):
			c.setAlarm(SecurityAlarm{Key: name, Requested: jsonOf(e.val), Kept: jsonOf(f), Source: e.src})
			c.pend(AuditEvent{Action: "config.security.ignored", Target: name, Before: format(f), After: format(e.val), Outcome: "denied"})
			vals[name] = entry{val: f, src: e.src, origin: "security floor"}
			continue
		case !s.atLeast(f, e.val):
			c.floors[name] = e.val
			raised = true
			c.pend(AuditEvent{Action: "config.security.raise", Target: name, Before: format(f), After: format(e.val), Outcome: "ok"})
		}
		c.clearAlarm(name, "")
	}
	return raised
}

func (c *Config) setAlarm(a SecurityAlarm) {
	if c.alarms == nil {
		c.alarms = map[string]SecurityAlarm{}
	}
	id := a.Tenant + "|" + a.Key
	if old, ok := c.alarms[id]; ok {
		a.Since = old.Since
	} else {
		a.Since = time.Now().UTC()
	}
	c.alarms[id] = a
}

func (c *Config) clearAlarm(key, tenant string) { delete(c.alarms, tenant+"|"+key) }

// pend queues an audit row (c.smu held); flushAudit sends them once the auditor is installed or at the next opportunity.
func (c *Config) pend(e AuditEvent) {
	e.Time = time.Now().UTC()
	e.User = "system"
	c.pending = append(c.pending, e)
}

func (c *Config) flushAudit(ctx context.Context) {
	c.smu.Lock()
	if _, nop := c.aud.(NopAuditor); nop { // keep the rows until a real auditor is installed
		c.smu.Unlock()
		return
	}
	p := c.pending
	c.pending = nil
	aud := c.aud
	c.smu.Unlock()
	for _, e := range p {
		aud.Record(ctx, e)
	}
}

func (c *Config) saveFloors() error {
	c.smu.Lock()
	defer c.smu.Unlock()
	if c.floorPath == "" {
		return nil
	}
	out := map[string]any{}
	for k, v := range c.floors {
		out[k] = jsonOf(v)
	}
	if key := c.floorKeyBytes(); len(key) > 0 {
		raw := map[string]json.RawMessage{}
		for k, v := range out {
			raw[k], _ = json.Marshal(v)
		}
		out[floorMACName] = floorMAC(key, raw)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	if err := os.MkdirAll(filepath.Dir(c.floorPath), 0o700); err != nil {
		return err
	}
	tmp := c.floorPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.floorPath)
}

// floorMACName is the member of the floor file that holds its HMAC.
const floorMACName = "_mac"

func (c *Config) floorKeyBytes() []byte {
	if c.floorKey == nil {
		return nil
	}
	return c.floorKey()
}

// SetFloorAuth sets the key that authenticates the floor file (nil or an empty key: not authenticated) and the probe that says whether the
// site already holds data from an earlier run. Call before ApplySecurityFloor.
func (c *Config) SetFloorAuth(key func() []byte, hasHistory func() bool) {
	c.smu.Lock()
	c.floorKey, c.hasHistory = key, hasHistory
	c.smu.Unlock()
}

// floorMAC is HMAC-SHA256 over the sorted name=value lines, with the values compacted so formatting of the file does not matter.
func floorMAC(key []byte, raw map[string]json.RawMessage) string {
	names := make([]string, 0, len(raw))
	for k := range raw {
		names = append(names, k)
	}
	sort.Strings(names)
	h := hmac.New(sha256.New, key)
	h.Write([]byte("nebula security floor v1\n"))
	for _, k := range names {
		var v any
		_ = json.Unmarshal(raw[k], &v)
		b, _ := json.Marshal(v)
		h.Write([]byte(k + "=" + string(b) + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func valuesEqual(a, b any) bool {
	x, _ := json.Marshal(jsonOf(a))
	y, _ := json.Marshal(jsonOf(b))
	return string(x) == string(y)
}
