package center

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/tenant"
)

// Info says what a subscriber needs to know to pin this center: the index key and the serial of the tree being served.
type Info struct {
	Enabled     bool   `json:"enabled"` // false: the center is not switched on; every other field is then empty
	Configured  bool   `json:"configured"`
	IndexKeyID  string `json:"indexKeyId,omitempty"`
	IndexKey    string `json:"indexKey,omitempty"` // public key file text, what a subscriber sets as the source's indexKey
	Serial      int64  `json:"serial"`
	Extensions  int    `json:"extensions"`
	Publishers  int    `json:"publishers"`
	Submissions int    `json:"openSubmissions"`
}

// GetInfo is the administrator's overview.
func (s *Service) GetInfo(ctx context.Context) (*Info, error) {
	// X25.p14-8b: an administrator asking an instance whose center is off gets the fact (enabled false), not a 404: a page that only asks does not log an error
	if s.enabled(ctx) != nil {
		p, ok := tenant.PrincipalFrom(ctx)
		if !ok {
			return nil, apierr.Unauthorized("missing or invalid credentials")
		}
		if !p.HasScope("admin") {
			return nil, apierr.Forbidden("insufficient_scope", "this needs the admin scope", "Ask an administrator.")
		}
		return &Info{Enabled: false}, nil
	}
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	in := &Info{Enabled: true, Configured: s.sgn != nil, IndexKeyID: s.IndexKeyID(), IndexKey: s.IndexPublicKey()}
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(serial),0) FROM tree_state WHERE tenant=?`, p.TenantID).Scan(&in.Serial)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT ext_id) FROM published WHERE tenant=?`, p.TenantID).Scan(&in.Extensions)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM publishers WHERE tenant=?`, p.TenantID).Scan(&in.Publishers)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM submissions WHERE tenant=? AND state IN ('submitted','approved')`, p.TenantID).Scan(&in.Submissions)
	return in, nil
}

// Publish attests the approved digest, adds it to the tree and swaps the new signed tree in. Everything up to the swap happens in one database
// transaction and a directory that is not served yet; if any step fails the previous tree stays in force and the call can be repeated (it is
// idempotent by digest: publishing a published version only makes sure the tree is current).
func (s *Service) Publish(ctx context.Context, id string) (*Submission, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	if s.sgn == nil {
		return nil, apierr.New(503, "center_unconfigured", "the center has no index key", "An operator sets "+KeyIndexKeyFile+".")
	}
	var serial int64
	err = func() error {
		x, err := s.sub(ctx, p, id)
		if err != nil {
			return err
		}
		if x.State == "published" {
			var cur int64
			_ = s.db.QueryRowContext(ctx, `SELECT serial FROM tree_state WHERE tenant=?`, p.TenantID).Scan(&cur)
			serial = cur
			return s.swap(p.TenantID, cur) // an earlier call may have stopped before the swap
		}
		if x.State != "approved" || x.ApprovalID == "" {
			return apierr.Conflict("not_approved", "only an approved version can be published (it is "+x.State+")", "")
		}
		// EC6: the bytes about to be published are the bytes that were approved
		raw, err := s.readObject(p.TenantID, x.Digest)
		if err != nil {
			return err
		}
		// R92-09: the required dependencies were checked at submit; one may have been revoked since, so check them again
		if pk, perr := pkg.Read(raw, pkg.Limits{MaxArchive: s.lims.MaxPackage}); perr == nil {
			for _, d := range pk.Manifest.Dependencies {
				if d.Optional || strings.HasPrefix(d.ID, "nebula.") {
					continue
				}
				if ok, derr := s.dependencySatisfied(ctx, p.TenantID, d.ID, d.Range); derr != nil {
					return derr
				} else if !ok {
					return apierr.Forbidden("dependency_unresolved", "the required extension "+d.ID+" "+d.Range+" is no longer published at this center", "Publish a version of it that is not revoked, or submit this version again without the dependency.")
				}
			}
		}
		var status string
		if err := s.db.QueryRowContext(ctx, `SELECT status FROM publishers WHERE tenant=? AND id=?`, p.TenantID, x.PublisherID).Scan(&status); err != nil || status != "verified" {
			return apierr.Conflict("publisher_not_verified", "the publisher is not verified", "")
		}
		var inside int
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM namespaces WHERE tenant=? AND publisher_id=? AND state='verified' AND ? LIKE prefix || '%'`, p.TenantID, x.PublisherID, x.ExtensionID).Scan(&inside)
		if inside == 0 {
			return apierr.Conflict("namespace_not_verified", "the namespace of this extension is no longer verified", "")
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		att, digest, err := s.sgn.attest(ctx, tx, p.TenantID, x.ApprovalID)
		if err != nil {
			return err
		}
		if digest != x.Digest {
			return errNoApproval
		}
		ab, _ := json.Marshal(att)
		now := s.now().Unix()
		if _, err := tx.ExecContext(ctx, `INSERT INTO published(tenant,ext_id,version,digest,approval_id,publisher_id,attestation,published_at) VALUES(?,?,?,?,?,?,?,?)`,
			p.TenantID, x.ExtensionID, x.Version, x.Digest, x.ApprovalID, x.PublisherID, string(ab), now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE submissions SET state='published', updated_at=? WHERE tenant=? AND id=?`, now, p.TenantID, x.ID); err != nil {
			return err
		}
		var err2 error
		if serial, err2 = s.cut(ctx, tx, p.TenantID, now); err2 != nil {
			return err2
		}
		// the audit row is written before the commit and the swap: a center that cannot audit does not publish
		if aerr := s.record(ctx, "center.submission.publish", x.ExtensionID+"@"+x.Version, nil, map[string]any{"digest": x.Digest, "approval": x.ApprovalID, "serial": serial}); aerr != nil {
			return aerr
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		return s.swap(p.TenantID, serial)
	}()
	if err != nil {
		var ae *apierr.Error
		if errors.As(err, &ae) {
			_ = s.record(ctx, "center.submission.publish", id, err, nil)
		}
		return nil, err
	}
	_ = serial
	return s.getSubmission(ctx, p.TenantID, id)
}

