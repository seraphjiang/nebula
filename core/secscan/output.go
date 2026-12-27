package secscan

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// WriteJSON writes the report as indented JSON.
func WriteJSON(w io.Writer, r *Report) error {
	if r.Findings == nil {
		r.Findings = []Finding{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// WriteText writes a human readable summary. Without verbose only active findings of medium and above are listed; the
// closing line counts all of them.
func WriteText(w io.Writer, r *Report, verbose bool) {
	fmt.Fprintf(w, "%s  rules %s  target %s  %d files\n", r.Tool, r.RulesVersion, r.Target, r.Files)
	n := 0
	for _, f := range r.Findings {
		if !verbose && (f.Allowlisted || f.Severity < Medium) {
			continue
		}
		n++
		loc := f.File
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d:%d", f.File, f.Line, f.Column)
		}
		tag := ""
		if f.Allowlisted {
			tag = " [allowlisted: " + f.Justification + "]"
		}
		fmt.Fprintf(w, "%-8s %-22s %s%s\n", strings.ToUpper(f.Severity.String()), f.Rule, loc, tag)
		fmt.Fprintf(w, "         %s\n", f.Message)
		if f.Snippet != "" {
			fmt.Fprintf(w, "         > %s\n", f.Snippet)
		}
		if f.Fix != "" {
			fmt.Fprintf(w, "         fix: %s\n", f.Fix)
		}
	}
	for _, x := range r.Warnings {
		fmt.Fprintf(w, "warning: %s\n", x)
	}
	c := r.Counts()
	allow := 0
	for _, f := range r.Findings {
		if f.Allowlisted {
			allow++
		}
	}
	keys := []string{"critical", "high", "medium", "low", "info"}
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%d %s", c[k], k))
	}
	fmt.Fprintf(w, "\n%s; %d allowlisted\n", strings.Join(parts, ", "), allow)
	_ = n
}

// WriteSARIF writes SARIF 2.1.0 so GitHub code scanning and other tools can read the result. Allowlisted findings
// carry a suppression with the justification.
func WriteSARIF(w io.Writer, r *Report) error {
	level := func(s Severity) string {
		switch {
		case s >= High:
			return "error"
		case s == Medium:
			return "warning"
		}
		return "note"
	}
	secSev := map[Severity]string{Critical: "9.5", High: "8.0", Medium: "5.5", Low: "3.0", Info: "1.0"}
	used := map[string]bool{}
	for _, f := range r.Findings {
		used[f.Rule] = true
	}
	var rules []map[string]any
	all := Rules()
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	for _, ru := range all {
		if !used[ru.ID] {
			continue
		}
		rules = append(rules, map[string]any{
			"id": ru.ID, "name": ru.ID, "shortDescription": map[string]string{"text": ru.Message},
			"help":                 map[string]string{"text": ru.Fix},
			"defaultConfiguration": map[string]string{"level": level(ru.Severity)},
			"properties":           map[string]any{"category": ru.Category, "security-severity": secSev[ru.Severity], "tags": []string{"security", ru.Category}},
		})
	}
	var results []map[string]any
	for _, f := range r.Findings {
		loc := map[string]any{"artifactLocation": map[string]string{"uri": f.File}}
		if f.Line > 0 {
			loc["region"] = map[string]any{"startLine": f.Line, "startColumn": max(f.Column, 1)}
		}
		res := map[string]any{
			"ruleId": f.Rule, "level": level(f.Severity),
			"message":             map[string]string{"text": f.Message + ifs(f.Fix != "", " Fix: "+f.Fix)},
			"locations":           []any{map[string]any{"physicalLocation": loc}},
			"partialFingerprints": map[string]string{"nebulaSecscan/v1": f.Fingerprint},
		}
		if f.Allowlisted {
			res["suppressions"] = []any{map[string]string{"kind": "external", "justification": f.Justification}}
		}
		results = append(results, res)
	}
	doc := map[string]any{
		"$schema": "https://json.schemastore.org/sarif-2.1.0.json",
		"version": "2.1.0",
		"runs": []any{map[string]any{
			"tool":       map[string]any{"driver": map[string]any{"name": r.Tool, "version": r.RulesVersion, "informationUri": "docs/SECURITY-SCANNING.md", "rules": rules}},
			"results":    results,
			"properties": map[string]any{"target": r.Target, "warnings": r.Warnings},
		}},
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

func ifs(c bool, s string) string {
	if c {
		return s
	}
	return ""
}
