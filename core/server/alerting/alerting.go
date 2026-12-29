// Package alerting holds the types and the closed rules of alerting (X34.2a, ADR 0010, docs/ALERTING.md): the rule, group, silence and
// routing policy models with their validators, the label registry, the alert states, the binding hash that decides when an edit needs a
// new approval, and the limits by security level (SECURITY-LEVELS C23 and C25).
//
// Nothing here evaluates or sends anything. The store, the state machine, the job kind `alert.evaluate` and the router are X34.2d and
// X34.2e; they use these types, so what a rule may contain is decided in one place. The rules that matter for safety are in the
// validators: a rule carries no recipient, channel or URL (labels come only from the tenant's registry), names are plain text, a silence
// always has a reason and an end, and an anomaly rule has exactly one source.
package alerting

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/notify"
)

// ---- durations ----

// Duration is a time span that travels as a string: a whole number and one of s, m, h, d ("30s", "5m", "4h", "7d"). More than a year,
// a negative or an unparseable value is refused.
type Duration time.Duration

var durRe = regexp.MustCompile(`^([0-9]{1,6})([smhd])$`)

const maxDuration = 365 * 24 * time.Hour

// ParseDuration reads the string form.
func ParseDuration(s string) (Duration, error) {
	m := durRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("a duration is a number and s, m, h or d (for example 5m), not %q", s)
	}
	n, _ := strconv.ParseInt(m[1], 10, 64)
	unit := map[string]time.Duration{"s": time.Second, "m": time.Minute, "h": time.Hour, "d": 24 * time.Hour}[m[2]]
	d := time.Duration(n) * unit
	if d > maxDuration {
		return 0, errors.New("a duration is at most one year")
	}
	return Duration(d), nil
}

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errors.New("a duration is a string such as 5m")
	}
	v, err := ParseDuration(s)
	if err != nil {
		return err
	}
	*d = v
	return nil
}

func (d Duration) MarshalJSON() ([]byte, error) {
	t := time.Duration(d)
	switch {
	case t != 0 && t%(24*time.Hour) == 0:
		return json.Marshal(strconv.FormatInt(int64(t/(24*time.Hour)), 10) + "d")
	case t != 0 && t%time.Hour == 0:
		return json.Marshal(strconv.FormatInt(int64(t/time.Hour), 10) + "h")
	case t != 0 && t%time.Minute == 0 && t < time.Hour:
		return json.Marshal(strconv.FormatInt(int64(t/time.Minute), 10) + "m")
	}
	return json.Marshal(strconv.FormatInt(int64(t/time.Second), 10) + "s")
}

// ---- label registry ----

// MaxLabels is the most labels a rule may carry; MaxLabelValue is the longest value.
const (
	MaxLabels     = 16
	MaxLabelValue = 64
)

var labelKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// LabelDef is one entry of the tenant's label registry (`alerting.labels`). A rule may only use keys of the registry, with values of the
// enum or matching the pattern; this is what stops an author inventing `team=attacker-room` or `severity=page` beyond what an admin allowed
// (ALERTING 2). External marks keys that may appear in a message to an external channel.
type LabelDef struct {
	Key      string   `json:"key"`
	Enum     []string `json:"enum,omitempty"`
	Pattern  string   `json:"pattern,omitempty"`
	External bool     `json:"external,omitempty"`
}

// LabelRegistry is the list of allowed labels.
type LabelRegistry []LabelDef

// Valid checks the registry itself (an admin edit): key syntax, unique keys, patterns that compile.
func (r LabelRegistry) Valid() error {
	seen := map[string]bool{}
	for _, d := range r {
		if !labelKeyRe.MatchString(d.Key) {
			return fmt.Errorf("label key %q: lower case letters, digits and _, starting with a letter, at most 32", d.Key)
		}
		if seen[d.Key] {
			return fmt.Errorf("label key %q is listed twice", d.Key)
		}
		seen[d.Key] = true
		if d.Pattern != "" {
			if len(d.Pattern) > 200 {
				return fmt.Errorf("label %q: the pattern is longer than 200 characters", d.Key)
			}
			if _, err := regexp.Compile(d.Pattern); err != nil {
				return fmt.Errorf("label %q: the pattern does not compile", d.Key)
			}
		}
		for _, v := range d.Enum {
			if err := labelValue(v); err != nil {
				return fmt.Errorf("label %q: %w", d.Key, err)
			}
		}
	}
	return nil
}

