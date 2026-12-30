// Package extscan runs the static security scan (core/secscan) at extension admission and keeps the result with the
// extension record (X29.3).
//
// Admission happens in every path that brings code into a tenant: install from the local catalog, install and update
// from a registry or an upload, and the upload review itself. A finding of severity high or critical that no
// allowlist entry covers refuses the package (mode enforce); medium findings are admitted and shown to the admin in the
// approval data. The result (counts, the top findings, the rules version, the time) is stored per tenant, extension,
// version and digest and returned as `security` by GET /v1/extensions/{id} and the version views. When the rules
// change (secscan.RulesVersion), the stored result of an installed version is replaced by a fresh scan of its files the
// next time it is read, and an installed version that now fails is flagged in the audit log.
package extscan

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/secscan"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// Modes of the scan gate (config extensions.scan.mode).
const (
	ModeEnforce = "enforce" // high and critical findings refuse the package
	ModeWarn    = "warn"    // everything is admitted, findings are shown and audited
	ModeOff     = "off"     // no scan (the result says so)
)

const maxFindings = 40

// Finding is the compact form stored and returned. Snippets are kept short; secret findings are already masked.
type Finding struct {
	Rule     string `json:"rule"`
	Severity string `json:"severity"`
	File     string `json:"file"`
	Line     int    `json:"line,omitempty"`
	Message  string `json:"message"`
	Snippet  string `json:"snippet,omitempty"`
	Fix      string `json:"fix,omitempty"`
}

// Summary is the stored and returned scan result (schema SecurityScan in api/openapi.yaml).
type Summary struct {
	Status       string         `json:"status"` // pass | warn | fail | skipped
	RulesVersion string         `json:"rulesVersion"`
	ScannedAt    time.Time      `json:"scannedAt"`
	Mode         string         `json:"mode"`
	Counts       map[string]int `json:"counts"`
	Allowlisted  int            `json:"allowlisted"`
	Findings     []Finding      `json:"findings"`
	Truncated    bool           `json:"truncated,omitempty"`
}

// Config configures the service.
type Config struct {
	DBDir string
	Mode  string // default enforce
	// Allowlist is the operator's allowlist (config extensions.scan.allowlist). Entries carry a justification and the sha256
	// digest of the one package they were reviewed for (Allowlist.RequireDigests): the extension id and the paths of a
	// package are chosen by its author, so an entry that does not pin the bytes could be claimed by any package.
	Allowlist *secscan.Allowlist
	// Audit records scan events (optional).
	Audit func(ctx context.Context, action, target, outcome string, detail map[string]any)
	// Ceilings are the host's upper bounds for server.limits (wasm.max_*, R143-04); zero values take the defaults. A package above them is
	// refused at admission whatever the scan mode, with a message that names the limit and the operator setting.
	Ceilings manifest.ServerCeilings
	Log      func(msg string, args ...any)
	Now      func() time.Time
}

// Service stores scan results and gates admission.
type Service struct {
	cfg  Config
	db   *sql.DB
	mu   sync.Mutex // one rescan at a time
	mode string
}

var migrations = []string{`
CREATE TABLE scans (
  tenant TEXT NOT NULL, ext_id TEXT NOT NULL, version TEXT NOT NULL, digest TEXT NOT NULL,
  rules_version TEXT NOT NULL, status TEXT NOT NULL, scanned_at TEXT NOT NULL, summary TEXT NOT NULL,
  PRIMARY KEY (tenant, ext_id, version, digest));
`}

// Open opens the store.
func Open(cfg Config) (*Service, error) {
	switch cfg.Mode {
	case "":
		cfg.Mode = ModeEnforce
	case ModeEnforce, ModeWarn, ModeOff:
	default:
		return nil, fmt.Errorf("extscan: mode must be enforce, warn or off, not %q", cfg.Mode)
	}
	if cfg.Allowlist != nil {
		if err := cfg.Allowlist.RequireDigests(); err != nil {
			return nil, fmt.Errorf("extscan: %w", err)
		}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = func(string, ...any) {}
	}
	db, err := store.OpenModuleDB(cfg.DBDir, "extscan", migrations)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg, db: db, mode: cfg.Mode}, nil
}

func (s *Service) Close() error { return s.db.Close() }

// Mode reports the gate mode.
func (s *Service) Mode() string { return s.mode }

// checkCeilings reads server.limits of the package's manifest and refuses values above the host ceilings.
func (s *Service) checkCeilings(in Input) error {
	raw, ok := in.Files["nebula.json"]
	if !ok {
		return nil
	}
	var m struct {
		Server *manifest.Server `json:"server"`
	}
	if json.Unmarshal(raw, &m) != nil || m.Server == nil {
		return nil // an unreadable manifest is the manifest validator's to refuse, not this check's
	}
	return s.cfg.Ceilings.Check(in.ID, m.Server)
}

