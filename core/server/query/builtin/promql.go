package builtin

import (
	"nebula.dev/nebula/core/server/query"
	"regexp"
	"strings"
)

// PromQL is the Prometheus query language. This is a "lite" parser: it finds the errors a user makes while typing
// (brackets, quotes, durations, matchers) and explains the query; the Prometheus server stays the final judge.
type promql struct{}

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

func promLex(text string) []query.Token { return query.Tokens("promql", text) }

func (promql) Validate(text string) []query.Diagnostic {
	if d := query.CheckSize(text); d != nil {
		return d
	}
	if strings.TrimSpace(text) == "" {
		return []query.Diagnostic{query.ErrAt(text, 0, 0, "the expression is empty")}
	}
	toks := promLex(text)
	ds := append(query.BadTokens(text, toks), query.Balanced(text, toks)...)
	if len(toks) == 0 {
		return append(ds, query.ErrAt(text, 0, 0, "the expression is empty"))
	}
	// Inside [...] a duration (optionally ":step") is expected.
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.Kind == query.TPunct && t.Text == "[" {
			j := i + 1
			for j < len(toks) && toks[j].Text != "]" {
				j++
			}
			if j == i+1 {
				ds = append(ds, query.ErrAt(text, t.Off, 1, "the range [] needs a duration such as [5m]"))
			}
			for _, w := range toks[i+1 : min(j, len(toks))] {
				if w.Kind == query.TWord {
					for _, part := range strings.Split(w.Text, ":") {
						if part != "" && !promDuration.MatchString(part) {
							ds = append(ds, query.ErrAt(text, w.Off, len(w.Text), "%q is not a duration (examples: 30s, 5m, 1h30m, 7d)", part))
						}
					}
				}
			}
		}
	}
	// Selector matchers: inside {...} items are label op "value".
	for i := 0; i < len(toks); i++ {
		if toks[i].Kind == query.TPunct && toks[i].Text == "{" {
			j := i + 1
			for j < len(toks) && toks[j].Text != "}" {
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
		if t.Kind == query.TWord && toks[i+1].Text == "(" && !promKeywords[strings.ToLower(t.Text)] {
			if _, agg := promAggs[t.Text]; !agg && !known[t.Text] && !strings.Contains(t.Text, ":") {
				ds = append(ds, query.WarnAt(text, t.Off, len(t.Text), "unknown function %q", t.Text))
			}
		}
	}
	// Trailing binary operator.
	if last := toks[len(toks)-1]; last.Kind == query.TPunct && strings.Contains("+-*/%^=<>,", last.Text[:1]) {
		ds = append(ds, query.ErrAt(text, last.Off, len(last.Text), "the expression ends with %q", last.Text))
	}
	return ds
}

func checkMatchers(text string, toks []query.Token) []query.Diagnostic {
	var ds []query.Diagnostic
	i := 0
	for i < len(toks) {
		if toks[i].Text == "," {
			i++
			continue
		}
		if toks[i].Kind != query.TWord && toks[i].Kind != query.TStr {
			ds = append(ds, query.ErrAt(text, toks[i].Off, len(toks[i].Text), "expected a label name"))
			i++
			continue
		}
		if i+2 >= len(toks) {
			ds = append(ds, query.ErrAt(text, toks[i].Off, len(toks[i].Text), "label matcher %q is incomplete: write name=\"value\"", toks[i].Text))
			break
		}
		switch toks[i+1].Text {
		case "=", "!=", "=~", "!~":
		default:
			ds = append(ds, query.ErrAt(text, toks[i+1].Off, len(toks[i+1].Text), "expected =, !=, =~ or !~ after %q", toks[i].Text))
		}
		if toks[i+2].Kind != query.TStr {
			ds = append(ds, query.ErrAt(text, toks[i+2].Off, len(toks[i+2].Text), "a label value must be a quoted string"))
		}
		i += 3
	}
	return ds
}

func (p promql) Normalize(text string) (string, error) {
	if ds := p.Validate(text); query.HasErrors(ds) {
		return "", &query.ValidationError{Diagnostics: ds}
	}
	toks := promLex(text)
	return query.JoinTokens(text, toks), nil
}

func (promql) Explain(text string) query.Explanation {
	toks := promLex(text)
	ex := query.Explanation{}
	var metrics, fns, labels []string
	braceDepth := 0
	for i, t := range toks {
		switch {
		case t.Kind == query.TPunct && t.Text == "{":
			braceDepth++
		case t.Kind == query.TPunct && t.Text == "}":
			braceDepth--
		case t.Kind == query.TWord && braceDepth > 0 && i+1 < len(toks) && strings.ContainsAny(toks[i+1].Text, "=!"):
			labels = append(labels, t.Text)
		case t.Kind == query.TWord && braceDepth == 0:
			low := strings.ToLower(t.Text)
			next := ""
			if i+1 < len(toks) {
				next = toks[i+1].Text
			}
			prevBy := i > 0 && (strings.EqualFold(toks[i-1].Text, "offset"))
			switch {
			case promKeywords[low] || promNumber.MatchString(t.Text) || promDuration.MatchString(t.Text) || prevBy:
			case next == "(" || (promAggs[t.Text] != "" && (strings.EqualFold(next, "by") || strings.EqualFold(next, "without"))):
				fns = append(fns, t.Text)
			case i > 0 && toks[i-1].Text == "(" && i > 1 && (strings.EqualFold(toks[i-2].Text, "by") || strings.EqualFold(toks[i-2].Text, "without") || strings.EqualFold(toks[i-2].Text, "on") || strings.EqualFold(toks[i-2].Text, "ignoring")):
				labels = append(labels, t.Text)
			case i > 0 && toks[i-1].Text == "," && inLabelList(toks, i):
				labels = append(labels, t.Text)
			default:
				metrics = append(metrics, t.Text)
			}
		}
	}
	ex.Sources, ex.Functions, ex.Fields = query.UniqSorted(metrics), query.UniqSorted(fns), query.UniqSorted(labels)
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
		if t.Text == "[" && i+1 < len(toks) {
			ex.Notes = append(ex.Notes, "range window ["+toks[i+1].Text+"]")
		}
	}
	ex.Summary = "PromQL expression"
	if len(ex.Sources) > 0 {
		ex.Summary += " over " + strings.Join(ex.Sources, ", ")
	}
	return ex
}

