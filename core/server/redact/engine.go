package redact

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Sink names where a value is going. Each sink has a spec (profile floor, field registry, caps) registered with the engine.
type Sink string

const (
	SinkLog         Sink = "log"
	SinkTraceAttr   Sink = "trace.attr"
	SinkTraceEvent  Sink = "trace.event"
	SinkAudit       Sink = "audit"
	SinkTelemetry   Sink = "telemetry"
	SinkJourney     Sink = "journey"
	SinkAgentEgress Sink = "agent.egress"
	SinkDebugRing   Sink = "debug.ring"
	SinkMetricLabel Sink = "metric.label"
	// SinkWorkflowRun is what a workflow run stores: parameters, step outputs and results (X41.2a, WORKFLOWS 9.4). Data the tenant
	// queried is expected here, so strings may be long; the credential floor, field names and the size caps still apply.
	SinkWorkflowRun Sink = "workflow.run"
	// SinkSchedulerRun is what the scheduler stores about a run and a job: the result summary, the error text and the check of job
	// parameters (X35.2, SCHEDULER 7). Same floor and caps as a workflow run; a value that changes here is never stored as is.
	SinkSchedulerRun Sink = "scheduler.run"
	// SinkNotify is the redaction profile `notify` (X34.2b, NOTIFICATIONS 7): every value that goes into a notification message (a variable, a label
	// value, an item) passes it after the content cap and before escaping. The credential floor always applies and cannot be relaxed; the caps are
	// short because a message is read by a person and sent to a third party; the stored delivery record holds a hash, never the body.
	SinkNotify Sink = "notify"
	// SinkReport is the redaction profile `report` (X35.6a, REPORTING 3): every cell and header of a report artifact passes it before the
	// artifact is stored. Floor rules only: a credential never ships in a report. It is not a PII scrubber (that is masking in the query
	// engine), so values are not capped and the identity patterns are not applied. A hit fails the run closed.
	SinkReport Sink = "report"
)

// Profile is how strict a sink is. A sink spec has a minimum; the engine profile can only raise it (a level raises the floor).
type Profile int

const (
	// ProfileProd masks sensitive fields and patterns. It is the zero value: an unconfigured engine is a production engine.
	ProfileProd Profile = iota
	// ProfileStrict drops sensitive fields instead of masking them.
	ProfileStrict
	// ProfileDev keeps the credential floor and text hygiene and lifts the personal data rules and size caps. Only the debug
	// ring may use it, and only in an eligible developer process (OBSERVABILITY-E2E 4.1); every other sink is raised to prod.
	ProfileDev
)

// rank orders profiles by strictness: dev < prod < strict.
func (p Profile) rank() int {
	switch p {
	case ProfileDev:
		return 0
	case ProfileStrict:
		return 2
	}
	return 1
}

// SinkSpec configures one sink.
type SinkSpec struct {
	// Profile is the minimum profile for this sink.
	Profile Profile
	// Registered, when non nil, lists the top level fields the sink accepts; every other field of a map value is dropped (not
	// redacted). Nil means free form: rules 1 to 3 plus caps.
	Registered []string
	// FloorOnly applies only the credential floor (and the budget); the sink's own data classes decide the rest. Agent egress.
	FloorOnly bool
	// Mark overrides the replacement text; empty means "[redacted:<class>]".
	Mark string
	// MaxString caps one string value in bytes (default 1024); MaxInput caps what is scanned of it (default 64 KiB). Zero
	// MaxString with FloorOnly means no cap.
	MaxString, MaxInput int
	// MaxNodes caps the nodes of a structured value (default 2048); MaxDepth the nesting (default 12).
	MaxNodes, MaxDepth int
	// MaskFreeText masks fields named like free text (message, body, prompt, ...) and query text becomes hash and length.
	MaskFreeText bool
	// Durable marks sinks that persist: the allow list can never keep personal identity data in them.
	Durable bool
	// NoBudget disables the time budget (the input cap still applies). Only for floor-only sinks with RE2 linear cost.
	NoBudget bool
	// MaxTotal caps the bytes of all strings of one value (default 1 MiB); the rest is dropped.
	MaxTotal int

	reg map[string]bool
}

