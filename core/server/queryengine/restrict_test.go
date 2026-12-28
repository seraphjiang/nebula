package queryengine_test

import (
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/queryengine"
)

func restrictSSN(action string) *queryengine.Restriction {
	return &queryengine.Restriction{Fields: []queryengine.FieldRule{{Name: "ssn", Action: action}}}
}

// The oracle corpus of QUERY-ENGINE 8.2 item 3 and R54-06: a restricted or masked field in any position that is not a plain
// projection is refused with restriction_unsupported, for deny and for mask, before any source is called.
var oracle = []struct{ name, lang, text string }{
	{"sql where like", "sql", "SELECT name FROM people WHERE ssn LIKE '1%'"},
	{"sql where equality", "sql", "SELECT name FROM people WHERE ssn = '111'"},
	{"sql where range", "sql", "SELECT name FROM people WHERE ssn > '100' AND ssn < '200'"},
	{"sql qualified and quoted", "sql", `SELECT name FROM people p WHERE p."SSN" LIKE '1%'`},
	{"sql backtick", "sql", "SELECT name FROM people WHERE `ssn` = '1'"},
	{"sql order by limit 1", "sql", "SELECT name FROM people ORDER BY ssn LIMIT 1"},
	{"sql order by ordinal of a restricted item", "sql", "SELECT ssn, name FROM people ORDER BY 1 LIMIT 1"},
	{"sql group by", "sql", "SELECT count(*) FROM people GROUP BY ssn"},
	{"sql group by ordinal", "sql", "SELECT ssn, count(*) FROM people GROUP BY 1"},
	{"sql having", "sql", "SELECT name FROM people GROUP BY name HAVING max(ssn) > '1'"},
	{"sql distinct", "sql", "SELECT DISTINCT ssn FROM people"},
	{"sql aggregate over field", "sql", "SELECT count(ssn) FROM people"},
	{"sql min over field", "sql", "SELECT min(ssn) FROM people"},
	{"sql calculation", "sql", "SELECT upper(ssn) FROM people"},
	{"sql cast", "sql", "SELECT CAST(ssn AS Int64) FROM people"},
	{"sql count with masked predicate", "sql", "SELECT count(*) FROM people WHERE ssn LIKE '9%'"},
	{"sql alias then filter", "sql", "SELECT ssn AS x FROM people WHERE x LIKE '1%'"},
	{"sql alias then order", "sql", "SELECT ssn AS x, name FROM people ORDER BY x"},
	{"sql alias in later calculation", "sql", "SELECT ssn AS x, upper(x) FROM people"},
	{"sql subquery", "sql", "SELECT name FROM (SELECT name, ssn FROM people) WHERE ssn = '1'"},
	{"sql subquery in where", "sql", "SELECT name FROM people WHERE name IN (SELECT name FROM people WHERE ssn = '1')"},
	{"sql union", "sql", "SELECT ssn FROM people UNION ALL SELECT ssn FROM people"},
	{"sql cte", "sql", "WITH t AS (SELECT ssn FROM people) SELECT * FROM t WHERE ssn = '1'"},
	{"sql join on masked key", "sql", "SELECT a.name FROM people a JOIN other b ON a.ssn = b.ssn"},
	{"sql window partition", "sql", "SELECT name, row_number() OVER (PARTITION BY ssn) FROM people"},
	{"sql window order", "sql", "SELECT name, rank() OVER (ORDER BY ssn) FROM people"},
	{"sql top-k", "sql", "SELECT name FROM people ORDER BY ssn DESC LIMIT 3"},
	{"sql column matcher", "sql", "SELECT COLUMNS('^s.n$') FROM people"},
	{"sql string names the field", "sql", "SELECT JSONExtractString(doc, 'ssn') FROM people"},
	{"sql comment hides nothing", "sql", "SELECT name FROM people WHERE /* x */ ssn = '1' -- done"},
	{"sql mixed case", "sql", "select name from people where SsN = '1'"},
	{"sql unterminated string", "sql", "SELECT name FROM people WHERE name = 'abc"},
	{"sql not a select", "sql", "SHOW TABLES"},
	{"ppl where", "ppl", "source=people | where ssn like '1%'"},
	{"ppl search term", "ppl", "source=people ssn='111'"},
	{"ppl sort", "ppl", "source=people | sort ssn | head 1"},
	{"ppl stats by", "ppl", "source=people | stats count() by ssn"},
	{"ppl stats over", "ppl", "source=people | stats max(ssn)"},
	{"ppl dedup", "ppl", "source=people | dedup ssn"},
	{"ppl top", "ppl", "source=people | top ssn"},
	{"ppl eval", "ppl", "source=people | eval x = ssn"},
	{"ppl rename then where", "ppl", "source=people | rename ssn as x | where x = '1'"},
	{"ppl where after fields", "ppl", "source=people | fields ssn | where ssn = '1'"},
	{"ppl join", "ppl", "source=people | join left=a right=b on a.id = b.id other"},
	{"ppl subsearch", "ppl", "source=people | where id in [ source=other | fields id ]"},
	{"ppl string names the field", "ppl", "source=people | eval x = json_extract(doc, 'ssn')"},
	{"promql matcher", "promql", `up{ssn="111"}`},
	{"promql regex matcher", "promql", `up{ssn=~"1.*"}`},
	{"promql by", "promql", `sum by (ssn) (up)`},
	{"promql without", "promql", `sum without (ssn) (up)`},
	{"promql label_replace", "promql", `label_replace(up, "x", "$1", "ssn", "(.*)")`},
	{"promql count_values", "promql", `count_values("ssn", up)`},
	{"unknown language cannot be proven", "klingon", "anything"},
}

