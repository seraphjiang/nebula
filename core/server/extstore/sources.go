package extstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/extscan"
	"net/http"
	"sort"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/semver"
	"nebula.dev/nebula/core/server/tenant"
)

// ---- tenant scoped source configuration (extsrc.ConfigStore) ----

func (s *Service) ListTenantSources(ctx context.Context, tn string) ([]extsrc.Config, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, type, settings, created_by, created_at FROM sources WHERE tenant = ? ORDER BY name`, tn)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []extsrc.Config
	for rows.Next() {
		var c extsrc.Config
		var settings, at string
		if err := rows.Scan(&c.Name, &c.Type, &settings, &c.CreatedBy, &at); err != nil {
			return nil, err
		}
		c.Scope, c.Settings = extsrc.ScopeTenant, json.RawMessage(settings)
		c.CreatedAt, _ = time.Parse(time.RFC3339Nano, at)
		out = append(out, c)
	}
	return out, rows.Err()
}

// TenantSourceNameUsed says whether any tenant has a source of this name (extsrc.TenantNameChecker, R45-03).
func (s *Service) TenantSourceNameUsed(ctx context.Context, name string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sources WHERE name = ?`, name).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// ---- registry administration ----

type RegistryInfo struct {
	Name      string          `json:"name"`
	Type      string          `json:"type"`
	Scope     string          `json:"scope"`
	Default   bool            `json:"default"`
	Settings  json.RawMessage `json:"settings,omitempty"`
	CreatedBy string          `json:"createdBy,omitempty"`
	CreatedAt *time.Time      `json:"createdAt,omitempty"`
}

type RegistryCheck struct {
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	Extensions int    `json:"extensions"`
}

type AddRegistryRequest struct {
	Name     string          `json:"name"`
	Type     string          `json:"type"`
	Settings json.RawMessage `json:"settings"`
}

type AddRegistryResult struct {
	Registry RegistryInfo  `json:"registry"`
	Check    RegistryCheck `json:"check"`
}

type RegistryType struct {
	ID           string          `json:"id"`
	Title        string          `json:"title"`
	Description  string          `json:"description"`
	Schema       json.RawMessage `json:"schema"`
	PlatformOnly bool            `json:"platformOnly"`
}

func (s *Service) RegistryTypes(ctx context.Context) ([]RegistryType, error) {
	if _, err := admin(ctx); err != nil {
		return nil, err
	}
	out := []RegistryType{}
	for _, t := range extsrc.SourceTypes() {
		out = append(out, RegistryType{ID: t.ID, Title: t.Title, Description: t.Description, Schema: t.Schema, PlatformOnly: t.Platform})
	}
	return out, nil
}

// ListRegistries returns the sources the tenant can install from: its own upload source, the operator's registries
// (platform) and the ones its admins added. Settings are shown for tenant registries only.
func (s *Service) ListRegistries(ctx context.Context) ([]RegistryInfo, error) {
	if _, err := admin(ctx); err != nil {
		return nil, err
	}
	return s.registries(ctx)
}

func (s *Service) registries(ctx context.Context) ([]RegistryInfo, error) {
	p, _ := tenant.PrincipalFrom(ctx)
	out := []RegistryInfo{}
	names, err := s.mgr.Names(ctx)
	if err != nil {
		return nil, err
	}
	cfgs, err := s.ListTenantSources(ctx, p.TenantID)
	if err != nil {
		return nil, err
	}
	byName := map[string]extsrc.Config{}
	for _, c := range cfgs {
		byName[c.Name] = c
	}
	def, hasDef := s.mgr.Default()
	for _, n := range names {
		ri := RegistryInfo{Name: n.Name, Type: n.Type, Scope: string(n.Scope), Default: hasDef && def.Name() == n.Name}
		if c, ok := byName[n.Name]; ok && n.Scope == extsrc.ScopeTenant {
			ri.Settings, ri.CreatedBy = c.Settings, c.CreatedBy
			at := c.CreatedAt
			ri.CreatedAt = &at
		}
		out = append(out, ri)
	}
	return out, nil
}

