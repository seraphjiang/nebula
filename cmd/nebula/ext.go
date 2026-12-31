package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/sign"
)

const extUsage = "usage:\n" + extLocalUsage + "\n" + extTreeUsage + "\n" + extRemoteUsage

const extLocalUsage = `
  nebula ext new <name> [--publisher acme] [--out dir]      scaffold an extension from the worked example (docs/EXTENSION-GUIDE.md)
  nebula ext new <dir> --kind viz --id <pack-id> [--types a,b] [--name title]
                                                            scaffold a visualization pack repository (docs/EXTENSIONS-VIZ.md)
  nebula ext validate [dir]                                 manifest, permissions, referenced files, secrets, packaging; exit 0 ok, 1 problems, 2 misuse
  nebula ext build [dir] [--bundle-kit|--with-fallback]     bundle web/src with the repository's esbuild (needs a checkout and Node.js)
  nebula ext dev [dir] [--addr 127.0.0.1:port]              run a throw away local server with the extension installed, rebuild on change
  nebula ext keygen --out <prefix>                          write <prefix>.key (secret, 0600) and <prefix>.pub
  nebula ext pack <dir> [--out file] [--key secret.key]     validate, then build a deterministic .nebulaext (and .minisig when --key)
  nebula ext sign <file.nebulaext> [--key secret.key] [--out file.minisig]
                                                            sign an existing package; the key is a mode 600 file or $NEBULA_SIGN_KEY, never printed
  nebula ext publish <file.nebulaext> --to URL [--sig f] [--unsigned] [--yes]
                                                            send to a server's upload registry for review; dry run unless --yes; token from $NEBULA_TOKEN
  nebula ext verify <file.nebulaext> [--sig file.minisig] [--trust key.pub]...
                                                            check structure, hashes, limits and (optionally) signature
  nebula ext scan <dir|file.nebulaext> [--format text|json|sarif] [--allowlist f]   static security scan (docs/SECURITY-SCANNING.md)
  nebula ext test [dir] [--skip a,b] [--js-budget n] [--route /path]
                                                            run the conformance checks of @nebula/testkit (needs Node.js and the kit)`

func runExt(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", extUsage)
	}
	switch args[0] {
	case "new":
		return extNew(args[1:], out)
	case "validate":
		return extValidate(args[1:], out)
	case "build":
		return extBuild(args[1:], out)
	case "dev":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer stop()
		return extDev(ctx, args[1:], out)
	case "sign":
		return extSign(args[1:], out)
	case "publish":
		return extPublish(args[1:], out)
	case "keygen":
		return extKeygen(args[1:], out)
	case "pack":
		return extPack(args[1:], out)
	case "verify":
		return extVerify(args[1:], out)
	case "upload":
		return extUpload(args[1:], out)
	case "install":
		return extInstall(args[1:], out)
	case "registries":
		return extRegistries(args[1:], out)
	case "test":
		return extTest(args[1:], out)
	case "scan":
		return extScan(args[1:], out)
	case "tree":
		return extTree(args[1:], out)
	}
	return fmt.Errorf("unknown subcommand %q\n%s", args[0], extUsage)
}

func extKeygen(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext keygen", flag.ContinueOnError)
	prefix := fs.String("out", "", "file prefix for the key pair")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *prefix == "" {
		return fmt.Errorf("--out is required")
	}
	sk, pk, err := sign.GenerateKey()
	if err != nil {
		return err
	}
	if err := writeNew(*prefix+".key", []byte(sk.String()+"\n"), 0o600); err != nil {
		return err
	}
	if err := writeNew(*prefix+".pub", []byte(pk.File()), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "key id %s\npublic key %s\n", pk.ID, pk)
	return nil
}

