package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"nebula.dev/nebula/core/schemasafe"
	"nebula.dev/nebula/schema"
)

// The semantic validator (docs/WORKFLOWS.md 3.9). Structural rules come from schema/workflow.schema.json (embedded), the others
// are checked here; the reference checker in tests/unit/workflow-schema.test.mjs mutation-tests the same codes. Problems are
// reported as `CODE path: message`, never with the value that caused them (a secret-looking value must not be echoed).

const schemaURL = "https://nebula.local/schema/workflow.schema.json"

var stepTypes = []string{"query", "transform", "write", "visualization.refresh", "metric.refresh", "dashboard.refresh", "report.render",
	"workflow.call", "action.call", "sequence", "parallel", "loop", "decision", "wait", "fail"}

var (
	compileOnce sync.Once
	whole       *jsonschema.Schema
	stepSchemas map[string]*jsonschema.Schema
	compileErr  error
)

func compileSchemas() {
	compileOnce.Do(func() {
		c := schemasafe.NewCompiler()
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema.Workflow))
		if err != nil {
			compileErr = err
			return
		}
		if err := c.AddResource(schemaURL, doc); err != nil {
			compileErr = err
			return
		}
		if whole, err = c.Compile(schemaURL); err != nil {
			compileErr = err
			return
		}
		stepSchemas = map[string]*jsonschema.Schema{}
		for _, t := range stepTypes {
			s, err := c.Compile(schemaURL + "#/$defs/step_" + strings.ReplaceAll(t, ".", "_"))
			if err != nil {
				compileErr = err
				return
			}
			stepSchemas[t] = s
		}
	})
}

var (
	secretKey = regexp.MustCompile(`(?i)(password|passwd|secret|token|api[_-]?key|authorization|credential|private[_-]?key|cookie)`)
	secretVal = []*regexp.Regexp{
		regexp.MustCompile(`\bBearer\s+[A-Za-z0-9._~+/=-]{8,}`),
		regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.`),
		regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`),
		regexp.MustCompile(`\bnbl_[A-Za-z0-9_-]{12,}`),
		regexp.MustCompile(`://[^/\s:@]*:[^@\s/]{3,}@`),
		regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	}
	urlLit = regexp.MustCompile(`(?i)\b(?:https?|file|ftp|wss?)://`)
)

// ValidateOptions carries state the document does not have.
type ValidateOptions struct {
	// Resolve returns the definition of a workflow in the same tenant (for WF022: cycles and call depth). Nil skips WF022.
	Resolve func(id string) (*Definition, bool)
}

type collector struct {
	seen map[string]bool
	out  []Problem
}

func (c *collector) add(code, path, msg string) {
	k := code + "\x00" + path
	if c.seen[k] {
		return
	}
	c.seen[k] = true
	c.out = append(c.out, Problem{Code: code, Path: path, Message: msg})
}

func (c *collector) sorted() []Problem {
	sort.SliceStable(c.out, func(i, j int) bool {
		if c.out[i].Code != c.out[j].Code {
			return c.out[i].Code < c.out[j].Code
		}
		return c.out[i].Path < c.out[j].Path
	})
	return c.out
}

// Validate checks a definition document. It returns the problems (empty means valid) and, when valid, the parsed definition.
func Validate(raw []byte, o ValidateOptions) ([]Problem, *Definition) {
	c := &collector{seen: map[string]bool{}}
	if len(raw) > MaxDefinitionBytes {
		c.add("WF001", "/", fmt.Sprintf("the definition is larger than %d KiB", MaxDefinitionBytes>>10))
		return c.sorted(), nil
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&doc); err != nil || dec.More() {
		c.add("WF001", "/", "the document is not one JSON value")
		return c.sorted(), nil
	}
	m, ok := doc.(map[string]any)
	if !ok {
		c.add("WF001", "/", "a workflow is a JSON object")
		return c.sorted(), nil
	}
	compileSchemas()
	if compileErr != nil {
		c.add("WF001", "/", "the workflow schema could not be loaded")
		return c.sorted(), nil
	}
	structural(m, c)
	if len(c.out) > 0 {
		return c.sorted(), nil
	}
	def, err := ParseDefinition(raw)
	if err != nil {
		c.add("WF001", "/", "the document does not match the format")
		return c.sorted(), nil
	}
	semantic(def, m, o, c)
	if len(c.out) > 0 {
		return c.sorted(), nil
	}
	return nil, def
}

