package config

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"sort"
	"syscall"
	"time"
)

// Reload re-reads the config file and environment and applies changes to hot-reloadable keys only. The reload is
// all or nothing: if anything is invalid the running configuration is untouched and an error lists the problems.
// Keys that are not hot-reloadable keep their running value and are reported in RestartRequired.
func (c *Config) Reload() (ReloadResult, error) {
	var res ReloadResult
	var fileVals map[string]any
	var stamp fileStamp
	if c.filePath != "" {
		var issues []Issue
		fileVals, stamp, issues = c.readFile(c.filePath)
		if len(issues) > 0 {
			return res, &ValidationError{Issues: dedupe(issues)}
		}
	}
	next, issues := c.layer(fileVals, c.filePath, false)
	if len(issues) > 0 {
		return res, &ValidationError{Issues: dedupe(issues)}
	}
	// A value below the security floor is ignored with an alarm (security.go); it never reaches the running configuration.
	raised := c.ratchet(next, c.securityEnforced())
	var changes []Change
	c.mu.Lock()
	for _, k := range c.reg.Keys() {
		old, nw := c.vals[k.Name], next[k.Name]
		if equal(old.val, nw.val) {
			// Same value, maybe a different layer: keep provenance accurate without notifying.
			if k.Hot {
				c.vals[k.Name] = nw
			}
			continue
		}
		if !k.Hot {
			res.RestartRequired = append(res.RestartRequired, k.Name)
			continue
		}
		c.vals[k.Name] = nw
		res.Applied = append(res.Applied, k.Name)
		changes = append(changes, Change{Key: k.Name, Source: nw.src})
	}
	c.fileMod = stamp
	c.mu.Unlock()
	sort.Strings(res.Applied)
	sort.Strings(res.RestartRequired)
	if raised {
		if err := c.saveFloors(); err != nil {
			return res, err
		}
	}
	c.flushAudit(context.Background())
	c.notify(changes)
	return res, nil
}

// AutoReload reloads on SIGHUP and when the config file changes (polled every interval; 0 means 2s) until ctx ends.
// Results are logged. It starts one goroutine and returns immediately.
func (c *Config) AutoReload(ctx context.Context, log *slog.Logger, interval time.Duration) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		defer signal.Stop(hup)
		t := time.NewTicker(interval)
		defer t.Stop()
		do := func(why string) {
			res, err := c.Reload()
			if err != nil {
				log.Error("config reload rejected, keeping the running configuration", "reason", why, "err", err.Error())
				return
			}
			log.Info("config reloaded", "reason", why, "applied", res.Applied, "restartRequired", res.RestartRequired)
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				do("SIGHUP")
			case <-t.C:
				if c.filePath == "" {
					continue
				}
				if st, err := stampOf(c.filePath); err == nil {
					c.mu.RLock()
					changed := st != c.fileMod
					c.mu.RUnlock()
					if changed {
						do("file changed")
					}
				}
			}
		}
	}()
}

func sortStrings(s []string) { sort.Strings(s) }
