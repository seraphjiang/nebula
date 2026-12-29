package center

import (
	"context"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

// Comment is a note on a submission. Kind is comment, changes_requested, rejected or approved (the decisions are comments too, so the publisher
// sees the reason in one place).
type Comment struct {
	ID     string    `json:"id"`
	Author string    `json:"author"`
	Role   string    `json:"role"` // publisher or reviewer
	Kind   string    `json:"kind"`
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
}

// CommentRequest is the body of a comment.
type CommentRequest struct {
	Text string `json:"text"`
}

func (s *Service) comments(ctx context.Context, tn, subID string) ([]Comment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,author,role,kind,text,at FROM comments WHERE tenant=? AND submission_id=? ORDER BY rowid`, tn, subID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Comment{}
	for rows.Next() {
		var c Comment
		var at int64
		if err := rows.Scan(&c.ID, &c.Author, &c.Role, &c.Kind, &c.Text, &at); err != nil {
			return nil, err
		}
		c.At = time.Unix(at, 0).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) addComment(ctx context.Context, tn, subID, author, role, kind, text string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO comments(tenant,id,submission_id,author,role,kind,text,at) VALUES(?,?,?,?,?,?,?,?)`,
		tn, "cc_"+randHex(8), subID, author, role, kind, text, s.now().Unix())
	return err
}

// Comment adds a note. The publisher of the submission and administrators may; anybody else gets 404 like for the submission itself.
func (s *Service) Comment(ctx context.Context, id string, req CommentRequest) (*Submission, error) {
	p, err := s.person(ctx)
	if err != nil {
		return nil, err
	}
	x, err := s.sub(ctx, p, id)
	if err != nil {
		return nil, err
	}
	err = func() error {
		if n := len(strings.TrimSpace(req.Text)); n < 1 || n > 2000 {
			return apierr.Validation("a comment of 1 to 2000 characters is required", "")
		}
		var n int
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM comments WHERE tenant=? AND submission_id=?`, p.TenantID, id).Scan(&n)
		if n >= 200 {
			return apierr.Conflict("too_many_comments", "this submission has the most comments allowed", "")
		}
		role := "publisher"
		if p.HasScope("admin") {
			role = "reviewer"
		}
		return s.addComment(ctx, p.TenantID, id, p.UserID, role, "comment", strings.TrimSpace(req.Text))
	}()
	if aerr := s.record(ctx, "center.submission.comment", id, err, nil); aerr != nil {
		return nil, aerr
	}
	return s.detail(ctx, p, x)
}

// RequestChanges sends an open submission back to the publisher with a reason. It ends this version (a changed package needs a new version, the
// same rule as for a rejection) but is not a verdict on the publisher.
func (s *Service) RequestChanges(ctx context.Context, id string, req DecisionRequest) (*Submission, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	err = func() error {
		x, err := s.sub(ctx, p, id)
		if err != nil {
			return err
		}
		if n := len(strings.TrimSpace(req.Reason)); n < 3 || n > 500 {
			return apierr.Validation("a reason of 3 to 500 characters is required", "")
		}
		if x.State != "submitted" && x.State != "approved" {
			return apierr.Conflict("not_open", "only an open submission can be sent back (it is "+x.State+")", "")
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `DELETE FROM approvals WHERE tenant=? AND submission_id=?`, p.TenantID, x.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE submissions SET state='changes_requested', reason=?, updated_at=? WHERE tenant=? AND id=?`, strings.TrimSpace(req.Reason), s.now().Unix(), p.TenantID, x.ID); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		return s.addComment(ctx, p.TenantID, x.ID, p.UserID, "reviewer", "changes_requested", strings.TrimSpace(req.Reason))
	}()
	if aerr := s.record(ctx, "center.submission.request_changes", id, err, map[string]any{"reason": req.Reason}); aerr != nil {
		return nil, aerr
	}
	x, err := s.getSubmission(ctx, p.TenantID, id)
	if err != nil {
		return nil, err
	}
	return s.detail(ctx, p, x)
}
