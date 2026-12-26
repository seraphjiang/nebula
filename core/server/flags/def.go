// Package flags is Nebula's feature flag system: boolean and variant flags with targeting rules (tenant, role,
// user id, stable percentage rollout), a kill switch, defaults that operators can change in configuration, and an
// evaluation context built from the authenticated Principal.
//
// Where flag definitions come from, most specific first:
//
//  1. a tenant's own definition, stored through PUT /v1/flags/{key} (affects only that tenant),
//  2. the platform definition list in configuration key flags.global (hot reloadable; the only place that can
//     target other tenants),
//  3. definitions declared in code with Service.Declare, whose default can be changed by config key flags.defaults.
//
// The kill switch beats everything: config key flags.kill (a list of flag keys), a definition's own Kill field, or
// flags.enabled=false (everything returns its default).
package flags

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type Kind string

const (
	Boolean Kind = "boolean"
	Variant Kind = "variant"
)

// Variant names of a boolean flag.
const (
	On  = "on"
	Off = "off"
)

// Def is a flag definition.
type Def struct {
	Key         string   `json:"key"`
	Description string   `json:"description,omitempty"`
	Kind        Kind     `json:"kind"`
	Variants    []string `json:"variants,omitempty"` // variant flags only; a boolean flag is on/off
	Default     string   `json:"default"`            // variant served when nothing else applies; on/off for boolean
	Kill        bool     `json:"kill,omitempty"`     // kill switch: serve KillVariant to everyone, ignoring rules
	KillVariant string   `json:"killVariant,omitempty"`
	Rules       []Rule   `json:"rules,omitempty"`
}

// Rule serves Serve to subjects that match every selector that is set. Rules are tried in order; the first match
// wins. Percent narrows a match to a stable slice of subjects: the same subject always lands in the same bucket
// for a given flag, and raising the percentage only adds subjects.
type Rule struct {
	Description string   `json:"description,omitempty"`
	Tenants     []string `json:"tenants,omitempty"`
	Roles       []string `json:"roles,omitempty"`
	Users       []string `json:"users,omitempty"`
	Percent     *float64 `json:"percent,omitempty"` // 0..100; nil means everyone who matches the selectors
	By          string   `json:"by,omitempty"`      // "user" (default) or "tenant": what the percentage buckets
	Serve       string   `json:"serve"`
}

var keyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

const (
	maxRules     = 50
	maxListItems = 200
)

// Normalize fills implied fields (boolean variants and kill variant) and returns the def.
func (d Def) Normalize() Def {
	if d.Kind == Boolean {
		d.Variants = []string{Off, On}
		if d.Default == "" {
			d.Default = Off
		}
		if d.KillVariant == "" {
			d.KillVariant = Off
		}
	} else if d.KillVariant == "" {
		d.KillVariant = d.Default
	}
	if d.Rules != nil {
		d.Rules = slices.Clone(d.Rules)
		for i := range d.Rules {
			if d.Rules[i].By == "" {
				d.Rules[i].By = "user"
			}
		}
	}
	return d
}

// Validate checks a definition and returns every problem found.
func (d Def) Validate() []string {
	var p []string
	if !keyRe.MatchString(d.Key) {
		p = append(p, "key must match "+keyRe.String())
	}
	switch d.Kind {
	case Boolean:
		if len(d.Variants) > 0 && !(slices.Equal(d.Variants, []string{Off, On}) || slices.Equal(d.Variants, []string{On, Off})) {
			p = append(p, "a boolean flag has no custom variants")
		}
	case Variant:
		if len(d.Variants) < 2 {
			p = append(p, "a variant flag needs at least two variants")
		}
		seen := map[string]bool{}
		for _, v := range d.Variants {
			if v == "" || len(v) > 64 {
				p = append(p, "variant names must be 1-64 characters")
			}
			if seen[v] {
				p = append(p, "duplicate variant "+v)
			}
			seen[v] = true
		}
	default:
		p = append(p, `kind must be "boolean" or "variant"`)
		return p
	}
	n := d.Normalize()
	has := func(v string) bool { return slices.Contains(n.Variants, v) }
	if !has(n.Default) {
		p = append(p, fmt.Sprintf("default %q is not one of the variants (%s)", n.Default, strings.Join(n.Variants, ", ")))
	}
	if !has(n.KillVariant) {
		p = append(p, fmt.Sprintf("killVariant %q is not one of the variants", n.KillVariant))
	}
	if len(d.Rules) > maxRules {
		p = append(p, fmt.Sprintf("at most %d rules", maxRules))
	}
	for i, r := range n.Rules {
		at := fmt.Sprintf("rules[%d]", i)
		if !has(r.Serve) {
			p = append(p, fmt.Sprintf("%s.serve %q is not one of the variants", at, r.Serve))
		}
		if r.Percent != nil && (*r.Percent < 0 || *r.Percent > 100) {
			p = append(p, at+".percent must be between 0 and 100")
		}
		if r.By != "user" && r.By != "tenant" {
			p = append(p, at+`.by must be "user" or "tenant"`)
		}
		if len(r.Tenants) > maxListItems || len(r.Roles) > maxListItems || len(r.Users) > maxListItems {
			p = append(p, fmt.Sprintf("%s: at most %d entries per selector", at, maxListItems))
		}
	}
	return p
}

// Result is the outcome of one evaluation.
type Result struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"` // boolean flags: on. Variant flags: true unless the variant is "off"
	Variant string `json:"variant"`
	Reason  string `json:"reason"` // default, rule[N], kill-switch, flags-disabled, unknown
	Known   bool   `json:"-"`
}