func TestOracleCorpusIsRefusedAndNothingRuns(t *testing.T) {
	for _, action := range []string{queryengine.FieldDeny, queryengine.FieldMask} {
		for _, c := range oracle {
			t.Run(action+"/"+c.name, func(t *testing.T) {
				r := newRig(t)
				req := src(c.lang, c.text)
				req.Restrict = restrictSSN(action)
				_, err := r.sh.Query(ctxFor("A"), req)
				if code(err) != "restriction_unsupported" {
					t.Fatalf("got %v", err)
				}
				if r.ex.n() != 0 {
					t.Fatal("a source ran for a refused query")
				}
				// the refusal does not name the field or the rule
				if strings.Contains(strings.ToLower(err.Error()), "ssn") {
					t.Fatalf("error names the field: %v", err)
				}
				ev := r.aud.all()
				if len(ev) != 1 || ev[0].Outcome != "denied" || ev[0].RestrictionFP == "" {
					t.Fatalf("audit: %+v", ev)
				}
				// Plan refuses the same way
				if _, err := r.sh.Plan(ctxFor("A"), req); code(err) != "restriction_unsupported" {
					t.Fatalf("plan: %v", err)
				}
			})
		}
	}
}

func TestProjectionOfAPlainColumnIsAllowedAndAppliedEngineSide(t *testing.T) {
	cases := []struct{ lang, text string }{
		{"sql", "SELECT ssn, name FROM people WHERE name = 'a' ORDER BY name LIMIT 10"},
		{"sql", "SELECT people.ssn AS s, name FROM people"},
		{"sql", `SELECT "ssn" FROM people`},
		{"sql", "SELECT * FROM people"},
		{"sql", "select count(*), name from people group by name"},
		{"ppl", "source=people | where name = 'a' | fields name, ssn"},
		{"ppl", "source=people | fields - ssn"},
	}
	for _, c := range cases {
		for _, action := range []string{queryengine.FieldDeny, queryengine.FieldMask} {
			r := newRig(t)
			req := src(c.lang, c.text)
			req.Restrict = restrictSSN(action)
			res, err := r.sh.Query(ctxFor("A"), req)
			if err != nil {
				t.Fatalf("%s %q: %v", action, c.text, err)
			}
			if !res.Restricted {
				t.Fatalf("%q: not applied", c.text)
			}
			f := res.Frames[0]
			for i, fld := range f.Fields {
				if fld.Name == "ssn" {
					if action == queryengine.FieldDeny {
						t.Fatalf("denied field returned: %+v", f.Fields)
					}
					for _, v := range f.Values[i] {
						if v != queryengine.MaskValue {
							t.Fatalf("masked field returned %v", v)
						}
					}
				}
			}
			if action == queryengine.FieldDeny && len(f.Fields) != 2 {
				t.Fatalf("fields: %+v", f.Fields)
			}
			if raw := string(mustJSON(f)); action == queryengine.FieldMask && (strings.Contains(raw, "111") || strings.Contains(raw, "222")) {
				t.Fatalf("masked value leaked: %s", raw)
			}
		}
	}
}

