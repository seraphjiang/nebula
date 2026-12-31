package main

import (
	"context"
	"io/fs"
	"log/slog"
	"os"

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
func bootstrapTree(cfg *config.Config, extDir string, log *slog.Logger) {
	var fsys fs.FS
	var keyText []byte
	src := "embedded"
	if dir := cfg.String("extensions.bootstrap_tree"); dir != "" {
		kf := cfg.String("extensions.bootstrap_key_file")
		if kf == "" {
			log.Error("extensions.bootstrap_tree needs extensions.bootstrap_key_file: no extension was installed from the tree")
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
	res, err := disttree.Install(context.Background(), fsys, disttree.InstallOptions{Keys: sign.NewKeyring(pk), ExtDir: extDir, Log: log})
	if err != nil {
		log.Error("the extension tree was not installed (nothing from it is trusted)", "source", src, "err", err.Error())
	}
	if res != nil {
		log.Info("extension tree", "source", src, "edition", edition, "label", res.Label, "serial", res.Serial, "installed", len(res.Installed), "kept", len(res.Kept), "skipped", len(res.Skipped))
	}
}