// Input is one package to admit.
type Input struct {
	ID, Version, Digest string
	Files               map[string][]byte
	// FirstParty is true for the operator's own catalog directory: the allowlist compiled into the binary (first-party
	// extensions) applies too. Uploads and registry packages never get it.
	FirstParty bool
}

func (s *Service) options(in Input) secscan.Options {
	al := s.cfg.Allowlist
	if in.FirstParty {
		al = secscan.DefaultAllowlist().Merge(al)
	}
	return secscan.Options{Allowlist: al, Digest: in.Digest, Now: s.cfg.Now}
}

func (s *Service) summarize(rep *secscan.Report) Summary {
	sum := Summary{Status: "pass", RulesVersion: rep.RulesVersion, ScannedAt: s.cfg.Now().UTC(), Mode: s.mode, Counts: rep.Counts(), Findings: []Finding{}}
	for _, f := range rep.Findings {
		if f.Allowlisted {
			sum.Allowlisted++
			continue
		}
		if f.Severity < secscan.Low {
			continue
		}
		if len(sum.Findings) >= maxFindings {
			sum.Truncated = true
			continue
		}
		sum.Findings = append(sum.Findings, Finding{Rule: f.Rule, Severity: f.Severity.String(), File: f.File, Line: f.Line, Message: f.Message, Snippet: f.Snippet, Fix: f.Fix})
	}
	switch m := rep.Max(); {
	case m >= secscan.High:
		sum.Status = "fail"
	case m == secscan.Medium:
		sum.Status = "warn"
	}
	return sum
}

// Scan runs the scan without deciding anything.
func (s *Service) Scan(in Input) Summary {
	if s.mode == ModeOff {
		return Summary{Status: "skipped", RulesVersion: secscan.RulesVersion(), ScannedAt: s.cfg.Now().UTC(), Mode: s.mode, Counts: map[string]int{}, Findings: []Finding{}}
	}
	return s.summarize(secscan.ScanExtensionFiles(in.ID+"@"+in.Version, in.ID, in.Files, s.options(in)))
}

// Admit scans a package and, in enforce mode, refuses it when it has an active finding of severity high or above.
// The summary is returned either way (nil error: admitted). It stores nothing: Record does, once the install is real.
func (s *Service) Admit(ctx context.Context, in Input) (Summary, error) {
	if err := s.checkCeilings(in); err != nil {
		s.audit(ctx, "extension.limits.refused", in.ID+"@"+in.Version, "denied", map[string]any{"reason": err.Error()})
		return Summary{Status: "skipped", Mode: s.mode}, apierr.Validation(err.Error(), "Server limits above the host ceiling are refused, never clamped. `nebula config` shows wasm.max_memory_mb, wasm.max_timeout, wasm.max_concurrent and wasm.max_response_kb.",
			apierr.Detail{Path: "nebula.json/server/limits", Issue: "above the host ceiling"})
	}
	sum := s.Scan(in)
	if sum.Status == "fail" && s.mode == ModeEnforce {
		blocking := []string{}
		for _, f := range sum.Findings {
			if f.Severity == "high" || f.Severity == "critical" {
				at := f.File
				if f.Line > 0 {
					at = fmt.Sprintf("%s:%d", f.File, f.Line)
				}
				blocking = append(blocking, f.Rule+" in "+at)
				if len(blocking) == 5 {
					break
				}
			}
		}
		s.audit(ctx, "extension.scan.block", in.ID+"@"+in.Version, "denied", map[string]any{"counts": sum.Counts, "rulesVersion": sum.RulesVersion, "findings": blocking})
		return sum, apierr.Forbidden("security_scan_blocked",
			fmt.Sprintf("%s@%s was refused by the security scan: %d high or critical finding(s), for example %s", in.ID, in.Version, sum.Counts["high"]+sum.Counts["critical"], strings.Join(blocking, "; ")),
			"Fix the findings and publish a new version, or ask the operator to allowlist a reviewed finding with a justification (docs/SECURITY-SCANNING.md). `nebula ext scan <dir>` shows the full report.")
	}
	if sum.Status == "fail" || sum.Status == "warn" {
		s.audit(ctx, "extension.scan.warn", in.ID+"@"+in.Version, "success", map[string]any{"counts": sum.Counts, "rulesVersion": sum.RulesVersion, "mode": s.mode})
	}
	return sum, nil
}

func (s *Service) audit(ctx context.Context, action, target, outcome string, d map[string]any) {
	if s.cfg.Audit != nil {
		s.cfg.Audit(ctx, action, target, outcome, d)
	}
}

