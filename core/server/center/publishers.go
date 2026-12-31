package center

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/sign"
)

// Publisher is a person with a publisher account. The contact address is private: it appears in the owner's and the administrator's view and
// never in the public tree (EC13).
type Publisher struct {
	ID           string          `json:"id"`
	UserID       string          `json:"userId"`
	DisplayName  string          `json:"displayName"`
	Contact      string          `json:"contact,omitempty"`
	Status       string          `json:"status"` // pending, verified, suspended
	StatusReason string          `json:"statusReason,omitempty"`
	CreatedAt    time.Time       `json:"createdAt"`
	Keys         []PublisherKey  `json:"keys"`
	Namespaces   []NamespaceInfo `json:"namespaces"`
}

// PublisherKey is a registered public minisign key. A retired key keeps verifying what it signed; it signs nothing new.
type PublisherKey struct {
	KeyID     string    `json:"keyId"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"createdAt"`
}

// NamespaceInfo is a claimed id prefix.
type NamespaceInfo struct {
	Prefix     string    `json:"prefix"`
	State      string    `json:"state"` // pending, verified
	Method     string    `json:"method,omitempty"`
	Domain     string    `json:"domain,omitempty"`
	Challenge  string    `json:"challenge,omitempty"` // what to publish to prove the domain (pending domain claims only)
	ClaimedAt  time.Time `json:"claimedAt"`
	VerifiedAt time.Time `json:"verifiedAt,omitzero"`
}

// Invite is what an administrator gets back once: the code is never stored, only its hash.
type Invite struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
	BoundUser string    `json:"boundUser,omitempty"`
}

// InviteRequest creates an invite. BoundUser (an instance user id) limits who may use it.
type InviteRequest struct {
	BoundUser    string `json:"boundUser"`
	Note         string `json:"note"`
	ValiditySecs int    `json:"validitySeconds"`
}

// SignupRequest joins the center with an invite.
type SignupRequest struct {
	Invite      string `json:"invite"`
	ID          string `json:"id"` // the publisher id: the manifest `publisher` of every extension; lowercase letters and digits
	DisplayName string `json:"displayName"`
	Contact     string `json:"contact"`
	PublicKey   string `json:"publicKey"` // the .pub file text of `nebula ext keygen`
}

func hashCode(code string) string {
	h := sha256.Sum256([]byte(code))
	return hex.EncodeToString(h[:])
}

// CreateInvite issues a single use invite (signup is invite only; there is no open signup in this release).
func (s *Service) CreateInvite(ctx context.Context, req InviteRequest) (*Invite, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	validity := time.Duration(req.ValiditySecs) * time.Second
	if validity == 0 {
		validity = 7 * 24 * time.Hour
	}
	if validity < time.Minute || validity > s.lims.InviteMaxValidity {
		return nil, apierr.Validation("validitySeconds is out of range", "Use 60 seconds up to 30 days.")
	}
	if len(req.Note) > 200 || len(req.BoundUser) > 128 {
		return nil, apierr.Validation("note or boundUser is too long", "")
	}
	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	code := "nci_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw))
	now := s.now()
	exp := now.Add(validity)
	_, err = s.db.ExecContext(ctx, `INSERT INTO invites(tenant,hash,created_by,bound_user,note,created_at,expires_at) VALUES(?,?,?,?,?,?,?)`,
		p.TenantID, hashCode(code), p.UserID, req.BoundUser, req.Note, now.Unix(), exp.Unix())
	if err != nil {
		return nil, err
	}
	if err := s.record(ctx, "center.invite.create", "", nil, map[string]any{"boundUser": req.BoundUser, "expiresAt": exp}); err != nil {
		return nil, err
	}
	return &Invite{Code: code, ExpiresAt: exp, BoundUser: req.BoundUser}, nil
}

func parseKey(text string) (sign.PublicKey, error) {
	pk, err := sign.ParsePublicKey(text)
	if err != nil {
		return pk, apierr.Validation("That is not a minisign public key.", "Paste the whole .pub file, or only its second line of letters and digits.")
	}
	return pk, nil
}