// stub replaces nested step lists so one level is validated at a time: the noise of the step union never leaks into the codes.
var stubSteps = []any{map[string]any{"id": "stub", "type": "wait", "durationMs": 100.0}}

func shallow(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	if _, ok := out["steps"].([]any); ok {
		out["steps"] = stubSteps
	}
	if _, ok := out["otherwise"].([]any); ok {
		out["otherwise"] = stubSteps
	}
	if bs, ok := out["branches"].([]any); ok {
		nb := make([]any, len(bs))
		for i, b := range bs {
			if bm, ok := b.(map[string]any); ok {
				nb[i] = shallow(bm)
			} else {
				nb[i] = b
			}
		}
		out["branches"] = nb
	}
	if cs, ok := out["cases"].([]any); ok {
		nc := make([]any, len(cs))
		for i, cc := range cs {
			if cm, ok := cc.(map[string]any); ok {
				nc[i] = shallow(cm)
			} else {
				nc[i] = cc
			}
		}
		out["cases"] = nc
	}
	return out
}

func structural(m map[string]any, c *collector) {
	top := shallow(m)
	report(whole.Validate(top), c, "")
	var walk func(list any, base string)
	walk = func(list any, base string) {
		arr, ok := list.([]any)
		if !ok {
			return
		}
		for i, s := range arr {
			p := base + "/" + strconv.Itoa(i)
			sm, ok := s.(map[string]any)
			if !ok {
				c.add("WF007", p, "a step is an object")
				continue
			}
			t, _ := sm["type"].(string)
			ss := stepSchemas[t]
			if ss == nil {
				c.add("WF007", p, "unknown step type")
				continue
			}
			report(ss.Validate(shallow(sm)), c, p)
			walk(sm["steps"], p+"/steps")
			walk(sm["otherwise"], p+"/otherwise")
			if bs, ok := sm["branches"].([]any); ok {
				for j, b := range bs {
					if bm, ok := b.(map[string]any); ok {
						walk(bm["steps"], p+"/branches/"+strconv.Itoa(j)+"/steps")
					}
				}
			}
			if cs, ok := sm["cases"].([]any); ok {
				for j, cc := range cs {
					if cm, ok := cc.(map[string]any); ok {
						walk(cm["steps"], p+"/cases/"+strconv.Itoa(j)+"/steps")
					}
				}
			}
		}
	}
	walk(m["steps"], "/steps")
}

// report maps schema failures to rule codes (the same mapping as the reference checker in the unit test).
func report(err error, c *collector, base string) {
	if err == nil {
		return
	}
	ve, ok := err.(*jsonschema.ValidationError)
	if !ok {
		c.add("WF001", base+"/", "the document does not match the format")
		return
	}
	var leaf func(e *jsonschema.ValidationError)
	leaf = func(e *jsonschema.ValidationError) {
		if len(e.Causes) > 0 {
			for _, ch := range e.Causes {
				leaf(ch)
			}
			return
		}
		code := codeOf(e)
		p := base
		if len(e.InstanceLocation) > 0 {
			p += "/" + strings.Join(e.InstanceLocation, "/")
		} else if p == "" {
			p = "/"
		}
		c.add(code, p, message(code))
	}
	leaf(ve)
}

func codeOf(e *jsonschema.ValidationError) string {
	loc := e.InstanceLocation
	last := ""
	if len(loc) > 0 {
		last = loc[len(loc)-1]
	}
	path := "/" + strings.Join(loc, "/")
	switch k := e.ErrorKind.(type) {
	case *kind.AdditionalProperties:
		return "WF002"
	case *kind.Required:
		if slices.Contains(k.Missing, "maxIterations") {
			return "WF009"
		}
	}
	switch {
	case strings.HasPrefix(path, "/run/as"):
		return "WF016"
	case strings.Contains(path, "/retry/") || strings.HasSuffix(path, "/retry"):
		return "WF011"
	case last == "branches":
		return "WF010"
	case last == "id":
		if path == "/id" {
			return "WF004"
		}
		return "WF006"
	}
	switch last {
	case "format":
		return "WF003"
	case "title":
		return "WF005"
	case "memoryMb":
		return "WF024"
	case "maxRuntimeMs":
		return "WF012"
	case "maxIterations":
		return "WF009"
	}
	return "WF001"
}

