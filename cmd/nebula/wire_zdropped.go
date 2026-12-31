package main

import (
	"context"
	"flag"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
)

// R171-01: an extension the catalog would not keep (Scan found its manifest invalid or its title taken, or a first-party extension installed later took
// the title) is never dropped silently: every workspace's administrators get the inbox notice store.extension_not_loaded, once per extension (the
// key makes a repeat after a restart one row). The notice names the extension id only; the reason stays in the log.
const droppedNoticeTemplate = "store.extension_not_loaded"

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
			var wg sync.WaitGroup
			r := &dropNotices{
				tenants: func(c context.Context) []string { return al.Tenants(c) },
				ready:   func() bool { return currentNotify != nil },
				notice: func(c context.Context, tn, key string, vars map[string]any) {
					if currentNotify != nil {
						currentNotify.Notice(c, tn, key, droppedNoticeTemplate, vars, "", true)
					}
				},
				log: log, wait: 500 * time.Millisecond, giveUp: 5 * time.Minute,
			}
			raise := func(d manifest.Dropped) {
				wg.Add(1)
				go func() { defer wg.Done(); r.raise(ctx, d) }()
			}
			for _, d := range env.Cat.Dropped() {
				raise(d)
			}
			env.Cat.OnDrop(func(d manifest.Dropped) {
				log.Warn("extension dropped", "id", d.ID, "reason", d.Reason)
				raise(d)
			})
			return httpapi.Module{}, closerFunc(func() error { cancel(); wg.Wait(); return nil }), nil
		}
	}})
}

type dropNotices struct {
	tenants func(context.Context) []string
	ready   func() bool
	notice  func(ctx context.Context, tn, key string, vars map[string]any)
	log     *slog.Logger
	wait    time.Duration
	giveUp  time.Duration
}

// raise waits for the notification service (it starts after the catalog is scanned) and then writes one notice per workspace.
func (r *dropNotices) raise(ctx context.Context, d manifest.Dropped) {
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
	for _, tn := range r.tenants(ctx) {
		if tn == audit.SystemTenant {
			continue
		}
		r.notice(ctx, tn, "ext-dropped:"+tn+":"+id, map[string]any{"extension": id, "link": "/admin/extensions"})
	}
}

// noticeExtID keeps an extension id or directory name to what a notice variable accepts.
func noticeExtID(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_' {
			b.WriteRune(c)
		} else {
			b.WriteByte('?')
		}
	}
	out := b.String()
	if len(out) > 80 {
		out = out[:80]
	}
	return out
}
