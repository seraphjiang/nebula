package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"io"
	"log/slog"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
)

// R171-01: an extension the catalog would not keep (Scan found its manifest invalid or its title taken, or a first-party extension installed later took
// the title) is never dropped silently: every workspace's administrators get the inbox notice store.extension_not_loaded, once per extension (the
// key makes a repeat after a restart one row, and a different drop of the same id its own row). The notice names the extension id only; the reason stays in the log.
const droppedNoticeTemplate = "store.extension_not_loaded"

// idLongNoticeTemplate is the notice for an extension that loads although its id is longer than a new install may have (R177-02b).
const idLongNoticeTemplate = "store.extension_id_long"

func init() {
	RegisterServeModule(ServeModule{Name: "zdropped", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if env.Cat == nil || env.Services == nil || env.Services.Audit == nil {
				return httpapi.Module{}, nil, nil
			}
			log := env.Log
			if log == nil {
				log = slog.Default()
			}
			al := env.Services.Audit
			ctx, cancel := context.WithCancel(context.Background())
			r := &dropNotices{
				tenants: func(c context.Context) []string { return al.Tenants(c) },
				ready:   func() bool { return currentNotify != nil },
				notice: func(c context.Context, tn, key, tmpl string, vars map[string]any) {
					if currentNotify != nil {
						currentNotify.Notice(c, tn, key, tmpl, vars, "", true)
					}
				},
				log: log, wait: 500 * time.Millisecond, giveUp: 5 * time.Minute,
			}
			for _, d := range append(env.Cat.Dropped(), wasmDrops...) {
				r.start(ctx, d)
			}
			env.Cat.OnDrop(func(d manifest.Dropped) {
				log.Warn("extension dropped", "id", d.ID, "reason", d.Reason)
				r.start(ctx, d)
			})
			return httpapi.Module{}, closerFunc(func() error { cancel(); r.wait2(); return nil }), nil
		}
	}})
}

type dropNotices struct {
	tenants func(context.Context) []string
	ready   func() bool
	notice  func(ctx context.Context, tn, key, tmpl string, vars map[string]any)
	log     *slog.Logger
	wait    time.Duration
	giveUp  time.Duration

	mu     sync.Mutex
	wg     sync.WaitGroup
	closed bool
}

// start raises one drop in the background. After the closer ran it does nothing (R172-05: Add never races with Wait).
func (r *dropNotices) start(ctx context.Context, d manifest.Dropped) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.wg.Add(1)
	go func() { defer r.wg.Done(); r.raise(ctx, d) }()
}

func (r *dropNotices) wait2() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.wg.Wait()
}

// raise waits for the notification service (it starts after the catalog is scanned) and then writes the notice for the workspaces that ran the extension
// (R172-03): the listed tenants; every workspace for an entry of the server's own extension directory; nobody for one no workspace ran (log only).
// A duplicate id says nothing: the other copy loaded, so nothing is missing.
func (r *dropNotices) raise(ctx context.Context, d manifest.Dropped) {
	if d.Duplicate || (!d.Local && len(d.Tenants) == 0) {
		return
	}
	deadline := time.Now().Add(r.giveUp)
	for !r.ready() {
		if time.Now().After(deadline) {
			r.log.Error("extension dropped and no notice could be raised: the notification service did not start", "id", d.ID)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(r.wait):
		}
	}
	id := noticeExtID(d.ID)
	suffix := dropKey(d) // a different drop of the same id is a different notice (R172-03), the same drop after a restart is the same one (R173-02)
	tns := d.Tenants
	if d.Local {
		tns = r.tenants(ctx)
	}
	for _, tn := range tns {
		if tn == audit.SystemTenant {
			continue
		}
		tmpl := droppedNoticeTemplate
		if d.Loaded {
			tmpl = idLongNoticeTemplate // the extension runs; the notice says only that its id is over the limit
		}
		r.notice(ctx, tn, "ext-dropped:"+tn+":"+id+":"+suffix, tmpl, map[string]any{"extension": id, "link": "/admin/extensions"})
	}
}

// dropKey is the stable part of a notice key: the extension id, the version, the fixed category of the problem and, when the manifest had no readable id,
// the directory's own name (which is only hashed, never shown). The reason text is not in it: the schema validator words one problem several ways.
func dropKey(d manifest.Dropped) string {
	where := ""
	if d.ID == "" {
		where = filepath.Base(d.Dir)
	}
	sum := sha256.Sum256([]byte(d.ID + "\x00" + d.Version + "\x00" + d.Category + "\x00" + where + "\x00" + reasonClass(d)))
	return hex.EncodeToString(sum[:4])
}

var (
	reasonPath   = regexp.MustCompile(`contributes\.[A-Za-z]+\[\d+\]\.[A-Za-z]+`)
	reasonQuoted = regexp.MustCompile(`"[^"]{1,80}"`)
)

// reasonClass is the part of the reason that names WHAT was refused, for the categories whose error has one cause (name, title, route): the manifest path
// it points at and the quoted values it names, sorted. A second, different title taken after the first (R174-04) is then its own notice. The categories whose
// text lists several findings in map order (schema, manifest, package) have no class: their key stays the category (R173-02).
func reasonClass(d manifest.Dropped) string {
	switch d.Category {
	case "name", "title", "route":
	default:
		return ""
	}
	parts := append(reasonPath.FindAllString(d.Reason, 2), reasonQuoted.FindAllString(d.Reason, 4)...)
	sort.Strings(parts)
	return strings.Join(parts, "\x01")
}

// noticeExtID keeps an extension id to what a notice variable accepts; no id (a manifest that could not be read) is a fixed phrase, never a directory name.
func noticeExtID(s string) string {
	if s == "" {
		return "an extension directory"
	}
	var b strings.Builder
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_' {
			b.WriteRune(c)
		} else {
			b.WriteByte('?')
		}
	}
	out := b.String()
	if len(out) > 60 { // R179-01: a long id is shortened with "..." so the text says it is cut; the notice variable takes 80
		out = out[:60] + "..."
	}
	return out
}