func TestAliasOfARestrictedColumnIsMaskedToo(t *testing.T) {
	r := newRig(t)
	r.ex.frames[0].Fields[1].Name = "s" // the source named the output after the alias
	req := src("sql", "SELECT ssn AS s, name FROM people")
	req.Restrict = restrictSSN(queryengine.FieldDeny)
	res, err := r.sh.Query(ctxFor("A"), req)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range res.Frames[0].Fields {
		if f.Name == "s" || f.Name == "ssn" {
			t.Fatalf("alias of a denied column returned: %+v", res.Frames[0].Fields)
		}
	}
}

func TestRowFilterAndNativeAreRefusedUntilAConnectorEnforcesThem(t *testing.T) {
	r := newRig(t)
	req := src("ppl", "source=people")
	req.Restrict = &queryengine.Restriction{RowFilter: &queryengine.Predicate{Op: "eq", Field: "tenant", Value: "A"}}
	if _, err := r.sh.Query(ctxFor("A"), req); code(err) != "restriction_unsupported" {
		t.Fatalf("row filter: %v", err)
	}
	req = queryengine.Request{Sources: []queryengine.SourceQuery{{Datasource: "ds1", Native: []byte(`{"query":"select ssn from people"}`)}}, Restrict: restrictSSN("deny")}
	if _, err := r.sh.Query(ctxFor("A"), req); code(err) != "restriction_unsupported" {
		t.Fatalf("native: %v", err)
	}
	if r.ex.n() != 0 {
		t.Fatal("ran")
	}
	// an empty restriction restricts nothing and is not an error
	req = src("ppl", "source=people | where ssn = '1'")
	req.Restrict = &queryengine.Restriction{}
	if _, err := r.sh.Query(ctxFor("A"), req); err != nil {
		t.Fatal(err)
	}
	// a malformed rule is a server side bug: refused, never ignored
	req.Restrict = &queryengine.Restriction{Fields: []queryengine.FieldRule{{Name: "ssn", Action: "allow"}}}
	if _, err := r.sh.Query(ctxFor("A"), req); err == nil {
		t.Fatal("a rule with an unknown action was ignored")
	}
}

func TestFingerprintIsStableOrderIndependentAndDifferentPerRestriction(t *testing.T) {
	a := &queryengine.Restriction{Fields: []queryengine.FieldRule{{Name: "ssn", Action: "deny"}, {Name: "email", Action: "mask"}}}
	b := &queryengine.Restriction{Fields: []queryengine.FieldRule{{Name: "EMAIL", Action: "mask"}, {Name: "ssn", Action: "deny"}}}
	c := &queryengine.Restriction{Fields: []queryengine.FieldRule{{Name: "ssn", Action: "mask"}, {Name: "email", Action: "mask"}}}
	if a.Fingerprint() != b.Fingerprint() || a.Fingerprint() == c.Fingerprint() || a.Fingerprint() == "" {
		t.Fatalf("%s %s %s", a.Fingerprint(), b.Fingerprint(), c.Fingerprint())
	}
	if (*queryengine.Restriction)(nil).Fingerprint() != "" || (&queryengine.Restriction{}).Fingerprint() != "" {
		t.Fatal("empty restriction has a fingerprint")
	}
	if strings.Contains(a.Fingerprint(), "ssn") {
		t.Fatal("fingerprint reveals a rule")
	}
}

func TestPromQLLabelsAreDeniedAndMaskedOnTheWayOut(t *testing.T) {
	for _, action := range []string{queryengine.FieldDeny, queryengine.FieldMask} {
		r := newRig(t)
		r.ex.frames = []connector.Frame{{Fields: []connector.Field{{Name: "time", Type: connector.TypeTime}, {Name: "value", Type: connector.TypeNumber, Labels: map[string]string{"job": "api", "ssn": "111"}}},
			Values: [][]any{{"2026-01-01T00:00:00Z"}, {1.0}}}}
		req := queryengine.Request{Sources: []queryengine.SourceQuery{{Datasource: "prom", Language: "promql", Query: "up"}}, Restrict: restrictSSN(action)}
		res, err := r.sh.Query(ctxFor("A"), req)
		if err != nil {
			t.Fatal(err)
		}
		l := res.Frames[0].Fields[1].Labels
		if _, ok := l["ssn"]; ok == (action == queryengine.FieldDeny) || l["job"] != "api" || (action == queryengine.FieldMask && l["ssn"] != queryengine.MaskValue) {
			t.Fatalf("%s: %v", action, l)
		}
	}
}
