package translate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"nebula.dev/nebula/core/migrate"
)

// Owner is the registry owner of the built in translators.
const Owner = "builtin"

// RegisterBuiltin registers a translator with the rich registry (Default) and, one adapter per language pair,
// with the migration engine's registry (migrate.Default), which is the extension point `migration.translator`.
func RegisterBuiltin(t Translator) {
	Default.Register(t)
	for _, a := range Adapters(t) {
		_ = migrate.Default.RegisterTranslator(Owner, a)
	}
}

// Adapters wraps a translator as migrate.Translator values, one per (from, to) pair.
func Adapters(t Translator) []migrate.Translator {
	var out []migrate.Translator
	for _, f := range t.From() {
		for _, to := range t.To() {
			out = append(out, &adapter{t: t, from: f, to: to})
		}
	}
	return out
}

type adapter struct {
	t        Translator
	from, to string
}

func (a *adapter) Info() migrate.TranslatorInfo {
	return migrate.TranslatorInfo{ID: a.from + "-" + a.to, Label: strings.ToUpper(a.from) + " to " + strings.ToUpper(a.to), From: a.from, To: a.to}
}

func (a *adapter) Translate(ctx context.Context, req migrate.TranslateRequest) (migrate.TranslateResult, error) {
	r, err := a.t.Translate(ctx, TranslateRequest{FromLanguage: a.from, ToLanguage: a.to, Text: req.Text, Hints: HintsFromMap(req.Hints)})
	if err != nil {
		return migrate.TranslateResult{}, err
	}
	return r.ToMigrate(), nil
}

// ToMigrate converts a rich result to the engine's: warnings are approximate items, unsupported constructs
// unsupported items. Text carries the supported prefix even when unsupported items exist.
func (r TranslateResult) ToMigrate() migrate.TranslateResult {
	out := migrate.TranslateResult{Text: r.Text}
	for _, w := range r.Warnings {
		out.Report.Add(fmt.Sprintf("%d:%d", w.Pos.Line, w.Pos.Column), migrate.StatusApproximate, w.Message)
	}
	for _, u := range r.Unsupported {
		out.Report.Add(fmt.Sprintf("%d:%d %s", u.Pos.Line, u.Pos.Column, u.Name), migrate.StatusUnsupported, u.Reason)
	}
	return out
}

// Func returns a function with the signature of migrate.ImportRequest.Translate backed by a registry, for
// callers (the CLI, tests) that import dashboards without the engine.
func (r *Registry) Func() func(context.Context, migrate.TranslateRequest) (migrate.TranslateResult, error) {
	return func(ctx context.Context, req migrate.TranslateRequest) (migrate.TranslateResult, error) {
		res, err := r.Translate(ctx, TranslateRequest{FromLanguage: req.From, ToLanguage: req.To, Text: req.Text, Hints: HintsFromMap(req.Hints)})
		if err != nil {
			return migrate.TranslateResult{}, err
		}
		return res.ToMigrate(), nil
	}
}

// HintsFromMap reads the engine's flat hint map: index, table, timeField, bodyField, dialect, defaultOtel,
// and prefixed maps field.<src>, index.<src>, sourcetype.<src>, table.<src>, metric.<src>. A "fieldMap" value that
// is a JSON object is merged too.
func HintsFromMap(m map[string]string) Hints {
	h := Hints{FieldMap: map[string]string{}, IndexMap: map[string]string{}, SourceTypeMap: map[string]string{}, TableMap: map[string]string{}, MetricMap: map[string]string{}}
	for k, v := range m {
		switch k {
		case "index":
			h.Index = v
		case "table":
			h.Table = v
		case "timeField":
			h.TimeField = v
		case "bodyField":
			h.BodyField = v
		case "dialect":
			h.Dialect = v
		case "pplParens":
			h.PPLParens = v == "true" || v == "1"
		case "defaultOtel":
			h.DefaultOTel = v == "true" || v == "1"
		case "fieldMap":
			var fm map[string]string
			if json.Unmarshal([]byte(v), &fm) == nil {
				for a, b := range fm {
					h.FieldMap[a] = b
				}
			}
		default:
			if p, name, ok := strings.Cut(k, "."); ok {
				switch p {
				case "field":
					h.FieldMap[name] = v
				case "index":
					h.IndexMap[name] = v
				case "sourcetype":
					h.SourceTypeMap[name] = v
				case "table":
					h.TableMap[name] = v
				case "metric":
					h.MetricMap[name] = v
				}
			}
		}
	}
	return h
}