// Allow is one allow list entry: a field name (normalized with the same word splitting) or dotted path that is known to be safe
// and skips the field name and pattern rules (never the credential floor; in a durable sink never the identity patterns).
type Allow struct {
	Sink  Sink // empty: every sink
	Field string
}

// Options configures NewEngine.
type Options struct {
	Profile Profile
	// Allow is added to the built in allow list (ids, hashes, counts that look like secrets or identity data).
	Allow []Allow
	// BudgetPerKiB is the time per KiB of input before a value is dropped (default 200 microseconds, on top of a 25 ms base that
	// absorbs scheduling delays on a loaded host; the input cap bounds the real cost).
	BudgetPerKiB time.Duration
	// Now is for tests.
	Now func() time.Time
}

// Report says what happened to one value. It never holds matched text.
type Report struct {
	Counts    map[string]int // per rule class
	Dropped   int            // fields or values removed (unregistered, budget, panic, unknown type, strict profile)
	BudgetHit bool
	Panicked  bool
}

// Total is the number of replacements and drops.
func (r Report) Total() int {
	n := r.Dropped
	for _, c := range r.Counts {
		n += c
	}
	return n
}

func (r *Report) add(class string) {
	if r.Counts == nil {
		r.Counts = map[string]int{}
	}
	r.Counts[class]++
}

// Engine applies the rules. It is safe for concurrent use. Registrations must happen before first use.
type Engine struct {
	profile Profile
	budget  time.Duration
	now     func() time.Time

	mu    sync.RWMutex
	sinks map[Sink]SinkSpec
	allow map[Sink]map[string]bool // normalized field names; "" key sink = all

	panics, budgetHits, drops atomic.Int64

	disabled map[string]bool // test hook for the mutation run (sweep must fail when a rule is off)
}

// DefaultAllow lists fields that are safe by construction and would otherwise look like identifiers or secrets.
var DefaultAllow = []Allow{
	{Field: "traceId"}, {Field: "spanId"}, {Field: "parentSpanId"}, {Field: "correlationId"}, {Field: "requestId"},
	{Field: "hash"}, {Field: "sha256"}, {Field: "digest"}, {Field: "etag"}, {Field: "fingerprint"}, {Field: "restrictionFingerprint"},
	{Field: "tenantId"}, {Field: "tenant"}, {Field: "extensionId"}, {Field: "operationId"},
}

// NewEngine returns an engine with the default sink specs (see DefaultSinks).
func NewEngine(o Options) *Engine {
	e := &Engine{profile: o.Profile, budget: o.BudgetPerKiB, now: o.Now, sinks: map[Sink]SinkSpec{}, allow: map[Sink]map[string]bool{}}
	if e.budget <= 0 {
		e.budget = 200 * time.Microsecond
	}
	if e.now == nil {
		e.now = time.Now
	}
	for s, sp := range DefaultSinks() {
		e.sinks[s] = prepare(sp)
	}
	for _, a := range append(append([]Allow(nil), DefaultAllow...), o.Allow...) {
		m := e.allow[a.Sink]
		if m == nil {
			m = map[string]bool{}
			e.allow[a.Sink] = m
		}
		m[normPath(a.Field)] = true
	}
	return e
}

