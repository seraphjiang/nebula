package query

import (
	"regexp"
	"strings"
)

// PromQL is the Prometheus query language. This is a "lite" parser: it finds the errors a user makes while typing
// (brackets, quotes, durations, matchers) and explains the query; the Prometheus server stays the final judge.
type promql struct{}

func init() { Default.Register(promql{}) }

func (promql) ID() string    { return "promql" }
func (promql) Label() string { return "PromQL" }

var promAggs = map[string]string{
	"sum": "total over series", "min": "smallest value", "max": "largest value", "avg": "average", "count": "number of series",
	"group": "1 per group", "stddev": "standard deviation", "stdvar": "standard variance", "topk": "k largest series",
	"bottomk": "k smallest series", "quantile": "quantile over series", "count_values": "count series per value",
	"limitk": "k series", "limit_ratio": "a ratio of series",
}

var promFuncs = []string{"rate", "irate", "increase", "delta", "idelta", "deriv", "predict_linear", "avg_over_time", "min_over_time",
	"max_over_time", "sum_over_time", "count_over_time", "quantile_over_time", "stddev_over_time", "last_over_time",
	"present_over_time", "histogram_quantile", "histogram_sum", "histogram_count", "label_replace", "label_join", "abs",
	"ceil", "floor", "round", "clamp", "clamp_min", "clamp_max", "exp", "ln", "log2", "log10", "sqrt", "sort", "sort_desc",
	"time", "timestamp", "vector", "scalar", "absent", "absent_over_time", "changes", "resets", "day_of_week", "hour",
	"minute", "month", "year", "holt_winters", "sgn", "pi"}

var promKeywords = map[string]bool{"by": true, "without": true, "on": true, "ignoring": true, "group_left": true, "group_right": true,
	"offset": true, "bool": true, "and": true, "or": true, "unless": true, "atan2": true, "start": true, "end": true, "inf": true, "nan": true}

var promDuration = regexp.MustCompile(`^(\d+(ms|s|m|h|d|w|y))+$`)
var promNumber = regexp.MustCompile(`^(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$|^0[xX][0-9a-fA-F]+$|^(?i:inf|nan)$`)

func promLex(text string) []token {
	return lex(text, lexOpts{backtick: true, lineComment: []string{"#"}, word: func(b byte) bool {
		return isIdentByte(b) || b == ':' || b == '.'
	}})
}

func (promql) Validate(text string) []Diagnostic {
	if d := checkSize(text); d != nil {
		return d
	}
	if strings.TrimSpace(text) == "" {
		return []Diagnostic{errAt(text, 0, 0, "the expression is empty")}
	}
	toks := promLex(text)
	ds := append(badTokens(text, toks), balanced(text, toks)...)
	if len(toks) == 0 {
		return append(ds, errAt(text, 0, 0, "the expression is empty"))
	}
	// Inside [...] a duration (optionally ":step") is expected.
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.kind == tPunct && t.text == "[" {
			j := i + 1
			for j < len(toks) && toks[j].text != "]" {
				j++
			}
			if j == i+1 {
				ds = append(ds, errAt(text, t.off, 1, "the range [] needs a duration such as [5m]"))
			}
			for _, w := range toks[i+1 : min(j, len(toks))] {
				if w.kind == tWord {
					for _, part := range strings.Split(w.text, ":") {
						if part != "" && !promDuration.MatchString(part) {
							ds = append(ds, errAt(text, w.off, len(w.text), "%q is not a duration (examples: 30s, 5m, 1h30m, 7d)", part))
						}
					}
				}
			}
		}
	}
	// Selector matchers: inside {...} items are label op "value".
	for i := 0; i < len(toks); i++ {
		if toks[i].kind == tPunct && toks[i].text == "{" {
			j := i + 1
			for j < len(toks) && toks[j].text != "}" {
				j++
			}
			ds = append(ds, checkMatchers(text, toks[i+1:min(j, len(toks))])...)
		}
	}
	// Unknown function: ident followed by "(" that is neither aggregation, known function nor keyword.
	known := map[string]bool{}
	for _, f := range promFuncs {
		known[f] = true
	}
	for i := 0; i+1 < len(toks); i++ {
		t := toks[i]
		if t.kind == tWord && toks[i+1].text == "(" && !promKeywords[strings.ToLower(t.text)] {
			if _, agg := promAggs[t.text]; !agg && !known[t.text] && !strings.Contains(t.text, ":") {
				ds = append(ds, warnAt(text, t.off, len(t.text), "unknown function %q", t.text))
			}
		}
	}
	// Trailing binary operator.
	if last := toks[len(toks)-1]; last.kind == tPunct && strings.Contains("+-*/%^=<>,", last.text[:1]) {
		ds = append(ds, errAt(text, last.off, len(last.text), "the expression ends with %q", last.text))
	}
	return ds
}

func checkMatchers(text string, toks []token) []Diagnostic {
	var ds []Diagnostic
	i := 0
	for i < len(toks) {
		if toks[i].text == "," {
			i++
			continue
		}
		if toks[i].kind != tWord && toks[i].kind != tStr {
			ds = append(ds, errAt(text, toks[i].off, len(toks[i].text), "expected a label name"))
			i++
			continue
		}
		if i+2 >= len(toks) {
			ds = append(ds, errAt(text, toks[i].off, len(toks[i].text), "label matcher %q is incomplete: write name=\"value\"", toks[i].text))
			break
		}
		switch toks[i+1].text {
		case "=", "!=", "=~", "!~":
		default:
			ds = append(ds, errAt(text, toks[i+1].off, len(toks[i+1].text), "expected =, !=, =~ or !~ after %q", toks[i].text))
		}
		if toks[i+2].kind != tStr {
			ds = append(ds, errAt(text, toks[i+2].off, len(toks[i+2].text), "a label value must be a quoted string"))
		}
		i += 3
	}
	return ds
}