func message(code string) string {
	switch code {
	case "WF002":
		return "an unknown member (a typo, or one the format does not allow)"
	case "WF003":
		return "format must be 1"
	case "WF004":
		return "id must be lower case letters, digits and hyphens, starting with a letter, at most 64 characters"
	case "WF005":
		return "title must be 1 to 100 characters without markup characters"
	case "WF006":
		return "step ids are lower case letters, digits, hyphens and underscores, and unique"
	case "WF007":
		return "unknown step type or a step that matches no type"
	case "WF009":
		return "a loop needs maxIterations of at most 1000"
	case "WF010":
		return "a parallel step has 2 to 16 branches"
	case "WF011":
		return "retry attempts (2 to 10) or backoff are outside the bounds"
	case "WF012":
		return "maxRuntimeMs must be 1 second to 24 hours"
	case "WF016":
		return "run.as is user, creator with a delegation reference, or service with an identity"
	case "WF024":
		return "memoryMb must be 16 to 4096"
	}
	return "a required member is missing or a value is of the wrong shape"
}

// ---- semantic rules ----

var groupKeys = map[string]bool{"steps": true, "branches": true, "cases": true, "otherwise": true}

type sem struct {
	d      *Definition
	c      *collector
	params map[string]bool
	seen   map[string]bool
	count  int
	maxD   int
}

func semantic(d *Definition, m map[string]any, o ValidateOptions, c *collector) {
	s := &sem{d: d, c: c, params: map[string]bool{}, seen: map[string]bool{}}
	for n, p := range d.Params {
		s.params[n] = true
		if secretKey.MatchString(n) {
			c.add("WF017", "/params/"+n, "a parameter that looks like a credential: secrets never enter a run as parameters")
		}
		s.scanValue(p.Default, "/params/"+n+"/default", nil, nil, false)
	}
	s.walk(d.Steps, newScope(nil), nil, 1, "/steps")
	// outputs may refer to any step of the definition
	all := map[string]bool{}
	for id := range s.seen {
		all[id] = true
	}
	for name, ex := range d.Outputs {
		s.checkString(ex, "/outputs/"+name, scopeFrom(all), nil, false)
	}
	if s.maxD > MaxDepth {
		c.add("WF013", "/steps", fmt.Sprintf("steps are nested more than %d levels", MaxDepth))
	}
	if s.count > MaxSteps {
		c.add("WF014", "/steps", fmt.Sprintf("more than %d steps in total", MaxSteps))
	}
	r := d.Run
	if r.MaxRuntimeMs > 0 && r.StepTimeoutMs > r.MaxRuntimeMs {
		c.add("WF012", "/run/stepTimeoutMs", "a step timeout is longer than the run's maxRuntimeMs")
	}
	sched := false
	seenTrig := map[string]bool{}
	for i, t := range d.Triggers {
		b, _ := json.Marshal(t)
		if seenTrig[string(b)] {
			c.add("WF026", "/triggers/"+strconv.Itoa(i), "the same trigger is listed twice")
		}
		seenTrig[string(b)] = true
		if t.Type == "schedule" {
			sched = true
			if t.EveryMs != 0 && t.EveryMs < 60000 {
				c.add("WF026", "/triggers/"+strconv.Itoa(i), "a schedule runs at most once a minute")
			}
		}
	}
	if sched && r.As.Kind != "service" && r.As.Kind != "creator" {
		c.add("WF015", "/run/as", "a schedule needs a service identity or a creator delegation: there is no login at the scheduled time")
	}
	if r.Mode == "sync" && r.MaxRuntimeMs > SyncCapMs {
		c.add("WF023", "/run/maxRuntimeMs", "a synchronous workflow runs at most 60 seconds")
	}
	for i, t := range d.Triggers {
		if t.Type == "mcp" && t.Approval == "never" && (d.HasWriteEffects() || r.As.Kind == "service" || r.As.Kind == "creator") {
			c.add("WF025", "/triggers/"+strconv.Itoa(i), "an agent may not start a workflow that writes or runs as a stored identity without approval")
		}
	}
	if o.Resolve != nil {
		checkCalls(d, o.Resolve, c)
	}
}

