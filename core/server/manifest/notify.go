package manifest

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/notify"
	"nebula.dev/nebula/core/server/semver"
)

// Contribution points of alerting (X34.2a, ADR 0010): notification channel types and anomaly detectors. The JSON Schema repeats the sizes
// and enums; the checks here are the ones it cannot express and the ones that must not depend on it alone (hosts, body slots, credential
// wiring, module paths, uniqueness).

// NotifyProvidePermission is what an extension that contributes channel types must request: its channel type receives the rendered
// messages of the tenant (as declarative configuration, core does the transport) and is listed at install with its egress hosts.
const NotifyProvidePermission = "notify:provide"

// Notification is one entry of contributes.notifications.
type Notification struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Engines struct {
		Notify string `json:"notify"`
	} `json:"engines"`
	Adapter struct {
		Kind     string `json:"kind"`
		Protocol string `json:"protocol"`
		Request  *struct {
			Method      string            `json:"method"`
			ContentType string            `json:"contentType"`
			BodyMap     map[string]string `json:"bodyMap"`
		} `json:"request,omitempty"`
		Credential *struct {
			Slot   string `json:"slot"`
			Inject string `json:"inject"`
		} `json:"credential,omitempty"`
	} `json:"adapter"`
	Egress struct {
		Hosts []string `json:"hosts"`
	} `json:"egress"`
	ConfigSchema    json.RawMessage `json:"configSchema,omitempty"`
	CredentialSlots []struct {
		Slot  string `json:"slot"`
		Label string `json:"label"`
		Kind  string `json:"kind"`
	} `json:"credentialSlots,omitempty"`
	Format string `json:"format"`
	Limits struct {
		MaxBodyBytes int `json:"maxBodyBytes"`
		MaxPerMinute int `json:"maxPerMinute"`
		TimeoutMs    int `json:"timeoutMs"`
	} `json:"limits"`
	Recipients struct {
		Kind string `json:"kind"`
	} `json:"recipients"`
}

// Detector is one entry of contributes.detectors.
type Detector struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Engines struct {
		Detector string `json:"detector"`
	} `json:"engines"`
	Runtime struct {
		Kind   string `json:"kind"`
		Module string `json:"module"`
	} `json:"runtime"`
	Params []struct {
		Key    string   `json:"key"`
		Type   string   `json:"type"`
		Values []string `json:"values"`
	} `json:"params,omitempty"`
	MinHistory string `json:"minHistory"`
	Step       string `json:"step"`
	Limits     struct {
		MaxPoints int `json:"maxPoints"`
		MaxMillis int `json:"maxMillis"`
	} `json:"limits"`
}

// MaxChannelConfigSchemaBytes caps the configSchema of a channel type.
const MaxChannelConfigSchemaBytes = 16 * 1024

// bodySlots are the only variables a body map may use: the fields of the closed message model (NOTIFICATIONS 5, 6).
var bodySlots = []string{"title", "summary", "state", "severity", "at", "link", "count", "class", "id"}

var (
	slotRe     = regexp.MustCompile(`\{\{(title|summary|state|severity|at|link|count|class|id)\}\}`)
	slotNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)
)

func (m *Manifest) validateNotifications() error {
	if len(m.Contributes.Notifications) == 0 {
		return nil
	}
	if !slices.Contains(m.Permissions, NotifyProvidePermission) {
		return fmt.Errorf("contributes.notifications needs the %q permission (a channel type receives the tenant's notifications)", NotifyProvidePermission)
	}
	seen := map[string]bool{}
	for i, n := range m.Contributes.Notifications {
		at := fmt.Sprintf("contributes.notifications[%d]", i)
		if !vizIDRe.MatchString(n.ID) || len(n.ID) > 100 {
			return fmt.Errorf("%s.id %q must be dotted lower case (a.b.c)", at, n.ID)
		}
		if seen[n.ID] {
			return fmt.Errorf("%s: id %s is declared twice", at, n.ID)
		}
		seen[n.ID] = true
		if c := utf8.RuneCountInString(n.Title); c == 0 || c > 80 {
			return fmt.Errorf("%s.title must be 1 to 80 characters", at)
		}
		if err := semver.ValidRange(n.Engines.Notify); err != nil {
			return fmt.Errorf("%s.engines.notify: %w", at, err)
		}
		if n.Adapter.Kind != "declarative" {
			return fmt.Errorf("%s.adapter.kind %q is not offered: channel types are declarative in this version (the core performs the transport, ADR 0010 decision 4)", at, n.Adapter.Kind)
		}
		if !slices.Contains(notify.Protocols, n.Adapter.Protocol) {
			return fmt.Errorf("%s.adapter.protocol %q is not one of %s", at, n.Adapter.Protocol, strings.Join(notify.Protocols, ", "))
		}
		if !slices.Contains(notify.Formats, n.Format) {
			return fmt.Errorf("%s.format %q is not one of %s", at, n.Format, strings.Join(notify.Formats, ", "))
		}
		if err := n.checkProtocol(at); err != nil {
			return err
		}
		if len(n.Egress.Hosts) > 8 {
			return fmt.Errorf("%s.egress.hosts has more than 8 entries", at)
		}
		hostSeen := map[string]bool{}
		for _, h := range n.Egress.Hosts {
			if err := notify.ValidHost(h); err != nil {
				return fmt.Errorf("%s.egress.hosts %q: %w", at, h, err)
			}
			if hostSeen[h] {
				return fmt.Errorf("%s.egress.hosts lists %s twice", at, h)
			}
			hostSeen[h] = true
		}
		kinds := map[string]string{}
		for _, cs := range n.CredentialSlots {
			if !slotNameRe.MatchString(cs.Slot) {
				return fmt.Errorf("%s.credentialSlots: slot %q must be a lower case name", at, cs.Slot)
			}
			if _, dup := kinds[cs.Slot]; dup {
				return fmt.Errorf("%s.credentialSlots: slot %s is declared twice", at, cs.Slot)
			}
			kinds[cs.Slot] = cs.Kind
		}
		if c := n.Adapter.Credential; c != nil {
			kind, ok := kinds[c.Slot]
			if !ok {
				return fmt.Errorf("%s.adapter.credential.slot %q is not a declared credential slot", at, c.Slot)
			}
			switch c.Inject {
			case "url":
				if kind != "url" || n.Adapter.Protocol != "http-post" {
					return fmt.Errorf("%s: inject url needs an http-post channel and a slot of kind url", at)
				}
			case "header":
				if kind == "url" || n.Adapter.Protocol != "http-post" {
					return fmt.Errorf("%s: inject header needs an http-post channel and a bearer, basic or password slot", at)
				}
			case "smtp-auth":
				if (kind != "basic" && kind != "password") || n.Adapter.Protocol != "smtp" {
					return fmt.Errorf("%s: inject smtp-auth needs an smtp channel and a basic or password slot", at)
				}
			}
		}
		if len(n.ConfigSchema) > MaxChannelConfigSchemaBytes {
			return fmt.Errorf("%s.configSchema is %d bytes, the limit is %d", at, len(n.ConfigSchema), MaxChannelConfigSchemaBytes)
		}
		if len(n.ConfigSchema) > 0 {
			if _, err := CompilePointSchema(n.ConfigSchema); err != nil {
				return fmt.Errorf("%s.configSchema: %w", at, err)
			}
		}
	}
	return nil
}