// Signup redeems an invite: the person becomes a pending publisher with one key. An administrator verifies the publisher and its
// namespaces before anything can be published. The invite is consumed in the same transaction, so two requests cannot share one.
func (s *Service) Signup(ctx context.Context, req SignupRequest) (*Publisher, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	pub, err := s.signup(ctx, p.TenantID, p.UserID, req)
	if aerr := s.record(ctx, "center.publisher.signup", req.ID, err, map[string]any{"publisher": req.ID}); aerr != nil {
		return nil, aerr
	}
	return pub, err
}

func (s *Service) signup(ctx context.Context, tn, user string, req SignupRequest) (*Publisher, error) {
	if !reIDpart.MatchString(req.ID) || reserved(req.ID) {
		return nil, apierr.Validation("the publisher id must be 3 to 32 lowercase letters or digits, starting with a letter, and not a reserved name", "Example: acme")
	}
	if n := len([]rune(strings.TrimSpace(req.DisplayName))); n < 2 || n > 80 {
		return nil, apierr.Validation("displayName must be 2 to 80 characters", "")
	}
	if n := len(req.Contact); n < 3 || n > 200 || !strings.Contains(req.Contact, "@") {
		return nil, apierr.Validation("contact must be an email address", "")
	}
	pk, err := parseKey(req.PublicKey)
	if err != nil {
		return nil, err
	}
	now := s.now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE invites SET used_by=?, used_at=? WHERE tenant=? AND hash=? AND used_at=0 AND expires_at>? AND (bound_user='' OR bound_user=?)`,
		user, now.Unix(), tn, hashCode(req.Invite), now.Unix(), user)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 { // unknown, used, expired or meant for someone else: one answer
		return nil, apierr.Forbidden("invite_invalid", "this invite is not valid for you", "Ask the center administrator for a new invite.")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO publishers(tenant,id,user_id,display_name,contact,status,created_at) VALUES(?,?,?,?,?,'pending',?)`,
		tn, req.ID, user, strings.TrimSpace(req.DisplayName), req.Contact, now.Unix()); err != nil {
		if isUnique(err) {
			return nil, apierr.Conflict("publisher_exists", "this publisher id is taken or you already have a publisher account", "Choose another id.")
		}
		return nil, err
	}
	if err := insertKey(ctx, tx, tn, req.ID, pk, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.loadPublisher(ctx, tn, req.ID, true)
}

type execer interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

func insertKey(ctx context.Context, tx execer, tn, pubID string, pk sign.PublicKey, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO publisher_keys(tenant,publisher_id,key_id,public_key,state,created_at) VALUES(?,?,?,?, 'active', ?)`,
		tn, pubID, pk.ID.String(), pk.File(), now.Unix())
	if isUnique(err) {
		return apierr.Conflict("key_in_use", "this key is already registered at this center", "Use a key of your own: nebula ext keygen.")
	}
	return err
}

func isUnique(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "constraint failed"))
}

func (s *Service) loadPublisher(ctx context.Context, tn, id string, private bool) (*Publisher, error) {
	var pub Publisher
	var created int64
	err := s.db.QueryRowContext(ctx, `SELECT id,user_id,display_name,contact,status,status_reason,created_at FROM publishers WHERE tenant=? AND id=?`, tn, id).
		Scan(&pub.ID, &pub.UserID, &pub.DisplayName, &pub.Contact, &pub.Status, &pub.StatusReason, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NotFound("no such publisher", "")
	}
	if err != nil {
		return nil, err
	}
	pub.CreatedAt = time.Unix(created, 0).UTC()
	pub.Keys, pub.Namespaces = []PublisherKey{}, []NamespaceInfo{}
	rows, err := s.db.QueryContext(ctx, `SELECT key_id,CASE WHEN revoked_at<>0 THEN 'revoked' ELSE state END,created_at FROM publisher_keys WHERE tenant=? AND publisher_id=? ORDER BY created_at, key_id`, tn, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k PublisherKey
		var c int64
		if err := rows.Scan(&k.KeyID, &k.State, &c); err != nil {
			rows.Close()
			return nil, err
		}
		k.CreatedAt = time.Unix(c, 0).UTC()
		pub.Keys = append(pub.Keys, k)
	}
	rows.Close()
	rows, err = s.db.QueryContext(ctx, `SELECT prefix,state,method,domain,challenge,claimed_at,verified_at FROM namespaces WHERE tenant=? AND publisher_id=? ORDER BY prefix`, tn, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n NamespaceInfo
		var c, v int64
		var ch string
		if err := rows.Scan(&n.Prefix, &n.State, &n.Method, &n.Domain, &ch, &c, &v); err != nil {
			return nil, err
		}
		if n.State == "pending" && n.Domain != "" {
			n.Challenge = challengeValue(id, n.Prefix, ch)
		}
		n.ClaimedAt = time.Unix(c, 0).UTC()
		if v != 0 {
			n.VerifiedAt = time.Unix(v, 0).UTC()
		}
		pub.Namespaces = append(pub.Namespaces, n)
	}
	if !private {
		pub.Contact = ""
	}
	return &pub, rows.Err()
}

// Me is the caller's own publisher account.
func (s *Service) Me(ctx context.Context) (*Publisher, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	pub, err := s.publisherOf(ctx, p)
	if err != nil {
		return nil, err
	}
	return s.loadPublisher(ctx, p.TenantID, pub.ID, true)
}

// MeOrNone is Me for a caller who may not be a publisher: that is answered as a fact ({"registered": false}), not as a 404 the browser logs
// as an error on every visit of an administrator who only reviews (p70a, p23-5). Everything else, including a center that is off, is as for Me.
func (s *Service) MeOrNone(ctx context.Context) (any, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM publishers WHERE tenant=? AND user_id=?`, p.TenantID, p.UserID).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return map[string]any{"registered": false}, nil
	}
	return s.Me(ctx)
}

