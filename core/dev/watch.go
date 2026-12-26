package dev

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"nebula.dev/nebula/core/dev/graph"
)

type stamp struct {
	mtime int64
	size  int64
}

// Snapshot is the set of watched files with their modification stamps.
type Snapshot map[string]stamp

// Scan walks the tree (skipping node_modules, .git, dist, bin, .nebula) and records every file.
func Scan(root string) (Snapshot, error) {
	s := Snapshot{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil // vanished while scanning
			}
			return err
		}
		if d.IsDir() {
			if p != root && graph.SkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		s[filepath.ToSlash(rel)] = stamp{fi.ModTime().UnixNano(), fi.Size()}
		return nil
	})
	return s, err
}

// Diff returns the paths added, removed or modified between two snapshots, sorted.
func Diff(old, cur Snapshot) []string {
	var out []string
	for p, st := range cur {
		if o, ok := old[p]; !ok || o != st {
			out = append(out, p)
		}
	}
	for p := range old {
		if _, ok := cur[p]; !ok {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// Watch polls the tree every interval and emits one batch of changed paths after the tree has been quiet for
// debounce, so saving several files at once, or a formatter touching many, leads to a single build.
// Polling needs no OS watch limits and behaves the same on every filesystem; content hashes in the build graph
// make touched-but-unchanged files harmless.
func Watch(ctx context.Context, root string, interval, debounce time.Duration) (<-chan []string, error) {
	last, err := Scan(root)
	if err != nil {
		return nil, err
	}
	out := make(chan []string, 1)
	go func() {
		defer close(out)
		t := time.NewTicker(interval)
		defer t.Stop()
		pending := map[string]bool{}
		var lastChange time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			cur, err := Scan(root)
			if err != nil {
				continue
			}
			if d := Diff(last, cur); len(d) > 0 {
				for _, p := range d {
					pending[p] = true
				}
				lastChange = time.Now()
				last = cur
			}
			if len(pending) > 0 && time.Since(lastChange) >= debounce {
				batch := make([]string, 0, len(pending))
				for p := range pending {
					batch = append(batch, p)
				}
				sort.Strings(batch)
				pending = map[string]bool{}
				select {
				case out <- batch:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}