// checkProtocol checks what depends on the protocol: the request map of http-post, the relay host and recipients of smtp, and which
// escaping profile fits which wire format.
func (n Notification) checkProtocol(at string) error {
	switch n.Adapter.Protocol {
	case "http-post":
		r := n.Adapter.Request
		if r == nil || r.Method != "POST" || r.ContentType == "" {
			return fmt.Errorf("%s.adapter.request: an http-post channel declares method POST, a content type and a body map", at)
		}
		for k, v := range r.BodyMap {
			if rest := slotRe.ReplaceAllString(v, ""); strings.Contains(rest, "{{") || strings.Contains(rest, "}}") {
				return fmt.Errorf("%s.adapter.request.bodyMap[%q]: only the slots {{%s}} are allowed, nothing else", at, k, strings.Join(bodySlots, "}}, {{"))
			}
		}
		if n.Format == "html-email" {
			return fmt.Errorf("%s.format html-email is for smtp channels", at)
		}
		if n.Format == "json" && r.ContentType != "application/json" {
			return fmt.Errorf("%s.format json needs the content type application/json", at)
		}
		if n.Recipients.Kind == "address" {
			return fmt.Errorf("%s.recipients.kind address is for smtp channels", at)
		}
	case "smtp":
		if n.Adapter.Request != nil {
			return fmt.Errorf("%s.adapter.request is for http-post; an smtp channel has a fixed message layout", at)
		}
		// egress.hosts may be empty: the instance admin then names the relay in the channel config (like a webhook host). The relay still has to
		// pass the operator allowlist and the third party switch at create and at every send (X34.4b), so naming it grants nothing.
		if n.Recipients.Kind != "address" {
			return fmt.Errorf("%s.recipients.kind: an smtp channel addresses people (kind address)", at)
		}
		if n.Format != "html-email" && n.Format != "text" {
			return fmt.Errorf("%s.format: an smtp channel is text or html-email", at)
		}
	}
	return nil
}

var minHistoryRe = regexp.MustCompile(`^[0-9]{1,3}[dh]$`)

func (m *Manifest) validateDetectors() error {
	seen := map[string]bool{}
	for i, d := range m.Contributes.Detectors {
		at := fmt.Sprintf("contributes.detectors[%d]", i)
		if !vizIDRe.MatchString(d.ID) || len(d.ID) > 100 {
			return fmt.Errorf("%s.id %q must be dotted lower case (a.b.c)", at, d.ID)
		}
		if seen[d.ID] {
			return fmt.Errorf("%s: id %s is declared twice", at, d.ID)
		}
		seen[d.ID] = true
		if c := utf8.RuneCountInString(d.Title); c == 0 || c > 80 {
			return fmt.Errorf("%s.title must be 1 to 80 characters", at)
		}
		if err := semver.ValidRange(d.Engines.Detector); err != nil {
			return fmt.Errorf("%s.engines.detector: %w", at, err)
		}
		switch d.Runtime.Kind {
		case "builtin":
			if !strings.HasPrefix(d.ID, "nebula.") || d.Runtime.Module != "" {
				return fmt.Errorf("%s.runtime builtin is for first party detectors (ids starting with nebula.) and has no module", at)
			}
		case "wasm":
			if why := SafeRelPath(d.Runtime.Module); d.Runtime.Module == "" || why != "" || !strings.HasSuffix(d.Runtime.Module, ".wasm") {
				if why == "" {
					why = "must be a package relative path ending in .wasm"
				}
				return fmt.Errorf("%s.runtime.module %s", at, why)
			}
		default:
			return fmt.Errorf("%s.runtime.kind %q is not builtin or wasm", at, d.Runtime.Kind)
		}
		for j, p := range d.Params {
			if p.Type == "enum" && len(p.Values) == 0 {
				return fmt.Errorf("%s.params[%d]: an enum parameter lists its values", at, j)
			}
		}
		if d.MinHistory != "" && !minHistoryRe.MatchString(d.MinHistory) {
			return fmt.Errorf("%s.minHistory %q is a number and d or h (14d)", at, d.MinHistory)
		}
	}
	return nil
}