// AddRegistry registers a tenant scoped registry. Settings are validated against the type's schema; credentials are
// only ever a secretRef into the tenant's vault. Platform registries come from the operator's configuration, never
// from this API. The new registry is probed once and the result is returned, but an unreachable registry is still added.
func (s *Service) AddRegistry(ctx context.Context, req AddRegistryRequest, dry bool) (AddRegistryResult, error) {
	p, err := s.adminAudited(ctx, "registry.add", req.Name)
	if err != nil {
		return AddRegistryResult{}, err
	}
	var res AddRegistryResult
	err = func() error {
		if s.cfg.TenantRegistriesDisabled {
			return apierr.Forbidden("tenant_registries_disabled", "tenant registries are turned off on this server", "An operator can enable them with the config key extensions.registries.tenant_enabled.")
		}
		if len(req.Settings) == 0 {
			req.Settings = json.RawMessage(`{}`)
		}
		c := extsrc.Config{Name: req.Name, Type: req.Type, Scope: extsrc.ScopeTenant, Settings: req.Settings}
		if err := s.mgr.Validate(ctx, c); err != nil {
			switch {
			case errors.Is(err, extsrc.ErrConflict):
				return apierr.Conflict("registry_name_taken", err.Error(), "Pick another name.")
			}
			return apierr.Validation(err.Error(), "List the registry types and their settings schemas with listRegistryTypes.")
		}
		cfgs, err := s.ListTenantSources(ctx, p.TenantID)
		if err != nil {
			return err
		}
		for _, x := range cfgs {
			if x.Name == req.Name {
				return apierr.Conflict("registry_name_taken", "registry "+req.Name+" already exists", "Remove it first, or pick another name.")
			}
		}
		if len(cfgs) >= 32 {
			return apierr.Conflict("too_many_registries", "a tenant can have at most 32 registries", "Remove one first.")
		}
		now := s.now().UTC()
		res.Registry = RegistryInfo{Name: req.Name, Type: req.Type, Scope: string(extsrc.ScopeTenant), Settings: req.Settings, CreatedBy: p.UserID, CreatedAt: &now}
		if !dry {
			if _, err := s.db.ExecContext(ctx, `INSERT INTO sources (tenant, name, type, settings, created_by, created_at) VALUES (?,?,?,?,?,?)`,
				p.TenantID, req.Name, req.Type, string(req.Settings), p.UserID, now.Format(time.RFC3339Nano)); err != nil {
				return err
			}
		}
		res.Check = s.probe(ctx, c, dry)
		return nil
	}()
	if dry {
		return res, err
	}
	s.dropSearchCache(p.TenantID)
	return res, s.record(ctx, "registry.add", req.Name, err, map[string]any{"type": req.Type, "settings": json.RawMessage(redactedSettings(req.Settings))})
}

// redactedSettings keeps the audit row free of anything that looks like a credential. The schema forbids credential
// fields, so this is belt and braces for types registered by future extensions.
func redactedSettings(raw json.RawMessage) []byte {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return []byte(`{}`)
	}
	for k := range m {
		l := strings.ToLower(k)
		if strings.Contains(l, "secret") || strings.Contains(l, "password") || strings.Contains(l, "token") || strings.Contains(l, "key") && l != "credentialsref" {
			m[k] = "(redacted)"
		}
	}
	b, _ := json.Marshal(m)
	return b
}

