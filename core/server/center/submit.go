package center

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
	"nebula.dev/nebula/core/server/tenant"
)

// Submission is one immutable (id, version, digest). A new digest needs a new version.
type Submission struct {
	ID          string    `json:"id"`
	PublisherID string    `json:"publisherId"`
	ExtensionID string    `json:"extensionId"`
	Version     string    `json:"version"`
	Digest      string    `json:"digest"`
	KeyID       string    `json:"keyId"`
	Size        int64     `json:"size"`
	Name        string    `json:"name,omitempty"`
	Description string    `json:"description,omitempty"`
	Permissions []string  `json:"permissions"`
	State       string    `json:"state"` // submitted, approved, rejected, published
	Reason      string    `json:"reason,omitempty"`
	ApprovalID  string    `json:"approvalId,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	// Review data, only in the answer for one submission: the scan result, the diff against the previous published version, the comments.
	Scan     json.RawMessage `json:"scan,omitempty"`
	Diff     json.RawMessage `json:"diff,omitempty"`
	Comments []Comment       `json:"comments,omitempty"`
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Service) root(tn string) string {
	h := sha256.Sum256([]byte(tn))
	return filepath.Join(s.o.TreeDir, hex.EncodeToString(h[:8]))
}

func (s *Service) objects(tn string) string { return filepath.Join(s.root(tn), "objects") }

func writeAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Submit runs the automated gate (section 5.2, the part that exists in this slice: archive limits and manifest, publisher standing, id inside a
// namespace the publisher verified, manifest publisher equals the publisher id, a signature by one of the publisher's active keys bound to this id
// and version, version newer than every earlier one, limits) and stores the package. Nothing is published by a submission.
func (s *Service) Submit(ctx context.Context, archive []byte, signature string) (*Submission, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	pub, err := s.publisherOf(ctx, p)
	if err != nil {
		return nil, err
	}
	sub, err := s.submit(ctx, p.TenantID, pub, archive, signature)
	target := ""
	if sub != nil {
		target = sub.ExtensionID + "@" + sub.Version
	}
	if aerr := s.record(ctx, "center.submission.create", target, err, map[string]any{"publisher": pub.ID}); aerr != nil {
		return nil, aerr
	}
	return sub, err
}

func (s *Service) submit(ctx context.Context, tn string, pub *Publisher, archive []byte, signature string) (*Submission, error) {
	switch pub.Status {
	case "suspended":
		return nil, apierr.Forbidden("publisher_suspended", "this publisher is suspended", "")
	case "pending":
		return nil, apierr.Forbidden("publisher_not_verified", "the publisher has not been verified yet", "An administrator verifies the publisher and its namespace first.")
	}
	if int64(len(archive)) > s.lims.MaxPackage {
		return nil, apierr.New(413, "payload_too_large", "the package is larger than the center limit", "")
	}
	var open, day int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM submissions WHERE tenant=? AND publisher_id=? AND state IN ('submitted','approved')`, tn, pub.ID).Scan(&open)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM submissions WHERE tenant=? AND publisher_id=? AND created_at>?`, tn, pub.ID, s.now().Add(-24*time.Hour).Unix()).Scan(&day)
	if open >= s.lims.OpenSubmissions || day >= s.lims.SubmissionsA {
		return nil, apierr.RateLimited("too many submissions: at most "+fmtInt(int64(s.lims.OpenSubmissions))+" open and "+fmtInt(int64(s.lims.SubmissionsA))+" a day", "Wait for the review of the open ones.", time.Hour)
	}
	pk, err := pkg.Read(archive, pkg.Limits{MaxArchive: s.lims.MaxPackage})
	if err != nil {
		return nil, apierr.Validation("the package is not valid: "+err.Error(), "Build it with `nebula ext pack`.")
	}
	m := pk.Manifest
	if !reExtID.MatchString(m.ID) || len(m.ID) > 100 || reserved(m.ID) || strings.HasPrefix(m.ID, "nebula.") {
		return nil, apierr.Forbidden("id_not_allowed", "this extension id cannot be published here", "The nebula. namespace belongs to the first party.")
	}
	if m.Publisher != pub.ID {
		return nil, apierr.Forbidden("publisher_mismatch", "the manifest publisher must equal your publisher id ("+pub.ID+")", "")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT prefix FROM namespaces WHERE tenant=? AND publisher_id=? AND state='verified'`, tn, pub.ID)
	if err != nil {
		return nil, err
	}
	inside := false
	for rows.Next() {
		var pre string
		if err := rows.Scan(&pre); err != nil {
			rows.Close()
			return nil, err
		}
		if strings.HasPrefix(m.ID, pre) {
			inside = true
		}
	}
	rows.Close()
	if !inside {
		return nil, apierr.Forbidden("namespace_not_verified", "the id "+m.ID+" is not inside a namespace you have verified", "Claim a namespace and ask an administrator to verify it.")
	}
	ring, err := s.activeKeys(ctx, tn, pub.ID)
	if err != nil {
		return nil, err
	}
	sg, key, verr := ring.Verify(archive, signature)
	if verr != nil || sg.TrustedComment != pkg.SignedComment(m.ID, m.Version) {
		return nil, apierr.Forbidden("signature_invalid", "the package is not signed for "+m.ID+"@"+m.Version+" by one of your active keys", "Sign with `nebula ext pack --key`; the key must be registered and not retired.")
	}
	// the id belongs to the first publisher that submitted it
	var owner string
	err = s.db.QueryRowContext(ctx, `SELECT publisher_id FROM submissions WHERE tenant=? AND ext_id=? AND state<>'rejected' LIMIT 1`, tn, m.ID).Scan(&owner)
	if err == nil && owner != pub.ID {
		return nil, apierr.Conflict("extension_owned", "this extension id belongs to another publisher", "")
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	// same id and version: the same bytes are an idempotent retry, anything else is refused (versions are immutable)
	if ex, err := s.byVersion(ctx, tn, m.ID, m.Version); err == nil {
		if ex.Digest == pk.Digest && ex.PublisherID == pub.ID && ex.State != "rejected" && ex.State != "changes_requested" {
			return ex, nil
		}
		return nil, apierr.Conflict("version_exists", "this version already exists", "A changed package needs a new version.")
	}
	vrows, err := s.db.QueryContext(ctx, `SELECT version FROM submissions WHERE tenant=? AND ext_id=? AND state NOT IN ('rejected','changes_requested')`, tn, m.ID)
	if err != nil {
		return nil, err
	}
	isNew := true
	for vrows.Next() {
		var v string
		if err := vrows.Scan(&v); err != nil {
			vrows.Close()
			return nil, err
		}
		isNew = false
		if registry.CompareVersions(m.Version, v) <= 0 {
			vrows.Close()
			return nil, apierr.Conflict("version_not_newer", "the version must be higher than "+v+", the highest submitted so far", "")
		}
	}
	vrows.Close()
	if isNew {
		var n int
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT ext_id) FROM submissions WHERE tenant=? AND publisher_id=? AND state NOT IN ('rejected','changes_requested')`, tn, pub.ID).Scan(&n)
		if n >= s.lims.Extensions {
			return nil, apierr.Conflict("too_many_extensions", "this publisher holds the most extensions the center allows", "")
		}
	}
	gr, err := s.gate(ctx, tn, pk)
	if err != nil {
		return nil, err
	}
	if err := writeAtomic(filepath.Join(s.objects(tn), pk.Digest+".nebulaext"), archive); err != nil {
		return nil, err
	}
	if err := writeAtomic(filepath.Join(s.objects(tn), pk.Digest+".minisig"), []byte(signature)); err != nil {
		return nil, err
	}
	depsJSON, _ := json.Marshal(gr.deps)
	perms, _ := json.Marshal(m.Permissions)
	now := s.now().Unix()
	id := "cs_" + randHex(8)
	desc := m.Description
	if len(desc) > 200 {
		desc = desc[:200]
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO submissions(tenant,id,publisher_id,ext_id,version,digest,key_id,size,name,description,permissions,scan,diff,deps,state,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,'submitted',?,?)`, tn, id, pub.ID, m.ID, m.Version, pk.Digest, key.ID.String(), len(archive), m.Name, desc, string(perms), string(gr.scan), string(gr.diff), string(depsJSON), now, now); err != nil {
		if isUnique(err) {
			return nil, apierr.Conflict("version_exists", "this version already exists", "")
		}
		return nil, err
	}
	s.tell(ctx, tn, "center.submission_waiting:"+id, "center.submission_waiting", m.ID, m.Version, "", true)
	return s.getSubmission(ctx, tn, id)
}

