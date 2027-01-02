package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"nebula.dev/nebula/core/server/store"
)

// The notify module database: channel instances and the delivery queue (which is also the effect record). Secrets are not here; they are in the
// vault under a name derived from the channel id (NOTIFICATIONS 4, 8).
var migrations = []string{`
CREATE TABLE nt_channel (
  tenant TEXT NOT NULL, id TEXT NOT NULL, name TEXT NOT NULL, type TEXT NOT NULL, config TEXT NOT NULL, egress_host TEXT NOT NULL,
  external INTEGER NOT NULL, recipients TEXT NOT NULL, state TEXT NOT NULL, secrets TEXT NOT NULL DEFAULT '[]',
  failures INTEGER NOT NULL DEFAULT 0, last_ok INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '', last_error_at INTEGER NOT NULL DEFAULT 0,
  approved_at INTEGER NOT NULL, last_reviewed_at INTEGER NOT NULL, version INTEGER NOT NULL DEFAULT 1, hash TEXT NOT NULL,
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, PRIMARY KEY (tenant, id));
CREATE UNIQUE INDEX nt_channel_name ON nt_channel (tenant, name);
CREATE TABLE nt_delivery (
  tenant TEXT NOT NULL, id TEXT NOT NULL, channel TEXT NOT NULL, template TEXT NOT NULL, class TEXT NOT NULL, purpose TEXT NOT NULL, sender TEXT NOT NULL,
  state TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '', status_code INTEGER NOT NULL DEFAULT 0, attempts INTEGER NOT NULL DEFAULT 0, effect_key TEXT NOT NULL,
  body_hash TEXT NOT NULL, body_len INTEGER NOT NULL, redactions INTEGER NOT NULL DEFAULT 0, payload BLOB,
  created_at INTEGER NOT NULL, next_at INTEGER NOT NULL, lease_until INTEGER NOT NULL DEFAULT 0, done_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (tenant, id));
CREATE UNIQUE INDEX nt_delivery_effect ON nt_delivery (tenant, effect_key);
CREATE INDEX nt_delivery_due ON nt_delivery (state, next_at);
CREATE INDEX nt_delivery_channel ON nt_delivery (tenant, channel, created_at);
`, `
ALTER TABLE nt_channel ADD COLUMN approved_hash TEXT NOT NULL DEFAULT '';
`, `
ALTER TABLE nt_delivery ADD COLUMN grp TEXT NOT NULL DEFAULT '';
CREATE INDEX nt_delivery_group ON nt_delivery (tenant, channel, grp, created_at);
CREATE TABLE nt_recipient (tenant TEXT NOT NULL, addr TEXT NOT NULL, at INTEGER NOT NULL);
CREATE INDEX nt_recipient_addr ON nt_recipient (tenant, addr, at);
CREATE TABLE nt_flag (tenant TEXT NOT NULL, kind TEXT NOT NULL, key TEXT NOT NULL, at INTEGER NOT NULL, PRIMARY KEY (tenant, kind, key));
CREATE TABLE nt_storm (
  tenant TEXT NOT NULL, channel TEXT NOT NULL, grp TEXT NOT NULL, started_at INTEGER NOT NULL, merged INTEGER NOT NULL DEFAULT 0,
  pending INTEGER NOT NULL DEFAULT 0, next_flush INTEGER NOT NULL, calm_since INTEGER NOT NULL DEFAULT 0, digests INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (tenant, channel, grp));
CREATE TABLE nt_storm_event (tenant TEXT NOT NULL, channel TEXT NOT NULL, grp TEXT NOT NULL, at INTEGER NOT NULL);
CREATE INDEX nt_storm_event_k ON nt_storm_event (tenant, channel, grp, at);
`, `
-- p22-5: the admin notice inbox. The four system notices are always written here too, whether a channel exists or not. The text is the template's
-- own text with its checked variables: no address, no reason, no person name. A key makes a repeat of the same event one row.
CREATE TABLE nt_inbox (
  tenant TEXT NOT NULL, id TEXT NOT NULL, kind TEXT NOT NULL, title TEXT NOT NULL, text TEXT NOT NULL, link TEXT NOT NULL, key TEXT NOT NULL,
  created_at INTEGER NOT NULL, read_at INTEGER NOT NULL DEFAULT 0, resolved INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (tenant, id));
CREATE UNIQUE INDEX nt_inbox_key ON nt_inbox (tenant, key);
CREATE INDEX nt_inbox_time ON nt_inbox (tenant, created_at);
`}