// Record stores the result for the caller's tenant.
func (s *Service) Record(ctx context.Context, id, version, digest string, sum Summary) error {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return err
	}
	b, err := json.Marshal(sum)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO scans (tenant, ext_id, version, digest, rules_version, status, scanned_at, summary) VALUES (?,?,?,?,?,?,?,?)
		ON CONFLICT(tenant, ext_id, version, digest) DO UPDATE SET rules_version = excluded.rules_version, status = excluded.status, scanned_at = excluded.scanned_at, summary = excluded.summary`,
		tn, id, version, digest, sum.RulesVersion, sum.Status, sum.ScannedAt.Format(time.RFC3339Nano), string(b))
	return err
}

// Delete forgets the results of an extension in the caller's tenant (uninstall).
func (s *Service) Delete(ctx context.Context, id string) {
	if tn, err := tenant.ID(ctx); err == nil {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM scans WHERE tenant = ? AND ext_id = ?`, tn, id)
	}
}

// Forget removes the results of an extension of one tenant (the uninstall hook gives the tenant id, not a context).
func (s *Service) Forget(tenantID, id string) {
	_, _ = s.db.Exec(`DELETE FROM scans WHERE tenant = ? AND ext_id = ?`, tenantID, id)
}

// Get returns the stored result of one version in the caller's tenant.
func (s *Service) Get(ctx context.Context, id, version, digest string) (*Summary, bool) {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return nil, false
	}
	var raw string
	q := `SELECT summary FROM scans WHERE tenant = ? AND ext_id = ? AND version = ?`
	args := []any{tn, id, version}
	if digest != "" {
		q += ` AND digest = ?`
		args = append(args, digest)
	}
	q += ` ORDER BY scanned_at DESC LIMIT 1`
	if err := s.db.QueryRowContext(ctx, q, args...).Scan(&raw); err != nil {
		return nil, false
	}
	var sum Summary
	if json.Unmarshal([]byte(raw), &sum) != nil {
		return nil, false
	}
	return &sum, true
}

// Current is what the views return: the stored result, scanned again from load() when the rules changed since it was
// stored or when nothing was stored (an extension installed before scanning existed). load may be nil (then only a
// stored result is returned). A rescan never changes enabled or approved state: it flags (audit event and status) and
// the admin decides. A failing rescan keeps the old result.
func (s *Service) Current(ctx context.Context, id, version, digest string, firstParty bool, load func() (map[string][]byte, error)) *Summary {
	if s == nil || s.mode == ModeOff {
		return nil
	}
	old, ok := s.Get(ctx, id, version, digest)
	if ok && old.RulesVersion == secscan.RulesVersion() {
		return old
	}
	if load == nil {
		return old
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if again, ok := s.Get(ctx, id, version, digest); ok && again.RulesVersion == secscan.RulesVersion() {
		return again
	}
	files, err := load()
	if err != nil {
		s.cfg.Log("extscan: rescan could not read files", "id", id, "version", version, "err", err.Error())
		return old
	}
	sum := s.Scan(Input{ID: id, Version: version, Digest: digest, Files: files, FirstParty: firstParty})
	if err := s.Record(ctx, id, version, digest, sum); err != nil {
		s.cfg.Log("extscan: storing a rescan failed", "id", id, "err", err.Error())
	}
	oldStatus := "none"
	if ok {
		oldStatus = old.Status
	}
	s.audit(ctx, "extension.scan.rescan", id+"@"+version, "success", map[string]any{"from": oldStatus, "to": sum.Status, "rulesVersion": sum.RulesVersion, "counts": sum.Counts})
	if sum.Status == "fail" {
		s.audit(ctx, "extension.scan.flagged", id+"@"+version, "denied", map[string]any{"counts": sum.Counts, "rulesVersion": sum.RulesVersion})
	}
	return &sum
}

// LoadDir reads an extension directory into the map the scanner takes. It skips source trees and dependency folders
// (they are not served) and, for the operator's own catalog only (skipDevFiles), test directories and spec files and files beyond the scan size limits are listed with nil content so the scanner reports them.
func LoadDir(dir string, skipDevFiles bool) (map[string][]byte, error) {
	files := map[string][]byte{}
	const maxFile = 8 << 20
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git":
				return fs.SkipDir
			case "test", "tests", "__tests__", "fixtures":
				if skipDevFiles {
					return fs.SkipDir
				}
			case "src":
				if filepath.Base(filepath.Dir(p)) == "web" || filepath.Base(filepath.Dir(p)) == "server" {
					return fs.SkipDir
				}
			}
			return nil
		}
		if skipDevFiles && (strings.Contains(d.Name(), ".spec.") || strings.Contains(d.Name(), ".test.")) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil // extracted packages hold regular files only; anything else is not served
		}
		if info.Size() > maxFile {
			files[rel] = make([]byte, maxFile+1)
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[rel] = b
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return files, err
}

// Names lists the sorted file names (tests).
func Names(files map[string][]byte) []string {
	out := make([]string, 0, len(files))
	for n := range files {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
