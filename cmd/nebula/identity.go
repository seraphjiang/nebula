package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"text/tabwriter"
)

const identityUsage = `usage: nebula identity list [--json]
       nebula identity show <id> [--json]
       nebula identity binding <workflow|job> <id> [--json]
       nebula identity disable <id>
       nebula identity revoke <id> --yes

  Reads service identities and their bindings, and stops one. Creating, widening, binding, reviewing and credentials need a person in a
  signed-in session (step-up at standard and strict, four eyes at hardened), so they are in the Access page, never in this command.
  disable and revoke only remove authority: disable is reversible by a person, revoke is final and ends every binding at its next run.
  server flags: --server URL (or NEBULA_URL, default http://127.0.0.1:8300); the API token comes from NEBULA_TOKEN (never a flag: argv is
  visible to other users). The token needs read to look and write to disable or revoke.`

var identityIDRe = regexp.MustCompile(`^si_[a-z2-7]{26}$`)

// runIdentity implements `nebula identity` (X35.3d): the read and stop-only half of the identity API.
func runIdentity(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("identity", flag.ContinueOnError)
	fs.SetOutput(stderr)
	server := fs.String("server", "", "server URL")
	asJSON := fs.Bool("json", false, "print JSON")
	yes := fs.Bool("yes", false, "confirm a revoke")
	// flags may come after the words: split them off
	var words, flags []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--server" || a == "-server":
			flags = append(flags, a)
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		case strings.HasPrefix(a, "-"):
			flags = append(flags, a)
		default:
			words = append(words, a)
		}
	}
	if err := fs.Parse(flags); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(stderr, "nebula identity:", err); return 1 }
	usage := func() int { fmt.Fprintln(stderr, identityUsage); return 2 }
	if len(words) == 0 {
		return usage()
	}
	needID := func(i int) (string, bool) {
		if len(words) <= i || !identityIDRe.MatchString(words[i]) {
			fmt.Fprintln(stderr, "nebula identity: give a service identity id (si_...)")
			return "", false
		}
		return words[i], true
	}
	var method, path string
	switch words[0] {
	case "list":
		method, path = "GET", "/v1/service-identities"
	case "show":
		id, ok := needID(1)
		if !ok {
			return 2
		}
		method, path = "GET", "/v1/service-identities/"+id
	case "binding":
		if len(words) != 3 || (words[1] != "workflow" && words[1] != "job") {
			return usage()
		}
		method, path = "GET", "/v1/service-identity-bindings/"+words[1]+"/"+url.PathEscape(words[2])
	case "disable", "revoke":
		id, ok := needID(1)
		if !ok {
			return 2
		}
		if words[0] == "revoke" && !*yes {
			fmt.Fprintln(stderr, "nebula identity: revoke is final; add --yes to confirm")
			return 2
		}
		method, path = "POST", "/v1/service-identities/"+id+"/"+words[0]
	default:
		return usage()
	}
	r, err := newRemote(*server)
	if err != nil {
		return fail(err)
	}
	status, body, err := r.do(method, path, "", nil)
	if err != nil {
		return fail(err)
	}
	if status < 200 || status > 299 {
		return fail(apiError(status, body))
	}
	if *asJSON {
		var buf bytes.Buffer
		if json.Indent(&buf, body, "", "  ") != nil {
			buf.Write(body)
		}
		fmt.Fprintln(stdout, buf.String())
		return 0
	}
	printIdentity(stdout, words[0], body)
	return 0
}

func printIdentity(w io.Writer, cmd string, body []byte) {
	var one map[string]any
	if cmd == "list" {
		var l struct {
			Items []map[string]any `json:"items"`
		}
		_ = json.Unmarshal(body, &l)
		tw := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tSTATE\tSCOPES\tEXPIRES")
		for _, x := range l.Items {
			fmt.Fprintf(tw, "%v\t%v\t%v\t%s\t%v\n", x["id"], x["name"], x["state"], joinAny(x["scopes"]), x["expiresAt"])
		}
		_ = tw.Flush()
		return
	}
	_ = json.Unmarshal(body, &one)
	keys := []string{"id", "name", "purpose", "state", "scopes", "datasources", "expiresAt", "credentialMode", "subjectKind", "subjectId", "identity", "binder", "approver", "hash", "reason", "level", "reviewDueAt"}
	for _, k := range keys {
		if v, ok := one[k]; ok && v != nil && v != "" {
			if l, isList := v.([]any); isList {
				fmt.Fprintf(w, "%-15s %s\n", k, joinAny(l))
			} else {
				fmt.Fprintf(w, "%-15s %v\n", k, v)
			}
		}
	}
}

func joinAny(v any) string {
	l, _ := v.([]any)
	var out []string
	for _, x := range l {
		out = append(out, fmt.Sprint(x))
	}
	return strings.Join(out, ",")
}