// buildIndex lists every published version of the tenant's center, newest serial first in the signed bytes (the serial is part of them).
func (s *Service) buildIndex(ctx context.Context, q interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}, tn string, serial int64) ([]byte, error) {
	rows, err := q.QueryContext(ctx, `SELECT p.ext_id, p.version, p.digest, p.attestation, p.published_at, s.size, s.permissions, s.name, s.description, p.publisher_id, u.display_name, p.yanked_at, p.yank_reason, p.deprecated, p.revoked_at, p.revoked_reason
		FROM published p JOIN submissions s ON s.tenant=p.tenant AND s.ext_id=p.ext_id AND s.version=p.version
		JOIN publishers u ON u.tenant=p.tenant AND u.id=p.publisher_id WHERE p.tenant=?`, tn)
	if err != nil {
		return nil, err
	}
	type row struct {
		ext, ver, digest, att, perms, name, desc, pub, pubName string
		yankReason, deprecated, revReason                      string
		at, size, yankedAt, revokedAt                          int64
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.ext, &r.ver, &r.digest, &r.att, &r.at, &r.size, &r.perms, &r.name, &r.desc, &r.pub, &r.pubName, &r.yankedAt, &r.yankReason, &r.deprecated, &r.revokedAt, &r.revReason); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, r)
	}
	rows.Close()
	byExt := map[string]*registry.Extension{}
	var ids []string
	var revoked []registry.Revocation
	for _, r := range all {
		e := byExt[r.ext]
		if e == nil {
			e = &registry.Extension{ID: r.ext, Name: r.name, Description: r.desc, Publisher: r.pub, PublisherName: r.pubName, Verified: true}
			byExt[r.ext] = e
			ids = append(ids, r.ext)
		}
		var perms []string
		_ = json.Unmarshal([]byte(r.perms), &perms)
		if perms == nil {
			perms = []string{}
		}
		var att registry.Attestation
		_ = json.Unmarshal([]byte(r.att), &att)
		v := registry.Version{Version: r.ver, Permissions: perms, SHA256: r.digest, Size: r.size,
			PublishedAt: timeStr(r.at), Attestations: []registry.Attestation{att}, Deprecated: r.deprecated}
		if r.yankedAt != 0 {
			v.Yanked = &registry.Yank{At: timeStr(r.yankedAt), Reason: r.yankReason}
		}
		e.Versions = append(e.Versions, v)
		if r.revokedAt != 0 {
			revoked = append(revoked, registry.Revocation{ID: r.ext, Version: r.ver, Reason: r.revReason})
		}
	}
	sort.Strings(ids)
	sort.Slice(revoked, func(i, j int) bool {
		return revoked[i].ID+"@"+revoked[i].Version < revoked[j].ID+"@"+revoked[j].Version
	})
	ix := registry.Index{Schema: 1, Serial: serial, GeneratedAt: timeStr(s.now().Unix()), Extensions: []registry.Extension{}, Revoked: revoked}
	for _, id := range ids {
		e := byExt[id]
		sort.Slice(e.Versions, func(i, j int) bool { return registry.CompareVersions(e.Versions[i].Version, e.Versions[j].Version) < 0 })
		last := e.Versions[len(e.Versions)-1]
		_ = last
		ix.Extensions = append(ix.Extensions, *e)
	}
	// rotation statements of the publishers' keys (unexpired, at most MaxRotationsPerExtension per extension), for subscribers pinned to an old key
	rrows, err := q.QueryContext(ctx, `SELECT ext_id, from_key, to_key, expires, signature FROM key_rotations WHERE tenant=? ORDER BY ext_id, created_at, from_key, to_key`, tn)
	if err != nil {
		return nil, err
	}
	for rrows.Next() {
		var ext string
		var kr registry.KeyRotation
		if err := rrows.Scan(&ext, &kr.From, &kr.To, &kr.Expires, &kr.Signature); err != nil {
			rrows.Close()
			return nil, err
		}
		if exp, err := time.Parse(time.RFC3339, kr.Expires); err != nil || !s.now().Before(exp) {
			continue
		}
		for i := range ix.Extensions {
			if ix.Extensions[i].ID == ext && len(ix.Extensions[i].Rotations) < registry.MaxRotationsPerExtension {
				ix.Extensions[i].Rotations = append(ix.Extensions[i].Rotations, kr)
			}
		}
	}
	rrows.Close()
	// which keys may sign which namespace at this center
	nrows, err := q.QueryContext(ctx, `SELECT n.prefix, k.key_id, k.public_key FROM namespaces n JOIN publisher_keys k ON k.tenant=n.tenant AND k.publisher_id=n.publisher_id
		WHERE n.tenant=? AND n.state='verified' AND k.revoked_at=0 ORDER BY n.prefix, k.key_id`, tn)
	if err != nil {
		return nil, err
	}
	defer nrows.Close()
	ix.Namespaces = map[string][]string{}
	ix.Keys = map[string]string{}
	for nrows.Next() {
		var pre, kid, pub string
		if err := nrows.Scan(&pre, &kid, &pub); err != nil {
			return nil, err
		}
		ix.Namespaces[pre] = append(ix.Namespaces[pre], kid)
		ix.Keys[kid] = pub
	}
	return json.Marshal(ix)
}