func (p promql) Normalize(text string) (string, error) {
	if ds := p.Validate(text); HasErrors(ds) {
		return "", &ValidationError{Diagnostics: ds}
	}
	toks := promLex(text)
	return joinTokens(text, toks), nil
}

func (promql) Explain(text string) Explanation {
	toks := promLex(text)
	ex := Explanation{}
	var metrics, fns, labels []string
	braceDepth := 0
	for i, t := range toks {
		switch {
		case t.kind == tPunct && t.text == "{":
			braceDepth++
		case t.kind == tPunct && t.text == "}":
			braceDepth--
		case t.kind == tWord && braceDepth > 0 && i+1 < len(toks) && strings.ContainsAny(toks[i+1].text, "=!"):
			labels = append(labels, t.text)
		case t.kind == tWord && braceDepth == 0:
			low := strings.ToLower(t.text)
			next := ""
			if i+1 < len(toks) {
				next = toks[i+1].text
			}
			prevBy := i > 0 && (strings.EqualFold(toks[i-1].text, "offset"))
			switch {
			case promKeywords[low] || promNumber.MatchString(t.text) || promDuration.MatchString(t.text) || prevBy:
			case next == "(" || (promAggs[t.text] != "" && (strings.EqualFold(next, "by") || strings.EqualFold(next, "without"))):
				fns = append(fns, t.text)
			case i > 0 && toks[i-1].text == "(" && i > 1 && (strings.EqualFold(toks[i-2].text, "by") || strings.EqualFold(toks[i-2].text, "without") || strings.EqualFold(toks[i-2].text, "on") || strings.EqualFold(toks[i-2].text, "ignoring")):
				labels = append(labels, t.text)
			case i > 0 && toks[i-1].text == "," && inLabelList(toks, i):
				labels = append(labels, t.text)
			default:
				metrics = append(metrics, t.text)
			}
		}
	}
	ex.Sources, ex.Functions, ex.Fields = uniqSorted(metrics), uniqSorted(fns), uniqSorted(labels)
	for _, f := range ex.Functions {
		if d, ok := promAggs[f]; ok {
			ex.Steps = append(ex.Steps, f+": "+d)
		} else {
			ex.Steps = append(ex.Steps, "call "+f)
		}
	}
	if len(ex.Sources) > 0 {
		ex.Steps = append([]string{"select series " + strings.Join(ex.Sources, ", ")}, ex.Steps...)
	}
	for i, t := range toks {
		if t.text == "[" && i+1 < len(toks) {
			ex.Notes = append(ex.Notes, "range window ["+toks[i+1].text+"]")
		}
	}
	ex.Summary = "PromQL expression"
	if len(ex.Sources) > 0 {
		ex.Summary += " over " + strings.Join(ex.Sources, ", ")
	}
	return ex
}

// inLabelList reports whether token i sits in a by(...) / without(...) / on(...) list.
func inLabelList(toks []token, i int) bool {
	for j := i - 1; j >= 0; j-- {
		switch toks[j].text {
		case "(":
			return j > 0 && (strings.EqualFold(toks[j-1].text, "by") || strings.EqualFold(toks[j-1].text, "without") || strings.EqualFold(toks[j-1].text, "on") || strings.EqualFold(toks[j-1].text, "ignoring") || strings.EqualFold(toks[j-1].text, "group_left") || strings.EqualFold(toks[j-1].text, "group_right"))
		case ")":
			return false
		}
	}
	return false
}

func (promql) Complete(text string, pos int, cx CompleteContext) []Completion {
	pos = max(0, min(pos, len(text)))
	word, start := wordBefore(text, pos, func(b byte) bool { return isIdentByte(b) || b == ':' })
	before := strings.TrimRight(text[:start], " \t\n")
	var out []Completion
	// Inside {...}: label names, or label values are unknown to the language layer.
	if open := strings.LastIndex(before, "{"); open >= 0 && !strings.Contains(before[open:], "}") {
		tail := before[open+1:]
		if !strings.HasSuffix(strings.TrimSpace(tail), "=") && !strings.HasSuffix(tail, "\"") {
			for _, l := range uniqSorted(cx.Labels) {
				out = append(out, Completion{Label: l, Kind: "label"})
			}
			return filterPrefix(out, word)
		}
		return nil
	}
	if strings.HasSuffix(before, "[") {
		for _, d := range []string{"1m", "5m", "15m", "1h", "6h", "1d"} {
			out = append(out, Completion{Label: d, Kind: "snippet", Insert: d + "]"})
		}
		return filterPrefix(out, word)
	}
	if strings.HasSuffix(before, ")") {
		for _, k := range []string{"by", "without", "offset", "and", "or", "unless", "on", "ignoring", "bool"} {
			out = append(out, Completion{Label: k, Kind: "keyword"})
		}
	}
	for _, m := range uniqSorted(cx.Metrics) {
		out = append(out, Completion{Label: m, Kind: "metric"})
	}
	var aggs []string
	for a := range promAggs {
		aggs = append(aggs, a)
	}
	for _, a := range uniqSorted(aggs) {
		out = append(out, Completion{Label: a, Kind: "function", Detail: promAggs[a], Insert: a + "("})
	}
	for _, f := range promFuncs {
		out = append(out, Completion{Label: f, Kind: "function", Insert: f + "("})
	}
	return filterPrefix(out, word)
}