// ListPublishers is the administrator's list.
func (s *Service) ListPublishers(ctx context.Context) ([]Publisher, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM publishers WHERE tenant=? ORDER BY id LIMIT 500`, p.TenantID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := []Publisher{}
	for _, id := range ids {
		pub, err := s.loadPublisher(ctx, p.TenantID, id, true)
		if err != nil {
			return nil, err
		}
		out = append(out, *pub)
	}
	return out, nil
}

// StatusRequest verifies or suspends a publisher. A reason is required: the audit row and the publisher see it.
type StatusRequest struct {
	Status string `json:"status"` // verified, suspended, pending
	Reason string `json:"reason"`
}

// SetPublisherStatus changes the standing of a publisher. Suspending stops new submissions and publishing; versions already published
// stay (what to do with them is a revocation decision, X45.2d).
func (s *Service) SetPublisherStatus(ctx context.Context, id string, req StatusRequest) (*Publisher, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	err = func() error {
		if req.Status != "verified" && req.Status != "suspended" && req.Status != "pending" {
			return apierr.Validation("status must be verified, suspended or pending", "")
		}
		if n := len(strings.TrimSpace(req.Reason)); n < 3 || n > 500 {
			return apierr.Validation("a reason of 3 to 500 characters is required", "")
		}
		res, err := s.db.ExecContext(ctx, `UPDATE publishers SET status=?, status_reason=? WHERE tenant=? AND id=?`, req.Status, strings.TrimSpace(req.Reason), p.TenantID, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return apierr.NotFound("no such publisher", "")
		}
		return nil
	}()
	if aerr := s.record(ctx, "center.publisher.status", id, err, map[string]any{"status": req.Status, "reason": req.Reason}); aerr != nil {
		return nil, aerr
	}
	return s.loadPublisher(ctx, p.TenantID, id, true)
}

// KeyRequest registers another key.
type KeyRequest struct {
	PublicKey string `json:"publicKey"`
}

// AddKey registers an extra key of the caller's publisher (backup or rotation). A suspended publisher cannot.
func (s *Service) AddKey(ctx context.Context, req KeyRequest) (*Publisher, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	pub, err := s.publisherOf(ctx, p)
	if err != nil {
		return nil, err
	}
	err = func() error {
		if pub.Status == "suspended" {
			return apierr.Forbidden("publisher_suspended", "this publisher is suspended", "")
		}
		pk, err := parseKey(req.PublicKey)
		if err != nil {
			return err
		}
		var n int
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM publisher_keys WHERE tenant=? AND publisher_id=?`, p.TenantID, pub.ID).Scan(&n)
		if n >= 8 {
			return apierr.Conflict("too_many_keys", "a publisher can register at most 8 keys", "Retire one first.")
		}
		return insertKey(ctx, s.db, p.TenantID, pub.ID, pk, s.now())
	}()
	if aerr := s.record(ctx, "center.publisher.key.add", pub.ID, err, nil); aerr != nil {
		return nil, aerr
	}
	return s.loadPublisher(ctx, p.TenantID, pub.ID, true)
}