func timeStr(unix int64) string { return timeFromUnix(unix).Format("2006-01-02T15:04:05Z") }

// writeVersionDir lays out the registry for one serial: index.json and index.json.minisig, and for every published version the package, the
// publisher's signature and the attestation, linked to the content addressed objects. The directory is not served until swap points at it.
func (s *Service) writeVersionDir(ctx context.Context, q interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}, tn string, serial int64, body []byte, sig string) error {
	dir := filepath.Join(s.root(tn), fmt.Sprintf("v%d", serial))
	_ = os.RemoveAll(dir) // a failed earlier attempt at this serial
	if err := writeAtomic(filepath.Join(dir, "index.json"), body); err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(dir, "index.json.minisig"), []byte(sig)); err != nil {
		return err
	}
	rows, err := q.QueryContext(ctx, `SELECT ext_id, version, digest, attestation FROM published WHERE tenant=?`, tn)
	if err != nil {
		return err
	}
	type pv struct{ ext, ver, digest, att string }
	var all []pv
	for rows.Next() {
		var x pv
		if err := rows.Scan(&x.ext, &x.ver, &x.digest, &x.att); err != nil {
			rows.Close()
			return err
		}
		all = append(all, x)
	}
	rows.Close()
	for _, x := range all {
		vd := filepath.Join(dir, x.ext, x.ver)
		if err := os.MkdirAll(vd, 0o755); err != nil {
			return err
		}
		base := filepath.Join(vd, x.ext+"-"+x.ver+".nebulaext")
		rel := filepath.Join("..", "..", "..", "objects", x.digest)
		if err := os.Symlink(rel+".nebulaext", base); err != nil {
			return err
		}
		if err := os.Symlink(rel+".minisig", base+".minisig"); err != nil {
			return err
		}
		if err := writeAtomic(base+".attest", []byte(x.att)); err != nil {
			return err
		}
	}
	return nil
}