func (s *Service) activeKeys(ctx context.Context, tn, pubID string) (*sign.Keyring, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT public_key FROM publisher_keys WHERE tenant=? AND publisher_id=? AND state='active'`, tn, pubID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []sign.PublicKey
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		if pk, err := sign.ParsePublicKey(t); err == nil {
			keys = append(keys, pk)
		}
	}
	return sign.NewKeyring(keys...), rows.Err()
}

const subCols = `s.id,s.publisher_id,s.ext_id,s.version,s.digest,s.key_id,s.size,s.name,s.description,s.permissions,s.state,s.reason,COALESCE(a.id,''),s.created_at,s.updated_at`
const subFrom = ` FROM submissions s LEFT JOIN approvals a ON a.tenant=s.tenant AND a.submission_id=s.id `

func scanSub(sc interface{ Scan(...any) error }) (*Submission, error) {
	var x Submission
	var perms string
	var c, u int64
	if err := sc.Scan(&x.ID, &x.PublisherID, &x.ExtensionID, &x.Version, &x.Digest, &x.KeyID, &x.Size, &x.Name, &x.Description, &perms, &x.State, &x.Reason, &x.ApprovalID, &c, &u); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(perms), &x.Permissions)
	if x.Permissions == nil {
		x.Permissions = []string{}
	}
	x.CreatedAt, x.UpdatedAt = time.Unix(c, 0).UTC(), time.Unix(u, 0).UTC()
	return &x, nil
}

func (s *Service) getSubmission(ctx context.Context, tn, id string) (*Submission, error) {
	return scanSub(s.db.QueryRowContext(ctx, `SELECT `+subCols+subFrom+`WHERE s.tenant=? AND s.id=?`, tn, id))
}

func (s *Service) byVersion(ctx context.Context, tn, ext, ver string) (*Submission, error) {
	return scanSub(s.db.QueryRowContext(ctx, `SELECT `+subCols+subFrom+`WHERE s.tenant=? AND s.ext_id=? AND s.version=?`, tn, ext, ver))
}

// ListSubmissions lists the caller's own submissions; an administrator sees all of them.
func (s *Service) ListSubmissions(ctx context.Context, state string) ([]Submission, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	q := `SELECT ` + subCols + subFrom + `WHERE s.tenant=?`
	args := []any{p.TenantID}
	if state != "" {
		switch state {
		case "submitted", "approved", "changes_requested", "rejected", "published":
		default:
			return nil, apierr.Validation("unknown state", "")
		}
		q += ` AND s.state=?`
		args = append(args, state)
	}
	if !p.HasScope("admin") {
		pub, err := s.publisherOf(ctx, p)
		if err != nil {
			return nil, err
		}
		q += ` AND s.publisher_id=?`
		args = append(args, pub.ID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY s.created_at DESC, s.id LIMIT 500`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Submission{}
	for rows.Next() {
		x, err := scanSub(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *x)
	}
	return out, rows.Err()
}

