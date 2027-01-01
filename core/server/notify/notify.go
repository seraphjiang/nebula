// Package notify holds the types and the closed rules of the notification interface (X34.2a, ADR 0010, docs/NOTIFICATIONS.md): the
// message model, the closed template set, the channel states, the refusal codes, the egress host check and the limits by security level.
//
// A channel is a data egress sink (S-024). The rules that make it safe are data here and are checked by the code that builds a message
// and by the manifest validator: a sender never passes free text (only a template id and typed variables), a channel names an exact public
// host, and every limit has a default and a ceiling by level (SECURITY-LEVELS C24). The queue, the dispatcher, the egress dialer and the
// redaction profile are X34.2b and X34.2c and build on these types.
package notify

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Class says what a message is about; it decides the path (system messages skip routing and silences, NOTIFICATIONS 12).
type Class string

const (
	ClassAlert    Class = "alert"
	ClassReport   Class = "report"
	ClassWorkflow Class = "workflow"
	ClassSystem   Class = "system"
	ClassTest     Class = "test"
)

// Classes lists the message classes.
var Classes = []Class{ClassAlert, ClassReport, ClassWorkflow, ClassSystem, ClassTest}

// ChannelState is the state of a channel instance (NOTIFICATIONS 4).
type ChannelState string

const (
	ChannelActive        ChannelState = "active"
	ChannelDisabled      ChannelState = "disabled"
	ChannelFailing       ChannelState = "failing"
	ChannelBlocked       ChannelState = "blocked"
	ChannelPendingReview ChannelState = "pending_review"
)

// Refusal is why a send was refused (NotifyRefusal in the SDK).
type Refusal string

const (
	RefChannelUnknown  Refusal = "channel_unknown"
	RefNotAllowed      Refusal = "not_allowed"
	RefRecipientNotOK  Refusal = "recipient_not_allowed"
	RefRate            Refusal = "rate"
	RefDisabled        Refusal = "disabled"
	RefPolicy          Refusal = "policy"
	RefTemplateUnknown Refusal = "template_unknown"
	RefVarsInvalid     Refusal = "vars_invalid"
	RefLevel           Refusal = "level"
)

// Refusals lists the refusal codes in the order of the SDK type.
var Refusals = []Refusal{RefChannelUnknown, RefNotAllowed, RefRecipientNotOK, RefRate, RefDisabled, RefPolicy, RefTemplateUnknown, RefVarsInvalid, RefLevel}

// Protocols are the wire protocols core implements for declarative channel adapters (NOTIFICATIONS 3). A channel extension picks one; it
// never brings its own transport code in v1.
var Protocols = []string{"http-post", "smtp"}

// Formats are the escaping profiles of a channel type (NOTIFICATIONS 6).
var Formats = []string{"text", "markdown-lite", "html-email", "json"}

// ---- plain text ----

// PlainName checks a name that people read in a list, a message or the agent panel (a rule, a group, a channel, a silence reason is
// checked by PlainText): 3 to 80 characters, plain text. Markup characters, URL scheme text, control characters, zero width and
// bidirectional controls and surrounding spaces are refused, so a name cannot deceive, inject markup or carry a link (S-108, S-120).
func PlainName(s string) error {
	n := utf8.RuneCountInString(s)
	if n < 3 || n > 80 {
		return errors.New("a name has 3 to 80 characters")
	}
	if strings.TrimSpace(s) != s {
		return errors.New("a name must not start or end with a space")
	}
	return plain(s, "a name")
}

var schemeText = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]{1,15}://|\b(javascript|data|vbscript):)`)

func plain(s, what string) error {
	for _, r := range s {
		switch {
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == '\u2028', r == '\u2029':
			return fmt.Errorf("%s must not contain control, zero width or direction characters", what)
		case r == '<' || r == '>' || r == '`':
			return fmt.Errorf("%s must not contain markup characters", what)
		}
	}
	if schemeText.MatchString(s) {
		return fmt.Errorf("%s must not contain a link", what)
	}
	return nil
}

// PlainText checks free text of a bounded length (a silence reason): min to max characters, same character rules as PlainName.
func PlainText(s string, min, max int) error {
	n := utf8.RuneCountInString(s)
	if n < min || n > max {
		return fmt.Errorf("the text has %d to %d characters", min, max)
	}
	return plain(s, "the text")
}

// ---- templates ----

// VarType is the type of a template variable.
type VarType string