type db struct{ *sql.DB }

func openDB(dir string) (*db, error) {
	d, err := store.OpenModuleDB(dir, "notify", migrations)
	if err != nil {
		return nil, err
	}
	return &db{d}, nil
}

func ms(t time.Time) int64 { return t.UTC().UnixMilli() }
func fromMS(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v).UTC()
}

var errNotFound = errors.New("notify: not found")
var errConflict = errors.New("notify: version conflict")
var errTaken = errors.New("notify: name taken")

// Recipients are the allowlists of a channel (empty by default: nobody can be addressed).
type Recipients struct {
	Users    []string   `json:"users"`
	Domains  []string   `json:"domains"`
	External []External `json:"external"`
}

// External is an approved outside address with an expiry (NOTIFICATIONS 4, 11).
type External struct {
	Address    string `json:"address"`
	ApprovedBy string `json:"approvedBy"`
	Until      string `json:"until"`
}

// Health is what the dispatcher saw of a channel. Only codes, never provider text.
type Health struct {
	LastOK              *time.Time `json:"lastOk,omitempty"`
	LastError           string     `json:"lastError,omitempty"`
	LastErrorAt         *time.Time `json:"lastErrorAt,omitempty"`
	ConsecutiveFailures int        `json:"consecutiveFailures"`
}

// Channel is a channel instance as the API shows it: never a secret value, only which slots are set.
type Channel struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Type           string         `json:"type"`
	Config         map[string]any `json:"config"`
	EgressHost     string         `json:"egressHost"`
	External       bool           `json:"external"`
	Recipients     Recipients     `json:"recipients"`
	State          ChannelState   `json:"state"`
	SecretsSet     []string       `json:"secretsSet"`
	Health         Health         `json:"health"`
	ApprovedAt     time.Time      `json:"approvedAt"`
	LastReviewedAt time.Time      `json:"lastReviewedAt"`
	CreatedBy      string         `json:"createdBy"`
	CreatedAt      time.Time      `json:"createdAt"`
	Version        int            `json:"version"`
	Hash           string         `json:"hash"`
	// ApprovedHash is the hash a reviewer approved (Create and Review set it). A channel sends only while its current hash, which covers the
	// adapter of its type too, equals it (R88-01, R88-03).
	ApprovedHash string `json:"approvedHash"`
	Tenant       string `json:"-"`
}

const chCols = `id,name,type,config,egress_host,external,recipients,state,secrets,failures,last_ok,last_error,last_error_at,approved_at,last_reviewed_at,version,hash,created_by,created_at,approved_hash`

type scanner interface{ Scan(...any) error }

func scanChannel(tn string, r scanner) (*Channel, error) {
	var c Channel
	var cfg, rec, sec, lastErr string
	var ext int
	var fails int
	var lastOK, lastErrAt, appr, rev, cre int64
	var st string
	if err := r.Scan(&c.ID, &c.Name, &c.Type, &cfg, &c.EgressHost, &ext, &rec, &st, &sec, &fails, &lastOK, &lastErr, &lastErrAt, &appr, &rev, &c.Version, &c.Hash, &c.CreatedBy, &cre, &c.ApprovedHash); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound
		}
		return nil, err
	}
	c.Tenant, c.External, c.State = tn, ext != 0, ChannelState(st)
	_ = json.Unmarshal([]byte(cfg), &c.Config)
	if c.Config == nil {
		c.Config = map[string]any{}
	}
	_ = json.Unmarshal([]byte(rec), &c.Recipients)
	_ = json.Unmarshal([]byte(sec), &c.SecretsSet)
	if c.SecretsSet == nil {
		c.SecretsSet = []string{}
	}
	if c.Recipients.Users == nil {
		c.Recipients.Users = []string{}
	}
	if c.Recipients.Domains == nil {
		c.Recipients.Domains = []string{}
	}
	if c.Recipients.External == nil {
		c.Recipients.External = []External{}
	}
	c.Health = Health{ConsecutiveFailures: fails, LastError: lastErr}
	if lastOK != 0 {
		t := fromMS(lastOK)
		c.Health.LastOK = &t
	}
	if lastErrAt != 0 {
		t := fromMS(lastErrAt)
		c.Health.LastErrorAt = &t
	}
	c.ApprovedAt, c.LastReviewedAt, c.CreatedAt = fromMS(appr), fromMS(rev), fromMS(cre)
	return &c, nil
}