type vscope struct{ defined map[string]bool }

func newScope(parent *vscope) *vscope {
	s := &vscope{defined: map[string]bool{}}
	if parent != nil {
		for k := range parent.defined {
			s.defined[k] = true
		}
	}
	return s
}

func scopeFrom(m map[string]bool) *vscope { return &vscope{defined: m} }

func (s *sem) walk(steps []Step, sc *vscope, vars map[string]bool, depth int, base string) {
	if depth > s.maxD {
		s.maxD = depth
	}
	for i, st := range steps {
		p := base + "/" + strconv.Itoa(i)
		s.count++
		if s.seen[st.ID] {
			s.c.add("WF006", p+"/id", "step id used twice")
		}
		s.seen[st.ID] = true
		s.step(st, sc, vars, p)
		switch st.Type {
		case "parallel":
			after := map[string]bool{}
			for j, b := range st.Branches {
				bp := p + "/branches/" + strconv.Itoa(j)
				if s.seen[b.ID] {
					s.c.add("WF006", bp+"/id", "branch id used twice")
				}
				s.seen[b.ID] = true
				local := newScope(sc)
				s.walk(b.Steps, local, vars, depth+1, bp+"/steps")
				for k := range local.defined {
					after[k] = true
				}
			}
			for k := range after {
				sc.defined[k] = true
			}
		case "decision":
			for j, cs := range st.Cases {
				cp := p + "/cases/" + strconv.Itoa(j)
				s.checkString(cs.When, cp+"/when", sc, vars, false)
				s.walk(cs.Steps, sc, vars, depth+1, cp+"/steps")
			}
			if len(st.Otherwise) > 0 {
				s.walk(st.Otherwise, sc, vars, depth+1, p+"/otherwise")
			}
		case "sequence", "loop":
			v := vars
			if st.Type == "loop" {
				s.checkString(st.ForEach, p+"/forEach", sc, vars, false)
				v = map[string]bool{"loop": true, st.As: true}
				for k := range vars {
					v[k] = true
				}
			}
			body := sc
			if st.Type == "loop" { // the steps of a loop body are not visible after the loop: only steps.<loop>.count and .items
				body = newScope(sc)
			}
			s.walk(st.Steps, body, v, depth+1, p+"/steps")
		}
		sc.defined[st.ID] = true
	}
}

// step checks the members of one step that are not child lists.
func (s *sem) step(st Step, sc *vscope, vars map[string]bool, p string) {
	// every string member of the step, except the child lists, is scanned
	b, _ := json.Marshal(st)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for k := range groupKeys {
		delete(m, k)
	}
	delete(m, "type")
	delete(m, "id")
	isQuery := st.Type == "query"
	for k, v := range m {
		s.scanValue(v, p+"/"+k, sc, vars, isQuery && k == "query")
	}
	if st.TimeoutMs > 0 && s.d.Run.MaxRuntimeMs > 0 && st.TimeoutMs > s.d.Run.MaxRuntimeMs {
		s.c.add("WF012", p+"/timeoutMs", "a step timeout is longer than the run's maxRuntimeMs")
	}
	if st.Type == "write" {
		if st.Mode == "upsert" && len(st.Key) == 0 {
			s.c.add("WF018", p+"/key", "an upsert needs key columns")
		}
		if st.Retry != nil && st.IdempotencyKey == "" {
			s.c.add("WF018", p+"/idempotencyKey", "a retried write needs an idempotency key")
		}
	}
	if st.Retry != nil && st.Retry.Backoff != nil && st.Retry.Backoff.MaxMs > 0 && st.Retry.Backoff.MaxMs < st.Retry.Backoff.InitialMs {
		s.c.add("WF011", p+"/retry/backoff/maxMs", "maxMs is smaller than initialMs")
	}
	if st.Type == "wait" && s.d.Run.MaxRuntimeMs > 0 && st.DurationMs > s.d.Run.MaxRuntimeMs {
		s.c.add("WF012", p+"/durationMs", "a wait is longer than the run's maxRuntimeMs")
	}
}

