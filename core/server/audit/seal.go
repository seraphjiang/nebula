package audit

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Keyed row hashes and the head sealed in the vault (R155-01, docs/AUDIT.md).
//
// A row hash that carries no secret can be recomputed by anyone who can write audit.db. From R155-01 a new row's hash is an HMAC-SHA-256 under a key
// that lives only in the vault (secret audit/row-key, separate from the checkpoint key), with the scheme (hv 1) and the key's id (kid) stored in
// the row. Rows written before keep hv 0 and their unkeyed hash and still verify as they were. A key is never removed, so a rotation (a new
// current key id) leaves every old row verifiable. Once a keyed row exists the check refuses an unkeyed row after it (scheme_downgrade), so a
// rewrite from some point on that does not have the key is found.
//
// The head sealed in the vault (secret audit/sealed-head) is the (seq, hash) of the last checkpoint. It lives in the vault, sealed by the master key
// kept apart from the data directory, so cutting the rows and the checkpoint file back to an earlier point leaves a head in the vault that the log
// no longer reaches (head_rolled_back). Only an older copy of vault.db hides that.

var errNoRowKey = errors.New("the row key is not available")

// RowKeys is the ring of row keys: Current is the id new rows use, Keys has every key ever made (old rows name theirs).
type RowKeys struct {
	Current string
	Keys    map[string][]byte
}

// NewRowKeys makes a ring with one new random key.
func NewRowKeys() (*RowKeys, error) {
	id, k := make([]byte, 4), make([]byte, 32)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	kid := hex.EncodeToString(id)
	return &RowKeys{Current: kid, Keys: map[string][]byte{kid: k}}, nil
}

// Key returns the key with that id.
func (r *RowKeys) Key(kid string) ([]byte, bool) {
	if r == nil {
		return nil, false
	}
	k, ok := r.Keys[kid]
	return k, ok && len(k) > 0
}

// Values is the ring as a vault secret: "current" and one "k:<id>" entry per key.
func (r *RowKeys) Values() map[string]string {
	m := map[string]string{"current": r.Current}
	for id, k := range r.Keys {
		m["k:"+id] = hex.EncodeToString(k)
	}
	return m
}

// ParseRowKeys reads a ring from a vault secret.
func ParseRowKeys(m map[string]string) (*RowKeys, error) {
	r := &RowKeys{Current: m["current"], Keys: map[string][]byte{}}
	for name, v := range m {
		id, ok := strings.CutPrefix(name, "k:")
		if !ok {
			continue
		}
		k, err := hex.DecodeString(v)
		if err != nil || len(k) < 16 {
			return nil, fmt.Errorf("the audit row key %q is not valid", id)
		}
		r.Keys[id] = k
	}
	if _, ok := r.Keys[r.Current]; !ok {
		return nil, errors.New("the audit row key ring has no current key")
	}
	return r, nil
}

func hashRowKeyed(key []byte, kid, prev string, e Event, detail, ref string) string {
	m := hmac.New(sha256.New, key)
	for _, f := range []string{"nebula audit row v1", kid, prev, strconv.FormatInt(e.Seq, 10), e.Time.UTC().Format(time.RFC3339Nano), e.Tenant, e.Actor, e.RequestID, e.Action, e.Target, e.Outcome, detail, ref} {
		fmt.Fprintf(m, "%d:%s|", len(f), f)
	}
	return hex.EncodeToString(m.Sum(nil))
}

// Head is the chain head the vault holds: the last checkpoint's row number and hash.
type Head struct {
	Seq  int64
	Hash string
	At   string
}

// SetRowKeys makes new rows keyed (nil: new rows are unkeyed, the scheme of a site without a vault).
func (l *Log) SetRowKeys(k *RowKeys) { l.rowKeys = k }

// SetSealedHead sets how Check reads the head sealed in the vault.
func (l *Log) SetSealedHead(get func(ctx context.Context) (*Head, error)) { l.sealGet = get }

// RowsKeyed says whether new rows are keyed.
func (l *Log) RowsKeyed() bool { return l.rowKeys != nil && l.rowKeys.Current != "" }

// Head is the last row (0 and "" for an empty log).
func (l *Log) Head(ctx context.Context) (seq int64, hash string, err error) {
	err = l.db.QueryRowContext(ctx, `SELECT seq, hash FROM audit_events ORDER BY seq DESC LIMIT 1`).Scan(&seq, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return
}

// SetRowKeyError records that the row key could not be read from the vault at start. The log then refuses keyed rows (fail closed), reports
// `row_key_unreadable` in every check, and /healthz says degraded (R156 remark 2).
func (l *Log) SetRowKeyError(err error) {
	l.stMu.Lock()
	l.rowKeyErr = err
	l.stMu.Unlock()
}

// RowKeyError is the reason the row key is unreadable, nil when it is fine.
func (l *Log) RowKeyError() error {
	l.stMu.Lock()
	defer l.stMu.Unlock()
	return l.rowKeyErr
}

// ErrOldSchema says the audit database was written by an older version and has not been upgraded yet.
var ErrOldSchema = errors.New("this audit data was written by an older version: start the new server once so the audit database is upgraded, then verify")

// CheckSchema fails with ErrOldSchema when the database lacks a column this version reads (a read only open does not migrate).
func (l *Log) CheckSchema(ctx context.Context) error {
	rows, err := l.db.QueryContext(ctx, `SELECT name FROM pragma_table_info('audit_events')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return err
		}
		have[n] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range []string{"cp_ref", "hv", "kid"} {
		if !have[c] {
			return ErrOldSchema
		}
	}
	return nil
}
