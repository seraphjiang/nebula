package center

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/tenant"
)

// VersionInfo is one published version with its flags.
type VersionInfo struct {
	Version     string    `json:"version"`
	Digest      string    `json:"digest"`
	PublishedAt time.Time `json:"publishedAt"`
	Yanked      bool      `json:"yanked"`
	YankReason  string    `json:"yankReason,omitempty"`
	YankedBy    string    `json:"yankedBy,omitempty"` // publisher or reviewer
	Deprecated  string    `json:"deprecated,omitempty"`
	Revoked     bool      `json:"revoked"`
	RevokeNote  string    `json:"revokeReason,omitempty"`
	RevokedBy   string    `json:"revokedBy,omitempty"`
}

// ExtensionInfo is a published extension with its versions, newest last.
type ExtensionInfo struct {
	ID          string        `json:"id"`
	PublisherID string        `json:"publisherId"`
	Versions    []VersionInfo `json:"versions"`
}

// ReasonRequest carries the reason of a yank or a revocation.
type ReasonRequest struct {
	Reason string `json:"reason"`
}

// DeprecateRequest sets (or, empty, clears) the deprecation message, such as "use acme.foo2".
type DeprecateRequest struct {
	Message string `json:"message"`
}

// ListExtensions lists what is published: all of it for an administrator, the publisher's own otherwise.
func (s *Service) ListExtensions(ctx context.Context) ([]ExtensionInfo, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	q := `SELECT ext_id, publisher_id, version, digest, published_at, yanked_at, yank_reason, yanked_by, deprecated, revoked_at, revoked_reason, revoked_by FROM published WHERE tenant=?`
	args := []any{p.TenantID}
	if !p.HasScope("admin") {
		pub, err := s.publisherOf(ctx, p)
		if err != nil {
			return nil, err
		}
		q += ` AND publisher_id=?`
		args = append(args, pub.ID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY ext_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := map[string]*ExtensionInfo{}
	var order []string
	for rows.Next() {
		var id, pub string
		var v VersionInfo
		var at, y, r int64
		if err := rows.Scan(&id, &pub, &v.Version, &v.Digest, &at, &y, &v.YankReason, &v.YankedBy, &v.Deprecated, &r, &v.RevokeNote, &v.RevokedBy); err != nil {
			return nil, err
		}
		v.PublishedAt, v.Yanked, v.Revoked = time.Unix(at, 0).UTC(), y != 0, r != 0
		e := byID[id]
		if e == nil {
			e = &ExtensionInfo{ID: id, PublisherID: pub, Versions: []VersionInfo{}}
			byID[id] = e
			order = append(order, id)
		}
		e.Versions = append(e.Versions, v)
	}
	out := []ExtensionInfo{}
	for _, id := range order {
		e := byID[id]
		sortVersions(e.Versions)
		out = append(out, *e)
	}
	return out, rows.Err()
}

func sortVersions(v []VersionInfo) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && registry.CompareVersions(v[j].Version, v[j-1].Version) < 0; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}

type vrow struct {
	publisher, yankedBy string
	yankedAt, revokedAt int64
}

// mutate runs one change of a published version and cuts the new signed tree for it in the same transaction. The caller may act when it is an
// administrator, or the publisher that owns the extension; anybody else gets 404 (the versions of others are not theirs to see). The audit row
// is written before the commit and the swap.
func (s *Service) mutate(ctx context.Context, action, id, version string, detail map[string]any, change func(tx *sql.Tx, p tenant.Principal, r vrow, admin bool) error) (*ExtensionInfo, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	if s.sgn == nil {
		return nil, apierr.New(503, "center_unconfigured", "the center has no index key", "An operator sets "+KeyIndexKeyFile+".")
	}
	var serial int64
	err = func() error {
		nf := apierr.NotFound("no such published version", "")
		var r vrow
		err := s.db.QueryRowContext(ctx, `SELECT publisher_id, yanked_at, yanked_by, revoked_at FROM published WHERE tenant=? AND ext_id=? AND version=?`, p.TenantID, id, version).
			Scan(&r.publisher, &r.yankedAt, &r.yankedBy, &r.revokedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return nf
		}
		if err != nil {
			return err
		}
		admin := p.HasScope("admin")
		if !admin {
			pub, err := s.publisherOf(ctx, p)
			if err != nil || pub.ID != r.publisher {
				return nf
			}
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := change(tx, p, r, admin); err != nil {
			return err
		}
		if serial, err = s.cut(ctx, tx, p.TenantID, s.now().Unix()); err != nil {
			return err
		}
		d := map[string]any{"serial": serial}
		for k, v := range detail {
			d[k] = v
		}
		if aerr := s.record(ctx, action, id+"@"+version, nil, d); aerr != nil {
			return aerr
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		return s.swap(p.TenantID, serial)
	}()
	if err != nil {
		if aerr := s.record(ctx, action, id+"@"+version, err, detail); aerr != nil {
			return nil, aerr
		}
		return nil, err
	}
	all, err := s.ListExtensions(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range all {
		if e.ID == id {
			return &e, nil
		}
	}
	return nil, apierr.NotFound("no such extension", "")
}

func reasonOK(r string) (string, error) {
	r = strings.TrimSpace(r)
	if n := len(r); n < 3 || n > 500 {
		return "", apierr.Validation("a reason of 3 to 500 characters is required", "")
	}
	return r, nil
}

// Yank hides a version from new installs and from latest. It is not a revocation: nothing already installed changes (EC9). The publisher yanks
// his own versions; an administrator any.
func (s *Service) Yank(ctx context.Context, id, version string, req ReasonRequest) (*ExtensionInfo, error) {
	reason, err := reasonOK(req.Reason)
	if err != nil {
		return nil, err
	}
	var tn, pubID string
	info, err := s.mutate(ctx, "center.version.yank", id, version, map[string]any{"reason": reason}, func(tx *sql.Tx, p tenant.Principal, r vrow, admin bool) error {
		tn, pubID = p.TenantID, r.publisher
		by := "publisher"
		if admin {
			by = "reviewer"
		}
		res, err := tx.ExecContext(ctx, `UPDATE published SET yanked_at=?, yank_reason=?, yanked_by=? WHERE tenant=? AND ext_id=? AND version=? AND yanked_at=0`, s.now().Unix(), reason, by, p.TenantID, id, version)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return apierr.Conflict("already_yanked", "this version is already yanked", "")
		}
		return nil
	})
	if err == nil {
		s.tell(ctx, tn, "center.version_yanked:"+id+"@"+version, "center.version_yanked", id, version, pubID, false)
	}
	return info, err
}

// Unyank brings a yanked version back. What an administrator yanked only an administrator brings back; a suspended publisher cannot.
func (s *Service) Unyank(ctx context.Context, id, version string) (*ExtensionInfo, error) {
	return s.mutate(ctx, "center.version.unyank", id, version, nil, func(tx *sql.Tx, p tenant.Principal, r vrow, admin bool) error {
		if r.yankedAt == 0 {
			return apierr.Conflict("not_yanked", "this version is not yanked", "")
		}
		if r.revokedAt != 0 {
			return apierr.Conflict("revoked", "a revoked version stays out", "")
		}
		if !admin {
			if r.yankedBy != "publisher" {
				return apierr.Forbidden("yanked_by_reviewer", "a reviewer yanked this version; only a reviewer can bring it back", "")
			}
			var st string
			if err := tx.QueryRowContext(ctx, `SELECT status FROM publishers WHERE tenant=? AND id=?`, p.TenantID, r.publisher).Scan(&st); err != nil || st != "verified" {
				return apierr.Forbidden("publisher_not_verified", "this publisher is not verified", "")
			}
		}
		// R92-07: the state read above may be stale; the conditions are enforced in the statement itself
		res, err := tx.ExecContext(ctx, `UPDATE published SET yanked_at=0, yank_reason='', yanked_by='' WHERE tenant=? AND ext_id=? AND version=? AND yanked_at<>0 AND revoked_at=0 AND (? OR yanked_by='publisher')`,
			p.TenantID, id, version, admin)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return apierr.Conflict("changed_meanwhile", "the version changed while you were lifting the yank", "Look at its state again.")
		}
		return nil
	})
}

// Deprecate sets or clears the deprecation message of a version.
func (s *Service) Deprecate(ctx context.Context, id, version string, req DeprecateRequest) (*ExtensionInfo, error) {
	msg := strings.TrimSpace(req.Message)
	if len(msg) > 200 || strings.ContainsAny(msg, "\r\n") {
		return nil, apierr.Validation("the message must be one line of at most 200 characters", "")
	}
	return s.mutate(ctx, "center.version.deprecate", id, version, map[string]any{"message": msg}, func(tx *sql.Tx, p tenant.Principal, r vrow, admin bool) error {
		_, err := tx.ExecContext(ctx, `UPDATE published SET deprecated=? WHERE tenant=? AND ext_id=? AND version=?`, msg, p.TenantID, id, version)
		return err
	})
}

// Revoke marks a version as revoked in the index: clients refuse it and, where their operator trusts the center's revocations (the namespace
// grant of the source), take it out of use. Only its publisher or an administrator can; there is no withdrawal in this release, because a
// withdrawal needs a signed statement of the same authority (S-005). The publisher revokes only his own versions.
func (s *Service) Revoke(ctx context.Context, id, version string, req ReasonRequest) (*ExtensionInfo, error) {
	reason, err := reasonOK(req.Reason)
	if err != nil {
		return nil, err
	}
	var tn, pubID string
	info, err := s.mutate(ctx, "center.version.revoke", id, version, map[string]any{"reason": reason}, func(tx *sql.Tx, p tenant.Principal, r vrow, admin bool) error {
		tn, pubID = p.TenantID, r.publisher
		by := "publisher"
		if admin {
			by = "reviewer"
		}
		res, err := tx.ExecContext(ctx, `UPDATE published SET revoked_at=?, revoked_reason=?, revoked_by=? WHERE tenant=? AND ext_id=? AND version=? AND revoked_at=0`, s.now().Unix(), reason, by, p.TenantID, id, version)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return apierr.Conflict("already_revoked", "this version is already revoked", "")
		}
		return nil
	})
	if err == nil {
		s.tell(ctx, tn, "center.version_revoked:"+id+"@"+version, "center.version_revoked", id, version, pubID, false)
	}
	return info, err
}