// GetSubmission returns one submission to its publisher or an administrator; anybody else gets 404 (drafts and rejected packages are private, EC13).
func (s *Service) GetSubmission(ctx context.Context, id string) (*Submission, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	x, err := s.sub(ctx, p, id)
	if err != nil {
		return nil, err
	}
	return s.detail(ctx, p, x)
}

// detail adds the review data. A publisher sees the scan, the diff and the comments of his own submission; an administrator sees all of them.
func (s *Service) detail(ctx context.Context, p tenant.Principal, x *Submission) (*Submission, error) {
	var scan, diff string
	if err := s.db.QueryRowContext(ctx, `SELECT scan, diff FROM submissions WHERE tenant=? AND id=?`, p.TenantID, x.ID).Scan(&scan, &diff); err != nil {
		return nil, err
	}
	if scan != "" {
		x.Scan = json.RawMessage(scan)
	}
	if diff != "" {
		x.Diff = json.RawMessage(diff)
	}
	// X25.p21-4: the stored diff was made at submit time; a version still waiting is compared again with what is published now
	if x.State == "submitted" || x.State == "approved" || x.State == "published" {
		before := ""
		if x.State == "published" {
			before = x.Version // X25.p22-3: a published version is compared with the one published before it
		}
		if raw, rerr := s.readObject(p.TenantID, x.Digest); rerr == nil {
			if pk, perr := pkg.Read(raw, pkg.Limits{MaxArchive: s.lims.MaxPackage}); perr == nil {
				if db, merr := json.Marshal(s.reviewDiff(ctx, p.TenantID, pk.Manifest, pk, before)); merr == nil {
					x.Diff = db
				}
			}
		}
	}
	var err error
	x.Comments, err = s.comments(ctx, p.TenantID, x.ID)
	return x, err
}

