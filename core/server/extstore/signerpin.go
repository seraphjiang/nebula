package extstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

// Signer pinning (S-004, X45.0b). A tenant that installs an extension from a signed package pins the key that signed it to the extension id
// (trust on first use, shown in the approval data and recorded in the audit log). An update must be signed by the pinned key, or by a key
// that the pinned key named in a rotation statement (registry.KeyRotation, signed by the pinned key, with an end of validity), or the admin
// must accept the change explicitly for exactly that key (acceptSigner) and it is audited. Anything else is refused with signer_changed, even
// when the new key is a trusted key of the tenant: trusting a key says who may sign, the pin says who may sign this id.
//
// Rows: one active pin per (tenant, id), a pending row for a staged update that changes the signer (it becomes active when the update is
// approved), and retired rows as the history. Unsigned installs have no pin; the first signed version pins.

const (
	pinActive  = "active"
	pinPending = "pending"
	pinRetired = "retired"

	viaFirst    = "first"    // first signed install or first signed version: trust on first use
	viaSame     = "same"     // signed by the pinned key
	viaRotation = "rotation" // the pinned key named the new one
	viaAdmin    = "admin"    // an administrator accepted the change
)

type signerPin struct {
	Key     string
	Version string
	State   string
	Via     string
	From    string
}

func (s *Service) activePin(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, tn, id string) (*signerPin, error) {
	var p signerPin
	err := q.QueryRowContext(ctx, `SELECT key_id, version, state, via, from_key FROM signer_pins WHERE tenant = ? AND ext_id = ? AND state = 'active'`, tn, id).Scan(&p.Key, &p.Version, &p.State, &p.Via, &p.From)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &p, err
}

// checkSigner decides whether a package signed by signer may follow the pinned key. via says why it may.
func (s *Service) checkSigner(ctx context.Context, tn, id, signer string, rots []extsrc.Rotation, accept string) (string, error) {
	if signer == "" {
		return "", nil // unsigned: the signature downgrade rule decides
	}
	pn, err := s.activePin(ctx, s.db, tn, id)
	if err != nil {
		return "", err
	}
	if pn == nil || pn.Key == "" {
		return viaFirst, nil
	}
	if pn.Key == signer {
		return viaSame, nil
	}
	if s.rotationNames(ctx, tn, id, pn.Key, signer, rots) {
		return viaRotation, nil
	}
	if accept != "" && accept == signer {
		return viaAdmin, nil
	}
	return "", apierr.Forbidden("signer_changed", id+" is pinned to the key "+pn.Key+" (since "+pn.Version+") but this release is signed by "+signer,
		"If the publisher changed keys, ask for a release that carries a rotation statement signed by the old key. Only if you have verified the change out of band, repeat the request with acceptSigner set to "+signer+".")
}

// rotationNames reports whether one of the statements is a valid, unexpired statement by the pinned key that names signer as its successor.
func (s *Service) rotationNames(ctx context.Context, tn, id, from, to string, rots []extsrc.Rotation) bool {
	ring, err := s.keyring(ctx, tn)
	if err != nil {
		return false
	}
	fk, err := sign.ParseKeyID(from)
	if err != nil {
		return false
	}
	pk, ok := ring.Get(fk) // the old key must still be a key this tenant trusts, or there is nothing to check the statement against
	if !ok {
		return false
	}
	now := s.now()
	for _, r := range rots {
		if r.From != from || r.To != to {
			continue
		}
		exp, err := time.Parse(time.RFC3339, r.Expires)
		if err != nil || !now.Before(exp) || exp.After(now.Add(registry.MaxRotationValidity)) {
			continue
		}
		sg, err := sign.ParseSignature(r.Signature)
		if err != nil || sg.TrustedComment != "key-rotation" {
			continue
		}
		if sign.Verify(pk, registry.KeyRotationMessage(id, r.From, r.To, r.Expires), sg) == nil {
			return true
		}
	}
	return false
}

// recordFirstPin pins the signer of a fresh install (replacing what an earlier install of the same id left behind: uninstalling is an explicit
// act that resets the pin).
func (s *Service) recordFirstPin(ctx context.Context, tx *sql.Tx, tn, id, version, signer string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM signer_pins WHERE tenant = ? AND ext_id = ?`, tn, id); err != nil {
		return err
	}
	if signer == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO signer_pins (tenant, ext_id, version, key_id, state, via, from_key, at) VALUES (?,?,?,?, 'active', ?, '', ?)`,
		tn, id, version, signer, viaFirst, s.now().UTC().Format(time.RFC3339Nano))
	return err
}

// stagePin records what approving the staged version will do to the pin: nothing when the signer is the pinned one, otherwise a pending row.
func (s *Service) stagePin(ctx context.Context, tx *sql.Tx, tn, id, version, signer, via string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM signer_pins WHERE tenant = ? AND ext_id = ? AND state = 'pending'`, tn, id); err != nil {
		return err
	}
	if signer == "" || via == viaSame {
		return nil
	}
	from := ""
	if pn, err := s.activePin(ctx, tx, tn, id); err != nil {
		return err
	} else if pn != nil {
		from = pn.Key
	}
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO signer_pins (tenant, ext_id, version, key_id, state, via, from_key, at) VALUES (?,?,?,?, 'pending', ?, ?, ?)`,
		tn, id, version, signer, via, from, s.now().UTC().Format(time.RFC3339Nano))
	return err
}

// approvePin applies the pending pin of the version being approved. The pin must still be what it was when the update was staged.
func (s *Service) approvePin(ctx context.Context, tx *sql.Tx, tn, id, version string) error {
	var pend signerPin
	err := tx.QueryRowContext(ctx, `SELECT key_id, version, state, via, from_key FROM signer_pins WHERE tenant = ? AND ext_id = ? AND version = ? AND state = 'pending'`, tn, id, version).
		Scan(&pend.Key, &pend.Version, &pend.State, &pend.Via, &pend.From)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	cur, err := s.activePin(ctx, tx, tn, id)
	if err != nil {
		return err
	}
	if (cur == nil) != (pend.From == "") || (cur != nil && cur.Key != pend.From) {
		return apierr.Conflict("signer_pin_changed", "the signer pinned for "+id+" changed after this update was staged", "Stage the update again.")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE signer_pins SET state = 'retired' WHERE tenant = ? AND ext_id = ? AND state = 'active'`, tn, id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE signer_pins SET state = 'active' WHERE tenant = ? AND ext_id = ? AND version = ? AND state = 'pending'`, tn, id, version)
	return err
}

// SignerPin is what the admin sees of the pin.
type SignerPin struct {
	Key   string `json:"key"`
	Since string `json:"since"`
	Via   string `json:"via"`
}

// PinnedSigner returns the key pinned for an id in the caller's tenant.
func (s *Service) PinnedSigner(ctx context.Context, tn, id string) (*SignerPin, error) {
	pn, err := s.activePin(ctx, s.db, tn, id)
	if err != nil || pn == nil {
		return nil, err
	}
	return &SignerPin{Key: pn.Key, Since: pn.Version, Via: pn.Via}, nil
}