func (d *db) channel(ctx context.Context, tn, id string) (*Channel, error) {
	return scanChannel(tn, d.QueryRowContext(ctx, `SELECT `+chCols+` FROM nt_channel WHERE tenant=? AND id=?`, tn, id))
}

func (d *db) channels(ctx context.Context, tn string) ([]*Channel, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+chCols+` FROM nt_channel WHERE tenant=? ORDER BY name`, tn)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Channel
	for rows.Next() {
		c, err := scanChannel(tn, rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (d *db) countChannels(ctx context.Context, tn string) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM nt_channel WHERE tenant=?`, tn).Scan(&n)
	return n, err
}

func (d *db) insertChannel(ctx context.Context, c *Channel, now time.Time) error {
	cfg, _ := json.Marshal(c.Config)
	rec, _ := json.Marshal(c.Recipients)
	sec, _ := json.Marshal(c.SecretsSet)
	ext := 0
	if c.External {
		ext = 1
	}
	_, err := d.ExecContext(ctx, `INSERT INTO nt_channel (tenant,id,name,type,config,egress_host,external,recipients,state,secrets,approved_at,last_reviewed_at,version,hash,created_by,created_at,updated_at,approved_hash)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, c.Tenant, c.ID, c.Name, c.Type, string(cfg), c.EgressHost, ext, string(rec), string(c.State), string(sec),
		ms(c.ApprovedAt), ms(c.LastReviewedAt), c.Version, c.Hash, c.CreatedBy, ms(c.CreatedAt), ms(now), c.ApprovedHash)
	if err != nil && isUnique(err) {
		return errTaken
	}
	return err
}

// saveChannel writes every editable field with an optimistic version check.
func (d *db) saveChannel(ctx context.Context, c *Channel, prev int, now time.Time) error {
	cfg, _ := json.Marshal(c.Config)
	rec, _ := json.Marshal(c.Recipients)
	sec, _ := json.Marshal(c.SecretsSet)
	ext := 0
	if c.External {
		ext = 1
	}
	res, err := d.ExecContext(ctx, `UPDATE nt_channel SET name=?,config=?,egress_host=?,external=?,recipients=?,state=?,secrets=?,approved_at=?,last_reviewed_at=?,version=?,hash=?,updated_at=?,approved_hash=?
		WHERE tenant=? AND id=? AND version=?`, c.Name, string(cfg), c.EgressHost, ext, string(rec), string(c.State), string(sec), ms(c.ApprovedAt), ms(c.LastReviewedAt), c.Version, c.Hash, ms(now), c.ApprovedHash,
		c.Tenant, c.ID, prev)
	if err != nil {
		if isUnique(err) {
			return errTaken
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errConflict
	}
	return nil
}

func (d *db) deleteChannel(ctx context.Context, tn, id string) error {
	if _, err := d.ExecContext(ctx, `DELETE FROM nt_delivery WHERE tenant=? AND channel=? AND state IN ('queued')`, tn, id); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `DELETE FROM nt_channel WHERE tenant=? AND id=?`, tn, id)
	return err
}

func isUnique(err error) bool {
	return err != nil && (contains2(err.Error(), "UNIQUE constraint") || contains2(err.Error(), "constraint failed"))
}

