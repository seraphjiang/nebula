package alerting

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"time"

	"nebula.dev/nebula/core/server/notify"
)

// The notification outbox (X34.2e-2). A state change that has to be told is written as a row of al_outbox in the transaction of its history
// row; the evaluator then sends from the table. A crash between the commit and the send leaves a pending row, and the next round of any group of
// the workspace sends it (the idempotency key `eventID:receiver` makes a second send of a receiver harmless). The routing policy is read when
// the row is sent, so a notice goes where the policy of that moment says. A row that cannot be sent is tried again for an hour or ten attempts,
// then closed as failed with an audit row; the history keeps the change either way.

const (
	outboxMaxAttempts = 10
	outboxMaxAge      = time.Hour
	outboxBatch       = 200
)

type outboxRow struct {
	eventID, rule, ruleName, severity, state string
	labels                                   map[string]string
	value                                    string
	created                                  time.Time
	attempts                                 int
}

func putOutbox(ctx context.Context, tx *sql.Tx, tn, event string, r Rule, to State, labels map[string]string, value float64, now time.Time) error {
	var state string
	switch to {
	case StateFiring:
		state = "firing"
	case StateNoData:
		state = "nodata"
	case StateError:
		state = "error"
	case StateResolved:
		state = "resolved"
	default:
		return nil
	}
	lb, _ := json.Marshal(routingLabels(r, labels)) // what routing may see, fixed at the event (R93-01)
	_, err := tx.ExecContext(ctx, `INSERT INTO al_outbox (tenant,event_id,rule,rule_name,severity,state,labels,value,created_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		tn, event, r.ID, r.Name, r.Severity, state, string(lb), strconv.FormatFloat(value, 'g', 6, 64), ms(now))
	return err
}

func (d *db) pendingOutbox(ctx context.Context, tn string) ([]outboxRow, error) {
	rows, err := d.QueryContext(ctx, `SELECT event_id,rule,rule_name,severity,state,labels,value,created_at,attempts FROM al_outbox WHERE tenant=? AND done_at=0 ORDER BY created_at, event_id LIMIT ?`, tn, outboxBatch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []outboxRow
	for rows.Next() {
		var x outboxRow
		var lb string
		var created int64
		if err := rows.Scan(&x.eventID, &x.rule, &x.ruleName, &x.severity, &x.state, &lb, &x.value, &created, &x.attempts); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(lb), &x.labels)
		x.created = fromMS(created)
		out = append(out, x)
	}
	return out, rows.Err()
}

func (d *db) closeOutbox(ctx context.Context, tn, event, result string, now time.Time) error {
	_, err := d.ExecContext(ctx, `UPDATE al_outbox SET done_at=?, result=? WHERE tenant=? AND event_id=? AND done_at=0`, ms(now), result, tn, event)
	return err
}

func (d *db) retryOutbox(ctx context.Context, tn, event string) error {
	_, err := d.ExecContext(ctx, `UPDATE al_outbox SET attempts=attempts+1 WHERE tenant=? AND event_id=? AND done_at=0`, tn, event)
	return err
}

// PendingNotices is the number of notices of a workspace that wait to be sent (for tests and the health view).
func (s *Service) PendingNotices(ctx context.Context, tn string) int {
	rows, err := s.db.pendingOutbox(ctx, tn)
	if err != nil {
		return 0
	}
	return len(rows)
}

// drainOutbox sends the pending notices of a workspace and returns how many messages it queued. One drain runs at a time per service.
func (s *Service) drainOutbox(ctx context.Context, tn string) (sent int) {
	if s.o.Notify == nil {
		return 0
	}
	s.outboxMu.Lock()
	defer s.outboxMu.Unlock()
	rows, err := s.db.pendingOutbox(ctx, tn)
	if err != nil {
		return 0
	}
	now := s.o.Now().UTC()
	for _, x := range rows {
		n, failed := s.sendNotice(ctx, tn, x)
		sent += n
		switch {
		case !failed:
			_ = s.db.closeOutbox(ctx, tn, x.eventID, "sent", now)
		case x.attempts+1 >= outboxMaxAttempts || now.Sub(x.created) > outboxMaxAge:
			_ = s.db.closeOutbox(ctx, tn, x.eventID, "failed", now)
			s.auditSystem(tn, "alerting.notify", "rule/"+x.rule, "error", map[string]any{"event": x.eventID, "gaveUp": true})
		default:
			_ = s.db.retryOutbox(ctx, tn, x.eventID)
		}
	}
	return sent
}

// sendNotice sends one notice to the receivers of the policy in force. failed is true when a receiver could not be handed the message (the
// notification service was away); a refusal is an answer, it is audited and not tried again.
func (s *Service) sendNotice(ctx context.Context, tn string, x outboxRow) (sent int, failed bool) {
	firing := 0
	if xs, err := s.db.instances(ctx, tn, x.rule); err == nil {
		for _, in := range xs {
			if in.State == StateFiring || in.State == StateResolving {
				firing++
			}
		}
	}
	link := "/alerting?rule=" + x.rule
	for _, rcv := range s.RouteFor(ctx, tn, x.labels, x.severity) {
		req := notify.SendRequest{Target: notify.Target{Receiver: rcv.ID}, Purpose: "alert." + x.state, IdempotencyKey: idemKey(x.eventID, rcv.ID)}
		if x.state == "resolved" {
			if !rcv.SendResolved {
				continue
			}
			req.Template, req.Vars = "alert.resolved", map[string]any{"rule": x.ruleName, "link": link}
		} else {
			vars := map[string]any{"rule": x.ruleName, "state": x.state, "count": max(firing, 1), "link": link}
			if x.severity != "" {
				vars["severity"] = x.severity
			}
			if x.state == "firing" {
				vars["value"] = x.value
			}
			req.Template, req.Vars = "alert.group", vars
		}
		var res *notify.SendResult
		var err error
		for try := 0; try < 2; try++ { // one quick retry; the idempotency key makes it safe
			if res, err = s.o.Notify.SendCore(ctx, tn, evalSender, req); err == nil {
				break
			}
		}
		switch {
		case err != nil:
			failed = true
		case res != nil && res.Status == "refused":
			s.auditSystem(tn, "alerting.notify", "rule/"+x.rule, "denied", map[string]any{"event": x.eventID, "receiver": rcv.ID, "reason": string(res.Reason)})
		default:
			sent++
		}
	}
	return sent, failed
}

func idemKey(event, receiver string) string {
	k := event + ":" + receiver
	if len(k) <= 120 {
		return k
	}
	h := sha256.Sum256([]byte(k))
	return event + ":" + hex.EncodeToString(h[:8])
}
