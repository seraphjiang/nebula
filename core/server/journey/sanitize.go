package journey

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strings"
	"time"
)

// sanitizer applies the server's redaction to one batch (REPLAY.md 4.3, layer 2). It never fails a batch for a bad value: it
// drops the field and counts it. A step that cannot be made valid is dropped whole.
type sanitizer struct {
	scrubber
	fields *Registry
	hash   func(value string) string // HMAC of an id with the tenant's key
	now    time.Time
}

func (z *sanitizer) header(h Header) (Header, bool) {
	out := Header{ID: h.ID, Session: h.Session, Actor: "user"}
	t, ok := parseTime(h.StartedAt)
	if !ok {
		return out, false
	}
	out.StartedAt = t.UTC().Format(time.RFC3339)
	if h.EndedAt != "" {
		if e, ok := parseTime(h.EndedAt); ok {
			out.EndedAt = e.UTC().Format(time.RFC3339)
		} else {
			z.dropped++
		}
	}
	if h.Name != "" {
		if v, ok := z.ident(h.Name); ok {
			out.Name = strings.ToLower(v)
		}
	}
	if h.App != "" {
		if reApp.MatchString(h.App) && !looksSecret(h.App) {
			out.App = h.App
		} else {
			z.dropped++ // a version code, never free text (S-026)
		}
	}
	// The actor is a claim of the client, not server knowledge (R48-01): it is kept for display only, next to the trust label,
	// and nothing is decided from it.
	switch h.Actor {
	case "", "user":
	case "automation", "agent":
		out.Actor = h.Actor
	default:
		z.dropped++
	}
	out.Viewport = h.Viewport // schema pattern checked by the spec validator
	if h.Locale != "" {
		out.Locale, _ = z.ident(h.Locale)
	}
	if h.Theme != "" {
		out.Theme, _ = z.ident(h.Theme)
	}
	out.TraceID = h.TraceID
	return out, true
}

func (z *sanitizer) names(in []string, max int) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range in {
		if len(out) >= max {
			z.dropped++
			continue
		}
		v, ok := z.ident(n)
		if !ok || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func (z *sanitizer) expect(e *Expect) *Expect {
	if e == nil {
		return nil
	}
	out := &Expect{Kind: e.Kind, WithinMs: e.WithinMs}
	if e.Target != "" {
		out.Target, _ = z.target(e.Target)
	}
	switch v := e.Value.(type) {
	case nil:
	case string:
		if c, ok := z.code(v); ok {
			out.Value = c
		}
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			out.Value = v
		}
	case bool:
		out.Value = v
	default:
		z.dropped++
	}
	return out
}

func (z *sanitizer) params(route string, in map[string]any) (map[string]any, []string) {
	out := map[string]any{}
	var dropped []string
	for name, raw := range in {
		if _, ok := z.ident(name); !ok {
			continue
		}
		f, reg := z.fields.Lookup(route, name)
		if bannedName(name) || !reg {
			z.dropped++
			dropped = append(dropped, name)
			continue
		}
		if len(out) >= 8 {
			z.dropped++
			continue
		}
		out[name] = z.paramValue(f, raw)
	}
	return out, dropped
}

func (z *sanitizer) paramValue(f Field, raw any) any {
	switch f.Class {
	case ClassEnum:
		if s, ok := raw.(string); ok {
			for _, v := range f.Values {
				if v == s {
					return s
				}
			}
		}
	case ClassNumber:
		if n, ok := raw.(float64); ok && n >= f.Min && n <= f.Max {
			return n
		}
	case ClassIDHash:
		// The browser sends the id with an "id:" prefix; only a keyed hash is stored, so the id is never recoverable.
		if s, ok := raw.(string); ok && strings.HasPrefix(s, "id:") && len(s) > 3 && len(s) <= 200 {
			return z.hash(s[3:])
		}
	case ClassPublic:
		if s, ok := raw.(string); ok {
			if v, ok := z.text(s, 64); ok {
				return v
			}
			return redacted
		}
	}
	z.dropped++
	return redacted
}

