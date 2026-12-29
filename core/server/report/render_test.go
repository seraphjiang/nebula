package report

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/redact"
)

func frame(cols []string, rows ...[]any) connector.Frame {
	f := connector.Frame{}
	for _, c := range cols {
		f.Fields = append(f.Fields, connector.Field{Name: c})
	}
	f.Values = make([][]any, len(cols))
	for _, r := range rows {
		for i := range cols {
			f.Values[i] = append(f.Values[i], r[i])
		}
	}
	return f
}

var injection = []string{
	"=1+1", "+1+1", "-1+1", "@SUM(A1)", "\t=1", "\r=1", "  =1+1", "\x01=cmd", "\u00a0=1", "=cmd|' /C calc'!A0", "@=1",
	"\uff1d1+1", "\uff0b1", "\uff0d1", "\uff20SUM(A1)", "\u2212=1", "\ufe62=1", "\ufe63=1", "\ufe66=1", "\ufe6b=1", " \t\uff1d1",
}

// RPT-3: every dangerous cell and every header is neutralized; safe text is untouched.
func TestNeutralizeCorpus(t *testing.T) {
	for _, in := range injection {
		out := Neutralize(in)
		if !strings.HasPrefix(out, "'") || out[1:] != in {
			t.Errorf("%q -> %q", in, out)
		}
	}
	for _, in := range []string{"", "plain", "a=b", "1+1", "x@y.z", "5", "'quoted", "É=é", "- not at the start"[2:]} {
		if out := Neutralize(in); out != in {
			t.Errorf("%q was changed to %q", in, out)
		}
	}
}

func TestCSVGoldenWithHostileCellsAndHeaders(t *testing.T) {
	f := frame([]string{"name", "=cmd|' /C calc'!A0", "\t@x", "\uff1dY", "n"},
		[]any{"=HYPERLINK(\"http://x\")", "a,b", "line1\nline2", "q\"uote", int64(-5)},
		[]any{"@evil", "+1", "plain", " =1", 3.5})
	var buf bytes.Buffer
	res, err := WriteCSV(&buf, f, Caps{RowCap: 100, ByteCap: 1 << 20}, CSVOptions{})
	if err != nil || res.Rows != 2 || res.Truncated {
		t.Fatalf("%v %+v", err, res)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"name", "'=cmd|' /C calc'!A0", "'\t@x", "'\uff1dY", "n"},
		{"'=HYPERLINK(\"http://x\")", "a,b", "line1\nline2", "q\"uote", "-5"}, // a real number stays a number
		{"'@evil", "'+1", "plain", "' =1", "3.5"},
	}
	if len(rows) != len(want) {
		t.Fatalf("%v", rows)
	}
	for i := range want {
		for j := range want[i] {
			if rows[i][j] != want[i][j] {
				t.Errorf("[%d][%d] %q, want %q", i, j, rows[i][j], want[i][j])
			}
		}
	}
	// a string that looks like a number is text and is neutralized
	var b2 bytes.Buffer
	WriteCSV(&b2, frame([]string{"v"}, []any{"-5"}), Caps{RowCap: 10, ByteCap: 1000}, CSVOptions{})
	if !strings.Contains(b2.String(), "'-5") {
		t.Fatalf("%q", b2.String())
	}
	// with rawNumbers off even numbers are prefixed
	var b3 bytes.Buffer
	off := false
	WriteCSV(&b3, frame([]string{"v"}, []any{int64(-5)}), Caps{RowCap: 10, ByteCap: 1000}, CSVOptions{RawNumbers: &off})
	if !strings.Contains(b3.String(), "'-5") {
		t.Fatalf("%q", b3.String())
	}
}

func TestCSVBOMOptionAndCRLF(t *testing.T) {
	var buf bytes.Buffer
	WriteCSV(&buf, frame([]string{"a"}, []any{"x"}), Caps{RowCap: 10, ByteCap: 1000}, CSVOptions{BOM: true})
	if !bytes.HasPrefix(buf.Bytes(), []byte("\xef\xbb\xbf")) || !strings.Contains(buf.String(), "\r\n") {
		t.Fatalf("%q", buf.String())
	}
	buf.Reset()
	WriteCSV(&buf, frame([]string{"a"}, []any{"x"}), Caps{RowCap: 10, ByteCap: 1000}, CSVOptions{})
	if bytes.HasPrefix(buf.Bytes(), []byte("\xef\xbb\xbf")) {
		t.Fatal("a BOM by default")
	}
}

