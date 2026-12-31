package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/disttree"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/sign"
)

const extTreeUsage = `  nebula ext tree build --out DIR --version V --serial N (--ephemeral | --key FILE | --key-env NAME) [--add NAME=FILE]... [--replace] <extension dir | .nebulaext>...
                                                            pack and sign every extension and write a signed registry tree (index, signatures, attestations, hashes, SHA256SUMS);
                                                            --ephemeral signs with a throwaway key made for this run (label ci-ephemeral), a key from a file or an
                                                            environment variable is the release key (label release); the secret is never printed
  nebula ext tree verify DIR --index-key index.pub [--require-release] [--no-files]
                                                            check a tree as a server would, and every file against hashes.json and SHA256SUMS; exit 1 when anything is wrong
  nebula ext tree stage SRC DST | stage --clear DST        copy a tree into the directory the all-in-one build embeds (it must hold a .gitkeep), or empty it
  nebula ext tree install DIR --index-key index.pub --into EXTENSIONS_DIR
                                                            verify, then put the newest version of each extension into a server's extension directory
                                                            (what the all-in-one distribution does at start); a downgrade or replay is refused`

// extTree is `nebula ext tree`: the distribution trees of DIST-1 (docs/RELEASING.md).
func extTree(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage:\n%s", extTreeUsage)
	}
	switch args[0] {
	case "build":
		return extTreeBuild(args[1:], out)
	case "verify":
		return extTreeVerify(args[1:], out)
	case "install":
		return extTreeInstall(args[1:], out)
	case "stage":
		return extTreeStage(args[1:], out)
	}
	return fmt.Errorf("unknown subcommand %q\nusage:\n%s", args[0], extTreeUsage)
}

