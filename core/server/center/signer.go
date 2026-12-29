package center

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

// dbq is what the signer reads and writes through: the transaction of the operation that asked, so the check it makes and the state it
// leaves (the signed serial) are one atomic step with the publish.
type dbq interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

// signer holds the index key. It has two entry points and no way to sign anything else:
//
//   - attest: a center-approval attestation, only for an approval record that exists, whose submission is approved or published, and whose digest,
//     id and version it reads from the stored record, never from the caller;
//   - signIndex: a whole index, only when every version in it has a published row backed by an approval record with the same digest, and the serial
//     is higher than every serial this signer signed before (a rolled back or replayed build is refused here, not only by subscribers).
//
// The secret key never leaves this file: no method returns it or a signature over caller chosen bytes.
type signer struct {
	sk  sign.SecretKey
	db  *sql.DB
	now func() time.Time
}

var errNoApproval = apierr.Forbidden("not_approved", "the center signs only what has an approval record for exactly that digest", "")

func (g *signer) attest(ctx context.Context, q dbq, tn, approvalID string) (registry.Attestation, string, error) {
	var ext, ver, digest, subState string
	err := q.QueryRowContext(ctx, `SELECT a.ext_id, a.version, a.digest, s.state FROM approvals a JOIN submissions s ON s.tenant=a.tenant AND s.id=a.submission_id
		WHERE a.tenant=? AND a.id=? AND s.digest=a.digest AND s.ext_id=a.ext_id AND s.version=a.version`, tn, approvalID).Scan(&ext, &ver, &digest, &subState)
	if errors.Is(err, sql.ErrNoRows) {
		return registry.Attestation{}, "", errNoApproval
	}
	if err != nil {
		return registry.Attestation{}, "", err
	}
	if subState != "approved" && subState != "published" {
		return registry.Attestation{}, "", errNoApproval
	}
	sig := g.sk.Sign(registry.AttestationMessage(ext, ver, digest, approvalID), registry.AttestationComment).String()
	return registry.Attestation{Type: registry.AttestationType, KeyID: g.sk.Public().ID.String(), Approval: approvalID, Sig: sig}, digest, nil
}

