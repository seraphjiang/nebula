package main

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/disttree"
	"nebula.dev/nebula/core/server/sign"
)

// The offline bootstrap of the extension packages (DIST-1; X17.4). At start, before the extension directory is read, a verified tree is put
// into it: the tree compiled into the all-in-one binary, or a tree directory the operator names (the unpacked Extension Center pack).
// Nothing here installs an extension for a workspace or grants a permission: the packages become available in the catalog, and the administrator
// (or `nebula provision`) installs them as before.
func init() {
	config.Default.Register(
		config.Key{Name: "extensions.bootstrap_tree", Type: config.String, Env: "NEBULA_EXTENSIONS_BOOTSTRAP_TREE",
			Description: "A directory holding a signed extension tree (the unpacked nebula-extensions pack). At start every extension in it is verified against extensions.bootstrap_key_file and put into the extension directory, no network. Empty: the tree compiled into an all-in-one build, if any. A tree that does not verify, is older than the last one seen, or is tampered with installs nothing (logged as an error); a version older than the one in place is never installed; a directory the operator made is never touched (docs/RELEASING.md)."},
		config.Key{Name: "extensions.bootstrap_key_file", Type: config.String, Env: "NEBULA_EXTENSIONS_BOOTSTRAP_KEY",
			Description: "The public key (index.pub) the tree named by extensions.bootstrap_tree must be signed with. Required with that key; the tree's own copy proves nothing."},
	)
}

// bootstrapTree runs the bootstrap; every failure is logged and leaves the extension directory as it was.
func bootstrapTree(cfg *config.Config, extDir, dataDir string, log *slog.Logger) {
	var fsys fs.FS
	var keyText []byte
	src := "embedded"
	if dir := cfg.String("extensions.bootstrap_tree"); dir != "" {
		kf := cfg.String("extensions.bootstrap_key_file")
		if kf == "" {
			log.Error("extensions.bootstrap_tree needs extensions.bootstrap_key_file: no extension was installed from the tree")
			return
		}
		if why := bootstrapUnsafe(kf, dir, dataDir); why != "" {
			bootstrapSkipped.Store(true)
			log.Error("the extension bootstrap was skipped: "+why+"; no extension was installed from the tree, the server starts without it", "keyFile", kf, "tree", dir)
			return
		}
		b, err := os.ReadFile(kf)
		if err != nil {
			log.Error("the bootstrap key cannot be read", "err", err.Error())
			return
		}
		fsys, keyText, src = disttree.Dir(dir), b, "directory"
	} else if f, k := embeddedTree(); f != nil {
		fsys, keyText = f, k
	}
	if fsys == nil {
		return
	}
	pk, err := sign.ParsePublicKey(string(keyText))
	if err != nil {
		log.Error("the bootstrap key is not a public key", "source", src)
		return
	}
	floor := ""
	if dataDir != "" {
		floor = filepath.Join(dataDir, ".nebula-tree-floor")
	}
	res, err := disttree.Install(context.Background(), fsys, disttree.InstallOptions{Keys: sign.NewKeyring(pk), ExtDir: extDir, Log: log, FloorFile: floor})
	if err != nil {
		bootstrapSkipped.Store(true)
		log.Error("the extension tree was not installed (nothing from it is trusted)", "source", src, "err", err.Error())
	}
	if res != nil {
		log.Info("extension tree", "source", src, "edition", edition, "label", res.Label, "serial", res.Serial, "installed", len(res.Installed), "kept", len(res.Kept), "skipped", len(res.Skipped))
	}
}

// bootstrapSkipped says a tree was configured and nothing from it was trusted. It is shown to administrators only (GET /v1/config, "notes"); the
// unauthenticated /healthz stays a status word (R162-02).
var bootstrapSkipped atomic.Bool

// bootstrapNotes is the administrators' view of the bootstrap: one plain sentence while a configured tree is being ignored.
func bootstrapNotes() []config.Note {
	if !bootstrapSkipped.Load() {
		return nil
	}
	return []config.Note{{Code: "extension_bootstrap_skipped", Text: "The extension tree named by extensions.bootstrap_tree was not installed because it could not be trusted. The server runs without it; the reason is in the server log."}}
}

// fileOwner is the owner of a file (uid, true), and a test replaces it (there is no second account to own a file in a test). Where the owner is not
// known it answers false and the owner rule is not applied.
var fileOwner = statOwner

// serverUID is the account the server runs as.
var serverUID = os.Geteuid

// bootstrapUnsafe says in one plain sentence why a configured tree or key cannot be trusted by where it lives, or "" when it can (R161-02).
// A key file or tree directory that others can write, a parent directory that others can write (so the tree can be swapped or the
// state beside it replaced), or a symlink into such a place, is refused. A sticky directory (like /tmp) is fine: entries there can
// be removed only by their owner. Parents are walked up to the data directory when the tree is inside it, otherwise to the root.
func bootstrapUnsafe(keyFile, treeDir, dataDir string) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	writable := func(fi os.FileInfo) bool { return fi.Mode().Perm()&0o022 != 0 }
	// whoever owns a file can rewrite it whatever its mode: only the server's own account and root may
	foreign := func(p string, fi os.FileInfo) bool {
		uid, ok := fileOwner(p, fi)
		return ok && uid != serverUID() && uid != 0
	}
	if fi, err := os.Stat(keyFile); err == nil {
		if writable(fi) {
			return "the key file can be written by its group or by everyone"
		}
		if foreign(keyFile, fi) {
			return "the key file is owned by another account"
		}
	}
	check := func(label, p string) string {
		if fi, err := os.Stat(p); err == nil {
			if writable(fi) && fi.Mode()&os.ModeSticky == 0 {
				return label + " can be written by its group or by everyone"
			}
			if foreign(p, fi) {
				return label + " is owned by another account"
			}
		}
		return ""
	}
	chain := func(label, p string) string {
		p = filepath.Clean(p)
		stop := ""
		if dataDir != "" {
			if abs, err := filepath.Abs(dataDir); err == nil {
				if rel, err := filepath.Rel(abs, p); err == nil && !strings.HasPrefix(rel, "..") {
					stop = abs
				}
			}
		}
		for {
			if why := check(label, p); why != "" {
				return why
			}
			parent := filepath.Dir(p)
			if p == stop || parent == p {
				return ""
			}
			p, label = parent, "a parent directory of "+strings.TrimPrefix(label, "a parent directory of ")
		}
	}
	absTree, err := filepath.Abs(treeDir)
	if err != nil {
		return "the tree directory cannot be resolved"
	}
	if why := chain("the tree directory", absTree); why != "" {
		return why
	}
	if fi, err := os.Lstat(absTree); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		real, err := filepath.EvalSymlinks(absTree)
		if err != nil {
			return "the tree directory is a symlink that cannot be resolved"
		}
		if why := chain("the tree directory (a symlink to "+real+")", real); why != "" {
			return why
		}
	}
	absKey, _ := filepath.Abs(keyFile)
	if why := chain("the key file's directory", filepath.Dir(absKey)); why != "" {
		return why
	}
	return ""
}