func contains2(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// ---- deliveries ----

// Delivery is the status of one message. It never holds the body (only a hash and a length) and never a provider response.
type Delivery struct {
	ID         string    `json:"id"`
	Channel    string    `json:"channel"`
	Template   string    `json:"template"`
	Class      string    `json:"class"`
	Purpose    string    `json:"purpose"`
	Status     string    `json:"status"` // queued | sent | failed | dead | suppressed
	Reason     string    `json:"reason,omitempty"`
	HTTPStatus int       `json:"httpStatus,omitempty"`
	Attempts   int       `json:"attempts"`
	EffectKey  string    `json:"effectKey"`
	BodyHash   string    `json:"bodyHash"`
	BodyLen    int       `json:"bodyLength"`
	Redactions int       `json:"redactions"`
	CreatedAt  time.Time `json:"createdAt"`
	DoneAt     time.Time `json:"doneAt,omitempty"`
	Sender     string    `json:"-"`
	Tenant     string    `json:"-"`
	NextAt     time.Time `json:"-"`
	Payload    []byte    `json:"-"`
	Group      string    `json:"-"` // the storm group (alert class): rule name
}

const dCols = `id,channel,template,class,purpose,sender,state,reason,status_code,attempts,effect_key,body_hash,body_len,redactions,created_at,done_at,next_at,payload`

func scanDelivery(tn string, r scanner) (*Delivery, error) {
	var d Delivery
	var cre, done, next int64
	if err := r.Scan(&d.ID, &d.Channel, &d.Template, &d.Class, &d.Purpose, &d.Sender, &d.Status, &d.Reason, &d.HTTPStatus, &d.Attempts, &d.EffectKey, &d.BodyHash, &d.BodyLen, &d.Redactions, &cre, &done, &next, &d.Payload); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound
		}
		return nil, err
	}
	d.Tenant, d.CreatedAt, d.DoneAt, d.NextAt = tn, fromMS(cre), fromMS(done), fromMS(next)
	return &d, nil
}

func (d *db) delivery(ctx context.Context, tn, id string) (*Delivery, error) {
	return scanDelivery(tn, d.QueryRowContext(ctx, `SELECT `+dCols+` FROM nt_delivery WHERE tenant=? AND id=?`, tn, id))
}

func (d *db) deliveryByEffect(ctx context.Context, tn, key string) (*Delivery, error) {
	return scanDelivery(tn, d.QueryRowContext(ctx, `SELECT `+dCols+` FROM nt_delivery WHERE tenant=? AND effect_key=?`, tn, key))
}

func (d *db) insertDelivery(ctx context.Context, x *Delivery) error {
	_, err := d.ExecContext(ctx, `INSERT INTO nt_delivery (tenant,id,channel,template,class,purpose,sender,state,effect_key,body_hash,body_len,redactions,payload,created_at,next_at,grp)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, x.Tenant, x.ID, x.Channel, x.Template, x.Class, x.Purpose, x.Sender, x.Status, x.EffectKey, x.BodyHash, x.BodyLen, x.Redactions, x.Payload,
		ms(x.CreatedAt), ms(x.NextAt), x.Group)
	if err != nil && isUnique(err) {
		return errTaken
	}
	return err
}

// countSince counts the deliveries of a channel (or of the whole tenant when channel is empty) created since t, for the rate limits.
func (d *db) countSince(ctx context.Context, tn, channel string, since time.Time, class string) (int, error) {
	q, args := `SELECT COUNT(*) FROM nt_delivery WHERE tenant=? AND created_at>=?`, []any{tn, ms(since)}
	if channel != "" {
		q += ` AND channel=?`
		args = append(args, channel)
	}
	if class != "" {
		q += ` AND class=?`
		args = append(args, class)
	}
	var n int
	err := d.QueryRowContext(ctx, q, args...).Scan(&n)
	return n, err
}

func (d *db) countQueued(ctx context.Context, tn string) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM nt_delivery WHERE tenant=? AND state='queued'`, tn).Scan(&n)
	return n, err
}