func extTreeBuild(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext tree build", flag.ContinueOnError)
	outDir := fs.String("out", "", "directory to write (must be new or empty)")
	version := fs.String("version", "", "the distribution version")
	serial := fs.Int64("serial", 0, "index serial; increases with every build of the same line (the commit time works)")
	ephemeral := fs.Bool("ephemeral", false, "sign with a throwaway key made for this run (label ci-ephemeral)")
	keyFile := fs.String("key", "", "secret key file (mode 600): the release key")
	keyEnv := fs.String("key-env", "", "name of an environment variable holding the secret key: the release key")
	var adds multiFlag
	fs.Var(&adds, "add", "NAME=FILE: add a file to the tree (README.txt, verify.sh); repeatable")
	replace := fs.Bool("replace", false, "when --out holds an earlier tree (index.json and hashes.json), replace it")
	pub := fs.String("pub-out", "", "also write the public key here")
	pos, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	if *outDir == "" || *version == "" || *serial <= 0 || len(pos) == 0 {
		return usageErr("build needs --out, --version, --serial and at least one extension\n%s", extTreeUsage)
	}
	var sk sign.SecretKey
	label := disttree.LabelRelease
	switch n := btoi(*ephemeral) + btoi(*keyFile != "") + btoi(*keyEnv != ""); {
	case n != 1:
		return usageErr("give exactly one of --ephemeral, --key, --key-env")
	case *ephemeral:
		var gerr error
		if sk, _, gerr = sign.GenerateKey(); gerr != nil {
			return gerr
		}
		label = disttree.LabelEphemeral
	default:
		if sk, err = loadSecretKey(*keyFile, *keyEnv); err != nil {
			return usageErr("%v", err)
		}
	}
	if *replace {
		if err := removeOldTree(*outDir); err != nil {
			return err
		}
	}
	var archives [][]byte
	for _, p := range pos {
		st, err := os.Stat(p)
		if err != nil {
			return err
		}
		if st.IsDir() {
			if _, problems, err := validateDir(p); err != nil {
				return usageErr("%v", err)
			} else if len(problems) > 0 {
				return &exitError{code: 1, msg: fmt.Sprintf("%s is not valid: %s", p, strings.Join(problems, "; "))}
			}
			b, err := pkg.Pack(p, pkg.Limits{})
			if err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			archives = append(archives, b)
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		archives = append(archives, b)
	}
	extra := map[string][]byte{}
	for _, a := range adds {
		name, file, ok := strings.Cut(a, "=")
		if !ok || name == "" || file == "" {
			return usageErr("--add wants NAME=FILE, got %q", a)
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		extra[name] = b
	}
	built, err := disttree.Build(disttree.BuildOptions{Out: *outDir, Archives: archives, Key: sk, Label: label, Version: *version, Serial: *serial, Now: time.Now(), Extra: extra})
	if err != nil {
		return err
	}
	if *pub != "" {
		if err := os.WriteFile(*pub, []byte(built.PublicKey), 0o644); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "tree %s  serial %d  %d extension versions  key %s  label %s\n", *outDir, built.Serial, len(built.Extensions), built.KeyID, label)
	if label != disttree.LabelRelease {
		fmt.Fprintln(out, "NOT A RELEASE: signed with a throwaway key; a server pinned to a release key refuses it")
	}
	return nil
}

// removeOldTree removes dir only when it is a tree this tool made (it has an index and a hash list); anything else is left and Build then refuses it.
func removeOldTree(dir string) error {
	for _, n := range []string{disttree.IndexName, disttree.HashesName} {
		if st, err := os.Lstat(filepath.Join(dir, n)); err != nil || !st.Mode().IsRegular() {
			return nil
		}
	}
	return os.RemoveAll(dir)
}

// extTreeStage is `nebula ext tree stage SRC DST` and `stage --clear DST`: DST is the directory the all-in-one build embeds. It must hold a
// .gitkeep; its other entries are replaced by a copy of SRC (or only removed with --clear).
func extTreeStage(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext tree stage", flag.ContinueOnError)
	clear := fs.Bool("clear", false, "only empty DST")
	pos, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	if (*clear && len(pos) != 1) || (!*clear && len(pos) != 2) {
		return usageErr("usage: nebula ext tree stage SRC DST | stage --clear DST")
	}
	dst := pos[len(pos)-1]
	if st, err := os.Lstat(filepath.Join(dst, ".gitkeep")); err != nil || !st.Mode().IsRegular() {
		return usageErr("%s is not a stage directory (it has no .gitkeep)", dst)
	}
	ents, err := os.ReadDir(dst)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if e.Name() != ".gitkeep" {
			if err := os.RemoveAll(filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
	}
	if *clear {
		return nil
	}
	src := pos[0]
	n := 0
	err = filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "." {
			return nil
		}
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", p)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		n++
		return os.WriteFile(to, b, 0o644)
	})
	if err == nil {
		fmt.Fprintf(out, "staged %d files into %s\n", n, dst)
	}
	return err
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func keysFromFiles(files []string) (*sign.Keyring, error) {
	var keys []sign.PublicKey
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		pk, err := sign.ParsePublicKey(string(raw))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		keys = append(keys, pk)
	}
	if len(keys) == 0 {
		return nil, usageErr("--index-key is required: the public key you pinned (the tree's own index.pub proves nothing)")
	}
	return sign.NewKeyring(keys...), nil
}

func extTreeVerify(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext tree verify", flag.ContinueOnError)
	var keyFiles multiFlag
	fs.Var(&keyFiles, "index-key", "public key file you pinned; repeatable")
	requireRelease := fs.Bool("require-release", false, "refuse a tree signed with a throwaway (ci-ephemeral) key")
	noFiles := fs.Bool("no-files", false, "skip hashes.json and SHA256SUMS (a registry tree without them)")
	pos, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageErr("verify needs one directory\n%s", extTreeUsage)
	}
	keys, err := keysFromFiles(keyFiles)
	if err != nil {
		return err
	}
	rep, err := disttree.Verify(context.Background(), disttree.Dir(pos[0]), disttree.VerifyOptions{Keys: keys, RequireRelease: *requireRelease, Files: !*noFiles})
	if err != nil {
		return &exitError{code: 1, msg: "NOT OK: " + err.Error()}
	}
	for _, v := range rep.Verified {
		fmt.Fprintf(out, "ok  %s@%s  sha256 %s\n", v.ID, v.Version, v.SHA256)
	}
	fmt.Fprintf(out, "tree ok  serial %d  %d extension versions  key %s  label %s  version %s\n", rep.Serial, len(rep.Verified), rep.KeyID, rep.Label, rep.Version)
	if rep.Label != disttree.LabelRelease {
		fmt.Fprintln(out, "NOT A RELEASE: signed with a throwaway key (ci-ephemeral); it proves the files are intact, not that the project released them")
	}
	return nil
}

func extTreeInstall(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext tree install", flag.ContinueOnError)
	var keyFiles multiFlag
	fs.Var(&keyFiles, "index-key", "public key file you pinned; repeatable")
	into := fs.String("into", "", "the server's extension directory")
	pos, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 || *into == "" {
		return usageErr("install needs one directory and --into\n%s", extTreeUsage)
	}
	keys, err := keysFromFiles(keyFiles)
	if err != nil {
		return err
	}
	res, err := disttree.Install(context.Background(), disttree.Dir(pos[0]), disttree.InstallOptions{Keys: keys, ExtDir: filepath.Clean(*into), Log: slog.New(slog.NewTextHandler(out, nil))})
	if res != nil {
		fmt.Fprintf(out, "installed %d, kept %d, skipped %d  (serial %d, label %s)\n", len(res.Installed), len(res.Kept), len(res.Skipped), res.Serial, res.Label)
		for _, s := range res.Skipped {
			fmt.Fprintln(out, "skipped", s)
		}
	}
	if err != nil {
		return &exitError{code: 1, msg: "NOT OK: " + err.Error()}
	}
	return nil
}