// swap points `current` at the directory of the serial, atomically, and removes trees older than the last three. It is serialized and
// monotonic (R92-01): a swap of a serial lower than the one `current` already serves does nothing, so a slow earlier operation cannot put
// an older, validly signed index (one without a later revocation) back in place.
func (s *Service) swap(tn string, serial int64) error {
	s.swapMu.Lock()
	defer s.swapMu.Unlock()
	root := s.root(tn)
	if dest, err := os.Readlink(filepath.Join(root, "current")); err == nil {
		var have int64
		if _, err := fmt.Sscanf(dest, "v%d", &have); err == nil && have > serial {
			return nil
		}
	}
	target := fmt.Sprintf("v%d", serial)
	if _, err := os.Stat(filepath.Join(root, target, "index.json")); err != nil {
		return apierr.New(500, "tree_missing", "the tree for serial "+fmtInt(serial)+" is missing", "")
	}
	tmp := filepath.Join(root, ".current.new")
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(root, "current")); err != nil {
		return err
	}
	ents, _ := os.ReadDir(root)
	var vs []int64
	for _, e := range ents {
		var n int64
		if strings.HasPrefix(e.Name(), "v") {
			if _, err := fmt.Sscanf(e.Name(), "v%d", &n); err == nil {
				vs = append(vs, n)
			}
		}
	}
	sort.Slice(vs, func(i, j int) bool { return vs[i] < vs[j] })
	for len(vs) > 3 {
		_ = os.RemoveAll(filepath.Join(root, fmt.Sprintf("v%d", vs[0])))
		vs = vs[1:]
	}
	return nil
}

// TreeDir is the directory a read only route (X45.2c) or a mirror serves: it holds index.json, index.json.minisig and the packages of the
// current serial. Empty until something was published.
func (s *Service) TreeDir(tn string) string { return filepath.Join(s.root(tn), "current") }

// cut builds the next index (serial = last signed serial + 1) from the published state, has the signer sign it, lays out its directory and records
// the serial. It runs in the caller's transaction; nothing is served until swap.
func (s *Service) cut(ctx context.Context, tx *sql.Tx, tn string, now int64) (int64, error) {
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO tree_state(tenant,serial,signed_serial,updated_at) VALUES(?,0,0,?)`, tn, now); err != nil {
		return 0, err
	}
	var prev int64
	if err := tx.QueryRowContext(ctx, `SELECT signed_serial FROM tree_state WHERE tenant=?`, tn).Scan(&prev); err != nil {
		return 0, err
	}
	serial := prev + 1
	body, err := s.buildIndex(ctx, tx, tn, serial)
	if err != nil {
		return 0, err
	}
	sig, err := s.sgn.signIndex(ctx, tx, tn, body)
	if err != nil {
		return 0, err
	}
	if err := s.writeVersionDir(ctx, tx, tn, serial, body, sig); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tree_state SET serial=?, updated_at=? WHERE tenant=?`, serial, now, tn); err != nil {
		return 0, err
	}
	return serial, nil
}
