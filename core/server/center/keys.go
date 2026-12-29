package center

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

// RotationStatement is one statement of the old key for one extension: "from now on this extension is signed by the new key". The
// publisher makes it offline (minisign, trusted comment key-rotation, over registry.KeyRotationMessage); the center only checks and republishes it.
type RotationStatement struct {
	Extension string `json:"extension"`
	Expires   string `json:"expires"`
	Signature string `json:"signature"`
}

// RotateRequest registers a new key and moves the caller's extensions to it.
type RotateRequest struct {
	PublicKey  string              `json:"publicKey"`
	Statements []RotationStatement `json:"statements"`
}

// RotateKey replaces the active key keyID of the caller's publisher by a new one. The old key is retired, not revoked: it keeps verifying what it
// signed (a retired key stays in the namespace map) and signs nothing new. Every statement must be signed by the old key, name an extension this
// publisher published, expire within registry.MaxRotationValidity, and use the key-rotation comment; the statements go into the next signed index so
// a subscriber pinned to the old key follows the new one without an administrator's word (EXTENSION-SOURCES 9). A statement of a revoked key is never
// accepted: a stolen key cannot hand over to a key of the thief.
func (s *Service) RotateKey(ctx context.Context, keyID string, req RotateRequest) (*Publisher, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	pub, err := s.publisherOf(ctx, p)
	if err != nil {
		return nil, err
	}
	var serial int64
	err = func() error {
		if pub.Status == "suspended" {
			return apierr.Forbidden("publisher_suspended", "this publisher is suspended", "")
		}
		if s.sgn == nil {
			return apierr.New(503, "center_unconfigured", "the center has no index key", "An operator sets "+KeyIndexKeyFile+".")
		}
		newKey, err := parseKey(req.PublicKey)
		if err != nil {
			return err
		}
		var oldPub, state string
		var revoked int64
		if err := s.db.QueryRowContext(ctx, `SELECT public_key, state, revoked_at FROM publisher_keys WHERE tenant=? AND publisher_id=? AND key_id=?`, p.TenantID, pub.ID, keyID).Scan(&oldPub, &state, &revoked); err != nil {
			return apierr.NotFound("no such key of yours", "")
		}
		if revoked != 0 || state != "active" {
			return apierr.Conflict("key_not_active", "only an active key can hand over to a new one", "A revoked key cannot rotate; register a new key and resubmit.")
		}
		oldKey, err := sign.ParsePublicKey(oldPub)
		if err != nil {
			return err
		}
		if newKey.ID == oldKey.ID {
			return apierr.Validation("the new key is the old key", "")
		}
		if len(req.Statements) == 0 || len(req.Statements) > 200 {
			return apierr.Validation("send one rotation statement per extension (1 to 200)", "Sign registry.KeyRotationMessage with the old key (trusted comment key-rotation).")
		}
		now := s.now()
		seen := map[string]bool{}
		for _, st := range req.Statements {
			if seen[st.Extension] {
				return apierr.Validation("two statements for "+st.Extension, "")
			}
			seen[st.Extension] = true
			var owner string
			if err := s.db.QueryRowContext(ctx, `SELECT publisher_id FROM published WHERE tenant=? AND ext_id=? LIMIT 1`, p.TenantID, st.Extension).Scan(&owner); err != nil || owner != pub.ID {
				return apierr.NotFound("no extension "+st.Extension+" published by you", "")
			}
			exp, err := time.Parse(time.RFC3339, st.Expires)
			if err != nil || !now.Before(exp) || exp.After(now.Add(registry.MaxRotationValidity)) {
				return apierr.Validation("the statement for "+st.Extension+" must expire in the future and within a year", "")
			}
			sg, err := sign.ParseSignature(st.Signature)
			if err != nil || sg.TrustedComment != "key-rotation" ||
				sign.Verify(oldKey, registry.KeyRotationMessage(st.Extension, oldKey.ID.String(), newKey.ID.String(), st.Expires), sg) != nil {
				return apierr.Forbidden("bad_rotation_statement", "the statement for "+st.Extension+" is not signed by "+keyID+" for this hand over", "Sign registry.KeyRotationMessage(extension, old key id, new key id, expires) with the old key; trusted comment key-rotation.")
			}
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := insertKey(ctx, tx, p.TenantID, pub.ID, newKey, now); err != nil {
			return err
		}
		// R92-07: only a key that is still active and not revoked hands over; a revoke that committed since the read above wins
		if res, err := tx.ExecContext(ctx, `UPDATE publisher_keys SET state='retired' WHERE tenant=? AND publisher_id=? AND key_id=? AND state='active' AND revoked_at=0`, p.TenantID, pub.ID, keyID); err != nil {
			return err
		} else if n, _ := res.RowsAffected(); n != 1 {
			return apierr.Conflict("key_not_active", "only an active key can hand over to a new one", "The key was revoked or retired while you rotated it.")
		}
		for _, st := range req.Statements {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO key_rotations(tenant,ext_id,from_key,to_key,publisher_id,expires,signature,created_at) VALUES(?,?,?,?,?,?,?,?)`,
				p.TenantID, st.Extension, oldKey.ID.String(), newKey.ID.String(), pub.ID, st.Expires, st.Signature, now.Unix()); err != nil {
				return err
			}
		}
		if serial, err = s.cut(ctx, tx, p.TenantID, now.Unix()); err != nil {
			return err
		}
		if aerr := s.record(ctx, "center.publisher.key.rotate", pub.ID, nil, map[string]any{"from": keyID, "to": newKey.ID.String(), "extensions": len(req.Statements), "serial": serial}); aerr != nil {
			return aerr
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		return s.swap(p.TenantID, serial)
	}()
	if err != nil {
		if aerr := s.record(ctx, "center.publisher.key.rotate", pub.ID, err, map[string]any{"from": keyID}); aerr != nil {
			return nil, aerr
		}
		return nil, err
	}
	return s.loadPublisher(ctx, p.TenantID, pub.ID, true)
}

// RevokeKey revokes a publisher key that is lost or stolen. The publisher that owns the key or an administrator can. Everything the key signed is
// taken out of use in one signed index: its published versions are revoked (listed in revoked[]), the key leaves the namespace map (so a subscriber
// no longer accepts a package it signed even from a copy it kept), submissions waiting with it are rejected, and rotation statements from or to
// it are deleted. The key cannot sign anything again. Revoking the last key leaves the publisher without a signing key until it registers another.
func (s *Service) RevokeKey(ctx context.Context, keyID string, req ReasonRequest) (*Publisher, error) {
	reason, err := reasonOK(req.Reason)
	if err != nil {
		return nil, err
	}
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	if s.sgn == nil {
		return nil, apierr.New(503, "center_unconfigured", "the center has no index key", "An operator sets "+KeyIndexKeyFile+".")
	}
	var owner string
	var serial int64
	err = func() error {
		nf := apierr.NotFound("no such key", "")
		var revoked int64
		if err := s.db.QueryRowContext(ctx, `SELECT publisher_id, revoked_at FROM publisher_keys WHERE tenant=? AND key_id=?`, p.TenantID, keyID).Scan(&owner, &revoked); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nf
			}
			return err
		}
		admin := p.HasScope("admin")
		by := "reviewer"
		if !admin {
			pub, err := s.publisherOf(ctx, p)
			if err != nil || pub.ID != owner {
				return nf
			}
			by = "publisher"
		}
		if revoked != 0 {
			return apierr.Conflict("already_revoked", "this key is already revoked", "")
		}
		now := s.now().Unix()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `UPDATE publisher_keys SET state='retired', revoked_at=?, revoked_reason=?, revoked_by=? WHERE tenant=? AND key_id=?`, now, reason, by, p.TenantID, keyID); err != nil {
			return err
		}
		why := fmt.Sprintf("signing key %s revoked: %s", keyID, reason)
		if _, err := tx.ExecContext(ctx, `UPDATE published SET revoked_at=?, revoked_reason=?, revoked_by=? WHERE tenant=? AND revoked_at=0 AND (ext_id, version) IN
			(SELECT ext_id, version FROM submissions WHERE tenant=? AND key_id=? AND state='published')`, now, why, by, p.TenantID, p.TenantID, keyID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE submissions SET state='rejected', reason=?, updated_at=? WHERE tenant=? AND key_id=? AND state IN ('submitted','approved','changes_requested')`, why, now, p.TenantID, keyID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM key_rotations WHERE tenant=? AND (from_key=? OR to_key=?)`, p.TenantID, keyID, keyID); err != nil {
			return err
		}
		if serial, err = s.cut(ctx, tx, p.TenantID, now); err != nil {
			return err
		}
		if aerr := s.record(ctx, "center.publisher.key.revoke", owner, nil, map[string]any{"keyId": keyID, "reason": reason, "serial": serial}); aerr != nil {
			return aerr
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		return s.swap(p.TenantID, serial)
	}()
	if err != nil {
		if aerr := s.record(ctx, "center.publisher.key.revoke", keyID, err, map[string]any{"reason": reason}); aerr != nil {
			return nil, aerr
		}
		return nil, err
	}
	s.tell(ctx, p.TenantID, "center.key_revoked:"+keyID, "center.key_revoked", "", "", owner, false)
	return s.loadPublisher(ctx, p.TenantID, owner, true)
}
