package notify

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// Erasure of a removed person (R149-01, docs/PRIVACY.md). A channel's allowlist names people by id (Users) and holds addresses an
// administrator typed (External). When a person is removed their id leaves every allowlist of their tenant, and so does every address the
// server knows for them (the sign-in name when it is an address, passed in by the removal). An address somebody else typed that belongs to the
// person cannot be recognised and stays until its expiry; docs/PRIVACY.md says so.

// EraseUser removes the person from the tenant's channels and clears what the delivery queue still holds about their addresses. A channel that
// ends with no recipient at all is reported: an audit row for each and one notice to the tenant's administrators. It never widens a channel:
// the new hash is adopted as approved only when the old one was, so a removal does not send an approved channel back to review.
func (s *Service) EraseUser(ctx context.Context, tenantID, userID string, addrs []string) error {
	gone, has := goneSet(userID, addrs)
	chs, err := s.db.channels(ctx, tenantID)
	if err != nil {
		return err
	}
	now := s.o.Now()
	var emptied []*Channel
	for _, c := range chs {
		n := len(c.Recipients.Users) + len(c.Recipients.Domains) + len(c.Recipients.External)
		us, ex := keep(c.Recipients, has)
		dropped := len(c.Recipients.Users) - len(us) + len(c.Recipients.External) - len(ex)
		if dropped == 0 {
			continue
		}
		ct, ok := s.channelType(ctx, c.Type)
		wasApproved := c.Hash == c.ApprovedHash
		c.Recipients.Users, c.Recipients.External = us, ex
		if c.Recipients.Users == nil {
			c.Recipients.Users = []string{}
		}
		if c.Recipients.External == nil {
			c.Recipients.External = []External{}
		}
		if ok {
			c.Hash = hashOf(ct, c)
			if wasApproved {
				c.ApprovedHash = c.Hash
			}
		}
		prev := c.Version
		c.Version++
		if err := s.db.saveChannel(ctx, c, prev, now); err != nil {
			return err
		}
		s.auditSystem(tenantID, "notify.channel.recipient_erased", "channel/"+c.ID, "ok", map[string]any{"removed": dropped, "remaining": n - dropped, "version": c.Version})
		if n > 0 && n-dropped == 0 {
			emptied = append(emptied, c)
		}
	}
	s.db.eraseAddresses(ctx, tenantID, gone)
	for _, c := range emptied {
		s.auditSystem(tenantID, "notify.channel.no_recipients", "channel/"+c.ID, "warned", map[string]any{"version": c.Version})
		s.Notice(ctx, tenantID, "no-recipients:"+tenantID+":"+c.ID+":"+strconv.Itoa(c.Version), "notify.channel_no_recipients", map[string]any{"channel": c.Name, "link": "/notifications"}, "", true)
	}
	return nil
}

// eraseAddresses forgets the rate-limit records of the addresses and takes the addresses out of the delivery queue: a queued message that holds
// one is suppressed (it must not go to a person who is gone), a finished one loses its body now instead of at the end of its retention. The
// row itself (sender id, hashes, state) stays: it is the delivery record.
func (d *db) eraseAddresses(ctx context.Context, tn string, gone map[string]bool) {
	for a := range gone {
		_, _ = d.ExecContext(ctx, `DELETE FROM nt_recipient WHERE tenant=? AND lower(addr)=lower(?)`, tn, a)
		if !strings.Contains(a, "@") { // a message body holds an address, never an opaque id
			continue
		}
		_, _ = d.ExecContext(ctx, `UPDATE nt_delivery SET state='suppressed', reason='recipient removed', payload=NULL, done_at=? WHERE tenant=? AND state='queued' AND payload IS NOT NULL AND instr(lower(CAST(payload AS TEXT)), lower(?))>0`, ms(time.Now()), tn, a)
		_, _ = d.ExecContext(ctx, `UPDATE nt_delivery SET payload=NULL WHERE tenant=? AND payload IS NOT NULL AND state<>'queued' AND instr(lower(CAST(payload AS TEXT)), lower(?))>0`, tn, a)
	}
}

func goneSet(userID string, addrs []string) (map[string]bool, func(string) bool) {
	gone := map[string]bool{userID: true}
	for _, a := range addrs {
		if a != "" {
			gone[strings.ToLower(a)] = true
		}
	}
	return gone, func(v string) bool { return gone[v] || gone[strings.ToLower(v)] }
}

// keep is the allowlist without the person.
func keep(r Recipients, has func(string) bool) (users []string, external []External) {
	for _, u := range r.Users {
		if !has(u) {
			users = append(users, u)
		}
	}
	for _, e := range r.External {
		if !has(e.Address) {
			external = append(external, e)
		}
	}
	return users, external
}

// CountUser is how many allowlist entries EraseUser would remove (R150-01); it changes nothing.
func (s *Service) CountUser(ctx context.Context, tenantID, userID string, addrs []string) (map[string]int, error) {
	_, has := goneSet(userID, addrs)
	chs, err := s.db.channels(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, c := range chs {
		us, ex := keep(c.Recipients, has)
		n += len(c.Recipients.Users) - len(us) + len(c.Recipients.External) - len(ex)
	}
	return map[string]int{"channelRecipientEntries": n}, nil
}