// writeNew refuses to overwrite: clobbering a secret key by accident is unrecoverable.
func writeNew(path string, b []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func extPack(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext pack", flag.ContinueOnError)
	outFile := fs.String("out", "", "output file (default <id>-<version>.nebulaext)")
	keyFile := fs.String("key", "", "secret key file from `nebula ext keygen`; writes <out>.minisig")
	// allow the directory before or after the flags
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(pos) != 1 {
		return fmt.Errorf("pack needs exactly one directory\n%s", extUsage)
	}
	var sk sign.SecretKey
	if *keyFile != "" { // the key is checked before anything is written (a key other users can read is refused)
		var err error
		if sk, err = loadSecretKey(*keyFile, ""); err != nil {
			return usageErr("%v", err)
		}
	}
	if _, problems, err := validateDir(pos[0]); err != nil {
		return usageErr("%v", err)
	} else if len(problems) > 0 { // validate before pack: nothing is packed from a directory that has problems
		for _, pr := range problems {
			fmt.Fprintln(out, "error:", pr)
		}
		return &exitError{code: 1, msg: fmt.Sprintf("%s is not valid: %d problem(s); nothing was packed (nebula ext validate %s shows them again)", pos[0], len(problems), pos[0])}
	}
	archive, err := pkg.Pack(pos[0], pkg.Limits{})
	if err != nil {
		return err
	}
	p, err := pkg.Read(archive, pkg.Limits{}) // prove what we built is what a server will accept
	if err != nil {
		return fmt.Errorf("built package does not verify: %w", err)
	}
	m := p.Manifest
	name := *outFile
	if name == "" {
		name = fmt.Sprintf("%s-%s%s", m.ID, m.Version, pkg.Ext)
	}
	if err := os.WriteFile(name, archive, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s  %d bytes  sha256 %s  (%d files)\n", name, len(archive), p.Digest, len(p.Files))
	if *keyFile != "" {
		sig := sk.Sign(archive, pkg.SignedComment(m.ID, m.Version))
		if err := os.WriteFile(name+".minisig", []byte(sig.String()), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s.minisig  signed by key %s\n", name, sk.ID)
	}
	return nil
}

func extVerify(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext verify", flag.ContinueOnError)
	sigFile := fs.String("sig", "", "signature file (default <file>.minisig when it exists)")
	var trust multiFlag
	fs.Var(&trust, "trust", "trusted public key file; repeatable. Required to check a signature")
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(pos) != 1 {
		return fmt.Errorf("verify needs exactly one file\n%s", extUsage)
	}
	archive, err := os.ReadFile(pos[0])
	if err != nil {
		return err
	}
	p, err := pkg.Read(archive, pkg.Limits{})
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(pos[0]), err)
	}
	m := p.Manifest
	fmt.Fprintf(out, "ok  %s@%s  %d files  sha256 %s\n", m.ID, m.Version, len(p.Files), p.Digest)
	sf := *sigFile
	if sf == "" {
		if _, err := os.Stat(pos[0] + ".minisig"); err == nil {
			sf = pos[0] + ".minisig"
		}
	}
	switch {
	case sf == "" && len(trust) > 0:
		return fmt.Errorf("--trust given but there is no signature file")
	case sf == "":
		fmt.Fprintln(out, "unsigned")
		return nil
	case len(trust) == 0:
		return fmt.Errorf("signature present (%s) but no --trust key to check it against", sf)
	}
	var keys []sign.PublicKey
	for _, t := range trust {
		raw, err := os.ReadFile(t)
		if err != nil {
			return err
		}
		pk, err := sign.ParsePublicKey(string(raw))
		if err != nil {
			return fmt.Errorf("%s: %w", t, err)
		}
		keys = append(keys, pk)
	}
	sigText, err := os.ReadFile(sf)
	if err != nil {
		return err
	}
	sg, pk, err := sign.NewKeyring(keys...).Verify(archive, string(sigText))
	if err != nil {
		return fmt.Errorf("signature: %w", err)
	}
	if want := pkg.SignedComment(m.ID, m.Version); sg.TrustedComment != want {
		return fmt.Errorf("signature is bound to %q, not %q", strings.TrimSpace(sg.TrustedComment), want)
	}
	fmt.Fprintf(out, "signature ok  key %s\n", pk.ID)
	return nil
}
