package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

const centerUsage = `usage:
  nebula center keygen --out <prefix>                  make the center's index key: <prefix>.key (secret, 0600, for center.index_key_file) and <prefix>.pub (what subscribers pin)
  nebula center inspect --url <center tree URL> --index-key <file.pub> [--format text|json]
                                                       read the center's public tree as a subscriber would: verify the index signature and every attestation, then list the versions
  nebula center review <registry> <id> [--version v] [--server URL]
                                                       what the install dialog shows for a version of a center subscription (admin token in NEBULA_TOKEN)
The center's own administration (publishers, reviews, yank, revoke) needs a signed-in session, so it is done in the web UI or with a session cookie, not with an API token.`

func runCenter(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", centerUsage)
	}
	switch args[0] {
	case "keygen":
		return centerKeygen(args[1:], out)
	case "inspect":
		return centerInspect(args[1:], out)
	case "review":
		return centerReview(args[1:], out)
	}
	return fmt.Errorf("unknown subcommand %q\n%s", args[0], centerUsage)
}

func centerKeygen(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("center keygen", flag.ContinueOnError)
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
	fmt.Fprintf(out, "index key id %s\nsecret key  %s.key  (set center.index_key_file; keep it off every other machine)\npublic key  %s.pub  (subscribers pin this; hand it over on a channel they already trust)\n", pk.ID, *prefix, *prefix)
	return nil
}

func centerInspect(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("center inspect", flag.ContinueOnError)
	u := fs.String("url", "", "URL of the center's public tree (https://host/center/v1/)")
	keyFile := fs.String("index-key", "", "the center's public key (.pub), pinned by you")
	format := fs.String("format", "text", "text or json")
	allow := fs.String("allow-range", "", "CIDR ranges (comma separated) to reach although they are loopback or private, like connectors.allowed_address_ranges")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *allow != "" {
		var pol netguard.Policy = netguard.Platform()
		for _, r := range strings.Split(*allow, ",") {
			pf, perr := netip.ParsePrefix(strings.TrimSpace(r))
			if perr != nil {
				return fmt.Errorf("--allow-range: %w", perr)
			}
			pol.Allowed = append(pol.Allowed, pf)
		}
		netguard.SetPlatform(pol)
	}
	if *u == "" || *keyFile == "" {
		return fmt.Errorf("--url and --index-key are required (there is no trust on first use)\n%s", centerUsage)
	}
	pu, err := url.Parse(*u)
	if err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "" {
		return fmt.Errorf("--url must be an http(s) URL")
	}
	raw, err := os.ReadFile(*keyFile)
	if err != nil {
		return err
	}
	pk, err := sign.ParsePublicKey(string(raw))
	if err != nil {
		return fmt.Errorf("--index-key: %w", err)
	}
	ring := sign.NewKeyring(pk)
	c, err := registry.New("center", *u, registry.Options{HTTP: netguard.NewClient(netguard.Options{Timeout: 30 * time.Second}), IndexKeys: ring})
	if err != nil {
		return err
	}
	idx, err := c.Index(context.Background())
	if err != nil {
		return fmt.Errorf("the index did not verify under %s: %w", pk.ID, err)
	}
	type row struct {
		ID, Version string
		Attested    bool
		Yanked      bool
	}
	var rows []row
	for _, e := range idx.Extensions {
		for _, v := range e.Versions {
			ok := false
			for _, a := range v.Attestations {
				if registry.VerifyAttestation(ring, e.ID, v, a) == nil {
					ok = true
				}
			}
			rows = append(rows, row{e.ID, v.Version, ok, v.Yanked != nil})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID+"@"+rows[i].Version < rows[j].ID+"@"+rows[j].Version })
	if *format == "json" {
		return json.NewEncoder(out).Encode(map[string]any{"indexKeyId": pk.ID.String(), "serial": idx.Serial, "namespaces": idx.Namespaces, "versions": rows, "revoked": len(idx.Revoked)})
	}
	fmt.Fprintf(out, "index signed by %s, serial %d, %d revoked\n", pk.ID, idx.Serial, len(idx.Revoked))
	var pre []string
	for p := range idx.Namespaces {
		pre = append(pre, p)
	}
	sort.Strings(pre)
	for _, p := range pre {
		fmt.Fprintf(out, "namespace %s signers %s\n", p, strings.Join(idx.Namespaces[p], ", "))
	}
	for _, r := range rows {
		state := "attested"
		switch {
		case !r.Attested:
			state = "NOT ATTESTED (a subscriber hides it)"
		case r.Yanked:
			state = "attested, yanked"
		}
		fmt.Fprintf(out, "%s@%s  %s\n", r.ID, r.Version, state)
	}
	return nil
}

func centerReview(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("center review", flag.ContinueOnError)
	server := fs.String("server", "", "server URL")
	version := fs.String("version", "", "version (default latest)")
	pos, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return fmt.Errorf("review needs <registry> <id>\n%s", centerUsage)
	}
	r, err := newRemote(*server)
	if err != nil {
		return err
	}
	path := "/v1/store/registries/" + url.PathEscape(pos[0]) + "/extensions/" + url.PathEscape(pos[1]) + "/review"
	if *version != "" {
		path += "?version=" + url.QueryEscape(*version)
	}
	st, b, err := r.do(http.MethodGet, path, "", nil)
	if err != nil {
		return err
	}
	if st/100 != 2 {
		return apiError(st, b)
	}
	var rv struct {
		ID, Version, Digest, Publisher, SignerFingerprint string
		Verified, SignerTrusted, Attested                 bool
		PermissionWords, SafeActions                      []string
		Scan                                              *struct {
			Status string
			Counts map[string]int
		}
		Dependencies []struct {
			ID, Range string
			Optional  bool
		}
	}
	if err := json.Unmarshal(b, &rv); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s@%s from %s (publisher %s, verified %v)\n", rv.ID, rv.Version, pos[0], rv.Publisher, rv.Verified)
	fmt.Fprintf(out, "  digest      %s\n  signer key  %s (%s)\n", rv.Digest, rv.SignerFingerprint, map[bool]string{true: "already trusted", false: "NOT trusted yet: install with --trust-signer " + rv.SignerFingerprint + " to trust it"}[rv.SignerTrusted])
	fmt.Fprintf(out, "  center approval attested: %v\n", rv.Attested)
	if rv.Scan != nil {
		fmt.Fprintf(out, "  scan        %s %v\n", rv.Scan.Status, rv.Scan.Counts)
	}
	for _, w := range rv.PermissionWords {
		fmt.Fprintf(out, "  will be able to: %s\n", w)
	}
	if len(rv.SafeActions) > 0 {
		fmt.Fprintf(out, "  agent actions that run without asking you (up to 5 automatic runs per message in all): %s\n", strings.Join(rv.SafeActions, ", "))
	}
	for _, d := range rv.Dependencies {
		fmt.Fprintf(out, "  needs %s %s%s\n", d.ID, d.Range, map[bool]string{true: " (optional)", false: ""}[d.Optional])
	}
	return nil
}