func (s *Service) sub(ctx context.Context, p tenant.Principal, id string) (*Submission, error) {
	nf := apierr.NotFound("no such submission", "")
	if !reSubmitID.MatchString(id) {
		return nil, nf
	}
	x, err := s.getSubmission(ctx, p.TenantID, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nf
	}
	if err != nil {
		return nil, err
	}
	if !p.HasScope("admin") {
		pub, err := s.publisherOf(ctx, p)
		if err != nil || pub.ID != x.PublisherID {
			return nil, nf
		}
	}
	return x, nil
}

// DecisionRequest carries the reason of a rejection.
type DecisionRequest struct {
	Reason string `json:"reason"`
}

// readObject loads the stored package and recomputes its digest (EC6: what is approved and signed is what is on disk now).
func (s *Service) readObject(tn, digest string) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(s.objects(tn), digest+".nebulaext"))
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(b)
	if hex.EncodeToString(h[:]) != digest {
		return nil, apierr.Conflict("digest_changed", "the stored package no longer matches its digest", "Nothing is signed. Reject the submission.")
	}
	return b, nil
}

// Approve records the approval of exactly this digest. A reviewer cannot approve a submission of his own publisher account (EC5).
func (s *Service) Approve(ctx context.Context, id string) (*Submission, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	var done *Submission
	err = func() error {
		x, err := s.sub(ctx, p, id)
		if err != nil {
			return err
		}
		done = x
		if x.State != "submitted" {
			return apierr.Conflict("not_submitted", "only a submitted version can be approved (it is "+x.State+")", "")
		}
		var user, status string
		if err := s.db.QueryRowContext(ctx, `SELECT user_id, status FROM publishers WHERE tenant=? AND id=?`, p.TenantID, x.PublisherID).Scan(&user, &status); err != nil {
			return err
		}
		if user == p.UserID {
			return apierr.Forbidden("self_review", "you cannot review your own submission", "Another administrator has to approve it.")
		}
		if status != "verified" {
			return apierr.Conflict("publisher_not_verified", "the publisher is not verified", "")
		}
		if _, err := s.readObject(p.TenantID, x.Digest); err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `INSERT INTO approvals(tenant,id,submission_id,ext_id,version,digest,reviewer,policy,at) VALUES(?,?,?,?,?,?,?,'manual',?)`,
			p.TenantID, "ca_"+randHex(8), x.ID, x.ExtensionID, x.Version, x.Digest, p.UserID, s.now().Unix()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE submissions SET state='approved', updated_at=? WHERE tenant=? AND id=? AND state='submitted'`, s.now().Unix(), p.TenantID, x.ID); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if aerr := s.record(ctx, "center.submission.approve", id, err, nil); aerr != nil {
		return nil, aerr
	}
	if err == nil && done != nil {
		s.tell(ctx, p.TenantID, "center.submission_approved:"+id, "center.submission_approved", done.ExtensionID, done.Version, done.PublisherID, false)
	}
	return s.getSubmission(ctx, p.TenantID, id)
}

// Reject ends a submission for good (this digest; the publisher may submit a changed package under a new version).
func (s *Service) Reject(ctx context.Context, id string, req DecisionRequest) (*Submission, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	var done *Submission
	err = func() error {
		x, err := s.sub(ctx, p, id)
		if err != nil {
			return err
		}
		done = x
		if n := len(strings.TrimSpace(req.Reason)); n < 3 || n > 500 {
			return apierr.Validation("a reason of 3 to 500 characters is required", "")
		}
		if x.State != "submitted" && x.State != "approved" {
			return apierr.Conflict("not_open", "only an open submission can be rejected (it is "+x.State+")", "")
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `DELETE FROM approvals WHERE tenant=? AND submission_id=?`, p.TenantID, x.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE submissions SET state='rejected', reason=?, updated_at=? WHERE tenant=? AND id=?`, strings.TrimSpace(req.Reason), s.now().Unix(), p.TenantID, x.ID); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		return s.addComment(ctx, p.TenantID, x.ID, p.UserID, "reviewer", "rejected", strings.TrimSpace(req.Reason))
	}()
	if aerr := s.record(ctx, "center.submission.reject", id, err, map[string]any{"reason": req.Reason}); aerr != nil {
		return nil, aerr
	}
	if err == nil && done != nil {
		s.tell(ctx, p.TenantID, "center.submission_rejected:"+id, "center.submission_rejected", done.ExtensionID, done.Version, done.PublisherID, false)
	}
	return s.getSubmission(ctx, p.TenantID, id)
}