// DefaultSinks is the registry of the sinks that exist today. The sink completeness test (X43.5) compares it with the writers
// found in the repository.
func DefaultSinks() map[Sink]SinkSpec {
	return map[Sink]SinkSpec{
		SinkLog:          {Profile: ProfileProd},
		SinkTraceAttr:    {Profile: ProfileProd, MaxString: 256, MaskFreeText: true, Durable: true},
		SinkTraceEvent:   {Profile: ProfileProd, MaxString: 256, MaskFreeText: true, Durable: true},
		SinkAudit:        {Profile: ProfileProd, MaxString: 4096, Durable: true},
		SinkTelemetry:    {Profile: ProfileProd, MaxString: 256, MaskFreeText: true, Durable: true},
		SinkJourney:      {Profile: ProfileProd, MaxString: 256, MaskFreeText: true, Durable: true},
		SinkAgentEgress:  {Profile: ProfileProd, FloorOnly: true, Mark: MarkEgress, MaxInput: 256 << 10, MaxTotal: 2 << 20, NoBudget: true, MaxNodes: 1 << 16, MaxDepth: 64},
		SinkDebugRing:    {Profile: ProfileDev, MaxString: 256 << 10, MaxInput: 256 << 10, MaxNodes: 1 << 16, MaxDepth: 32},
		SinkMetricLabel:  {Profile: ProfileStrict, MaxString: 64, MaskFreeText: true, Durable: true},
		SinkWorkflowRun:  {Profile: ProfileProd, MaxString: 8192, MaxInput: 64 << 10, MaxNodes: 1 << 17, MaxDepth: 32, MaxTotal: 2 << 20, Durable: true},
		SinkReport:       {Profile: ProfileProd, FloorOnly: true, NoBudget: true, MaxInput: 1 << 20, MaxNodes: 1 << 10, MaxDepth: 4},
		SinkNotify:       {Profile: ProfileProd, MaxString: 512, MaskFreeText: true, MaxInput: 16 << 10, MaxNodes: 1 << 10, MaxDepth: 4, MaxTotal: 64 << 10, Durable: true},
		SinkSchedulerRun: {Profile: ProfileProd, MaxString: 4096, MaxInput: 64 << 10, MaxNodes: 1 << 16, MaxDepth: 16, MaxTotal: 256 << 10, Durable: true},
	}
}

func prepare(sp SinkSpec) SinkSpec {
	if sp.Registered != nil {
		sp.reg = make(map[string]bool, len(sp.Registered))
		for _, r := range sp.Registered {
			sp.reg[r] = true
		}
	}
	return sp
}