const (
	VString VarType = "string" // plain text, at most Max characters
	VInt    VarType = "int"    // a whole number, 0 to 1,000,000,000
	VEnum   VarType = "enum"   // one of Enum
	VLink   VarType = "link"   // an absolute path on the tenant's own origin ("/alerting/...")
)

// VarSpec declares one variable of a template.
type VarSpec struct {
	Type     VarType
	Max      int      // VString: characters
	Enum     []string // VEnum
	Required bool
}

// Template is a closed notification text: plain text with {{name}} slots of declared variables, nothing else (NOTIFICATIONS 6). There are
// no conditionals, loops, functions or includes, so there is nothing to execute and no template to inject into.
type Template struct {
	ID      string
	Class   Class
	Title   string // at most 120 characters after filling
	Summary string // at most 300 characters after filling
	Vars    map[string]VarSpec
}

var alertStates = []string{"firing", "resolved", "nodata", "error"}
var severities = []string{"info", "warning", "critical"}

// Templates are the core templates of v1. Extensions cannot add templates yet (`contributes.notifyTemplates` is later).
var Templates = map[string]Template{
	"alert.group": {ID: "alert.group", Class: ClassAlert, Title: "{{rule}} is {{state}}", Summary: "{{count}} alert instance(s) in {{rule}}, state {{state}}.",
		Vars: map[string]VarSpec{"rule": {VString, 80, nil, true}, "state": {VEnum, 0, alertStates, true}, "count": {VInt, 0, nil, true},
			"link": {VLink, 0, nil, true}, "severity": {VEnum, 0, severities, false}, "value": {VString, 64, nil, false}}},
	"alert.resolved": {ID: "alert.resolved", Class: ClassAlert, Title: "{{rule}} resolved", Summary: "The alert {{rule}} is back to normal.",
		Vars: map[string]VarSpec{"rule": {VString, 80, nil, true}, "link": {VLink, 0, nil, true}}},
	"report.ready": {ID: "report.ready", Class: ClassReport, Title: "Report {{report}} is ready", Summary: "The report {{report}} has {{rows}} row(s).",
		Vars: map[string]VarSpec{"report": {VString, 80, nil, true}, "rows": {VInt, 0, nil, true}, "link": {VLink, 0, nil, true}}},
	"system.scheduler_lag": {ID: "system.scheduler_lag", Class: ClassSystem, Title: "The scheduler is late", Summary: "No trigger arrived for {{lagSeconds}} seconds.",
		Vars: map[string]VarSpec{"lagSeconds": {VInt, 0, nil, true}, "link": {VLink, 0, nil, true}}},
	"system.channel_failing": {ID: "system.channel_failing", Class: ClassSystem, Title: "A notification channel is failing", Summary: "The channel {{channel}} failed {{failures}} time(s) in a row.",
		Vars: map[string]VarSpec{"channel": {VString, 80, nil, true}, "failures": {VInt, 0, nil, true}, "link": {VLink, 0, nil, true}}},
	"system.storm": {ID: "system.storm", Class: ClassSystem, Title: "A notification storm was held back", Summary: "More than the allowed number of alerts arrived for {{channel}}; they are sent as digests until the rate falls.",
		Vars: map[string]VarSpec{"channel": {VString, 80, nil, true}, "count": {VInt, 0, nil, true}, "link": {VLink, 0, nil, true}}},
	"system.rate_limited": {ID: "system.rate_limited", Class: ClassSystem, Title: "Notifications to you are rate limited", Summary: "You reached the limit of {{limit}} messages per hour; further messages are held back until it passes.",
		Vars: map[string]VarSpec{"limit": {VInt, 0, nil, true}, "link": {VLink, 0, nil, true}}},
	"system.alert_rule_paused": {ID: "system.alert_rule_paused", Class: ClassSystem, Title: "An alert rule was paused", Summary: "The alert rule {{rule}} was paused after repeated errors. Open it to see why.",
		Vars: map[string]VarSpec{"rule": {VString, 80, nil, true}, "link": {VLink, 0, nil, true}}},
	"system.alert_review": {ID: "system.alert_review", Class: ClassSystem, Title: "An alert group needs a review", Summary: "A rule of the alert group {{group}} cannot run with its author's current rights; the group waits for a review.",
		Vars: map[string]VarSpec{"group": {VString, 80, nil, true}, "link": {VLink, 0, nil, true}}},
	"system.alert_lagging": {ID: "system.alert_lagging", Class: ClassSystem, Title: "Alert evaluations are being skipped", Summary: "{{count}} alert evaluation(s) were skipped because the workspace is over its evaluation budget.",
		Vars: map[string]VarSpec{"count": {VInt, 0, nil, true}, "link": {VLink, 0, nil, true}}},
	// center events (X34.4d): link only. The text names the extension and version (both checked at submit); a reason, a publisher name or a
	// contact never enters a message, the link leads to the page that shows them to people who may see them.
	"center.submission_waiting": {ID: "center.submission_waiting", Class: ClassWorkflow, Title: "A submission waits for review", Summary: "{{extension}} {{version}} was submitted to the extension center and waits for review.",
		Vars: map[string]VarSpec{"extension": {VString, 80, nil, true}, "version": {VString, 40, nil, true}, "link": {VLink, 0, nil, true}}},
	"center.submission_approved": {ID: "center.submission_approved", Class: ClassWorkflow, Title: "A submission was approved", Summary: "{{extension}} {{version}} was approved.",
		Vars: map[string]VarSpec{"extension": {VString, 80, nil, true}, "version": {VString, 40, nil, true}, "link": {VLink, 0, nil, true}}},
	"center.submission_rejected": {ID: "center.submission_rejected", Class: ClassWorkflow, Title: "A submission was rejected", Summary: "{{extension}} {{version}} was rejected. Open the center to read why.",
		Vars: map[string]VarSpec{"extension": {VString, 80, nil, true}, "version": {VString, 40, nil, true}, "link": {VLink, 0, nil, true}}},
	"center.version_yanked": {ID: "center.version_yanked", Class: ClassWorkflow, Title: "A version was yanked", Summary: "{{extension}} {{version}} was yanked: it is hidden from new installs. Open the center for the reason.",
		Vars: map[string]VarSpec{"extension": {VString, 80, nil, true}, "version": {VString, 40, nil, true}, "link": {VLink, 0, nil, true}}},
	"center.version_revoked": {ID: "center.version_revoked", Class: ClassWorkflow, Title: "A version was revoked", Summary: "{{extension}} {{version}} was revoked: subscribers stop trusting it. Open the center for the reason.",
		Vars: map[string]VarSpec{"extension": {VString, 80, nil, true}, "version": {VString, 40, nil, true}, "link": {VLink, 0, nil, true}}},
	"center.key_revoked": {ID: "center.key_revoked", Class: ClassWorkflow, Title: "A publisher key was revoked", Summary: "A signing key was revoked and what it signed was taken out of use. Open the center to see which versions.",
		Vars: map[string]VarSpec{"link": {VLink, 0, nil, true}}},
	"notify.channel_no_recipients": {ID: "notify.channel_no_recipients", Class: ClassWorkflow, Title: "A notification channel has no recipient left", Summary: "The channel {{channel}} lost its last recipient because a person was removed, so it sends to nobody. Open Access, then Notifications, and add a domain or an address under Recipients on that channel.",
		Vars: map[string]VarSpec{"channel": {VString, 80, nil, true}, "link": {VLink, 0, nil, true}}},
	"audit.chain_broken": {ID: "audit.chain_broken", Class: ClassWorkflow, Title: "The audit log failed its integrity check", Summary: "Rows of the audit log may have been changed or removed outside the server. Ask the person who runs the server to run `nebula audit verify` and treat this as a security incident.",
		Vars: map[string]VarSpec{"link": {VLink, 0, nil, true}}},
	"audit.row_key_unreadable": {ID: "audit.row_key_unreadable", Class: ClassWorkflow, Title: "The audit log cannot read its key", Summary: "The server could not read the audit log's signing key from the vault, so it takes no new keyed audit rows and actions that need an audit record are refused until it can. Ask the person who runs the server to check the vault, then restart.",
		Vars: map[string]VarSpec{"link": {VLink, 0, nil, true}}},
	"audit.checkpoint_late": {ID: "audit.checkpoint_late", Class: ClassWorkflow, Title: "The audit log is behind with its checkpoint", Summary: "The newest audit head has been waiting for its checkpoint because another process holds the checkpoint file lock. Audit rows are still written and the chain is intact, but the checkpoint that proves it is late. Ask the person who runs the server to look for a stopped or hung `nebula` command.",
		Vars: map[string]VarSpec{"link": {VLink, 0, nil, true}}},
	"store.version_blocked": {ID: "store.version_blocked", Class: ClassWorkflow, Title: "An extension was blocked", Summary: "{{extension}} {{version}} was blocked because a source you subscribed to revoked it. Open Extensions, then the Revocations tab, to see why.",
		Vars: map[string]VarSpec{"extension": {VString, 80, nil, true}, "version": {VString, 40, nil, true}, "link": {VLink, 0, nil, true}}},
	"store.extension_not_loaded": {ID: "store.extension_not_loaded", Class: ClassWorkflow, Title: "An extension was not loaded", Summary: "{{extension}} was not loaded because its manifest no longer passes the checks, or a title or name it uses is now taken by a first-party page. It is still on disk. Open Extensions, then ask its publisher for a fixed version or remove it.",
		Vars: map[string]VarSpec{"extension": {VString, 80, nil, true}, "link": {VLink, 0, nil, true}}},
	"store.extension_id_long": {ID: "store.extension_id_long", Class: ClassWorkflow, Title: "An extension id is longer than allowed", Summary: "{{extension}} has an id longer than 80 characters. It still loads and runs, but a new install or an update with an id that long is refused. Open Extensions, then ask its publisher for a version with a shorter id.",
		Vars: map[string]VarSpec{"extension": {VString, 80, nil, true}, "link": {VLink, 0, nil, true}}},
	"store.source_unreachable": {ID: "store.source_unreachable", Class: ClassWorkflow, Title: "Extension source {{source}} cannot be reached", Summary: "The extension source {{source}} did not answer several times in a row, so its revocations are not being read. Open the store to check it.",
		Vars: map[string]VarSpec{"source": {VString, 80, nil, true}, "link": {VLink, 0, nil, true}}},
	"test": {ID: "test", Class: ClassTest, Title: "Test notification", Summary: "This is a test message from Nebula. It carries no data.", Vars: map[string]VarSpec{}},
}

