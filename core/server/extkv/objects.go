package extkv

import (
	"context"
	"encoding/json"
	"strings"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/tenant"
)

// Typed objects (G10.1): the two read operations beside ext-storage. Writes, reads of one object and deletes stay the ext-storage operations (a key
// "<kind id>:<id>" of a declared kind is a managed document, managed.go); these list the kinds and the objects of one kind.

// KindView is a declared kind as the API shows it.
type KindView struct {
	ID          string         `json:"id"`
	Ext         string         `json:"ext"`
	Version     int            `json:"version"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	MaxBytes    int            `json:"maxBytes"`
	MaxObjects  int            `json:"maxObjects"`
	Schema      map[string]any `json:"schema"`
}

func viewKind(k *manifest.ObjectKind) KindView {
	props := map[string]any{}
	for _, p := range k.Props {
		b, _ := json.Marshal(p)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		delete(m, "key")
		delete(m, "scope") // a scope belongs to a setting, not to an object field
		props[p.Key] = m
	}
	sch := map[string]any{"type": "object", "properties": props}
	if len(k.Required) > 0 {
		sch["required"] = k.Required
	}
	return KindView{ID: k.ID, Ext: k.Ext, Version: k.Version, Title: k.Title, Description: k.Description, MaxBytes: k.MaxBytes, MaxObjects: k.MaxObjects, Schema: sch}
}

// objectKinds lists the kinds the caller may see. A token bound to an extension sees that extension's kinds only.
func (s *Service) objectKinds(ctx context.Context, p tenant.Principal, ext string) map[string]any {
	out := []KindView{}
	if s.kinds != nil {
		for _, k := range s.kinds.AllObjectKinds(ctx) {
			if (p.ExtID != "" && k.Ext != p.ExtID) || (ext != "" && k.Ext != ext) {
				continue
			}
			out = append(out, viewKind(k))
		}
	}
	return map[string]any{"items": out}
}

// ObjectItem is one object of a kind as the list shows it.
type ObjectItem struct {
	ID          string          `json:"id"`
	Scope       string          `json:"scope"` // user: yours; tenant: shared with you or the workspace's
	Value       json.RawMessage `json:"value"`
	UpdatedAt   string          `json:"updatedAt"`
	KindVersion int             `json:"kindVersion"`
	Stale       bool            `json:"stale,omitempty"` // written under an older version of the kind than the one installed
	Provisioned bool            `json:"provisioned,omitempty"`
}

var errNoKind = apierr.NotFound("no such object kind", "GET /v1/ext-objects/kinds lists the kinds of the installed extensions.")

// objectList lists the objects of one kind the caller may read: their own (scope user), those shared with them or the workspace's (scope tenant),
// or both. What a person may read is the authorization engine's answer for each object, exactly as for a read of one key.
func (s *Service) objectList(ctx context.Context, p tenant.Principal, kindID, scope string, limit int) (any, error) {
	if scope != "" && scope != "user" && scope != "tenant" {
		return nil, apierr.Validation("scope must be user or tenant", "Leave it out to list both.")
	}
	j := strings.LastIndexByte(kindID, '.')
	if s.kinds == nil || j <= 0 {
		return nil, errNoKind
	}
	ext := kindID[:j]
	var kind *manifest.ObjectKind
	for _, k := range s.kinds.ObjectKindsFor(ctx, ext) {
		if k.ID == kindID {
			kind = k
		}
	}
	if kind == nil {
		return nil, errNoKind
	}
	what := scope
	if what == "" {
		what = "any"
	}
	cross, err := s.access(ctx, p, ext, false, what, "list:"+kind.Prefix())
	if err != nil {
		return nil, err
	}
	list := s.List
	if cross {
		list = s.ListShared
		defer s.auditCross(ctx, ext, tenant.ExtCallerFrom(ctx), what, "list:"+kind.Prefix(), "ok")
	}
	items := []ObjectItem{}
	for _, sc := range []string{"user", "tenant"} {
		if scope != "" && scope != sc {
			continue
		}
		rows, err := list(ctx, p, ext, sc, kind.Prefix(), limit-len(items))
		if err != nil {
			return nil, mapErr(err)
		}
		for _, it := range rows {
			items = append(items, ObjectItem{ID: strings.TrimPrefix(it.Key, kind.Prefix()), Scope: sc, Value: it.Value, UpdatedAt: it.UpdatedAt,
				KindVersion: it.KindVersion, Stale: it.KindVersion < kind.Version, Provisioned: it.Provisioned})
		}
		if len(items) >= limit {
			break
		}
	}
	return map[string]any{"kind": map[string]any{"id": kind.ID, "version": kind.Version}, "items": items}, nil
}