// RetireKey retires a key of the caller. It keeps verifying versions it signed; the last active key cannot be retired (the publisher
// could not sign anything again), and a compromised key is a revocation matter for the administrator (X45.2d).
func (s *Service) RetireKey(ctx context.Context, keyID string) (*Publisher, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	pub, err := s.publisherOf(ctx, p)
	if err != nil {
		return nil, err
	}
	err = func() error {
		var active int
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM publisher_keys WHERE tenant=? AND publisher_id=? AND state='active'`, p.TenantID, pub.ID).Scan(&active)
		var state string
		if err := s.db.QueryRowContext(ctx, `SELECT state FROM publisher_keys WHERE tenant=? AND publisher_id=? AND key_id=?`, p.TenantID, pub.ID, keyID).Scan(&state); err != nil {
			return apierr.NotFound("no such key of yours", "")
		}
		if state == "active" && active <= 1 {
			return apierr.Conflict("last_key", "this is your only active key", "Register another key first.")
		}
		// R92-07: the "not the last active key" rule is part of the statement, so two concurrent calls cannot retire the last two keys
		res, err := s.db.ExecContext(ctx, `UPDATE publisher_keys SET state='retired' WHERE tenant=? AND publisher_id=? AND key_id=?
			AND (state<>'active' OR (SELECT COUNT(*) FROM publisher_keys WHERE tenant=? AND publisher_id=? AND state='active')>1)`, p.TenantID, pub.ID, keyID, p.TenantID, pub.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return apierr.Conflict("last_key", "this is your only active key", "Register another key first.")
		}
		return nil
	}()
	if aerr := s.record(ctx, "center.publisher.key.retire", pub.ID, err, map[string]any{"keyId": keyID}); aerr != nil {
		return nil, aerr
	}
	return s.loadPublisher(ctx, p.TenantID, pub.ID, true)
}

// ClaimRequest claims an id prefix such as acme. (ids of that publisher are acme.something).
type ClaimRequest struct {
	Prefix string `json:"prefix"`
	// Domain, when given, is a domain the publisher controls whose reversed name is the prefix (acme.com for com.acme.). The claim is verified
	// by proving the domain (DNS TXT or a well-known file, CheckNamespace) instead of by an administrator's word, and then it need not start
	// with the publisher id.
	Domain string `json:"domain"`
}

// ClaimNamespace records a pending claim. The first claim of a prefix wins and a claim that overlaps another publisher's (the same prefix,
// a longer one inside it, or a shorter one around it) is refused: that is the squatting rule (EC1). `nebula.` can never be claimed.
func (s *Service) ClaimNamespace(ctx context.Context, req ClaimRequest) (*Publisher, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	pub, err := s.publisherOf(ctx, p)
	if err != nil {
		return nil, err
	}
	err = func() error {
		if pub.Status == "suspended" {
			return apierr.Forbidden("publisher_suspended", "this publisher is suspended", "")
		}
		pre := req.Prefix
		if !reNS.MatchString(pre) || len(pre) > 64 || reserved(strings.TrimSuffix(pre, ".")) || strings.HasPrefix(pre, "nebula.") {
			return apierr.Validation("the namespace must look like acme. (lowercase, ending in a dot) and cannot be a reserved one such as nebula.", "")
		}
		if req.Domain != "" {
			if err := validDomain(req.Domain); err != nil {
				return err
			}
			if reverseDomain(req.Domain)+"." != pre {
				return apierr.Validation("the namespace must be the reversed domain ("+reverseDomain(req.Domain)+".)", "")
			}
		} else if pre != pub.ID+"." && !strings.HasPrefix(pre, pub.ID+".") {
			// a publisher's own namespaces start with its id: it cannot claim another company's name by choosing it as a prefix
			return apierr.Validation("a namespace must start with your publisher id ("+pub.ID+".), or come with the domain it is named after", "")
		}
		// a pending claim that nobody verified within a week is dropped, so a stale claim cannot block a name for ever
		_, _ = s.db.ExecContext(ctx, `DELETE FROM namespaces WHERE tenant=? AND state='pending' AND claimed_at<?`, p.TenantID, s.now().Add(-7*24*time.Hour).Unix())
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		rows, err := tx.QueryContext(ctx, `SELECT prefix, publisher_id FROM namespaces WHERE tenant=?`, p.TenantID)
		if err != nil {
			return err
		}
		var n int
		for rows.Next() {
			var other, owner string
			if err := rows.Scan(&other, &owner); err != nil {
				rows.Close()
				return err
			}
			if owner == pub.ID {
				n++
				if other == pre {
					rows.Close()
					return apierr.Conflict("namespace_claimed", "you already claimed this namespace", "")
				}
				continue
			}
			if strings.HasPrefix(pre, other) || strings.HasPrefix(other, pre) {
				rows.Close()
				return apierr.Conflict("namespace_taken", "this namespace overlaps one claimed by another publisher", "")
			}
		}
		rows.Close()
		if n >= 10 {
			return apierr.Conflict("too_many_namespaces", "a publisher can claim at most 10 namespaces", "")
		}
		challenge := ""
		if req.Domain != "" {
			challenge = randHex(16)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO namespaces(tenant,prefix,publisher_id,state,domain,challenge,claimed_at) VALUES(?,?,?,'pending',?,?,?)`, p.TenantID, pre, pub.ID, req.Domain, challenge, s.now().Unix()); err != nil {
			if isUnique(err) {
				return apierr.Conflict("namespace_taken", "this namespace is claimed", "")
			}
			return err
		}
		return tx.Commit()
	}()
	if aerr := s.record(ctx, "center.namespace.claim", req.Prefix, err, map[string]any{"publisher": pub.ID}); aerr != nil {
		return nil, aerr
	}
	return s.loadPublisher(ctx, p.TenantID, pub.ID, true)
}