// scanValue walks a JSON value: keys that look like credentials, strings with secrets or URLs, expressions in strings.
func (s *sem) scanValue(v any, p string, sc *vscope, vars map[string]bool, queryText bool) {
	switch x := v.(type) {
	case string:
		s.checkString(x, p, sc, vars, queryText)
	case []any:
		for i, e := range x {
			s.scanValue(e, p+"/"+strconv.Itoa(i), sc, vars, queryText)
		}
	case map[string]any:
		for k, e := range x {
			if secretKey.MatchString(k) {
				s.c.add("WF017", p+"/"+k, "a member named like a credential: secrets never belong in a definition")
			}
			s.scanValue(e, p+"/"+k, sc, vars, queryText)
		}
	}
}

func (s *sem) checkString(str, p string, sc *vscope, vars map[string]bool, queryText bool) {
	if urlLit.MatchString(str) {
		s.c.add("WF019", p, "a URL in a definition: endpoints are named by the operator, never by a workflow")
	}
	for _, re := range secretVal {
		if re.MatchString(str) {
			s.c.add("WF017", p, "a value that looks like a credential")
			break
		}
	}
	if !strings.Contains(str, "${") {
		return
	}
	segs, err := SplitTemplate(str)
	if err != nil {
		s.c.add("WF020", p, "an expression is not closed")
		return
	}
	for _, sg := range segs {
		if !sg.IsEx {
			continue
		}
		a := Analyze(sg.Expr)
		if a.Err != nil {
			s.c.add("WF020", p, "expression: "+strings.TrimPrefix(a.Err.Error(), ErrExpr.Error()+": "))
			continue
		}
		for _, n := range a.Params {
			if !s.params[n] {
				s.c.add("WF008", p, "a parameter that is not declared: "+n)
			}
		}
		for _, n := range a.Steps {
			if sc == nil || !sc.defined[n] {
				s.c.add("WF021", p, "a step that has not completed before this point, or sits in a sibling scope: "+n)
			}
		}
		for _, n := range a.Names {
			switch n {
			case "params", "steps", "run", "now":
			default:
				if !vars[n] {
					s.c.add("WF020", p, "unknown name "+n)
				}
			}
		}
		if queryText {
			// a value in query text is a word the starter picks (table, index, metric): it must come from a fixed list in the definition,
			// unless it is a number or a flag (R64-04)
			for _, n := range a.Params {
				if pd, ok := s.d.Params[n]; ok && pd.Type != "integer" && pd.Type != "number" && pd.Type != "boolean" && len(pd.Enum) == 0 {
					s.c.add("WF020", p, "a parameter used in query text must have an enum (or be a number or boolean): "+n)
				}
			}
		}
		if queryText && len(a.Steps) > 0 {
			s.c.add("WF020", p, "query text may use parameters and loop variables only, never the output of another step")
		}
	}
}

// checkCalls reports WF022: a workflow.call cycle or a chain deeper than 3.
func checkCalls(d *Definition, resolve func(string) (*Definition, bool), c *collector) {
	var visit func(cur *Definition, chain []string)
	reported := false
	visit = func(cur *Definition, chain []string) {
		for _, child := range cur.ChildWorkflows() {
			if reported {
				return
			}
			if slices.Contains(chain, child) {
				c.add("WF022", "/steps", "workflow.call cycle")
				reported = true
				return
			}
			if len(chain) >= MaxCallDepth {
				c.add("WF022", "/steps", fmt.Sprintf("workflow.call is nested deeper than %d", MaxCallDepth))
				reported = true
				return
			}
			if cd, ok := resolve(child); ok {
				visit(cd, append(slices.Clone(chain), child))
			}
		}
	}
	visit(d, []string{d.ID})
}