// inLabelList reports whether token i sits in a by(...) / without(...) / on(...) list.
func inLabelList(toks []query.Token, i int) bool {
	for j := i - 1; j >= 0; j-- {
		switch toks[j].Text {
		case "(":
			return j > 0 && (strings.EqualFold(toks[j-1].Text, "by") || strings.EqualFold(toks[j-1].Text, "without") || strings.EqualFold(toks[j-1].Text, "on") || strings.EqualFold(toks[j-1].Text, "ignoring") || strings.EqualFold(toks[j-1].Text, "group_left") || strings.EqualFold(toks[j-1].Text, "group_right"))
		case ")":
			return false
		}
	}
	return false
}

func (promql) Complete(text string, pos int, cx query.CompleteContext) []query.Completion {
	pos = max(0, min(pos, len(text)))
	word, start := query.WordBefore(text, pos, func(b byte) bool { return query.IsIdentByte(b) || b == ':' })
	before := strings.TrimRight(text[:start], " \t\n")
	var out []query.Completion
	// Inside {...}: label names, or label values are unknown to the language layer.
	if open := strings.LastIndex(before, "{"); open >= 0 && !strings.Contains(before[open:], "}") {
		tail := before[open+1:]
		if !strings.HasSuffix(strings.TrimSpace(tail), "=") && !strings.HasSuffix(tail, "\"") {
			for _, l := range query.UniqSorted(cx.Labels) {
				out = append(out, query.Completion{Label: l, Kind: "label"})
			}
			return query.FilterPrefix(out, word)
		}
		return nil
	}
	if strings.HasSuffix(before, "[") {
		for _, d := range []string{"1m", "5m", "15m", "1h", "6h", "1d"} {
			out = append(out, query.Completion{Label: d, Kind: "snippet", Insert: d + "]"})
		}
		return query.FilterPrefix(out, word)
	}
	if strings.HasSuffix(before, ")") {
		for _, k := range []string{"by", "without", "offset", "and", "or", "unless", "on", "ignoring", "bool"} {
			out = append(out, query.Completion{Label: k, Kind: "keyword"})
		}
	}
	for _, m := range query.UniqSorted(cx.Metrics) {
		out = append(out, query.Completion{Label: m, Kind: "metric"})
	}
	var aggs []string
	for a := range promAggs {
		aggs = append(aggs, a)
	}
	for _, a := range query.UniqSorted(aggs) {
		out = append(out, query.Completion{Label: a, Kind: "function", Detail: promAggs[a], Insert: a + "("})
	}
	for _, f := range promFuncs {
		out = append(out, query.Completion{Label: f, Kind: "function", Insert: f + "("})
	}
	return query.FilterPrefix(out, word)
}