func (s *Service) probe(ctx context.Context, c extsrc.Config, dry bool) RegistryCheck {
	env := s.mgr.Env()
	env.Scope = c.Scope
	if p, ok := tenant.PrincipalFrom(ctx); ok {
		env.Tenant = p.TenantID
	}
	src, err := extsrc.NewSource(env, c.Type, c.Name, c.Settings)
	if err != nil {
		return RegistryCheck{Error: err.Error()}
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ms, err := src.List(cctx, extsrc.Query{})
	if err != nil {
		return RegistryCheck{Error: scrub(err)}
	}
	return RegistryCheck{OK: true, Extensions: len(ms)}
}

func scrub(err error) string {
	m := err.Error()
	if len(m) > 300 {
		m = m[:300]
	}
	return m
}

// RemoveRegistry deletes a tenant registry. Extensions installed from it keep running (their packages are in the
// package store); updates from it stop until the registry is added again. Platform registries cannot be removed here.
func (s *Service) RemoveRegistry(ctx context.Context, name string, dry bool) error {
	p, err := s.adminAudited(ctx, "registry.remove", name)
	if err != nil {
		return err
	}
	err = func() error {
		if name == extsrc.UploadName {
			return apierr.Conflict("registry_builtin", "the upload registry is part of the server and cannot be removed", "")
		}
		var one int
		qerr := s.db.QueryRowContext(ctx, `SELECT 1 FROM sources WHERE tenant = ? AND name = ?`, p.TenantID, name).Scan(&one)
		if errors.Is(qerr, sql.ErrNoRows) {
			for _, ps := range s.mgr.Platform() {
				if ps.Name() == name {
					return apierr.Conflict("registry_platform", "registry "+name+" is configured by the operator", "Platform registries are changed in the server configuration (extensions.sources, --registry).")
				}
			}
			return apierr.NotFound("registry "+name+" does not exist", "")
		} else if qerr != nil {
			return qerr
		}
		if dry {
			return nil
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM sources WHERE tenant = ? AND name = ?`, p.TenantID, name); err != nil {
			return err
		}
		if sec := s.secrets(); sec != nil {
			_ = sec.Delete(ctx, extsrc.VaultName(name)) // absent is fine
		}
		return nil
	}()
	if dry {
		return err
	}
	s.dropSearchCache(p.TenantID)
	return s.record(ctx, "registry.remove", name, err, nil)
}

// adminAudited is admin() that also writes a denied audit row for an authenticated non-admin.
func (s *Service) adminAudited(ctx context.Context, action, target string) (tenant.Principal, error) {
	p, err := admin(ctx)
	if err != nil {
		var ae *apierr.Error
		if _, ok := tenant.PrincipalFrom(ctx); ok && errors.As(err, &ae) && ae.Status == http.StatusForbidden {
			_ = s.record(ctx, action, target, err, nil)
		}
		return p, err
	}
	return p, nil
}

// ListRegistryExtensions lists what one registry offers, with versions and permissions, for the install dialog.
func (s *Service) ListRegistryExtensions(ctx context.Context, name, q string) ([]extsrc.Meta, error) {
	if _, err := admin(ctx); err != nil {
		return nil, err
	}
	src, err := s.src(ctx, name)
	if err != nil {
		return nil, err
	}
	ms, err := src.List(ctx, extsrc.Query{Text: q})
	if err != nil {
		return nil, apierr.Conflict("registry_error", scrub(err), "Check the registry, or retry later.")
	}
	return ms, nil
}

// What the registry search costs (R105-01): all registries are asked at the same time under ONE deadline, each registry's answer is kept for a short time
// per workspace and registry, and a registry offers at most searchPerRegistry entries. One dead registry therefore costs the search at most the deadline,
// once per cache time, and never delays the others' answers (a registry that answered in time is used even when another timed out).
const (
	searchTotal       = 5 * time.Second  // the whole search, however many registries
	searchCacheTTL    = 45 * time.Second // a good answer of one registry for one workspace and one text
	searchFailTTL     = 15 * time.Second // a failed or timed out registry is not asked again at once
	searchPerRegistry = 200              // offers kept per registry
	searchCacheMax    = 512              // entries kept; past it the cache starts over (it holds only answers that are cheap to ask again)
)

type searchEntry struct {
	at     time.Time
	offers []extensions.RegistryOffer
	failed bool
}

// searchList asks one registry for its extensions matching q (a test replaces it).
type searchList func(ctx context.Context, tn, registry, q string) ([]extsrc.Meta, error)

func (s *Service) listRegistryMetas(ctx context.Context, _, name, q string) ([]extsrc.Meta, error) {
	src, err := s.src(ctx, name)
	if err != nil {
		return nil, err
	}
	return src.List(ctx, extsrc.Query{Text: q})
}

// dropSearchCache forgets what the workspace's registries answered; every change of its registries (add, remove, new credentials) calls it.
func (s *Service) dropSearchCache(tn string) {
	s.searchMu.Lock()
	defer s.searchMu.Unlock()
	for k := range s.searchCache {
		if strings.HasPrefix(k, tn+"\x00") {
			delete(s.searchCache, k)
		}
	}
}

// SearchRegistries is what searchStore merges in for an administrator (M2.7): the extensions every registry the tenant can install from offers,
// matching q, with the highest version that is not revoked as the latest and the permissions that version asks for. It needs the same right as
// listRegistries and answers nothing otherwise; an unreachable or failing registry is left out, so one bad registry never fails the search. It reads
// the registry listings only: nothing is downloaded, installed or stored. See searchTotal for what it costs.
func (s *Service) SearchRegistries(ctx context.Context, q string) []extensions.RegistryOffer {
	p, err := admin(ctx)
	if err != nil {
		return nil
	}
	regs, err := s.registries(ctx)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(regs))
	for _, r := range regs {
		names = append(names, r.Name)
	}
	list := s.searchListFn
	if list == nil {
		list = s.listRegistryMetas
	}
	total := s.searchDeadline
	if total <= 0 {
		total = searchTotal
	}
	return s.searchRegistries(ctx, p.TenantID, names, q, list, total)
}

func (s *Service) searchRegistries(ctx context.Context, tn string, names []string, q string, list searchList, total time.Duration) []extensions.RegistryOffer {
	ctx, cancel := context.WithTimeout(ctx, total)
	defer cancel()
	now := s.now()
	type answer struct {
		offers []extensions.RegistryOffer
		failed bool
	}
	results := make([]answer, len(names))
	type reply struct {
		i int
		a answer
	}
	replies := make(chan reply, len(names)) // buffered: a registry that answers after the deadline never blocks
	pending, asked := map[int]bool{}, map[int]bool{}
	for i, name := range names {
		key := tn + "\x00" + name + "\x00" + q
		s.searchMu.Lock()
		e, hit := s.searchCache[key]
		s.searchMu.Unlock()
		if hit {
			ttl := searchCacheTTL
			if e.failed {
				ttl = searchFailTTL
			}
			if now.Sub(e.at) < ttl {
				results[i] = answer{e.offers, e.failed}
				continue
			}
		}
		pending[i], asked[i] = true, true
		go func(i int, name string) {
			ms, err := list(ctx, tn, name, q)
			if err != nil {
				replies <- reply{i, answer{failed: true}}
				return
			}
			replies <- reply{i, answer{offers: offersOf(name, ms)}}
		}(i, name)
	}
	take := func(r reply) {
		results[r.i] = r.a
		delete(pending, r.i)
	}
wait:
	for len(pending) > 0 {
		select {
		case r := <-replies:
			take(r)
		case <-ctx.Done():
			break wait
		}
	}
	for { // whatever answered by now is kept, even when the deadline hit while another registry was still stalled
		select {
		case r := <-replies:
			take(r)
			continue
		default:
		}
		break
	}
	for i := range pending { // out of time: these registries are left out
		results[i] = answer{failed: true}
	}
	s.searchMu.Lock()
	for i := range asked { // what was asked now is kept (a failure too, for less time)
		if s.searchCache == nil || len(s.searchCache) >= searchCacheMax {
			s.searchCache = map[string]searchEntry{}
		}
		s.searchCache[tn+"\x00"+names[i]+"\x00"+q] = searchEntry{at: now, offers: results[i].offers, failed: results[i].failed}
	}
	s.searchMu.Unlock()
	var out []extensions.RegistryOffer
	for _, r := range results {
		out = append(out, r.offers...)
	}
	return out
}

// offersOf turns one registry's listing into offers: the highest version that is not revoked is the latest one, an extension with only revoked versions
// is not offered, the list is in id order and cut at searchPerRegistry.
func offersOf(registry string, ms []extsrc.Meta) []extensions.RegistryOffer {
	var out []extensions.RegistryOffer
	for _, m := range ms {
		best := -1
		for i, v := range m.Versions {
			if v.Revoked {
				continue
			}
			if best < 0 || semver.CompareStrings(v.Version, m.Versions[best].Version) > 0 {
				best = i
			}
		}
		if best < 0 {
			continue
		}
		v := m.Versions[best]
		out = append(out, extensions.RegistryOffer{Registry: registry, ID: m.ID, Name: m.Name, Description: m.Description, Publisher: m.Publisher,
			LatestVersion: v.Version, Categories: m.Categories, Permissions: v.Permissions})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > searchPerRegistry {
		out = out[:searchPerRegistry]
	}
	return out
}

// ---- upload ----

type Dependency struct {
	ID       string `json:"id"`
	Range    string `json:"range,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

type UploadReview struct {
	ID               string       `json:"id"`
	Name             string       `json:"name,omitempty"`
	Version          string       `json:"version"`
	Publisher        string       `json:"publisher,omitempty"`
	Description      string       `json:"description,omitempty"`
	Permissions      []string     `json:"permissions"`
	Dependencies     []Dependency `json:"dependencies"`
	Digest           string       `json:"digest"`
	Size             int64        `json:"size"`
	Files            int          `json:"files"`
	Source           string       `json:"source"`
	Signed           bool         `json:"signed"`
	Signer           string       `json:"signer,omitempty"`
	InstalledVersion string       `json:"installedVersion,omitempty"`
	Downgrade        bool         `json:"downgrade"`
	Warnings         []string     `json:"warnings"`
	// Security is the static scan result (X29.3); a package with a high finding is refused before this review exists.
	Security *extscan.Summary `json:"security,omitempty"`
	Stored   bool             `json:"stored"`
}

func (s *Service) uploadLimits() pkg.Limits {
	l := s.cfg.Limits
	if l.MaxTotalSize <= 0 {
		l.MaxTotalSize = 64 << 20 // below the install default (128 MiB): an upload is held in memory while it is checked
	}
	l.MaxArchive = s.cfg.MaxUploadBytes
	if l.MaxArchive <= 0 {
		l.MaxArchive = 32 << 20
	}
	return l
}

// UploadLimit is the largest accepted archive, for the HTTP layer.
func (s *Service) UploadLimit() int64 { return s.uploadLimits().MaxArchive }

func dependenciesOf(raw json.RawMessage) []Dependency {
	var m struct {
		Dependencies json.RawMessage `json:"dependencies"`
	}
	out := []Dependency{}
	if json.Unmarshal(raw, &m) != nil || len(m.Dependencies) == 0 {
		return out
	}
	var obj map[string]string
	if json.Unmarshal(m.Dependencies, &obj) == nil {
		for id, rg := range obj {
			out = append(out, Dependency{ID: id, Range: rg})
		}
		sortDeps(out)
		return out
	}
	var arr []struct {
		ID       string `json:"id"`
		Range    string `json:"range"`
		Version  string `json:"version"`
		Optional bool   `json:"optional"`
	}
	if json.Unmarshal(m.Dependencies, &arr) == nil {
		for _, d := range arr {
			rg := d.Range
			if rg == "" {
				rg = d.Version
			}
			out = append(out, Dependency{ID: d.ID, Range: rg, Optional: d.Optional})
		}
		sortDeps(out)
	}
	return out
}

func sortDeps(d []Dependency) {
	for i := 1; i < len(d); i++ {
		for j := i; j > 0 && d[j].ID < d[j-1].ID; j-- {
			d[j], d[j-1] = d[j-1], d[j]
		}
	}
}

// Upload validates a package an admin sends and, unless dry, keeps it in the tenant's upload registry. It returns the
// review an admin needs before installing: id, version, permissions, dependencies, signature state and what it would
// replace. Installing is a separate step (installRegistryExtension with registry "upload"), which re-verifies
// everything, so an upload can never skip the signature policy, permission grants or revocation checks.
func (s *Service) Upload(ctx context.Context, archive []byte, signature string, dry bool) (UploadReview, error) {
	p, err := s.adminAudited(ctx, "extension.upload", "")
	if err != nil {
		return UploadReview{}, err
	}
	var rev UploadReview
	target := ""
	err = func() error {
		if s.cfg.UploadsDisabled {
			return apierr.Forbidden("uploads_disabled", "package uploads are turned off on this server", "An operator can enable them with the config key extensions.upload.enabled.")
		}
		if len(archive) == 0 {
			return apierr.Validation("no package was sent", "Send the .nebulaext file in the multipart field 'package'.")
		}
		pk, err := pkg.Read(archive, s.uploadLimits())
		if err != nil {
			return apierr.Validation("package rejected: "+err.Error(), "The archive is malformed or violates package limits (nebula ext verify checks a file locally).")
		}
		m := pk.Manifest
		target = m.ID + "@" + m.Version
		if err := extsrc.ValidID(m.ID); err != nil {
			return apierr.Validation("package rejected: "+err.Error(), "")
		}
		if err := extsrc.ValidVersion(m.Version); err != nil {
			return apierr.Validation("package rejected: "+err.Error(), "")
		}
		rev = UploadReview{ID: m.ID, Name: m.Name, Version: m.Version, Publisher: m.Publisher, Description: m.Description,
			Permissions: nzs(m.Permissions), Dependencies: dependenciesOf(m.Raw), Digest: pk.Digest, Size: int64(len(archive)), Files: len(pk.Files),
			Source: extsrc.UploadName, Warnings: []string{}}
		if rv, why := s.isRevoked(m.ID, m.Version); rv {
			return apierr.Forbidden("revoked", target+" is revoked: "+why, "Upload a different version.")
		}
		if err := s.runChecks(ctx, m); err != nil {
			return err
		}
		ring, err := s.keyring(ctx, p.TenantID)
		if err != nil {
			return err
		}
		trust, err := extsrc.VerifySignature(&extsrc.Package{ID: m.ID, Version: m.Version, Archive: archive, Signature: signature}, ring, pkg.SignedComment)
		var te *extsrc.TrustError
		if errors.As(err, &te) {
			return apierr.Forbidden(te.Code, "signature check failed: "+te.Error(), "Trust the publisher's key (addTrustedKey) or upload a properly signed release. A bad signature is never accepted.")
		} else if err != nil {
			return err
		}
		rev.Signed, rev.Signer = trust.Level == extsrc.TrustSigned, trust.Signer
		if err := s.guardIdentity(ctx, p.TenantID, extsrc.UploadName, m.ID, trust.Signer, nil); err != nil {
			return err
		}
		if !rev.Signed {
			if s.cfg.ForbidUnsigned {
				rev.Warnings = append(rev.Warnings, "unsigned: blocked by operator policy (extensions.allow_unsigned is off), it can never be installed on this server; sign it and trust the publisher's key")
			} else if s.allowUnsigned(ctx, p.TenantID) {
				rev.Warnings = append(rev.Warnings, "not signed: installing it needs allowUnsigned and your tenant policy allows that")
			} else {
				rev.Warnings = append(rev.Warnings, "not signed: your tenant policy does not allow unsigned extensions, so it cannot be installed until you trust a publisher key and upload the signature (setStorePolicy, addTrustedKey)")
			}
		}
		rs, err := s.rows(ctx, s.db, p.TenantID, m.ID)
		if err != nil {
			return err
		}
		if act := find(rs, "active"); act != nil {
			rev.InstalledVersion = act.version
			switch c := registry.CompareVersions(m.Version, act.version); {
			case c < 0:
				rev.Downgrade = true
				rev.Warnings = append(rev.Warnings, fmt.Sprintf("older than the installed %s: it cannot be staged as an update (use rollback to return to the previous version)", act.version))
			case c == 0 && act.digest != pk.Digest:
				rev.Warnings = append(rev.Warnings, "same version as installed but different content: versions are immutable, bump the version")
			}
			if act.signer != "" && !rev.Signed {
				rev.Warnings = append(rev.Warnings, "the installed version is signed and this one is not: it will be refused as a signature downgrade")
			}
		}
		if len(rev.Dependencies) > 0 {
			rev.Warnings = append(rev.Warnings, fmt.Sprintf("depends on %d other extension(s): install them first", len(rev.Dependencies)))
		}
		if s.cfg.Scanner != nil && s.cfg.Scanner.Mode() != extscan.ModeOff {
			sum, err := s.cfg.Scanner.Admit(ctx, extscan.Input{ID: m.ID, Version: m.Version, Digest: pk.Digest, Files: pk.Files})
			if err != nil {
				return err // refused at upload: nothing is stored
			}
			rev.Security = &sum
			if sum.Status != "pass" {
				rev.Warnings = append(rev.Warnings, fmt.Sprintf("security scan: %s (%d high or critical, %d medium); read the findings before installing", sum.Status, sum.Counts["high"]+sum.Counts["critical"], sum.Counts["medium"]))
			}
		}
		if dry {
			return nil
		}
		up, err := s.mgr.Uploads(ctx)
		if err != nil {
			return apierr.Conflict("uploads_disabled", err.Error(), "")
		}
		if err := s.makeRoom(ctx, up, p.TenantID, pk.Digest, int64(len(archive))); err != nil {
			return err
		}
		if _, err := up.Put(ctx, archive, signature); err != nil {
			if errors.Is(err, extsrc.ErrConflict) {
				return apierr.Conflict("version_exists", err.Error(), "")
			}
			return err
		}
		rev.Stored = true
		return nil
	}()
	if dry {
		return rev, err
	}
	detail := map[string]any{"digest": rev.Digest, "size": rev.Size, "signed": rev.Signed, "signer": rev.Signer, "warnings": len(rev.Warnings)}
	return rev, s.record(ctx, "extension.upload", target, err, detail)
}

func (s *Service) secrets() extsrc.SecretStore {
	if s.cfg.Secrets == nil {
		return nil
	}
	return s.cfg.Secrets()
}

// SetRegistryCredentials stores the S3 style credentials of a tenant registry in the vault, write only: they are
// never returned, logged or audited (the audit row names the registry and which fields were set). Registry settings
// reference them as credentialsRef "vault:extsrc/<name>".
func (s *Service) SetRegistryCredentials(ctx context.Context, name string, creds map[string]string, dry bool) error {
	p, err := s.adminAudited(ctx, "registry.credentials.set", name)
	if err != nil {
		return err
	}
	err = func() error {
		allowed := map[string]bool{"accessKeyId": true, "secretAccessKey": true, "sessionToken": true}
		var fields []string
		for k, v := range creds {
			if !allowed[k] || v == "" || len(v) > 4096 {
				return apierr.Validation("credentials accept accessKeyId, secretAccessKey and sessionToken as non-empty strings", "")
			}
			fields = append(fields, k)
		}
		if creds["accessKeyId"] == "" || creds["secretAccessKey"] == "" {
			return apierr.Validation("accessKeyId and secretAccessKey are required", "")
		}
		cfgs, err := s.ListTenantSources(ctx, p.TenantID)
		if err != nil {
			return err
		}
		found := false
		for _, c := range cfgs {
			found = found || c.Name == name
		}
		if !found {
			return apierr.NotFound("registry "+name+" does not exist", "Add the registry first, then set its credentials.")
		}
		sec := s.secrets()
		if sec == nil {
			return apierr.Conflict("vault_unavailable", "the credential vault is not available", "")
		}
		if dry {
			return nil
		}
		return sec.Put(ctx, extsrc.VaultName(name), creds)
	}()
	if dry {
		return err
	}
	s.dropSearchCache(p.TenantID)
	return s.record(ctx, "registry.credentials.set", name, err, map[string]any{"fields": len(creds)})
}

// AcquireUpload reserves one of the server wide upload slots; the caller must call release. When all are busy the
// request is refused at once with 429 instead of queueing archives in memory.
func (s *Service) AcquireUpload() (release func(), err error) {
	select {
	case s.upSem <- struct{}{}:
		return func() { <-s.upSem }, nil
	default:
		e := apierr.New(http.StatusTooManyRequests, "too_many_uploads", "too many uploads are being processed", "Retry in a few seconds.")
		e.RetryAfter = 5 * time.Second
		return nil, e
	}
}

// makeRoom enforces the per tenant upload quota. Uploads that no install of this tenant references are pruned,
// oldest version first, until the new package fits; if it still does not, the upload is refused with 413.
func (s *Service) makeRoom(ctx context.Context, up *extsrc.UploadSource, tn, digest string, size int64) error {
	refs, err := up.Refs(ctx)
	if err != nil {
		return err
	}
	for _, r := range refs {
		if r.Digest == digest {
			return nil // the same bytes again: no new storage
		}
	}
	used := func() (int64, int) {
		var b int64
		for _, r := range refs {
			b += r.Size
		}
		return b, len(refs)
	}
	over := func() bool {
		b, n := used()
		return b+size > s.cfg.UploadQuotaBytes || n+1 > s.cfg.UploadQuotaVersions
	}
	if !over() {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT digest FROM versions WHERE tenant = ?`, tn)
	if err != nil {
		return err
	}
	referenced := map[string]bool{}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			rows.Close()
			return err
		}
		referenced[d] = true
	}
	rows.Close()
	sort.SliceStable(refs, func(i, j int) bool { // oldest first: lowest version of each extension
		if refs[i].ID == refs[j].ID {
			return registry.CompareVersions(refs[i].Version, refs[j].Version) < 0
		}
		return refs[i].ID < refs[j].ID
	})
	for i := 0; i < len(refs) && over(); {
		if referenced[refs[i].Digest] {
			i++
			continue
		}
		if err := up.Remove(ctx, refs[i]); err != nil {
			return err
		}
		_ = s.audit.Record(ctx, audit.Entry{Action: "extension.upload.prune", Target: refs[i].ID + "@" + refs[i].Version, Outcome: "ok", Detail: map[string]any{"reason": "quota"}})
		refs = append(refs[:i], refs[i+1:]...)
	}
	if over() {
		b, n := used()
		return apierr.New(http.StatusRequestEntityTooLarge, "upload_quota_exceeded",
			fmt.Sprintf("this tenant's upload registry holds %d versions / %d bytes; adding this package would pass the quota (%d versions, %d bytes) and every kept version is installed", n, b, s.cfg.UploadQuotaVersions, s.cfg.UploadQuotaBytes),
			"Uninstall or update extensions so old uploads are released, or ask the operator to raise extensions.upload.quota_bytes.")
	}
	return nil
}
