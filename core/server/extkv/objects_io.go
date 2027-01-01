package extkv

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/tenant"
)

// Export and import of the objects of one kind as one JSON bundle (G10.2). Both ride on what G10.1 already decides: the export is the list the caller
// may read (each object by the authorization engine's answer), the import is a put of every object, so the schema of the kind, the size and count
// limits, the per person share, the provisioning mark and the owner and share rules apply to every object exactly as to a single write. Nothing here
// names another permission: both operations need `kv`, and an extension imports only its own kinds (a foreign kind may be exported with kv:read:<owner>).

const (
	// BundleFormat names the bundle layout; an import of any other value is refused.
	BundleFormat = "nebula.objects/1"
	// BundleMaxItems and BundleMaxBytes bound one bundle. The import body limit of the API is 1 MiB, so an export always fits back in.
	BundleMaxItems = 500
	BundleMaxBytes = 768 << 10
)

// bundleMaxBytes is BundleMaxBytes; a test lowers it.
var bundleMaxBytes = BundleMaxBytes

var bundleID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]{0,79}$`)

// Bundle is the exchange form of the objects of one kind. It carries values only: no owner, share, grant or timestamp, and no reference to another
// object (an id inside a value is just data; nothing is rewritten).
type Bundle struct {
	Format     string         `json:"format"`
	Kind       BundleKind     `json:"kind"`
	ExportedAt string         `json:"exportedAt,omitempty"`
	Truncated  bool           `json:"truncated,omitempty"`
	Items      []BundleObject `json:"items"`
}

// BundleKind names the kind and the version of its schema the values were written under.
type BundleKind struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

// BundleObject is one object of a bundle.
type BundleObject struct {
	ID    string          `json:"id"`
	Value json.RawMessage `json:"value"`
}

func (s *Service) kindOf(ctx context.Context, kindID string) (*manifest.ObjectKind, string, error) {
	j := strings.LastIndexByte(kindID, '.')
	if s.kinds == nil || j <= 0 {
		return nil, "", errNoKind
	}
	ext := kindID[:j]
	for _, k := range s.kinds.ObjectKindsFor(ctx, ext) {
		if k.ID == kindID {
			return k, ext, nil
		}
	}
	return nil, "", errNoKind
}

// objectExport answers the bundle of the objects of a kind the caller may read (scope user: their own, tenant: shared with them or the workspace's,
// empty: both). It holds at most BundleMaxItems objects and BundleMaxBytes of values and says so (truncated) when there are more.
func (s *Service) objectExport(ctx context.Context, p tenant.Principal, kindID, scope string) (*Bundle, error) {
	res, err := s.objectList(ctx, p, kindID, scope, BundleMaxItems+1)
	if err != nil {
		return nil, err
	}
	kind, _, _ := s.kindOf(ctx, kindID)
	m := res.(map[string]any)
	b := &Bundle{Format: BundleFormat, Kind: BundleKind{ID: kindID, Version: kind.Version}, ExportedAt: s.clock().UTC().Format("2006-01-02T15:04:05Z"), Items: []BundleObject{}}
	size := 0
	for _, it := range m["items"].([]ObjectItem) {
		if len(b.Items) >= BundleMaxItems || size+len(it.Value) > bundleMaxBytes {
			b.Truncated = true
			break
		}
		size += len(it.Value)
		b.Items = append(b.Items, BundleObject{ID: it.ID, Value: it.Value})
	}
	s.auditObjects(ctx, p, "extobjects.export", kindID, "ok", map[string]any{"scope": scope, "count": len(b.Items), "truncated": b.Truncated})
	return b, nil
}

// ImportRequest is the body of an import.
type ImportRequest struct {
	Bundle  Bundle `json:"bundle"`
	Scope   string `json:"scope"`   // user (default): private objects of the caller; tenant: the workspace's (administrators)
	Replace bool   `json:"replace"` // false: an id that already exists is skipped; true: its value is replaced
}

// ImportItem is the outcome for one object of a bundle; problems name fields and rules, never a value.
type ImportItem struct {
	ID       string   `json:"id"`
	Status   string   `json:"status"` // create, update, skip or invalid
	Problems []string `json:"problems,omitempty"`
}

// ImportReport is the answer of an import or of its rehearsal.
type ImportReport struct {
	DryRun  bool         `json:"dryRun"`
	Applied bool         `json:"applied"`
	Created int          `json:"created"`
	Updated int          `json:"updated"`
	Skipped int          `json:"skipped"`
	Invalid int          `json:"invalid"`
	Items   []ImportItem `json:"items"`
}

// objectImport checks every object of a bundle first (shape, id, existence, the kind's schema and limits, the caller's access), all of them, and
// writes only when none is invalid: one bad object refuses the whole import with nothing written. A dry run stops after the checks and answers the
// same report. The writes are ordinary puts, so each one is checked again (a racing writer can still fill the kind), and an import that stops then
// says how far it got.
func (s *Service) objectImport(ctx context.Context, p tenant.Principal, kindID string, req ImportRequest, dry bool) (*ImportReport, error) {
	kind, ext, err := s.kindOf(ctx, kindID)
	if err != nil {
		return nil, err
	}
	scope := req.Scope
	if scope == "" {
		scope = "user"
	}
	if scope != "user" && scope != "tenant" {
		return nil, apierr.Validation("scope must be user or tenant", "Leave it out to import as your own private objects.")
	}
	b := req.Bundle
	switch {
	case b.Format != BundleFormat:
		return nil, apierr.Validation("the bundle format must be "+BundleFormat, "Import a bundle that an export of this kind produced.")
	case b.Kind.ID != kindID:
		return nil, apierr.Validation("the bundle holds objects of another kind than "+kindID, "Import a bundle into the kind it was exported from.")
	case b.Kind.Version > kind.Version:
		return nil, apierr.Validation(fmt.Sprintf("the bundle was written under version %d of the kind, newer than the installed version %d", b.Kind.Version, kind.Version), "Update the extension first.")
	case len(b.Items) == 0:
		return nil, apierr.Validation("the bundle holds no objects", "Export the objects first.")
	case len(b.Items) > BundleMaxItems:
		return nil, apierr.Validation(fmt.Sprintf("the bundle holds %d objects, at most %d", len(b.Items), BundleMaxItems), "Import in parts.")
	}
	m, ok := s.managedForCtx(ctx, ext, kind.Prefix()+"x")
	if !ok || m.Kind == nil {
		return nil, errNoKind
	}
	rep := &ImportReport{DryRun: dry, Items: make([]ImportItem, 0, len(b.Items))}
	seen := map[string]bool{}
	newN, newBytes := 0, 0
	for _, it := range b.Items {
		r := ImportItem{ID: it.ID}
		bad := func(msg string) { r.Status = "invalid"; r.Problems = append(r.Problems, msg) }
		switch {
		case !bundleID.MatchString(it.ID):
			bad("the id must be 1 to 80 letters, digits, dots, dashes, tildes or underscores, starting with a letter or digit")
			r.ID = ""
		case seen[it.ID]:
			bad("the id appears twice in the bundle")
		}
		if r.Status == "" {
			seen[it.ID] = true
			key := kind.Prefix() + it.ID
			have, err := s.Get(ctx, p, ext, scope, key)
			switch {
			case err != nil:
				return nil, mapErr(err)
			case have != nil && !req.Replace:
				r.Status = "skip"
			default:
				// the same decision as the write: the schema and size of the kind, the caller's right to create or change it, the provisioning mark
				if _, err := s.mPut(ctx, p, m, scope, key, it.Value, nil, true); err != nil {
					bad(problemText(mapErr(err)))
				} else if have != nil {
					r.Status = "update"
				} else {
					r.Status, newN, newBytes = "create", newN+1, newBytes+len(it.Value)
				}
			}
		}
		switch r.Status {
		case "create":
			rep.Created++
		case "update":
			rep.Updated++
		case "skip":
			rep.Skipped++
		default:
			rep.Invalid++
		}
		rep.Items = append(rep.Items, r)
	}
	// every create was rehearsed alone: together they must fit the kind's room, the person's share and the extension's whole share
	if newN > 0 && rep.Invalid == 0 {
		if err := s.importRoom(ctx, p, m, scope, newN, newBytes); err != nil {
			return nil, mapErr(err)
		}
	}
	if dry || rep.Invalid > 0 {
		if rep.Invalid > 0 && !dry {
			s.auditObjects(ctx, p, "extobjects.import", kindID, "refused", map[string]any{"scope": scope, "invalid": rep.Invalid, "count": len(b.Items)})
			return nil, apierr.Validation(fmt.Sprintf("%d of %d objects cannot be imported, nothing was written: %s", rep.Invalid, len(b.Items), firstProblems(rep.Items)), "Fix them and import again; a dry run (dryRun=true) lists every problem.")
		}
		return rep, nil
	}
	done := 0
	for i, it := range b.Items {
		if rep.Items[i].Status != "create" && rep.Items[i].Status != "update" {
			continue
		}
		if _, err := s.PutShared(ctx, p, ext, scope, kind.Prefix()+it.ID, it.Value, nil); err != nil {
			s.auditObjects(ctx, p, "extobjects.import", kindID, "partial", map[string]any{"scope": scope, "written": done, "count": len(b.Items)})
			ae := mapErr(err)
			return nil, apierr.Conflict("import_stopped", fmt.Sprintf("the import stopped after %d objects: %s", done, problemText(ae)), "Import again; objects already written are updated or skipped.")
		}
		done++
	}
	rep.Applied = true
	s.auditObjects(ctx, p, "extobjects.import", kindID, "ok", map[string]any{"scope": scope, "created": rep.Created, "updated": rep.Updated, "skipped": rep.Skipped, "replace": req.Replace})
	return rep, nil
}

func problemText(err error) string {
	if ae, ok := err.(*apierr.Error); ok {
		return ae.Message
	}
	return "refused"
}

func firstProblems(items []ImportItem) string {
	var out []string
	for _, it := range items {
		if it.Status == "invalid" && len(out) < 3 {
			out = append(out, fmt.Sprintf("%q: %s", it.ID, strings.Join(it.Problems, "; ")))
		}
	}
	return strings.Join(out, " | ")
}

// importRoom checks that n new objects of size bytes fit together: the kind's room, the person's share and the extension's whole share.
func (s *Service) importRoom(ctx context.Context, p tenant.Principal, m ManagedKey, scope string, n, size int) error {
	own := 0
	if scope == "user" {
		mine, err := s.acl.Filter(ctx, authz.FromTenant(p), authz.Read, m.Type)
		if err != nil {
			return apierr.Internal()
		}
		for _, it := range mine {
			if it.Owner == p.UserID && strings.HasPrefix(it.ID, m.Kind.Prefix()) {
				own++
			}
		}
	}
	return s.kindRoomFor(ctx, p, m, size, own, scope == "user", n)
}

func (s *Service) auditObjects(ctx context.Context, p tenant.Principal, action, kindID, outcome string, detail map[string]any) {
	if s.audit == nil {
		return
	}
	if c := tenant.ExtCallerFrom(ctx); c != "" {
		detail["via"] = c
	}
	_ = s.audit.Record(ctx, audit.Entry{Action: action, Target: kindID, Outcome: outcome, Tenant: p.TenantID, Actor: p.UserID, Detail: detail})
}