// claim leases up to n due deliveries (round robin across tenants: oldest per tenant first, one pass per tenant).
func (d *db) claim(ctx context.Context, now time.Time, lease time.Duration, n int) ([]*Delivery, error) {
	rows, err := d.QueryContext(ctx, `SELECT tenant,`+dCols+` FROM nt_delivery WHERE state='queued' AND next_at<=? AND lease_until<=? ORDER BY next_at LIMIT ?`, ms(now), ms(now), n*4)
	if err != nil {
		return nil, err
	}
	var cand []*Delivery
	for rows.Next() {
		var tn string
		var x Delivery
		var cre, done, next int64
		if err := rows.Scan(&tn, &x.ID, &x.Channel, &x.Template, &x.Class, &x.Purpose, &x.Sender, &x.Status, &x.Reason, &x.HTTPStatus, &x.Attempts, &x.EffectKey, &x.BodyHash, &x.BodyLen, &x.Redactions, &cre, &done, &next, &x.Payload); err != nil {
			rows.Close()
			return nil, err
		}
		x.Tenant, x.CreatedAt, x.DoneAt, x.NextAt = tn, fromMS(cre), fromMS(done), fromMS(next)
		cand = append(cand, &x)
	}
	rows.Close()
	// fair: take one per tenant per round
	var out []*Delivery
	byT := map[string][]*Delivery{}
	var order []string
	for _, x := range cand {
		if _, ok := byT[x.Tenant]; !ok {
			order = append(order, x.Tenant)
		}
		byT[x.Tenant] = append(byT[x.Tenant], x)
	}
	for len(out) < n {
		moved := false
		for _, t := range order {
			if len(byT[t]) > 0 && len(out) < n {
				out = append(out, byT[t][0])
				byT[t] = byT[t][1:]
				moved = true
			}
		}
		if !moved {
			break
		}
	}
	var got []*Delivery
	for _, x := range out {
		res, err := d.ExecContext(ctx, `UPDATE nt_delivery SET lease_until=? WHERE tenant=? AND id=? AND state='queued' AND lease_until<=?`, ms(now.Add(lease)), x.Tenant, x.ID, ms(now))
		if err != nil {
			return nil, err
		}
		if c, _ := res.RowsAffected(); c == 1 {
			got = append(got, x)
		}
	}
	return got, nil
}

// finish records the outcome. A terminal state drops the payload except for the classes whose body is kept for debugging (test and system).
func (d *db) finish(ctx context.Context, x *Delivery, status, reason string, code int, attempts int, now time.Time, keepBody bool) error {
	q := `UPDATE nt_delivery SET state=?,reason=?,status_code=?,attempts=?,done_at=?,lease_until=0`
	if !keepBody {
		q += `,payload=NULL`
	}
	_, err := d.ExecContext(ctx, q+` WHERE tenant=? AND id=?`, status, reason, code, attempts, ms(now), x.Tenant, x.ID)
	return err
}

func (d *db) retryAt(ctx context.Context, x *Delivery, reason string, code, attempts int, next time.Time) error {
	_, err := d.ExecContext(ctx, `UPDATE nt_delivery SET reason=?,status_code=?,attempts=?,next_at=?,lease_until=0 WHERE tenant=? AND id=?`, reason, code, attempts, ms(next), x.Tenant, x.ID)
	return err
}