// signIndex parses the index it is asked to sign and checks every entry before it signs a byte.
func (g *signer) signIndex(ctx context.Context, q dbq, tn string, body []byte) (string, error) {
	var ix registry.Index
	if err := json.Unmarshal(body, &ix); err != nil {
		return "", apierr.Validation("the index to sign is not valid JSON", "")
	}
	for _, e := range ix.Extensions {
		for _, v := range e.Versions {
			var n int
			err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM published p JOIN approvals a ON a.tenant=p.tenant AND a.id=p.approval_id
				JOIN submissions s ON s.tenant=a.tenant AND s.id=a.submission_id
				WHERE p.tenant=? AND p.ext_id=? AND p.version=? AND p.digest=? AND a.digest=p.digest AND a.ext_id=p.ext_id AND a.version=p.version
				AND s.digest=p.digest AND s.state='published'`, tn, e.ID, v.Version, v.SHA256).Scan(&n)
			if err != nil {
				return "", err
			}
			if n != 1 {
				return "", apierr.Forbidden("not_approved", "the index lists "+e.ID+"@"+v.Version+" which has no approval record for that digest", "")
			}
		}
		for _, v := range e.Versions {
			// a flag in the index must be backed by what an administrator or the publisher did: nothing is hidden, deprecated or revoked by an
			// index that the state does not agree with
			var deprecated string
			var yankedAt int64
			if err := q.QueryRowContext(ctx, `SELECT yanked_at, deprecated FROM published WHERE tenant=? AND ext_id=? AND version=?`, tn, e.ID, v.Version).Scan(&yankedAt, &deprecated); err != nil {
				return "", err
			}
			if (v.Yanked != nil) != (yankedAt != 0) || v.Deprecated != deprecated {
				return "", apierr.Forbidden("not_approved", "the index flags "+e.ID+"@"+v.Version+" differently from the recorded state", "")
			}
		}
		// R92-08: every attestation names the approval the record holds and carries a signature of this signer over exactly that content
		for _, v := range e.Versions {
			var approval string
			if err := q.QueryRowContext(ctx, `SELECT approval_id FROM published WHERE tenant=? AND ext_id=? AND version=? AND digest=?`, tn, e.ID, v.Version, v.SHA256).Scan(&approval); err != nil {
				return "", apierr.Forbidden("not_approved", "the index lists "+e.ID+"@"+v.Version+" which is not published with that digest", "")
			}
			for _, a := range v.Attestations {
				if a.KeyID != g.sk.Public().ID.String() {
					return "", apierr.Forbidden("not_approved", "the index carries an attestation made with another key", "")
				}
				sg, err := sign.ParseSignature(a.Sig)
				if a.Type != registry.AttestationType || a.Approval != approval || err != nil || sg.TrustedComment != registry.AttestationComment ||
					sign.Verify(g.sk.Public(), registry.AttestationMessage(e.ID, v.Version, v.SHA256, approval), sg) != nil {
					return "", apierr.Forbidden("not_approved", "the attestation of "+e.ID+"@"+v.Version+" does not match its approval record", "")
				}
			}
		}
	}
	// R92-08: the namespace map and the key texts offered to subscribers are the verified namespaces and the keys not revoked
	for prefix, ids := range ix.Namespaces {
		var verified int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM namespaces WHERE tenant=? AND prefix=? AND state='verified'`, tn, prefix).Scan(&verified); err != nil {
			return "", err
		}
		if verified != 1 {
			return "", apierr.Forbidden("not_approved", "the index lists the namespace "+prefix+" which is not verified", "")
		}
		for _, kid := range ids {
			var n int
			if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM publisher_keys k JOIN namespaces n ON n.tenant=k.tenant AND n.publisher_id=k.publisher_id
				WHERE k.tenant=? AND k.key_id=? AND k.revoked_at=0 AND n.prefix=? AND n.state='verified'`, tn, kid, prefix).Scan(&n); err != nil {
				return "", err
			}
			if n != 1 {
				return "", apierr.Forbidden("not_approved", "the index lets key "+kid+" sign "+prefix+" which the records do not back", "")
			}
		}
	}
	for kid, text := range ix.Keys {
		var stored string
		if err := q.QueryRowContext(ctx, `SELECT public_key FROM publisher_keys WHERE tenant=? AND key_id=? AND revoked_at=0`, tn, kid).Scan(&stored); err != nil || stored != text {
			return "", apierr.Forbidden("not_approved", "the index offers a key text for "+kid+" that is not the registered key", "")
		}
	}
	for _, e := range ix.Extensions {
		for _, kr := range e.Rotations {
			var n int
			if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM key_rotations WHERE tenant=? AND ext_id=? AND from_key=? AND to_key=? AND expires=? AND signature=?`, tn, e.ID, kr.From, kr.To, kr.Expires, kr.Signature).Scan(&n); err != nil {
				return "", err
			}
			if n != 1 {
				return "", apierr.Forbidden("not_approved", "the index carries a rotation statement for "+e.ID+" that was not recorded", "")
			}
		}
	}
	for _, r := range ix.Revoked {
		var n int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM published WHERE tenant=? AND ext_id=? AND version=? AND revoked_at<>0`, tn, r.ID, r.Version).Scan(&n); err != nil {
			return "", err
		}
		if n != 1 || r.Withdrawn || r.Signature != "" {
			return "", apierr.Forbidden("not_approved", "the index revokes "+r.ID+"@"+r.Version+" without a recorded revocation", "")
		}
	}
	for _, e := range ix.Extensions {
		for _, v := range e.Versions {
			var n int
			if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM published WHERE tenant=? AND ext_id=? AND version=? AND revoked_at<>0`, tn, e.ID, v.Version).Scan(&n); err != nil {
				return "", err
			}
			if n == 1 { // a revoked version must also be listed as revoked, or a client would see it as fine
				found := false
				for _, r := range ix.Revoked {
					found = found || r.ID == e.ID && r.Version == v.Version
				}
				if !found {
					return "", apierr.Forbidden("not_approved", "the index hides the revocation of "+e.ID+"@"+v.Version, "")
				}
			}
		}
	}
	if _, err := q.ExecContext(ctx, `INSERT OR IGNORE INTO tree_state(tenant,serial,signed_serial,updated_at) VALUES(?,0,0,?)`, tn, g.now().Unix()); err != nil {
		return "", err
	}
	res, err := q.ExecContext(ctx, `UPDATE tree_state SET signed_serial=?, updated_at=? WHERE tenant=? AND signed_serial<?`, ix.Serial, g.now().Unix(), tn, ix.Serial)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", apierr.Conflict("serial_not_higher", "an index with this serial or a higher one was already signed", "")
	}
	return g.sk.Sign(body, "nebula-center-index serial="+itoa(ix.Serial)).String(), nil
}

func itoa(n int64) string { return fmtInt(n) }