func labelValue(v string) error {
	if utf8.RuneCountInString(v) > MaxLabelValue {
		return fmt.Errorf("a label value is at most %d characters", MaxLabelValue)
	}
	for _, r := range v {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return errors.New("a label value must not contain control, zero width or direction characters")
		}
	}
	return nil
}

// Has reports whether the registry lists the key.
func (r LabelRegistry) Has(key string) bool {
	for _, d := range r {
		if d.Key == key {
			return true
		}
	}
	return false
}

// External reports whether the key may appear in a message to an external channel.
func (r LabelRegistry) External(key string) bool {
	for _, d := range r {
		if d.Key == key {
			return d.External
		}
	}
	return false
}

// Check validates the labels of a rule.
func (r LabelRegistry) Check(labels map[string]string) error {
	if len(labels) > MaxLabels {
		return fmt.Errorf("a rule has at most %d labels", MaxLabels)
	}
	for k, v := range labels {
		var def *LabelDef
		for i := range r {
			if r[i].Key == k {
				def = &r[i]
			}
		}
		if def == nil {
			return fmt.Errorf("the label %q is not in the label registry", k)
		}
		if err := labelValue(v); err != nil {
			return fmt.Errorf("label %q: %w", k, err)
		}
		if len(def.Enum) > 0 {
			ok := false
			for _, e := range def.Enum {
				ok = ok || e == v
			}
			if !ok {
				return fmt.Errorf("label %q: %q is not one of %s", k, v, strings.Join(def.Enum, ", "))
			}
		}
		if def.Pattern != "" {
			if !regexp.MustCompile(def.Pattern).MatchString(v) {
				return fmt.Errorf("label %q: the value does not match the allowed pattern", k)
			}
		}
	}
	return nil
}

// ---- rules ----

// Expression kinds.
const (
	ExprQuery      = "query"
	ExprSavedQuery = "savedQuery"
	ExprAnomaly    = "anomaly"
)

// Expr is what a rule measures.
type Expr struct {
	Kind       string `json:"kind"`
	Datasource string `json:"datasource,omitempty"`
	Query      string `json:"query,omitempty"`
	// Language is the query language of an inline query (ppl, promql, sql). Empty: the first language of the data source type. It is part of the
	// binding hash only when set, so a rule approved before it existed keeps its approval.
	Language    string         `json:"language,omitempty"`
	Params      map[string]any `json:"params,omitempty"`
	SavedQuery  string         `json:"id,omitempty"`
	SavedRev    int            `json:"revision,omitempty"`
	SavedHash   string         `json:"contentHash,omitempty"` // set at approval; "latest" waits for re-approval (S-096)
	Source      *Expr          `json:"source,omitempty"`
	Detector    string         `json:"detector,omitempty"`
	Sensitivity string         `json:"sensitivity,omitempty"`
	Seasonality string         `json:"seasonality,omitempty"`
}

// Condition is when the measured value is bad.
type Condition struct {
	Op     string   `json:"op"`
	Value  float64  `json:"value,omitempty"`
	Reduce string   `json:"reduce,omitempty"`
	Window Duration `json:"window,omitempty"`
}

// Rule is one alert rule. It carries no recipient, channel or URL (ADR 0010 decision 2).
type Rule struct {
	ID         string            `json:"id"`
	Group      string            `json:"group"`
	Name       string            `json:"name"`
	Expr       Expr              `json:"expr"`
	Condition  Condition         `json:"condition"`
	For        Duration          `json:"for,omitempty"`
	KeepFiring Duration          `json:"keepFiring,omitempty"`
	NoData     string            `json:"noData,omitempty"`
	OnError    string            `json:"onError,omitempty"`
	Severity   string            `json:"severity,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	// RouteLabelKeys lists the keys of data (series) labels that routing may look at (at most MaxRouteLabelKeys). Routing otherwise sees only the
	// rule's own labels and its severity, so a value in the data can never select a route (R93-01). It is part of the binding hash only when
	// set, so a rule approved before it existed keeps its approval; listing a key needs a new approval.
	RouteLabelKeys []string `json:"routeLabelKeys,omitempty"`
	State          string   `json:"state,omitempty"`
	Version        int      `json:"version,omitempty"`
}

// Group is the unit that is scheduled (job kind alert.evaluate) and bound to a service identity.
type Group struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Interval    Duration `json:"interval"`
	Identity    string   `json:"identity"`
	Rules       []Rule   `json:"rules"`
	State       string   `json:"state,omitempty"`
	PausedUntil string   `json:"pausedUntil,omitempty"`
	PauseReason string   `json:"pauseReason,omitempty"`
}

// MaxGroupRules is the most rules of one group; MaxQueryLen the longest query text; MaxFor the longest `for` and `keepFiring`.
const (
	MaxGroupRules = 50
	MaxQueryLen   = 8192
	MaxFor        = 24 * time.Hour
)

var (
	idRe           = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	detectRe       = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9-]+)+$`)
	ops            = []string{"gt", "gte", "lt", "lte", "eq", "ne"}
	queryLanguages = []string{"ppl", "promql", "sql"}
	reduces        = []string{"last", "avg", "min", "max", "sum", "count"}
	sens           = []string{"low", "medium", "high"}
	seasons        = []string{"none", "daily", "weekly", "auto"}
	ruleSt         = []string{"", "draft", "active", "paused", "pending_review", "denied"}
	noDatas        = []string{"", "nodata", "ok", "keep"}
	onErrs         = []string{"", "error", "keep"}
	sevs           = []string{"", "info", "warning", "critical"}
)