// RPT-4: caps. Whole rows only, the flag says it, and the bytes written never pass the cap.
func TestCapsAndTruncatedFlag(t *testing.T) {
	var rows [][]any
	for i := 0; i < 1000; i++ {
		rows = append(rows, []any{int64(i), strings.Repeat("x", 50)})
	}
	f := frame([]string{"i", "s"}, rows...)
	var buf bytes.Buffer
	res, _ := WriteCSV(&buf, f, Caps{RowCap: 10, ByteCap: 1 << 20}, CSVOptions{})
	if res.Rows != 10 || !res.Truncated || res.Reason != "row_cap" {
		t.Fatalf("%+v", res)
	}
	buf.Reset()
	res, _ = WriteCSV(&buf, f, Caps{RowCap: 5000, ByteCap: 1000}, CSVOptions{})
	if !res.Truncated || res.Reason != "byte_cap" || buf.Len() > 1000 || res.Rows == 0 || res.Rows >= 1000 {
		t.Fatalf("%+v len %d", res, buf.Len())
	}
	if !strings.HasSuffix(buf.String(), "\r\n") { // a whole row, never half of one
		t.Fatalf("%q", buf.String()[buf.Len()-20:])
	}
	// a first row that does not fit is an error, not an empty file with a good flag
	buf.Reset()
	if _, err := WriteCSV(&buf, f, Caps{RowCap: 5, ByteCap: 10}, CSVOptions{}); err == nil {
		t.Fatal("the header alone does not fit")
	}
	// a frame that the source already truncated says so
	f.Meta.Truncated = true
	buf.Reset()
	res, _ = WriteCSV(&buf, f, Caps{RowCap: 5000, ByteCap: 1 << 20}, CSVOptions{})
	if !res.Truncated || res.Reason != "source_cap" {
		t.Fatalf("%+v", res)
	}
}

func TestJSONIsValidHasMetaAndStableOrder(t *testing.T) {
	ts := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	f := frame([]string{"z", "a", "a", "t", "f", "b"},
		[]any{"=1+1\u2028\"\\</script>", "x", int64(7), ts, math.NaN(), []byte("raw")},
		[]any{nil, "y", 2.5, ts, math.Inf(1), []byte{0xff, 0xfe}})
	var buf bytes.Buffer
	meta := Meta{Report: "rp_1", Version: 3, Run: "r_9", GeneratedAt: ts, SourceHash: "sha256:abc"}
	res, err := WriteJSON(&buf, f, Caps{RowCap: 100, ByteCap: 1 << 20}, meta)
	if err != nil || res.Rows != 2 {
		t.Fatalf("%v %+v", err, res)
	}
	var doc struct {
		Meta map[string]any   `json:"meta"`
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("not valid JSON: %v\n%s", err, buf.String())
	}
	if doc.Meta["report"] != "rp_1" || doc.Meta["rows"].(float64) != 2 || doc.Meta["truncated"] != false || doc.Meta["sourceHash"] != "sha256:abc" || doc.Meta["run"] != "r_9" {
		t.Fatalf("%v", doc.Meta)
	}
	if doc.Rows[0]["z"] != "=1+1\u2028\"\\</script>" { // JSON carries data: no prefix, exact text
		t.Fatalf("%q", doc.Rows[0]["z"])
	}
	if _, ok := doc.Rows[0]["a_2"]; !ok { // duplicate column names are made distinct
		t.Fatalf("%v", doc.Rows[0])
	}
	if doc.Rows[0]["f"] != nil || doc.Rows[1]["f"] != nil {
		t.Fatal("NaN and Inf must be null")
	}
	// the order of the keys is the order of the columns
	s := buf.String()
	if !(strings.Index(s, `"z"`) < strings.Index(s, `"a"`) && strings.Index(s, `"a"`) < strings.Index(s, `"a_2"`) && strings.Index(s, `"a_2"`) < strings.Index(s, `"t"`)) {
		t.Fatalf("column order: %s", s)
	}
}

// RPT-5: a credential in a result stops the run before anything is stored.
func TestRedactionFailsClosedOnACredential(t *testing.T) {
	r := redact.NewEngine(redact.Options{})
	secret := "AKIAIOSFODNN7EXAMPLE"
	f := frame([]string{"k", "v"}, []any{"ok", "fine"}, []any{"leak", "aws " + secret})
	if err := CheckSecrets(r, f); err == nil {
		t.Fatal("a credential in a cell was not caught")
	}
	hdr := frame([]string{"password=hunter2hunter2", "v"}, []any{"a", "b"})
	_ = hdr
	if err := CheckSecrets(r, frame([]string{"k", "v"}, []any{"ok", "fine"}, []any{"n", int64(3)})); err != nil {
		t.Fatalf("clean data refused: %v", err)
	}
	if err := CheckSecrets(r, frame([]string{"Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijklmnop"}, []any{"x"})); err == nil {
		t.Fatal("a token in a header was not caught")
	}
}

func TestNameRules(t *testing.T) {
	for _, ok := range []string{"Weekly errors", "Q4 revenue (EU)", "Ärger-Bericht"} {
		if err := ValidName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"ab", strings.Repeat("x", 81), "two\nlines", "tab\there", "http://evil.example", "see https://x", "<b>x</b>", "a\u202eb", "zero\u200bwidth", "javascript:alert(1)", "  ", "pay now ftp://x"} {
		if err := ValidName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := ValidDescription(strings.Repeat("d", 501)); err == nil {
		t.Error("long description accepted")
	}
	if err := ValidDescription("line\nbreak"); err == nil {
		t.Error("newline in description")
	}
}
