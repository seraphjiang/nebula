package all

import (
	"context"
	"encoding/json"
	"flag"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/migrate/translate"
)

var update = flag.Bool("update", false, "rewrite the expected output of the fixtures")

type fixture struct {
	Name        string          `json:"name"`
	From        string          `json:"from"`
	To          string          `json:"to"`
	Text        string          `json:"text"`
	Hints       translate.Hints `json:"hints"`
	Expect      string          `json:"expect"`
	Unsupported []string        `json:"unsupported,omitempty"`
	Warnings    int             `json:"warnings"`
	Note        string          `json:"note,omitempty"`
}

func loadFixtures(t *testing.T) map[string][]fixture {
	files, _ := filepath.Glob("../testdata/*.json")
	if len(files) == 0 {
		t.Fatal("no fixtures")
	}
	out := map[string][]fixture{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx []fixture
		if err := json.Unmarshal(b, &fx); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out[f] = fx
	}
	return out
}

func TestFixtures(t *testing.T) {
	for file, fx := range loadFixtures(t) {
		changed := false
		for i := range fx {
			f := &fx[i]
			t.Run(filepath.Base(file)+"/"+f.Name, func(t *testing.T) {
				r, err := translate.Default.Translate(context.Background(), translate.TranslateRequest{FromLanguage: f.From, ToLanguage: f.To, Text: f.Text, Hints: f.Hints})
				if err != nil {
					t.Fatal(err)
				}
				var un []string
				for _, u := range r.Unsupported {
					un = append(un, u.Name)
					if u.Pos.Line < 1 || u.Pos.Column < 1 {
						t.Errorf("unsupported %q has no position", u.Name)
					}
				}
				if r.Partial != (len(un) > 0) {
					t.Errorf("Partial=%v with %d unsupported", r.Partial, len(un))
				}
				if r.Partial && r.Confidence > 0.3 || r.Confidence <= 0 || r.Confidence > 1 {
					t.Errorf("confidence %v for partial=%v", r.Confidence, r.Partial)
				}
				if *update {
					f.Expect, f.Unsupported, f.Warnings = r.Text, un, len(r.Warnings)
					changed = true
					return
				}
				if r.Text != f.Expect {
					t.Errorf("text\n got: %s\nwant: %s", r.Text, f.Expect)
				}
				if strings.Join(un, "|") != strings.Join(f.Unsupported, "|") {
					t.Errorf("unsupported got %v want %v", un, f.Unsupported)
				}
				if len(r.Warnings) != f.Warnings {
					t.Errorf("warnings got %d want %d: %+v", len(r.Warnings), f.Warnings, r.Warnings)
				}
			})
		}
		if *update && changed {
			b, _ := json.MarshalIndent(fx, "", "  ")
			if err := os.WriteFile(file, append(b, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// Garbage in, no panic out: random bytes, truncations and mutations of every fixture for every language pair.
func TestRobustness(t *testing.T) {
	rnd := rand.New(rand.NewSource(7))
	var corpus []fixture
	for _, fx := range loadFixtures(t) {
		corpus = append(corpus, fx...)
	}
	pairs := [][2]string{{"spl", "ppl"}, {"spl", "sql"}, {"lucene", "ppl"}, {"kql", "ppl"}, {"dsl", "ppl"}, {"promql", "promql"}, {"clickhouse", "sql"}}
	alphabet := []byte(" |=()[]{}\"'`\\,.:*-+/<>!@#$%^&~?;\nabcdefghijklmnopqrstuvwxyz0123456789_")
	run := func(p [2]string, text string) {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("panic %v", r)
			}
		}()
		st := time.Now()
		defer func() {
			if d := time.Since(st); d > 200*time.Millisecond {
				t.Errorf("slow (%v) %s->%s on %q", d, p[0], p[1], text)
			}
		}()
		res, err := translate.Default.Translate(context.Background(), translate.TranslateRequest{FromLanguage: p[0], ToLanguage: p[1], Text: text,
			Hints: translate.Hints{Index: "idx", Table: "tbl", DefaultOTel: true}})
		if err == nil && res.Text != "" && res.Confidence <= 0 {
			t.Fatalf("zero confidence with text for %q", text)
		}
	}
	for _, p := range pairs {
		for i := 0; i < 400; i++ {
			n := rnd.Intn(60)
			b := make([]byte, n)
			for j := range b {
				b[j] = alphabet[rnd.Intn(len(alphabet))]
			}
			run(p, string(b))
		}
		for _, f := range corpus {
			if translate.Canonical(f.From) != p[0] && !(p[0] == "lucene" || p[0] == "kql") {
				continue
			}
			s := f.Text
			for i := 0; i < 60 && len(s) > 0; i++ {
				cut := s[:rnd.Intn(len(s)+1)]
				run(p, cut)
				m := []byte(s)
				m[rnd.Intn(len(m))] = alphabet[rnd.Intn(len(alphabet))]
				run(p, string(m))
			}
		}
		run(p, strings.Repeat("(", 5000))
		run(p, strings.Repeat("a | ", 3000))
	}
}