var linkRe = regexp.MustCompile(`^/[A-Za-z0-9/_.\-?=&%#]{0,199}$`)

// CheckVars checks the variables of a request against the template: the template exists, no unknown variable, every required one set,
// types and enums right, strings plain and short, links own paths. It never fills the template (the renderer does, after the content
// cap and the redaction, NOTIFICATIONS 7).
func CheckVars(template string, vars map[string]any) error {
	tp, ok := Templates[template]
	if !ok {
		return fmt.Errorf("unknown template %q", template)
	}
	for k := range vars {
		if _, ok := tp.Vars[k]; !ok {
			return fmt.Errorf("the template %s has no variable %q", template, k)
		}
	}
	for name, sp := range tp.Vars {
		v, set := vars[name]
		if !set {
			if sp.Required {
				return fmt.Errorf("variable %q is required", name)
			}
			continue
		}
		switch sp.Type {
		case VString:
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("variable %q must be text", name)
			}
			if utf8.RuneCountInString(s) > sp.Max {
				return fmt.Errorf("variable %q is longer than %d characters", name, sp.Max)
			}
			if err := plainValue(s); err != nil {
				return fmt.Errorf("variable %q: %w", name, err)
			}
		case VInt:
			n, ok := asInt(v)
			if !ok || n < 0 || n > 1_000_000_000 {
				return fmt.Errorf("variable %q must be a whole number", name)
			}
		case VEnum:
			s, ok := v.(string)
			if !ok || !contains(sp.Enum, s) {
				return fmt.Errorf("variable %q must be one of %s", name, strings.Join(sp.Enum, ", "))
			}
		case VLink:
			s, ok := v.(string)
			if !ok || !linkRe.MatchString(s) || strings.HasPrefix(s, "//") {
				return fmt.Errorf("variable %q must be a path on this site", name)
			}
		}
	}
	return nil
}