func (z *sanitizer) step(s Step) (StoredStep, bool) {
	var out StoredStep
	if s.Index < 0 || s.Index > maxIndex {
		z.dropped++
		return out, false
	}
	at, ok := parseTime(s.At)
	if !ok || at.After(z.now.Add(24*time.Hour)) || at.Before(z.now.Add(-60*24*time.Hour)) {
		z.dropped++
		return out, false
	}
	if !reRoute.MatchString(s.Route) || looksSecret(s.Route) {
		z.dropped++
		return out, false
	}
	target, ok := z.target(s.Action.Target)
	if !ok {
		target = redacted
	}
	out.Index, out.SpanID, out.At, out.Route, out.Outcome = s.Index, s.SpanID, at.UTC().Format(time.RFC3339), s.Route, s.Outcome
	out.DurationMs, out.Cause = s.DurationMs, s.Cause
	out.Action = Action{Kind: s.Action.Kind, Target: target, ClassHint: s.Action.ClassHint, InputLength: s.Action.InputLength}
	if out.Action.InputLength != nil && *out.Action.InputLength > 100000 {
		n := 100000
		out.Action.InputLength = &n
	}
	// The action value is kept only as a short enum code or a bounded number.
	out.Action.ValueClass = s.Action.ValueClass
	switch s.Action.ValueClass {
	case "enum":
		if v, ok := s.Action.Value.(string); ok && reEnum.MatchString(v) && !looksSecret(v) {
			out.Action.Value = v
		} else {
			z.dropped++
			out.Action.ValueClass = "redacted"
		}
	case "number":
		if v, ok := s.Action.Value.(float64); ok && math.Abs(v) <= 1e9 {
			out.Action.Value = v
		} else {
			z.dropped++
			out.Action.ValueClass = "redacted"
		}
	default:
		if s.Action.Value != nil {
			z.dropped++
		}
	}
	out.Params, out.ParamsDropped = z.params(s.Route, s.Params)
	out.ParamsDropped = append(out.ParamsDropped, z.names(s.ParamsDropped, 16)...)
	out.ParamsDropped = dedupe(out.ParamsDropped, 16)
	out.QueryKeys = z.names(s.QueryKeys, 16)
	if s.Ext != nil {
		id, ok1 := z.ident(s.Ext.ID)
		ver, ok2 := z.ident(s.Ext.Version)
		if ok1 && ok2 {
			out.Ext = &ExtRef{ID: id, Version: ver}
		}
	}
	out.Expected, out.Observed = z.expect(s.Expected), z.expect(s.Observed)
	if s.ErrorCode != "" {
		out.ErrorCode, _ = z.ident(s.ErrorCode)
	}
	// Source: the server cannot tell the shell from an extension that holds the person's session (journey:emit is checked only in
	// the browser), so until extension bound tokens exist (X32.2) every stored step is a claim of the client (R48-01). Never "shell",
	// never "automation"; nothing here is evidence.
	out.Source = SourceClientClaimed
	return out, true
}

func dedupe(in []string, max int) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range in {
		if !seen[s] && len(out) < max {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (z *sanitizer) log(l Log) (Log, bool) {
	at, ok := parseTime(l.At)
	if !ok {
		z.dropped++
		return Log{}, false
	}
	sev := l.Severity
	if sev == "" {
		sev = "info"
	}
	return Log{At: at.UTC().Format(time.RFC3339), Step: l.Step, Severity: sev, Code: l.Code}, true
}

// idHasher returns the keyed hash used for id-hash fields: 12 hex characters of HMAC-SHA256.
func idHasher(key []byte) func(string) string {
	return func(v string) string {
		m := hmac.New(sha256.New, key)
		m.Write([]byte(v))
		return hex.EncodeToString(m.Sum(nil))[:12]
	}
}
