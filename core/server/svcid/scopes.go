// Package svcid is the service identity module (X35.3, ADR 0009, docs/SERVICE-IDENTITIES.md): accounts for unattended work that are not
// people, own nothing, never hold a session and carry a small explicit set of rights. This slice (X35.3a and X35.3b) holds the
// resource type core.serviceidentity with its lifecycle, the narrow run principal and the optional `nbsi_` credential with its live
// record check. Binding to jobs and workflows (X35.3c) and the scheduler (X35.2) build on it and are not here.
package svcid

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// ServiceScopes is the service scope set (SERVICE-IDENTITIES 2): the only scopes an identity may hold. It is separate from
// auth.KnownScopes on purpose, so a role editor can never hand `run` plus `admin` to a service.
var ServiceScopes = []string{"read", "query", "write", "run"}

// ForbiddenScopes are the scopes and permissions a service identity never holds, whatever anyone approves: administration, the agent,
// skipping human approval, and the permission that changes who may do what. A doc test compares both lists with the design text and
// with auth.KnownScopes, so a new scope has to be classified before it can ship.
//
// The alerting and notification scopes are forbidden too (X34.2a, ADR 0010 amended): an alert group runs with `query` on its datasources, the
// evaluator and the dispatcher are core code, and an identity must never silence an alert, edit a rule, change a policy or send a message.
var ForbiddenScopes = []string{"admin", "agent", "approve:auto", "access:admin", "alerts:read", "alerts:write", "alerts:silence", "alerts:admin", "notify:send", "mcp:call"}

// WriteKinds are the purpose kinds that may hold `write` (SERVICE-IDENTITIES 2: "refused unless the identity's purpose kind is listed as
// needing it"). Reports and alert evaluation read; only a workflow or an external CI caller may change things.
var WriteKinds = []string{"workflow", "ci"}

// PurposeKinds are the allowed purpose kinds (the presets of the create dialog).
var PurposeKinds = []string{"report", "alert", "workflow", "ci", "other"}

var (
	nameRe     = regexp.MustCompile(`^[a-z][a-z0-9-]{2,39}$`)
	datasrcRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	reservedNm = []string{"svc", "system", "nebula", "admin", "root", "anonymous", "everyone", "default"}
)

// ValidName checks an identity name: lower case, 3 to 40 characters, no reserved prefix (they would look like a person, a group or the
// system in an audit row or an access list).
func ValidName(n string) error {
	if !nameRe.MatchString(n) {
		return fmt.Errorf("a name has 3 to 40 characters: lower case letters, digits and dashes, starting with a letter")
	}
	for _, r := range reservedNm {
		if n == r || strings.HasPrefix(n, r+"-") {
			return fmt.Errorf("the name %q is reserved", r)
		}
	}
	return nil
}

// ValidateScopes checks scopes against the service scope set and the purpose kind and returns them sorted and unique. A scope of the
// forbidden set gets its own message; the answer for an unknown scope never lists the forbidden ones as options.
func ValidateScopes(scopes []string, purposeKind string) ([]string, error) {
	out := []string{}
	for _, s := range scopes {
		switch {
		case slices.Contains(ForbiddenScopes, s):
			return nil, fmt.Errorf("a service identity can never hold %q", s)
		case !slices.Contains(ServiceScopes, s):
			return nil, fmt.Errorf("unknown scope %q (a service identity may hold: %s)", s, strings.Join(ServiceScopes, ", "))
		case s == "write" && !slices.Contains(WriteKinds, purposeKind):
			return nil, fmt.Errorf("write is only for the purpose kinds %s", strings.Join(WriteKinds, " and "))
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out, nil
}

// intersectScopes returns the scopes in both lists that are also in the service scope set: never nil, sorted. The set check is a second
// barrier: a record or a claim that somehow names a forbidden scope contributes nothing.
func intersectScopes(a, b []string) []string {
	out := []string{}
	for _, s := range a {
		if slices.Contains(b, s) && slices.Contains(ServiceScopes, s) && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}