// VerifyRequest confirms a claim by hand. DNS and well-known file checks come with the center UI; until then the confirmation is a
// recorded note of how the administrator convinced himself.
type VerifyRequest struct {
	Prefix string `json:"prefix"`
	Note   string `json:"note"`
}

// VerifyNamespace marks a claim verified. The publisher must not be suspended.
func (s *Service) VerifyNamespace(ctx context.Context, req VerifyRequest) (*Publisher, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	var owner string
	err = func() error {
		if n := len(strings.TrimSpace(req.Note)); n < 3 || n > 500 {
			return apierr.Validation("a note of 3 to 500 characters saying how the claim was verified is required", "")
		}
		var status string
		if err := s.db.QueryRowContext(ctx, `SELECT n.publisher_id, p.status FROM namespaces n JOIN publishers p ON p.tenant=n.tenant AND p.id=n.publisher_id WHERE n.tenant=? AND n.prefix=?`,
			p.TenantID, req.Prefix).Scan(&owner, &status); err != nil {
			return apierr.NotFound("no such namespace claim", "")
		}
		if status == "suspended" {
			return apierr.Conflict("publisher_suspended", "the publisher is suspended", "")
		}
		_, err := s.db.ExecContext(ctx, `UPDATE namespaces SET state='verified', method='manual', note=?, verified_by=?, verified_at=? WHERE tenant=? AND prefix=?`,
			strings.TrimSpace(req.Note), p.UserID, s.now().Unix(), p.TenantID, req.Prefix)
		return err
	}()
	if aerr := s.record(ctx, "center.namespace.verify", req.Prefix, err, map[string]any{"publisher": owner, "note": req.Note}); aerr != nil {
		return nil, aerr
	}
	return s.loadPublisher(ctx, p.TenantID, owner, true)
}