// purge drops kept bodies older than 7 days (NOTIFICATIONS 7.4) and finished rows older than the history window.
func (d *db) purge(ctx context.Context, now time.Time, bodyKeep, rowKeep time.Duration) error {
	if _, err := d.ExecContext(ctx, `UPDATE nt_delivery SET payload=NULL WHERE payload IS NOT NULL AND state<>'queued' AND done_at<?`, ms(now.Add(-bodyKeep))); err != nil {
		return err
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM nt_delivery WHERE state<>'queued' AND done_at<>0 AND done_at<?`, ms(now.Add(-rowKeep))); err != nil {
		return err
	}
	_, _ = d.ExecContext(ctx, `DELETE FROM nt_recipient WHERE at<?`, ms(now.Add(-2*time.Hour)))
	_, _ = d.ExecContext(ctx, `DELETE FROM nt_storm_event WHERE at<?`, ms(now.Add(-time.Hour)))
	_, err := d.ExecContext(ctx, `DELETE FROM nt_flag WHERE kind<>'degraded' AND at<?`, ms(now.Add(-48*time.Hour)))
	return err
}

func (d *db) health(ctx context.Context, tn, id string, ok bool, code string, now time.Time) (failures int, err error) {
	if ok {
		_, err = d.ExecContext(ctx, `UPDATE nt_channel SET failures=0,last_ok=? WHERE tenant=? AND id=?`, ms(now), tn, id)
		return 0, err
	}
	if _, err = d.ExecContext(ctx, `UPDATE nt_channel SET failures=failures+1,last_error=?,last_error_at=? WHERE tenant=? AND id=?`, code, ms(now), tn, id); err != nil {
		return 0, err
	}
	err = d.QueryRowContext(ctx, `SELECT failures FROM nt_channel WHERE tenant=? AND id=?`, tn, id).Scan(&failures)
	return failures, err
}

func (d *db) setState(ctx context.Context, tn, id string, from, to ChannelState) (bool, error) {
	res, err := d.ExecContext(ctx, `UPDATE nt_channel SET state=? WHERE tenant=? AND id=? AND state=?`, string(to), tn, id, string(from))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// rehashApproved replaces an approved hash by the same approval in the current hash format (compare and set: only if it still is `from`).
func (d *db) rehashApproved(ctx context.Context, tn, id, from, to string) (bool, error) {
	res, err := d.ExecContext(ctx, `UPDATE nt_channel SET approved_hash=? WHERE tenant=? AND id=? AND approved_hash=?`, to, tn, id, from)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// adoptApproved gives a channel from before the approved hash existed its first approved hash (once).
func (d *db) adoptApproved(ctx context.Context, tn, id, hash string) (bool, error) {
	res, err := d.ExecContext(ctx, `UPDATE nt_channel SET approved_hash=? WHERE tenant=? AND id=? AND approved_hash=''`, hash, tn, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ---- controls (X34.2c) ----

// flagWithin reports whether the flag was set less than `within` ago.
func (d *db) flagWithin(ctx context.Context, tn, kind, key string, now time.Time, within time.Duration) (bool, error) {
	var at int64
	err := d.QueryRowContext(ctx, `SELECT at FROM nt_flag WHERE tenant=? AND kind=? AND key=?`, tn, kind, key).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return now.Sub(fromMS(at)) < within, nil
}

func (d *db) setFlag(ctx context.Context, tn, kind, key string, now time.Time) error {
	_, err := d.ExecContext(ctx, `INSERT INTO nt_flag (tenant,kind,key,at) VALUES (?,?,?,?) ON CONFLICT(tenant,kind,key) DO UPDATE SET at=excluded.at`, tn, kind, key, ms(now))
	return err
}

func (d *db) clearFlag(ctx context.Context, tn, kind, key string) error {
	_, err := d.ExecContext(ctx, `DELETE FROM nt_flag WHERE tenant=? AND kind=? AND key=?`, tn, kind, key)
	return err
}

func (d *db) countRecipient(ctx context.Context, tn, addr string, since time.Time) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM nt_recipient WHERE tenant=? AND addr=? AND at>=?`, tn, addr, ms(since)).Scan(&n)
	return n, err
}

func (d *db) recordRecipients(ctx context.Context, tn string, addrs []string, now time.Time) {
	for _, a := range addrs {
		_, _ = d.ExecContext(ctx, `INSERT INTO nt_recipient (tenant,addr,at) VALUES (?,?,?)`, tn, a, ms(now))
	}
}

