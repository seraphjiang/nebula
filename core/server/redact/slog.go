package redact

import (
	"context"
	"log/slog"
)

// Handler is the log sink: a slog.Handler that passes the message and every attribute through the engine (sink "log") before
// the inner handler sees them. Keys are checked, values are redacted and capped, groups are flattened to objects, newlines and
// control characters are escaped, and any failure drops the attribute. The correlation fields come from ctxAttrs (they are ids
// minted by the server, allow-listed by name).
type Handler struct {
	inner    slog.Handler
	e        *Engine
	ctxAttrs func(context.Context) []slog.Attr
	pre      []slog.Attr // already redacted WithAttrs
	groups   []string
}

// NewHandler wraps inner. ctxAttrs may be nil.
func NewHandler(inner slog.Handler, e *Engine, ctxAttrs func(context.Context) []slog.Attr) *Handler {
	return &Handler{inner: inner, e: e, ctxAttrs: ctxAttrs}
}

func (h *Handler) Enabled(ctx context.Context, l slog.Level) bool { return h.inner.Enabled(ctx, l) }

func (h *Handler) clone() *Handler { c := *h; return &c }

func (h *Handler) WithAttrs(as []slog.Attr) slog.Handler {
	c := h.clone()
	c.inner = h.inner.WithAttrs(h.redactAttrs(as))
	return c
}

func (h *Handler) WithGroup(name string) slog.Handler {
	c := h.clone()
	c.inner = h.inner.WithGroup(safeKey(name))
	return c
}

func safeKey(k string) string {
	if reKeyOK.MatchString(k) {
		return k
	}
	return "invalid_key"
}

func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	msg := h.e.Message(SinkLog, r.Message)
	nr := slog.NewRecord(r.Time, r.Level, msg, r.PC)
	if h.ctxAttrs != nil {
		nr.AddAttrs(h.ctxAttrs(ctx)...) // ids only, minted or validated by the server
	}
	var as []slog.Attr
	r.Attrs(func(a slog.Attr) bool { as = append(as, a); return true })
	nr.AddAttrs(h.redactAttrs(as)...)
	return h.inner.Handle(ctx, nr)
}

func (h *Handler) redactAttrs(as []slog.Attr) []slog.Attr {
	if len(as) == 0 {
		return nil
	}
	m := map[string]any{}
	order := make([]string, 0, len(as))
	for _, a := range as {
		a.Value = a.Value.Resolve()
		k := safeKey(a.Key)
		if _, dup := m[k]; !dup {
			order = append(order, k)
		}
		m[k] = attrValue(a.Value)
	}
	out, _ := h.e.Apply(context.Background(), SinkLog, m)
	om, _ := out.(map[string]any)
	res := make([]slog.Attr, 0, len(order))
	for _, k := range order {
		if v, ok := om[k]; ok {
			res = append(res, slog.Any(k, v))
		}
	}
	// keys the engine renamed (a key that carried data) are appended in sorted order by the map walk
	for k, v := range om {
		if _, ok := m[k]; !ok {
			res = append(res, slog.Any(k, v))
		}
	}
	return res
}

func attrValue(v slog.Value) any {
	switch v.Kind() {
	case slog.KindGroup:
		g := map[string]any{}
		for _, a := range v.Group() {
			g[safeKey(a.Key)] = attrValue(a.Value.Resolve())
		}
		return g
	case slog.KindAny:
		return v.Any()
	default:
		return v.Any()
	}
}