// Sinks lists the registered sinks, sorted.
func (e *Engine) Sinks() []Sink {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Sink, 0, len(e.sinks))
	for s := range e.sinks {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Register adds or replaces a sink spec (before first use).
func (e *Engine) Register(s Sink, sp SinkSpec) {
	sp = prepare(sp)
	e.mu.Lock()
	e.sinks[s] = sp
	e.mu.Unlock()
}

// Counters returns how often a panic, a budget overrun and a drop happened (for the alarm metric).
func (e *Engine) Counters() (panics, budgetHits, drops int64) {
	return e.panics.Load(), e.budgetHits.Load(), e.drops.Load()
}

// DisableRule switches one rule class off. It exists for the mutation run of the sink sweep and is not reachable from
// configuration. The floor cannot be disabled.
func (e *Engine) DisableRule(class string) {
	e.mu.Lock()
	n := make(map[string]bool, len(e.disabled)+1) // copy on write: calls in flight keep the map they started with
	for k, v := range e.disabled {
		n[k] = v
	}
	n[class] = true
	e.disabled = n
	e.mu.Unlock()
}

func normField(f string) string { return strings.Join(words(f), "") }

// normPath normalizes each dotted segment, so "client_ip" and "clientIp" are the same field and "a.hash" is not "hash".
func normPath(p string) string {
	segs := strings.Split(p, ".")
	for i, s := range segs {
		segs[i] = normField(s)
	}
	return strings.Join(segs, ".")
}

// Message redacts a log message: constant text by convention, so only credential shapes and personal data patterns apply, not
// "name = value" keyword rules (user data belongs in attributes, where every rule applies).
func (e *Engine) Message(sink Sink, s string) string {
	e.mu.RLock()
	sp, ok := e.sinks[sink]
	e.mu.RUnlock()
	if !ok {
		return dropMark
	}
	c := &call{e: e, sink: sink, sp: sp, profile: e.profile, shapes: true, allow: e.allow[sink], allowAll: e.allow[""]}
	if sp.Profile.rank() > c.profile.rank() {
		c.profile = sp.Profile
	}
	if c.profile == ProfileDev {
		c.profile = ProfileProd
	}
	if c.sp.MaxString == 0 {
		c.sp.MaxString = 1024
	}
	if c.sp.MaxInput == 0 {
		c.sp.MaxInput = 64 << 10
	}
	c.sp.MaxNodes, c.sp.MaxDepth = 8, 8
	var out any
	func() {
		defer func() {
			if recover() != nil {
				e.panics.Add(1)
				out = dropMark
			}
		}()
		out = c.str(s, "", "", 7)
	}()
	str, _ := out.(string)
	return str
}

// Text redacts one string for a sink and returns it with its report. Unknown sinks are refused (the value is dropped).
func (e *Engine) Text(sink Sink, s string) (string, Report) {
	v, r := e.Apply(context.Background(), sink, s)
	str, _ := v.(string)
	return str, r
}

const dropMark = "[redacted:dropped]"

type call struct {
	e        *Engine
	sink     Sink
	sp       SinkSpec
	profile  Profile
	deadline time.Time
	timed    bool
	nodes    int
	rep      Report
	shapes   bool // message mode: floor shapes only
	inText   int  // > 0 while walking JSON text found inside a string
	bytes    int  // bytes of strings seen so far (MaxTotal)
	failed   bool // budget exceeded: everything not yet written is dropped
	allow    map[string]bool
	allowAll map[string]bool
	disabled map[string]bool
}

// Apply returns a redacted copy of v for sink. It never mutates v, never panics and returns within the budget: on any failure
// the value (or the rest of it) is dropped, never passed through (fail closed). Supported values: nil, bool, numbers, string,
// []byte, error, time.Time, time.Duration, []any, []string, map[string]any, map[string]string, other types through JSON.
func (e *Engine) Apply(ctx context.Context, sink Sink, v any) (out any, rep Report) {
	e.mu.RLock()
	sp, ok := e.sinks[sink]
	dis := e.disabled
	e.mu.RUnlock()
	if !ok {
		e.drops.Add(1)
		return nil, Report{Dropped: 1}
	}
	c := &call{e: e, sink: sink, sp: sp, profile: e.profile, allow: e.allow[sink], allowAll: e.allow[""], disabled: dis}
	if sp.Profile.rank() > c.profile.rank() {
		c.profile = sp.Profile
	}
	if sink != SinkDebugRing && c.profile == ProfileDev {
		c.profile = ProfileProd // dev relaxations exist for the debug ring only
	}
	if c.sp.MaxString == 0 && !sp.FloorOnly {
		c.sp.MaxString = 1024
	}
	if c.sp.MaxInput == 0 {
		c.sp.MaxInput = 64 << 10
	}
	if c.sp.MaxTotal == 0 {
		c.sp.MaxTotal = 1 << 20
	}
	if c.sp.MaxNodes == 0 {
		c.sp.MaxNodes = 2048
	}
	if c.sp.MaxDepth == 0 {
		c.sp.MaxDepth = 12
	}
	if !sp.NoBudget {
		c.timed = true
		c.deadline = e.now().Add(25*time.Millisecond + e.budget*time.Duration(sizeHint(v)/1024+1))
		if d, ok := ctx.Deadline(); ok && d.Before(c.deadline) {
			c.deadline = d
		}
	}
	defer func() {
		if p := recover(); p != nil {
			e.panics.Add(1)
			out, rep = nil, Report{Dropped: 1, Panicked: true}
		}
		if c.failed {
			e.budgetHits.Add(1)
			rep = c.rep
			rep.BudgetHit = true
		}
		e.drops.Add(int64(rep.Dropped))
	}()
	out = c.value(v, "", 0, "")
	rep = c.rep
	if c.failed {
		rep.BudgetHit = true
	}
	return out, rep
}

func sizeHint(v any) int {
	switch x := v.(type) {
	case string:
		return len(x)
	case []byte:
		return len(x)
	case map[string]any:
		n := 0
		for k, e := range x {
			n += len(k) + sizeHint(e)
		}
		return n
	case []any:
		n := 0
		for _, e := range x {
			n += sizeHint(e)
		}
		return n
	case map[string]string:
		n := 0
		for k, e := range x {
			n += len(k) + len(e)
		}
		return n
	case []string:
		n := 0
		for _, e := range x {
			n += len(e)
		}
		return n
	}
	return 256
}

func (c *call) over() bool {
	if c.failed {
		return true
	}
	if c.timed && c.e.now().After(c.deadline) {
		c.failed = true
	}
	return c.failed
}

func (c *call) drop() any {
	c.rep.Dropped++
	return dropMark
}

func (c *call) mark(class string) string {
	if c.sp.Mark != "" {
		return c.sp.Mark
	}
	return "[redacted:" + class + "]"
}

func (c *call) off(class string) bool { return c.disabled != nil && c.disabled[class] }

// isAllowed matches the allow list by the full dotted path of the field from the value's root (R60-09): a bare entry such as
// "hash" is the top level field "hash" of a sink record, not a member of that name at any depth, and never a member found inside
// JSON text that came from data.
func (c *call) isAllowed(name, path string) bool {
	if name == "" || c.inText > 0 {
		return false
	}
	if path == "" {
		path = name
	}
	k := normPath(path)
	return c.allow[k] || c.allowAll[k]
}

// value walks v. name is the field name it sits under (for field rules), path the dotted path.
func (c *call) value(v any, name string, depth int, path string) any {
	if c.over() {
		return c.drop()
	}
	c.nodes++
	if c.nodes > c.sp.MaxNodes || depth > c.sp.MaxDepth {
		return c.drop()
	}
	switch x := v.(type) {
	case nil:
		return nil
	case bool:
		return x
	case string:
		return c.str(x, name, path, depth)
	case []byte:
		if len(x) > c.sp.MaxInput {
			x = x[:c.sp.MaxInput]
			c.rep.Dropped++
		}
		return c.str(string(x), name, path, depth)
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		s := fmt.Sprint(x)
		if len(s) >= 13 && len(s) <= 19 && Luhn(s) && !c.sp.FloorOnly && c.profile != ProfileDev && !c.off("card") {
			c.rep.add("card")
			return c.mark("card")
		}
		if cls := c.fieldClassOf(name, path); cls == ClassSecret && !c.sp.FloorOnly {
			// a numeric value under a secret name is a code or a pin
			c.rep.add(string(cls))
			return c.mark(string(cls))
		}
		return x
	case float32, float64:
		if f, _ := x.(float64); f == math.Trunc(f) && math.Abs(f) >= 1e12 && math.Abs(f) < 1e19 && !c.sp.FloorOnly && c.profile != ProfileDev && !c.off("card") {
			if Luhn(strconv.FormatFloat(f, 'f', 0, 64)) {
				c.rep.add("card")
				return c.mark("card")
			}
		}
		return x
	case json.Number:
		if d := string(x); len(d) >= 13 && len(d) <= 19 && !c.sp.FloorOnly && c.profile != ProfileDev && !c.off("card") && Luhn(d) {
			c.rep.add("card")
			return c.mark("card")
		}
		return x
	case error:
		return c.str(x.Error(), name, path, depth)
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	case time.Duration:
		return x.String()
	case map[string]any:
		return c.object(x, depth, path)
	case map[string]string:
		m := make(map[string]any, len(x))
		for k, s := range x {
			m[k] = s
		}
		return c.object(m, depth, path)
	case []any:
		out := make([]any, 0, len(x))
		for _, e := range x {
			if c.over() || c.nodes >= c.sp.MaxNodes {
				c.rep.Dropped++
				break
			}
			out = append(out, c.value(e, name, depth+1, path))
		}
		return out
	case []string:
		out := make([]any, 0, len(x))
		for _, e := range x {
			if c.over() || c.nodes >= c.sp.MaxNodes {
				c.rep.Dropped++
				break
			}
			out = append(out, c.value(e, name, depth+1, path))
		}
		return out
	case json.RawMessage:
		return c.str(string(x), name, path, depth)
	}
	// anything else goes through JSON; what cannot be marshaled is dropped
	b, err := json.Marshal(v)
	if err != nil || len(b) > c.sp.MaxInput {
		return c.drop()
	}
	var generic any
	if json.Unmarshal(b, &generic) != nil {
		return c.drop()
	}
	if _, isStr := generic.(string); isStr {
		return c.value(generic, name, depth+1, path)
	}
	switch generic.(type) {
	case map[string]any, []any, float64, bool, nil:
		return c.value(generic, name, depth+1, path)
	}
	return c.drop()
}

var reKeyOK = regexp.MustCompile(`^[A-Za-z0-9_.:/\-@]{1,64}$`)

func (c *call) object(m map[string]any, depth int, path string) any {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var reg map[string]bool
	if c.sp.Registered != nil && depth == 0 {
		reg = c.sp.reg
		if reg == nil { // a spec used without Register
			reg = map[string]bool{}
			for _, r := range c.sp.Registered {
				reg[r] = true
			}
		}
	}
	out := make(map[string]any, len(m))
	for i, k := range keys {
		if c.over() {
			c.rep.Dropped++
			break
		}
		if reg != nil && !reg[k] {
			c.rep.Dropped++ // not registered: dropped, not redacted
			continue
		}
		outKey := k
		if !reKeyOK.MatchString(k) || (!c.sp.FloorOnly && c.keyLeaks(k)) {
			outKey = "[redacted:key]#" + strconv.Itoa(i)
			c.rep.add("key")
		}
		p := k
		if path != "" {
			p = path + "." + k
		}
		fk, _ := fold(k) // look alike letters in a key do not hide its meaning
		cls := c.fieldClassOf(fk, p)
		if cls != "" && !c.sp.FloorOnly {
			if c.profile == ProfileStrict && cls != ClassQueryText {
				c.rep.add(string(cls))
				c.rep.Dropped++
				continue
			}
			if s, isStr := v2str(m[k]); isStr && cls == ClassQueryText {
				out[outKey] = querySummary(s)
				c.rep.add(string(cls))
				continue
			}
			if cls == ClassQueryText || cls == ClassFreeText {
				if !c.sp.MaskFreeText {
					cls = ""
				}
			}
			if cls != "" && !c.off(string(cls)) && c.profile != ProfileDev {
				c.rep.add(string(cls))
				out[outKey] = c.mark(string(cls))
				continue
			}
			if cls == ClassSecret && !c.off(string(cls)) {
				c.rep.add(string(cls))
				out[outKey] = c.mark(string(cls))
				continue
			}
		}
		out[outKey] = c.value(m[k], k, depth+1, p)
	}
	return out
}

func v2str(v any) (string, bool) { s, ok := v.(string); return s, ok }

func querySummary(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "[query len=" + strconv.Itoa(len(s)) + " sha=" + hex.EncodeToString(sum[:6]) + "]"
}

// fieldClassOf applies the allow list and the disabled switches to fieldClass. The secret class cannot be allow-listed.
func (c *call) fieldClassOf(name, path string) Class {
	if name == "" {
		return ""
	}
	cls := fieldClass(name)
	if cls == "" {
		return ""
	}
	if cls == ClassSecret {
		if c.off("secret_field") {
			return ""
		}
		return cls
	}
	if c.isAllowed(name, path) && !(cls == ClassIdentity && c.sp.Durable) {
		return ""
	}
	if c.off(string(cls)) {
		return ""
	}
	return cls
}

// keyLeaks reports whether a map key itself carries a secret or personal data (a key built from user text).
func (c *call) keyLeaks(k string) bool {
	out, n := Floor(k, "x")
	if n > 0 || out != k {
		return true
	}
	if c.profile != ProfileDev {
		cnt := map[string]int{}
		scanPatterns(patternRules, k, c.mark, cnt, false)
		return len(cnt) > 0
	}
	return false
}

var reJSONish = regexp.MustCompile(`^\s*[\[{"]`)
var reB64 = regexp.MustCompile(`[A-Za-z0-9+/_\-]{16,}={0,2}`)
var reUni = regexp.MustCompile(`\\u([0-9a-fA-F]{4})`)

// str redacts one string. Order: size cap, hygiene, structured payload inside the string (JSON), floor, pattern rules, then the
// decoded variants (percent encoding, JSON escapes, base64 tokens, look alike characters) which can only add masks.
func (c *call) str(s, name, path string, depth int) any {
	if c.bytes += len(s); c.bytes > c.sp.MaxTotal && c.sp.MaxTotal > 0 {
		return c.drop()
	}
	if c.sp.FloorOnly {
		return c.floorOnly(s)
	}
	// Structured text first (R61-03): a JSON document carried as a string is parsed within MaxInput and walked, so the member name
	// rules apply to members wherever they sit; the output is cut after redaction. Only the text path below is cut to the scan cap.
	if depth < 6 && len(s) > 1 && looksJSON(s) && len(s) <= c.sp.MaxInput && json.Valid([]byte(s)) {
		var g any
		dec := json.NewDecoder(strings.NewReader(s))
		dec.UseNumber() // a card number as a JSON number keeps its digits (R60-08)
		if dec.Decode(&g) == nil {
			switch g.(type) {
			case map[string]any, []any:
				c.inText++
				sub := c.value(g, name, depth+1, path)
				c.inText--
				if b, err := json.Marshal(sub); err == nil {
					return Truncate(string(b), c.sp.MaxString)
				}
				return c.drop()
			}
		}
	}
	// Redact first, truncate after: what is scanned is at most twice what can be written (R60-05); the cut never leaves half a
	// token at its end. A text longer than MaxInput that is not JSON is cut at MaxInput first.
	scanCap := c.sp.MaxInput
	if c.sp.MaxString > 0 && 2*c.sp.MaxString < scanCap && !capsOff.Load() {
		scanCap = 2 * c.sp.MaxString
	}
	if len(s) > scanCap {
		s = cutAtToken(s, scanCap)
		c.rep.Dropped++
	}
	s = Hygiene(s)
	floorFn := Floor
	if c.shapes {
		floorFn = FloorShapes
	}
	out, n := floorFn(s, c.mark("secret"))
	if n > 0 {
		c.rep.add("secret")
	}
	if c.profile != ProfileDev {
		// an allow listed field is a digest, an id or a count: a value longer than a plausible digest is not one (R60-09)
		allowed := len(s) <= 128 && c.isAllowed(name, path)
		var cnt map[string]int
		if !allowed || c.sp.Durable {
			cnt = map[string]int{}
			out = c.patterns(out, cnt, allowed)
		}
		for k, v := range cnt {
			for i := 0; i < v; i++ {
				c.rep.add(k)
			}
		}
		if c.over() {
			return c.drop()
		}
		out = c.variants(out, n+len(cnt))
	}
	if c.over() {
		return c.drop()
	}
	return Truncate(out, c.sp.MaxString)
}

func looksJSON(s string) bool {
	for i := 0; i < len(s) && i < 16; i++ {
		switch s[i] {
		case ' ', '\t', '\n', '\r':
			continue
		case '{', '[', '"':
			return true
		}
		return false
	}
	return false
}

// cutAtToken cuts s to at most max bytes on a rune boundary and then back to the last white space of its final 128 bytes, so
// a credential cut in half does not survive as its first half.
func cutAtToken(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	s = s[:cut]
	lo := len(s) - 128
	if lo < 0 {
		lo = 0
	}
	if i := strings.LastIndexAny(s[lo:], " \t\r\n,;&\"'"); i >= 0 {
		return s[:lo+i]
	}
	return s[:lo]
}

func (c *call) floorOnly(s string) any {
	if len(s) > c.sp.MaxInput {
		s = cutAtToken(s, c.sp.MaxInput)
		c.rep.Dropped++
		out, n := Floor(s, c.mark("secret"))
		if n > 0 {
			c.rep.Counts = addN(c.rep.Counts, "secret", n)
		}
		return out + "…[truncated]"
	}
	out, n := Floor(s, c.mark("secret"))
	if n > 0 {
		c.rep.Counts = addN(c.rep.Counts, "secret", n)
	}
	return out
}

func addN(m map[string]int, k string, n int) map[string]int {
	if m == nil {
		m = map[string]int{}
	}
	m[k] += n
	return m
}

// patterns runs rule 3, skipping disabled classes. identityOnly: the field is allow-listed, so only identity patterns run.
func (c *call) patterns(s string, cnt map[string]int, identityOnly bool) string {
	if len(c.disabled) > 0 || identityOnly {
		var keep []patternRule
		for _, p := range patternRules {
			if c.off(p.class) {
				continue
			}
			if identityOnly && p.class != "email" && p.class != "phone" && p.class != "national_id" && p.class != "card" {
				continue
			}
			keep = append(keep, p)
		}
		return scanPatterns(keep, s, c.mark, cnt, c.profile == ProfileStrict)
	}
	return scanPatterns(patternRules, s, c.mark, cnt, c.profile == ProfileStrict)
}

// hits reports whether text still matches a floor or pattern rule (the masks themselves do not).
func (c *call) hits(s string) bool {
	if _, n := Floor(s, "x"); n > 0 {
		return true
	}
	cnt := map[string]int{}
	rules := patternRules
	if len(c.disabled) > 0 {
		rules = nil
		for _, p := range patternRules {
			if !c.off(p.class) {
				rules = append(rules, p)
			}
		}
	}
	scanPatterns(rules, s, c.mark, cnt, c.profile == ProfileStrict)
	return len(cnt) > 0
}

// variants looks at decoded forms of s. A hit in a decoded form that the direct scan missed masks the base64 token it came from,
// or the whole value when the encoding is not local (percent, JSON escapes, look alike characters).
func (c *call) variants(s string, already int) string {
	if c.off("variants") {
		return s
	}
	out := s
	f := features(out)
	if gatesOff.Load() { // differential tests: every variant runs
		f.b64run, f.backslash, f.nonASCII = 1<<20, true, true
	}
	// base64 tokens
	for _, m := range b64Candidates(out, f) {
		if c.over() {
			return out
		}
		if dec, ok := decodeB64(m); ok && c.hits(dec) {
			out = strings.Replace(out, m, c.mark("encoded"), 1)
			c.rep.add("encoded")
		}
	}
	whole := func(class string) string {
		c.rep.add(class)
		return c.mark(class)
	}
	if gatesOff.Load() || strings.IndexByte(out, '%') >= 0 || strings.IndexByte(out, '+') >= 0 {
		if d, err := url.PathUnescape(out); err == nil && d != out && c.hits(Hygiene(d)) {
			return whole("encoded")
		}
		if d, err := url.QueryUnescape(out); err == nil && d != out && c.hits(Hygiene(d)) {
			return whole("encoded")
		}
	}
	if f.backslash {
		d := out
		for i := 0; i < 4; i++ { // JSON inside JSON inside JSON: one level of escapes per round
			nd := reUni.ReplaceAllStringFunc(d, func(m string) string {
				n, _ := strconv.ParseUint(m[2:], 16, 32)
				return string(rune(n))
			})
			nd = strings.NewReplacer(`\"`, `"`, `\\`, `\`, `\/`, `/`).Replace(nd)
			if nd == d {
				break
			}
			d = nd
			if c.hits(Hygiene(d)) {
				return whole("encoded")
			}
		}
	}
	if !f.nonASCII {
		return out
	}
	if f, changed := fold(out); changed && c.hits(f) {
		return whole("confusable")
	}
	return out
}

// b64Candidates lists the base64 looking tokens of s, or none when s has no run of 16 such characters.
func b64Candidates(s string, f feat) []string {
	if f.b64run < 16 {
		return nil
	}
	return reB64.FindAllString(s, -1)
}

func decodeB64(m string) (string, bool) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(m); err == nil && len(b) >= 8 && utf8.Valid(b) {
			printable := 0
			for _, x := range b {
				if x >= 0x20 && x < 0x7f || x == '\n' || x == '\t' {
					printable++
				}
			}
			if printable*10 >= len(b)*9 {
				return string(b), true
			}
		}
	}
	return "", false
}

var (
	defaultOnce   sync.Once
	defaultEngine *Engine
)

// Default is the process wide production engine (profile prod, default sinks and allow list). Sinks that need other settings
// build their own with NewEngine.
func Default() *Engine {
	defaultOnce.Do(func() { defaultEngine = NewEngine(Options{}) })
	return defaultEngine
}
