package migrate

import (
	"context"
	"testing"
)

type fakeTr struct{ id, from, to string }

func (f fakeTr) Info() TranslatorInfo { return TranslatorInfo{ID: f.id, From: f.from, To: f.to} }
func (f fakeTr) Translate(context.Context, TranslateRequest) (TranslateResult, error) {
	return TranslateResult{Text: "x"}, nil
}

func TestRegistryOwnershipAndAllow(t *testing.T) {
	r := NewRegistry()
	if err := r.RegisterTranslator("ext-a", fakeTr{"spl-ppl", "spl", "ppl"}); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterTranslator("ext-b", fakeTr{"spl-ppl", "spl", "ppl"}); err == nil {
		t.Fatal("another owner must not replace a translator")
	}
	if err := r.RegisterTranslator("ext-a", fakeTr{"spl-ppl", "spl", "ppl"}); err != nil {
		t.Fatalf("owner may replace its entry: %v", err)
	}
	if _, ok := r.Translator("spl", "ppl", nil); !ok {
		t.Fatal("not found")
	}
	if _, ok := r.Translator("spl", "ppl", func(o string) bool { return o != "ext-a" }); ok {
		t.Fatal("disabled owner must not resolve")
	}
	if _, ok := r.Translator("spl", "sql", nil); ok {
		t.Fatal("wrong pair resolved")
	}
	if err := r.RegisterSource(SourceType{Descriptor: Descriptor{ID: "Bad ID", Label: "x", Owner: "builtin", Signals: []Signal{Logs}}}); err == nil {
		t.Fatal("invalid source accepted")
	}
}

func TestIDDeterministicAndUnambiguous(t *testing.T) {
	if ID("a", "b") != ID("a", "b") || ID("ab", "c") == ID("a", "bc") {
		t.Fatal("ID must be deterministic and length prefixed")
	}
}

func TestReportStatus(t *testing.T) {
	var r Report
	if r.Status() != StatusExact {
		t.Fatal()
	}
	r.Add("a", StatusApproximate, "")
	if r.Status() != StatusApproximate {
		t.Fatal()
	}
	r.Add("b", StatusUnsupported, "")
	if r.Status() != StatusUnsupported {
		t.Fatal()
	}
}