// plainValue refuses control, zero width and direction characters in a value. Markup characters are allowed here (a series label may hold
// them); the renderer escapes them for the target format, which is why the character rules of a name are stricter.
func plainValue(s string) error {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return errors.New("must not contain control, zero width or direction characters")
		}
	}
	return nil
}

func asInt(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		if n == float64(int64(n)) {
			return int64(n), true
		}
	}
	return 0, false
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// ---- hosts ----

var hostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidHost checks the egress host a channel type declares or a channel instance names (NOTIFICATIONS 8): one exact lower case public DNS
// name with at least two labels. Wildcards, IP literals in any notation, ports, paths, user info, single label names, loopback, local and
// internal names are refused here; the dialer applies the same rules to the resolved address again (S-106).
func ValidHost(h string) error {
	if h == "" || len(h) > 253 {
		return errors.New("a host is 1 to 253 characters")
	}
	if h != strings.ToLower(h) {
		return errors.New("a host is lower case")
	}
	if strings.ContainsAny(h, "*:/@[]\\ \t?#%") {
		return errors.New("a host is one exact name without wildcard, port, path or address brackets")
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return errors.New("a host is a name, not an IP address")
	}
	labels := strings.Split(h, ".")
	if len(labels) < 2 {
		return errors.New("a host needs at least two labels")
	}
	allDigitsOrHex := true
	for _, l := range labels {
		if !hostLabel.MatchString(l) {
			return errors.New("a host label is 1 to 63 letters, digits or dashes")
		}
		if !numericLabel.MatchString(l) {
			allDigitsOrHex = false
		}
	}
	if allDigitsOrHex { // decimal, octal and hex spellings of an address (2130706433, 0x7f.1)
		return errors.New("a host is a name, not an IP address")
	}
	last := labels[len(labels)-1]
	if last == "local" || last == "internal" || last == "localhost" || last == "lan" || last == "home" || last == "corp" || last == "intranet" || h == "localhost" {
		return errors.New("a host must be a public name (not local or internal)")
	}
	return nil
}