func (d *db) countGroup(ctx context.Context, tn, channel, grp string, since time.Time) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM nt_delivery WHERE tenant=? AND channel=? AND grp=? AND created_at>=?`, tn, channel, grp, ms(since)).Scan(&n)
	return n, err
}

type storm struct {
	Tenant, Channel, Group string
	Pending, Digests       int
	NextFlush, CalmSince   time.Time
}

func (d *db) stormOn(ctx context.Context, tn, channel, grp string) (bool, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM nt_storm WHERE tenant=? AND channel=? AND grp=?`, tn, channel, grp).Scan(&n)
	return n > 0, err
}

// stormStart opens a storm; false when it is open already.
func (d *db) stormStart(ctx context.Context, tn, channel, grp string, now time.Time) (bool, error) {
	res, err := d.ExecContext(ctx, `INSERT OR IGNORE INTO nt_storm (tenant,channel,grp,started_at,next_flush) VALUES (?,?,?,?,?)`, tn, channel, grp, ms(now), ms(now.Add(stormFirstFlush)))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (d *db) stormMerge(ctx context.Context, tn, channel, grp string, now time.Time) error {
	if _, err := d.ExecContext(ctx, `UPDATE nt_storm SET merged=merged+1,pending=pending+1 WHERE tenant=? AND channel=? AND grp=?`, tn, channel, grp); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `INSERT INTO nt_storm_event (tenant,channel,grp,at) VALUES (?,?,?,?)`, tn, channel, grp, ms(now))
	return err
}

func (d *db) storms(ctx context.Context) ([]*storm, error) {
	rows, err := d.QueryContext(ctx, `SELECT tenant,channel,grp,pending,digests,next_flush,calm_since FROM nt_storm`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*storm
	for rows.Next() {
		var x storm
		var nf, cs int64
		if err := rows.Scan(&x.Tenant, &x.Channel, &x.Group, &x.Pending, &x.Digests, &nf, &cs); err != nil {
			return nil, err
		}
		x.NextFlush = fromMS(nf)
		if cs != 0 {
			x.CalmSince = fromMS(cs)
		}
		out = append(out, &x)
	}
	return out, rows.Err()
}

func (d *db) stormGet(ctx context.Context, tn, channel, grp string) (*storm, error) {
	all, err := d.storms(ctx)
	if err != nil {
		return nil, err
	}
	for _, x := range all {
		if x.Tenant == tn && x.Channel == channel && x.Group == grp {
			return x, nil
		}
	}
	return nil, errNotFound
}

func (d *db) stormEventsSince(ctx context.Context, x *storm, since time.Time) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM nt_storm_event WHERE tenant=? AND channel=? AND grp=? AND at>=?`, x.Tenant, x.Channel, x.Group, ms(since)).Scan(&n)
	return n, err
}

func (d *db) stormCalm(ctx context.Context, x *storm, at int64) error {
	_, err := d.ExecContext(ctx, `UPDATE nt_storm SET calm_since=? WHERE tenant=? AND channel=? AND grp=?`, at, x.Tenant, x.Channel, x.Group)
	return err
}

func (d *db) stormDefer(ctx context.Context, x *storm, next time.Time) error {
	_, err := d.ExecContext(ctx, `UPDATE nt_storm SET next_flush=? WHERE tenant=? AND channel=? AND grp=?`, ms(next), x.Tenant, x.Channel, x.Group)
	return err
}

// stormFlushed takes the flushed count off (messages merged while the digest was queued stay pending) and sets the next flush.
func (d *db) stormFlushed(ctx context.Context, x *storm, next time.Time) error {
	_, err := d.ExecContext(ctx, `UPDATE nt_storm SET pending=MAX(pending-?,0),digests=digests+1,next_flush=? WHERE tenant=? AND channel=? AND grp=?`, x.Pending, ms(next), x.Tenant, x.Channel, x.Group)
	return err
}

func (d *db) stormEnd(ctx context.Context, tn, channel, grp string) error {
	if _, err := d.ExecContext(ctx, `DELETE FROM nt_storm_event WHERE tenant=? AND channel=? AND grp=?`, tn, channel, grp); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `DELETE FROM nt_storm WHERE tenant=? AND channel=? AND grp=?`, tn, channel, grp)
	return err
}
