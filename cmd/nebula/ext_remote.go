package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/pkg"
)

const extRemoteUsage = `  nebula ext upload  <file.nebulaext> [--sig file.minisig] [--dry-run]   send a package to a server for review (does not install)
  nebula ext install --file <file.nebulaext> [--sig file.minisig] [--grant perm]... [--allow-unsigned] [--dry-run]
                                                            upload, show the review, then install from the upload registry
  nebula ext install --registry <name> <id> [--version v] [--grant perm]... [--allow-unsigned] [--trust-signer keyid]
                                                            install from a configured registry
  nebula ext registries                                     list registries (platform, tenant, upload)
  server flags: --server URL (or NEBULA_URL, default http://127.0.0.1:8300); the admin token comes from NEBULA_TOKEN (never a flag: argv is visible to other users)`

type remote struct {
	base  string
	token string
	hc    *http.Client
}

func newRemote(server string) (*remote, error) {
	if server == "" {
		server = os.Getenv("NEBULA_URL")
	}
	if server == "" {
		server = "http://127.0.0.1:8300"
	}
	u, err := url.Parse(server)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("--server must be an http(s) URL")
	}
	tok := os.Getenv("NEBULA_TOKEN")
	if tok == "" {
		return nil, fmt.Errorf("set NEBULA_TOKEN to an admin API token")
	}
	return &remote{base: strings.TrimRight(server, "/"), token: tok, hc: &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (r *remote) do(method, path, ctype string, body io.Reader) (int, []byte, error) {
	req, err := http.NewRequest(method, r.base+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("Accept", "application/json")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if method == http.MethodPost {
		req.Header.Set("Idempotency-Key", fmt.Sprintf("cli-%d", time.Now().UnixNano()))
	}
	resp, err := r.hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, b, nil
}

func apiError(status int, b []byte) error {
	var e struct {
		Code, Message, Hint string
	}
	_ = json.Unmarshal(b, &e)
	if e.Code == "" {
		return fmt.Errorf("server answered HTTP %d", status)
	}
	msg := e.Code + ": " + e.Message
	if e.Hint != "" {
		msg += " (" + e.Hint + ")"
	}
	return fmt.Errorf("%s", msg)
}

type review struct {
	ID, Version, Digest, Source, InstalledVersion string
	Name                                          string
	Permissions, Warnings                         []string
	Dependencies                                  []struct{ ID, Range string }
	Signed, Downgrade, Stored                     bool
	Signer                                        string
}

func (r *remote) upload(file, sigFile string, dry bool, out io.Writer) (*review, error) {
	archive, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if _, err := pkg.Read(archive, pkg.Limits{}); err != nil { // fail locally with the same checks the server applies
		return nil, fmt.Errorf("%s: %w", filepath.Base(file), err)
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	hd := textproto.MIMEHeader{}
	hd.Set("Content-Disposition", `form-data; name="package"; filename="`+filepath.Base(file)+`"`)
	hd.Set("Content-Type", "application/gzip")
	w, _ := mw.CreatePart(hd)
	w.Write(archive)
	if sigFile == "" {
		if _, err := os.Stat(file + ".minisig"); err == nil {
			sigFile = file + ".minisig"
		}
	}
	if sigFile != "" {
		sig, err := os.ReadFile(sigFile)
		if err != nil {
			return nil, err
		}
		mw.WriteField("signature", string(sig))
	}
	mw.Close()
	path := "/v1/extensions/upload"
	if dry {
		path += "?dryRun=true"
	}
	st, b, err := r.do(http.MethodPost, path, mw.FormDataContentType(), &body)
	if err != nil {
		return nil, err
	}
	if st/100 != 2 {
		return nil, apiError(st, b)
	}
	var rv review
	if err := json.Unmarshal(b, &rv); err != nil {
		return nil, err
	}
	fmt.Fprintf(out, "%s@%s  sha256 %.16s  signed=%v  permissions=%v\n", rv.ID, rv.Version, rv.Digest, rv.Signed, rv.Permissions)
	for _, d := range rv.Dependencies {
		fmt.Fprintf(out, "  depends on %s %s\n", d.ID, d.Range)
	}
	if rv.InstalledVersion != "" {
		fmt.Fprintf(out, "  installed now: %s\n", rv.InstalledVersion)
	}
	for _, w := range rv.Warnings {
		fmt.Fprintf(out, "  warning: %s\n", w)
	}
	return &rv, nil
}

// grabArgs lets flags come before or after positional arguments.
func parseMixed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	return pos, nil
}

func extUpload(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext upload", flag.ContinueOnError)
	server := fs.String("server", "", "server URL")
	sig := fs.String("sig", "", "signature file (default <file>.minisig when present)")
	dry := fs.Bool("dry-run", false, "validate and review only; store nothing")
	pos, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("upload needs exactly one file\n%s", extRemoteUsage)
	}
	r, err := newRemote(*server)
	if err != nil {
		return err
	}
	_, err = r.upload(pos[0], *sig, *dry, out)
	return err
}

func extInstall(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext install", flag.ContinueOnError)
	server := fs.String("server", "", "server URL")
	file := fs.String("file", "", "local .nebulaext to upload and install")
	sig := fs.String("sig", "", "signature file (default <file>.minisig when present)")
	registryName := fs.String("registry", "", "install from this configured registry instead")
	version := fs.String("version", "", "version (registry installs; default latest)")
	unsigned := fs.Bool("allow-unsigned", false, "accept an unsigned package when the tenant policy allows it")
	dry := fs.Bool("dry-run", false, "review only; change nothing")
	trust := fs.String("trust-signer", "", "key id of the publisher key to trust for this install (center sources; see `nebula center review`)")
	var grant multiFlag
	fs.Var(&grant, "grant", "permission to grant (repeatable)")
	pos, err := parseMixed(fs, args)
	if err != nil {
		return err
	}
	r, err := newRemote(*server)
	if err != nil {
		return err
	}
	id, reg, ver := "", *registryName, *version
	switch {
	case *file != "" && reg == "" && len(pos) == 0:
		rv, err := r.upload(*file, *sig, *dry, out)
		if err != nil {
			return err
		}
		id, reg, ver = rv.ID, "upload", rv.Version
	case *file == "" && reg != "" && len(pos) == 1:
		id = pos[0]
	default:
		return fmt.Errorf("use either --file <package> or --registry <name> <id>\n%s", extRemoteUsage)
	}
	body, _ := json.Marshal(map[string]any{"registry": reg, "version": ver, "allowUnsigned": *unsigned, "grantPermissions": append([]string{}, grant...)})
	if *trust != "" {
		if reg == "" || reg == "upload" {
			return fmt.Errorf("--trust-signer is only for --registry installs from a center source")
		}
		body, _ = json.Marshal(map[string]any{"registry": reg, "version": ver, "allowUnsigned": *unsigned, "grantPermissions": append([]string{}, grant...), "trustSigner": *trust})
	}
	path := "/v1/store/extensions/" + url.PathEscape(id) + "/install"
	if *dry {
		path += "?dryRun=true"
	}
	st, b, err := r.do(http.MethodPost, path, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	if st/100 != 2 {
		return apiError(st, b)
	}
	var v struct {
		Active struct{ Version, Status string }
	}
	_ = json.Unmarshal(b, &v)
	verb := "installed"
	if *dry {
		verb = "would install"
	}
	fmt.Fprintf(out, "%s %s@%s from %s (starts blocked: approve it to let users enable it)\n", verb, id, v.Active.Version, reg)
	return nil
}

func extRegistries(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext registries", flag.ContinueOnError)
	server := fs.String("server", "", "server URL")
	if _, err := parseMixed(fs, args); err != nil {
		return err
	}
	r, err := newRemote(*server)
	if err != nil {
		return err
	}
	st, b, err := r.do(http.MethodGet, "/v1/store/registries", "", nil)
	if err != nil {
		return err
	}
	if st/100 != 2 {
		return apiError(st, b)
	}
	var l struct {
		Items []struct {
			Name, Type, Scope string
			Default           bool
		}
	}
	_ = json.Unmarshal(b, &l)
	for _, x := range l.Items {
		d := ""
		if x.Default {
			d = "  (default)"
		}
		fmt.Fprintf(out, "%-20s %-10s %s%s\n", x.Name, x.Scope, x.Type, d)
	}
	return nil
}