var numericLabel = regexp.MustCompile(`^(0x[0-9a-f]+|[0-9]+)$`)

// ---- limits ----

// Limits are the notification limits of a tenant (NOTIFICATIONS 11). The defaults are the `standard` values; the level ceiling
// (LevelLimitsFor) caps the tenant rate and the config keys are read live.
type Limits struct {
	TenantPerMin     int // notifications per tenant per minute
	ChannelPerMin    int // per channel per minute
	RecipientPerHour int // messages per address per hour, over all channels
	MaxRecipients    int // recipients per message
	StormThreshold   int // messages per group per 5 minutes before a digest replaces them
	QueueMax         int // queued messages per tenant
	RetryMax         int // delivery attempts after the first
}

// DefaultLimits are the standard level defaults of the design.
func DefaultLimits() Limits {
	return Limits{TenantPerMin: 120, ChannelPerMin: 30, RecipientPerHour: 20, MaxRecipients: 25, StormThreshold: 10, QueueMax: 5000, RetryMax: 5}
}

// LevelLimits are the controls of SECURITY-LEVELS C24 for one level.
type LevelLimits struct {
	TenantPerMin                int  // ceiling of notify.rate.tenant_per_min
	ThirdPartyOperatorHostsOnly bool // true: a third party host must be on the operator's allowlist (notify.allowed_hosts), no tenant statement is enough
	ExternalRecipientMaxDays    int  // longest approval of an external recipient; 0: external recipients are refused
}

// LevelLimitsFor returns the C24 values of a level. An unknown level is read as the strictest (fail closed).
func LevelLimitsFor(level string) LevelLimits {
	switch level {
	case "open":
		return LevelLimits{TenantPerMin: 240, ExternalRecipientMaxDays: 90}
	case "standard":
		return LevelLimits{TenantPerMin: 120, ExternalRecipientMaxDays: 30}
	case "strict":
		return LevelLimits{TenantPerMin: 60, ThirdPartyOperatorHostsOnly: true, ExternalRecipientMaxDays: 7}
	}
	return LevelLimits{TenantPerMin: 30, ThirdPartyOperatorHostsOnly: true}
}

// Config keys (registered in cmd/nebula/wire_alerting.go).
const (
	KeyThirdParty        = "notify.third_party"
	KeyAllowedHosts      = "notify.allowed_hosts"
	KeyInternalHosts     = "notify.internal_hosts"
	KeyRateTenantPerMin  = "notify.rate.tenant_per_min"
	KeyRateChannelPerMin = "notify.rate.channel_per_min"
	KeyRateRecipientHour = "notify.rate.recipient_per_hour"
	KeyMaxRecipients     = "notify.max_recipients"
	KeyStormThreshold    = "notify.storm.threshold"
	KeyQueueMax          = "notify.queue.max"
	KeyRetryMax          = "notify.retry.max"
	KeySystemReceivers   = "notify.system.receivers"
	KeyLinkOrigin        = "notify.link_origin"
)