func in(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func checkExpr(e Expr, nested bool) error {
	switch e.Kind {
	case ExprQuery:
		if !idRe.MatchString(e.Datasource) {
			return errors.New("a query rule names its datasource")
		}
		if strings.TrimSpace(e.Query) == "" || len(e.Query) > MaxQueryLen {
			return fmt.Errorf("the query has 1 to %d characters", MaxQueryLen)
		}
		if e.Language != "" && !in(queryLanguages, e.Language) {
			return errors.New("language is ppl, promql or sql")
		}
		if len(e.Params) > 32 {
			return errors.New("a query has at most 32 parameters")
		}
		for k, v := range e.Params {
			switch v.(type) {
			case string, float64, int, int64, bool:
			default:
				return fmt.Errorf("parameter %q must be text, a number or a boolean", k)
			}
		}
	case ExprSavedQuery:
		if e.Language != "" {
			return errors.New("a saved query has its own language")
		}
		if !idRe.MatchString(e.SavedQuery) {
			return errors.New("a saved query rule names the saved query")
		}
	case ExprAnomaly:
		if nested {
			return errors.New("an anomaly rule cannot be the source of another")
		}
		if e.Source == nil {
			return errors.New("an anomaly rule needs a source query")
		}
		if err := checkExpr(*e.Source, true); err != nil {
			return err
		}
		if !detectRe.MatchString(e.Detector) {
			return errors.New("an anomaly rule names its detector (a dotted id)")
		}
		if !in(sens, e.Sensitivity) {
			return errors.New("sensitivity is low, medium or high")
		}
		if e.Seasonality != "" && !in(seasons, e.Seasonality) {
			return errors.New("seasonality is none, daily, weekly or auto")
		}
	default:
		return fmt.Errorf("unknown expression kind %q", e.Kind)
	}
	return nil
}

// ValidateRule checks a rule against the label registry. It checks shape and safety; whether the author may query the datasource is the
// engine's decision at save and at every run (ALERTING 3.2).
func ValidateRule(r Rule, reg LabelRegistry) error {
	if !idRe.MatchString(r.ID) {
		return errors.New("a rule has an id")
	}
	if !idRe.MatchString(r.Group) {
		return errors.New("a rule belongs to a group")
	}
	if err := notify.PlainName(r.Name); err != nil {
		return err
	}
	if err := checkExpr(r.Expr, false); err != nil {
		return err
	}
	c := r.Condition
	switch {
	case r.Expr.Kind == ExprAnomaly:
		if c.Op != "outside_band" {
			return errors.New("an anomaly rule fires on outside_band")
		}
	case c.Op == "absent":
	case in(ops, c.Op):
		if !in(reduces, c.Reduce) {
			return errors.New("reduce is last, avg, min, max, sum or count")
		}
	default:
		return fmt.Errorf("unknown condition %q", c.Op)
	}
	if time.Duration(r.For) > MaxFor || time.Duration(r.KeepFiring) > MaxFor || time.Duration(c.Window) > MaxFor {
		return errors.New("for, keepFiring and window are at most 24 hours")
	}
	if !in(noDatas, r.NoData) || !in(onErrs, r.OnError) || !in(sevs, r.Severity) || !in(ruleSt, r.State) {
		return errors.New("noData, onError, severity or state has an unknown value")
	}
	if err := checkRouteLabelKeys(r.RouteLabelKeys); err != nil {
		return err
	}
	return reg.Check(r.Labels)
}

// MaxRouteLabelKeys is the most data label keys one rule may let routing see.
const MaxRouteLabelKeys = 8

func checkRouteLabelKeys(keys []string) error {
	if len(keys) > MaxRouteLabelKeys {
		return fmt.Errorf("routeLabelKeys has at most %d keys", MaxRouteLabelKeys)
	}
	seen := map[string]bool{}
	for _, k := range keys {
		if !labelKeyRe.MatchString(k) || k == "severity" || strings.HasPrefix(k, "series_") {
			return fmt.Errorf("routeLabelKeys: %q is not a usable label key (lower case letters, digits and _, at most 32; not severity)", k)
		}
		if seen[k] {
			return fmt.Errorf("routeLabelKeys lists %q twice", k)
		}
		seen[k] = true
	}
	return nil
}

// routingLabels are the labels routing may look at for an instance of a rule: the rule's own labels, then the data labels whose key the rule
// listed in RouteLabelKeys (never over a rule label). The severity is added by RouteInstance from the rule.
func routingLabels(r Rule, labels map[string]string) map[string]string {
	out := make(map[string]string, len(r.Labels))
	for k, v := range r.Labels {
		out[k] = v
	}
	for _, k := range r.RouteLabelKeys {
		if _, own := r.Labels[k]; own {
			continue
		}
		if v, ok := labels[k]; ok {
			out[k] = v
		}
	}
	return out
}

// ValidateGroup checks a group and each of its rules. floor is the smallest interval the level and the config allow.
func ValidateGroup(g Group, reg LabelRegistry, floor time.Duration) error {
	if !idRe.MatchString(g.ID) {
		return errors.New("a group has an id")
	}
	if err := notify.PlainName(g.Name); err != nil {
		return err
	}
	if time.Duration(g.Interval) < floor || time.Duration(g.Interval) > 24*time.Hour {
		return fmt.Errorf("the interval is between %s and 24h", floor)
	}
	if g.Identity == "" {
		return errors.New("a group is bound to a service identity (purpose alert)")
	}
	if len(g.Rules) == 0 || len(g.Rules) > MaxGroupRules {
		return fmt.Errorf("a group has 1 to %d rules", MaxGroupRules)
	}
	seen := map[string]bool{}
	for _, r := range g.Rules {
		if seen[r.ID] {
			return fmt.Errorf("rule id %q is used twice", r.ID)
		}
		seen[r.ID] = true
		if r.Group != g.ID {
			return fmt.Errorf("rule %q belongs to another group", r.ID)
		}
		if err := ValidateRule(r, reg); err != nil {
			return fmt.Errorf("rule %q: %w", r.ID, err)
		}
	}
	return nil
}

// BindingHash is the hash an approval binds (ALERTING 3.2): what could widen authority (datasource, query text or the saved query's
// content hash, anomaly detector and source). Thresholds, durations, severity, labels, annotations and names are not in it, so tuning an
// alert does not need a new approval.
func (r Rule) BindingHash() string {
	h := sha256.New()
	writeExpr(h, r.Expr)
	if len(r.RouteLabelKeys) > 0 {
		keys := append([]string(nil), r.RouteLabelKeys...)
		sort.Strings(keys)
		fmt.Fprintf(h, "routekeys\x00%s\x00", strings.Join(keys, "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// BindingHash of a group covers its identity, interval and the hash of every rule (by id order).
func (g Group) BindingHash() string {
	h := sha256.New()
	fmt.Fprintf(h, "group\x00%s\x00%d\x00%s\x00", g.ID, time.Duration(g.Interval), g.Identity)
	rules := append([]Rule(nil), g.Rules...)
	sort.Slice(rules, func(i, j int) bool { return rules[i].ID < rules[j].ID })
	for _, r := range rules {
		fmt.Fprintf(h, "rule\x00%s\x00%s\x00", r.ID, r.BindingHash())
	}
	return hex.EncodeToString(h.Sum(nil))
}

func writeExpr(h interface{ Write([]byte) (int, error) }, e Expr) {
	fmt.Fprintf(h, "expr\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00", e.Kind, e.Datasource, e.Query, e.SavedQuery, e.SavedHash, e.Detector)
	keys := make([]string, 0, len(e.Params))
	for k := range e.Params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b, _ := json.Marshal(e.Params[k])
		fmt.Fprintf(h, "param\x00%s\x00%s\x00", k, b)
	}
	if e.Language != "" {
		fmt.Fprintf(h, "lang\x00%s\x00", e.Language)
	}
	if e.Source != nil {
		writeExpr(h, *e.Source)
	}
}

// ---- states ----

// State is the state of one alert instance (ALERTING 4).
type State string

const (
	StateNormal    State = "normal"
	StatePending   State = "pending"
	StateFiring    State = "firing"
	StateResolving State = "resolving"
	StateResolved  State = "resolved"
	StateNoData    State = "nodata"
	StateError     State = "error"
)

// Valid reports a known state.
func (s State) Valid() bool {
	return in([]string{"normal", "pending", "firing", "resolving", "resolved", "nodata", "error"}, string(s))
}

// Notifies reports whether a transition is a notification event: only a change to firing, resolved, nodata or error is; pending and
// resolving never are, and staying in a state is not a transition.
func Notifies(from, to State) bool {
	if from == to {
		return false
	}
	return to == StateFiring || to == StateResolved || to == StateNoData || to == StateError
}

// ---- silences ----

// Matcher selects alert instances by a label.
type Matcher struct {
	Key   string `json:"key"`
	Op    string `json:"op"` // = != =~ !~
	Value string `json:"value"`
}

// MaxMatchers is the most matchers of a silence or a route; MaxRegex the longest regular expression (RE2 semantics: linear time).
const (
	MaxMatchers = 10
	MaxRegex    = 200
)

func (m Matcher) valid() error {
	if !labelKeyRe.MatchString(m.Key) {
		return fmt.Errorf("matcher key %q is not a label key", m.Key)
	}
	if utf8.RuneCountInString(m.Value) > MaxRegex {
		return fmt.Errorf("a matcher value is at most %d characters", MaxRegex)
	}
	switch m.Op {
	case "=", "!=":
	case "=~", "!~":
		if _, err := regexp.Compile("^(?:" + m.Value + ")$"); err != nil {
			return errors.New("the regular expression does not compile")
		}
	default:
		return fmt.Errorf("matcher operator %q is not = != =~ !~", m.Op)
	}
	return nil
}

// Match applies the matcher to a label set (a missing label is the empty string). Regular expressions are anchored.
func (m Matcher) Match(labels map[string]string) (bool, error) {
	if err := m.valid(); err != nil {
		return false, err
	}
	v := labels[m.Key]
	switch m.Op {
	case "=":
		return v == m.Value, nil
	case "!=":
		return v != m.Value, nil
	}
	re := regexp.MustCompile("^(?:" + m.Value + ")$")
	if m.Op == "=~" {
		return re.MatchString(v), nil
	}
	return !re.MatchString(v), nil
}

// Silence mutes notifications (never evaluation, state or history) for instances that match every matcher.
type Silence struct {
	ID        string    `json:"id"`
	Matchers  []Matcher `json:"matchers"`
	RuleIDs   []string  `json:"ruleIds,omitempty"`
	StartsAt  time.Time `json:"startsAt"`
	EndsAt    time.Time `json:"endsAt"`
	Reason    string    `json:"reason"`
	CreatedBy string    `json:"createdBy,omitempty"`
}

// ValidateSilence checks a new silence against the rules of ALERTING 6 that do not need the store: a reason, an end, a maximum duration
// by level (C23), valid matchers. That the silencer may write every selected rule, and that a broad silence has an admin with step-up,
// are decisions of the service.
func ValidateSilence(s Silence, now time.Time, level string) error {
	if err := notify.PlainText(s.Reason, 3, 200); err != nil {
		return fmt.Errorf("the reason: %w", err)
	}
	if len(s.Matchers) == 0 && len(s.RuleIDs) == 0 {
		return errors.New("a silence selects something: at least one matcher or rule")
	}
	if len(s.Matchers) > MaxMatchers {
		return fmt.Errorf("a silence has at most %d matchers", MaxMatchers)
	}
	for _, m := range s.Matchers {
		if err := m.valid(); err != nil {
			return err
		}
	}
	if s.EndsAt.IsZero() {
		return errors.New("a silence has an end; there is no indefinite silence")
	}
	if !s.EndsAt.After(s.StartsAt) {
		return errors.New("the silence must end after it starts")
	}
	if s.StartsAt.Before(now.Add(-5 * time.Minute)) {
		return errors.New("a silence cannot start in the past")
	}
	max := time.Duration(LevelLimitsFor(level).SilenceMaxHours) * time.Hour
	if s.EndsAt.Sub(now) > max {
		return fmt.Errorf("a silence lasts at most %d hours at this level", LevelLimitsFor(level).SilenceMaxHours)
	}
	return nil
}

// BroadSilenceRules is the number of selected rules above which a silence needs an alert admin with step-up.
const BroadSilenceRules = 10

// Broad reports whether a silence needs an alert admin with step-up (ALERTING 6 rule 3): it selects more than BroadSilenceRules rules, or
// it has no positive anchor (no rule id and no equality matcher with a value), such as a match all regular expression or only negations.
func (s Silence) Broad(matchedRules int) bool {
	if matchedRules > BroadSilenceRules {
		return true
	}
	if len(s.RuleIDs) > 0 {
		return false
	}
	for _, m := range s.Matchers {
		if m.Op == "=" && m.Value != "" {
			return false
		}
	}
	return true
}

// ---- routing policy ----

// Receiver is where a routed alert goes: a channel (empty: the banner and Home only, nothing leaves) and, for channels that address
// people, a subset of the channel's recipient allowlist.
type Receiver struct {
	ID             string   `json:"id"`
	Channel        string   `json:"channel,omitempty"`
	Recipients     []string `json:"recipients,omitempty"`
	SendResolved   bool     `json:"sendResolved,omitempty"`
	LabelsIncluded []string `json:"labelsIncluded,omitempty"`
}

// Route is one node of the routing policy.
type Route struct {
	Match          []Matcher `json:"match"`
	Receiver       string    `json:"receiver"`
	GroupBy        []string  `json:"groupBy,omitempty"`
	GroupWait      Duration  `json:"groupWait,omitempty"`
	GroupInterval  Duration  `json:"groupInterval,omitempty"`
	RepeatInterval Duration  `json:"repeatInterval,omitempty"`
	Continue       bool      `json:"continue,omitempty"`
}

// Escalation changes the receiver of an unacknowledged critical alert after a time.
type Escalation struct {
	After Duration `json:"after"`
	To    string   `json:"to"`
}

// Policy is the routing policy (`nebula.alerting.policy`), owned by an alert admin.
type Policy struct {
	Receivers  []Receiver   `json:"receivers"`
	Routes     []Route      `json:"routes"`
	Default    string       `json:"default"`
	Escalation []Escalation `json:"escalation,omitempty"`
}

// Policy limits.
const (
	MaxRecipients     = 25
	MaxRoutes         = 100
	MinRepeatInterval = 5 * time.Minute
)

func validRecipient(a string) error {
	if a == "" || len(a) > 254 || strings.ContainsAny(a, " \t\r\n,;<>\"'\\") {
		return fmt.Errorf("recipient %q is not a plain address or handle", a)
	}
	for _, r := range a {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("recipient %q is not a plain address or handle", a)
		}
	}
	return nil
}

// ValidatePolicy checks the shape of a policy: a default receiver, unique receivers, routes that name existing receivers, valid matchers,
// no repeat interval under five minutes, at most 25 recipients per receiver, labels only from the registry. That the author holds `use` on
// each channel and that recipients are on the channel's allowlist are checks of the service, live at save and at each send.
func ValidatePolicy(p Policy, reg LabelRegistry) error {
	ids := map[string]bool{}
	for _, r := range p.Receivers {
		if !idRe.MatchString(r.ID) {
			return fmt.Errorf("receiver id %q is not valid", r.ID)
		}
		if ids[r.ID] {
			return fmt.Errorf("receiver %q is listed twice", r.ID)
		}
		ids[r.ID] = true
		if r.Channel == "" && (len(r.Recipients) > 0 || len(r.LabelsIncluded) > 0) {
			return fmt.Errorf("receiver %q has no channel (banner only), so it has no recipients or labels", r.ID)
		}
		if len(r.Recipients) > MaxRecipients {
			return fmt.Errorf("receiver %q has more than %d recipients", r.ID, MaxRecipients)
		}
		for _, a := range r.Recipients {
			if err := validRecipient(a); err != nil {
				return err
			}
		}
		for _, k := range r.LabelsIncluded {
			if !reg.Has(k) {
				return fmt.Errorf("receiver %q includes the label %q, which is not in the registry", r.ID, k)
			}
		}
	}
	if p.Default == "" || !ids[p.Default] {
		return errors.New("the policy needs a default receiver that exists")
	}
	if len(p.Routes) > MaxRoutes {
		return fmt.Errorf("a policy has at most %d routes", MaxRoutes)
	}
	for i, r := range p.Routes {
		if !ids[r.Receiver] {
			return fmt.Errorf("route %d names the receiver %q, which does not exist", i+1, r.Receiver)
		}
		if len(r.Match) > MaxMatchers {
			return fmt.Errorf("route %d has more than %d matchers", i+1, MaxMatchers)
		}
		for _, m := range r.Match {
			if err := m.valid(); err != nil {
				return fmt.Errorf("route %d: %w", i+1, err)
			}
		}
		for _, k := range r.GroupBy {
			if !labelKeyRe.MatchString(k) {
				return fmt.Errorf("route %d: groupBy key %q is not a label key", i+1, k)
			}
		}
		if r.RepeatInterval != 0 && time.Duration(r.RepeatInterval) < MinRepeatInterval {
			return fmt.Errorf("route %d: the repeat interval is at least 5m", i+1)
		}
		if time.Duration(r.GroupWait) > time.Hour || time.Duration(r.GroupInterval) > 24*time.Hour || time.Duration(r.RepeatInterval) > 7*24*time.Hour {
			return fmt.Errorf("route %d: a grouping time is too long", i+1)
		}
	}
	for i, e := range p.Escalation {
		if !ids[e.To] || time.Duration(e.After) < time.Minute {
			return fmt.Errorf("escalation %d needs an existing receiver and at least 1m", i+1)
		}
	}
	return nil
}

// ---- limits ----

// Limits are the evaluation limits of ALERTING 3.3, the `standard` defaults; the config keys are read live.
type Limits struct {
	MaxRules         int
	MaxGroupRules    int
	MaxSeries        int
	GroupTimeout     time.Duration
	EvalBudgetPerMin int
	ErrorPauseAfter  int
	NoDataRounds     int
}

// DefaultLimits are the defaults of the design.
func DefaultLimits() Limits {
	return Limits{MaxRules: 500, MaxGroupRules: MaxGroupRules, MaxSeries: 1000, GroupTimeout: 20 * time.Second, EvalBudgetPerMin: 600, ErrorPauseAfter: 20, NoDataRounds: 3}
}

// LevelLimits are the controls C23 (silence and pause maximum, hours) and C25 (history retention, days) for one level.
type LevelLimits struct {
	SilenceMaxHours int
	HistoryDays     int
}

// LevelLimitsFor returns the values of a level; an unknown level is read as the strictest (fail closed).
func LevelLimitsFor(level string) LevelLimits {
	switch level {
	case "open", "standard":
		return LevelLimits{SilenceMaxHours: 168, HistoryDays: 90}
	case "strict":
		return LevelLimits{SilenceMaxHours: 24, HistoryDays: 30}
	}
	return LevelLimits{SilenceMaxHours: 4, HistoryDays: 14}
}

// SystemSilenceMaxHours is the longest admin silence of a system signal (NOTIFICATIONS 12), at every level.
const SystemSilenceMaxHours = 4

// Config keys (registered in cmd/nebula/wire_alerting.go).
const (
	KeyEnabled          = "alerting.enabled"
	KeyMaxRules         = "alerting.max_rules"
	KeyMaxGroupRules    = "alerting.max_group_rules"
	KeyMaxSeries        = "alerting.max_series"
	KeyGroupTimeoutSec  = "alerting.group_timeout_sec"
	KeyEvalBudgetPerMin = "alerting.eval_budget_per_min"
	KeyErrorPauseAfter  = "alerting.error_pause_after"
	KeyLabels           = "alerting.labels"
	KeyNoDataRounds     = "alerting.nodata_rounds"
	KeySilenceMaxHours  = "alerting.silence.max_hours"
	KeyHistoryDays      = "alerting.history_days"
	KeyAgentTools       = "alerting.agent_tools"
	KeyAnomalyEnabled   = "anomaly.enabled"
	KeyAnomalyMaxModels = "anomaly.max_models"
	KeyAnomalyMaxSeries = "anomaly.max_series"
	KeyAnomalyAIExplain = "anomaly.ai_explain"
)
