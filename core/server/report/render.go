// Package report is the reporting core (X35.6a, docs/REPORTING.md): the resource `core.report`, the job kind `report.run`, the CSV and JSON
// pipeline over the query engine, the neutralization of formulas, the caps, the secret check and the artifacts with their retention.
// Delivery (recipients, links, channels) is X35.6b.
package report

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/redact"
)

// Caps bound one artifact. A zero cap is a bug of the caller and means nothing is written (fail closed).
type Caps struct {
	RowCap  int
	ByteCap int64
}

// CSVOptions of the CSV writer.
type CSVOptions struct {
	// BOM writes a UTF-8 byte order mark (off by default).
	BOM bool
	// RawNumbers keeps values that are real numbers (Go numeric types, which carry no text) unprefixed: a negative number stays a number.
	// Nil means true. A string that looks like a number is text and is always neutralized.
	RawNumbers *bool
}

// Result says what was written.
type Result struct {
	Rows      int
	Bytes     int64
	Truncated bool
	Reason    string // row_cap, byte_cap or source_cap (the datasource cut the result)
}

// Meta is the object that comes first in a JSON artifact.
type Meta struct {
	Report      string
	Version     int64
	Run         string
	GeneratedAt time.Time
	SourceHash  string
}

// dangerous are the characters that make a spreadsheet read a cell as a formula, after leading whitespace and control characters are skipped:
// the ASCII ones, the full width forms and the look alike plus, minus, equals and at signs.
var dangerous = map[rune]bool{
	'=': true, '+': true, '-': true, '@': true, '\t': true, '\r': true,
	'\uff1d': true, '\uff0b': true, '\uff0d': true, '\uff20': true, // full width = + - @
	'\u2212': true, '\u2796': true, '\ufe62': true, '\ufe63': true, '\ufe66': true, '\ufe6b': true, // minus sign, small forms
	'\u207a': true, '\u207b': true, '\u208a': true, '\u208b': true, // superscript and subscript plus and minus
}

// Neutralize prefixes a single quote when a spreadsheet could read s as a formula. The leading whitespace and control characters it skips
// before looking are the ones a spreadsheet skips too; a tab or carriage return at the very start is itself dangerous.
func Neutralize(s string) string {
	for _, r := range s {
		if dangerous[r] {
			return "'" + s
		}
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '\u200b' || r == '\ufeff' {
			continue
		}
		return s
	}
	return s
}

func rawNumbers(o CSVOptions) bool { return o.RawNumbers == nil || *o.RawNumbers }

func cell(v any, o CSVOptions) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return Neutralize(x)
	case []byte:
		return Neutralize(string(bytes.ToValidUTF8(x, []byte("\ufffd"))))
	case bool:
		return strconv.FormatBool(x)
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return numText(fmt.Sprint(x), o)
	case float32:
		return numText(fnum(float64(x)), o)
	case float64:
		return numText(fnum(x), o)
	case json.Number:
		return numText(x.String(), o)
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	case time.Duration:
		return x.String()
	}
	return Neutralize(fmt.Sprint(v))
}

func numText(s string, o CSVOptions) string {
	if rawNumbers(o) {
		return s
	}
	return Neutralize(s)
}

func fnum(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return ""
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// ErrTooSmall is returned when not even the header and one row fit in the byte cap.
var ErrTooSmall = errors.New("report: the byte cap is too small for one row")

// limiter counts what was written.
type limiter struct {
	w io.Writer
	n int64
}

func (l *limiter) Write(p []byte) (int, error) {
	n, err := l.w.Write(p)
	l.n += int64(n)
	return n, err
}

// WriteCSV writes the first frame as RFC 4180 CSV with CRLF line ends. Header cells and data cells are neutralized the same way (field names
// come from queries and from datasources, so they are attacker influenced). Only whole rows are written: when the next row would pass the
// byte cap, or the row cap is reached, writing stops and Truncated is set.
func WriteCSV(w io.Writer, f connector.Frame, c Caps, o CSVOptions) (Result, error) {
	var res Result
	if c.RowCap <= 0 || c.ByteCap <= 0 {
		return res, ErrTooSmall
	}
	lw := &limiter{w: w}
	if o.BOM {
		if _, err := lw.Write([]byte("\xef\xbb\xbf")); err != nil {
			return res, err
		}
	}
	line := func(cells []string) []byte {
		var b bytes.Buffer
		cw := csv.NewWriter(&b)
		cw.UseCRLF = true
		_ = cw.Write(cells)
		cw.Flush()
		return b.Bytes()
	}
	head := make([]string, len(f.Fields))
	for i, fl := range f.Fields {
		head[i] = Neutralize(fl.Name)
	}
	hb := line(head)
	if lw.n+int64(len(hb)) > c.ByteCap {
		return res, ErrTooSmall
	}
	_, _ = lw.Write(hb)
	n := 0
	if len(f.Values) > 0 {
		n = len(f.Values[0])
	}
	cells := make([]string, len(f.Fields))
	for r := 0; r < n; r++ {
		if res.Rows >= c.RowCap {
			res.Truncated, res.Reason = true, "row_cap"
			break
		}
		for i := range cells {
			var v any
			if i < len(f.Values) && r < len(f.Values[i]) {
				v = f.Values[i][r]
			}
			cells[i] = cell(v, o)
		}
		b := line(cells)
		if lw.n+int64(len(b)) > c.ByteCap {
			if res.Rows == 0 {
				return res, ErrTooSmall
			}
			res.Truncated, res.Reason = true, "byte_cap"
			break
		}
		_, _ = lw.Write(b)
		res.Rows++
	}
	if !res.Truncated && f.Meta.Truncated {
		res.Truncated, res.Reason = true, "source_cap"
	}
	res.Bytes = lw.n
	return res, nil
}

func jsonValue(v any) any {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil
		}
	case float32:
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return nil
		}
	case []byte:
		return string(bytes.ToValidUTF8(x, []byte("\ufffd")))
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	case time.Duration:
		return x.String()
	case string:
		if !utf8.ValidString(x) {
			return strings.ToValidUTF8(x, "\ufffd")
		}
	}
	return v
}

// WriteJSON writes {"meta": {...}, "rows": [{...}]} with the keys of each row in the order of the columns (a name that repeats gets _2, _3).
// The meta object holds the counts, so it is written after the rows are known: the rows are held in a buffer that the byte cap bounds.
func WriteJSON(w io.Writer, f connector.Frame, c Caps, m Meta) (Result, error) {
	var res Result
	if c.RowCap <= 0 || c.ByteCap <= 0 {
		return res, ErrTooSmall
	}
	names := make([]string, len(f.Fields))
	seen := map[string]int{}
	for i, fl := range f.Fields {
		n := fl.Name
		seen[n]++
		if seen[n] > 1 {
			n = n + "_" + strconv.Itoa(seen[n])
		}
		names[i], _ = n, 0
	}
	keys := make([][]byte, len(names))
	for i, n := range names {
		keys[i], _ = json.Marshal(n)
	}
	const overhead = 512 // the meta object
	var body bytes.Buffer
	n := 0
	if len(f.Values) > 0 {
		n = len(f.Values[0])
	}
	for r := 0; r < n; r++ {
		if res.Rows >= c.RowCap {
			res.Truncated, res.Reason = true, "row_cap"
			break
		}
		var row bytes.Buffer
		row.WriteByte('{')
		for i := range names {
			if i > 0 {
				row.WriteByte(',')
			}
			row.Write(keys[i])
			row.WriteByte(':')
			var v any
			if i < len(f.Values) && r < len(f.Values[i]) {
				v = f.Values[i][r]
			}
			b, err := json.Marshal(jsonValue(v))
			if err != nil {
				b, _ = json.Marshal(fmt.Sprint(v))
			}
			row.Write(b)
		}
		row.WriteByte('}')
		if int64(body.Len()+row.Len()+overhead+2) > c.ByteCap {
			if res.Rows == 0 {
				return res, ErrTooSmall
			}
			res.Truncated, res.Reason = true, "byte_cap"
			break
		}
		if res.Rows > 0 {
			body.WriteByte(',')
		}
		body.Write(row.Bytes())
		res.Rows++
	}
	if !res.Truncated && f.Meta.Truncated {
		res.Truncated, res.Reason = true, "source_cap"
	}
	meta := map[string]any{"report": m.Report, "version": m.Version, "run": m.Run, "generatedAt": m.GeneratedAt.UTC().Format(time.RFC3339), "rows": res.Rows,
		"truncated": res.Truncated, "sourceHash": m.SourceHash}
	if res.Truncated {
		meta["truncatedReason"] = res.Reason
	}
	mb, _ := json.Marshal(meta)
	lw := &limiter{w: w}
	_, _ = lw.Write([]byte(`{"meta":`))
	_, _ = lw.Write(mb)
	_, _ = lw.Write([]byte(`,"rows":[`))
	_, _ = lw.Write(body.Bytes())
	_, _ = lw.Write([]byte("]}\n"))
	res.Bytes = lw.n
	return res, nil
}

// ErrSecret is the failure of the secret check; it never says what matched or where.
var ErrSecret = errors.New("report: a credential was found in the result")

// CheckSecrets runs every header and every string cell through the `report` redaction profile (floor rules only). A hit means the artifact
// is not stored and the run fails closed with the code redacted_secret.
func CheckSecrets(r *redact.Engine, f connector.Frame) error {
	if r == nil {
		return ErrSecret // no engine: nothing can be said to be clean
	}
	check := func(s string) bool {
		if s == "" {
			return true
		}
		_, rep := r.Text(redact.SinkReport, s)
		return rep.Total() == 0
	}
	for _, fl := range f.Fields {
		if !check(fl.Name) {
			return ErrSecret
		}
	}
	for _, col := range f.Values {
		for _, v := range col {
			switch x := v.(type) {
			case string:
				if !check(x) {
					return ErrSecret
				}
			case []byte:
				if !check(string(x)) {
					return ErrSecret
				}
			case nil, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, time.Time, time.Duration, json.Number:
			default:
				if !check(fmt.Sprint(x)) {
					return ErrSecret
				}
			}
		}
	}
	return nil
}

const (
	maxNameLen = 80
	minNameLen = 3
	maxDescLen = 500
)

// ValidName is the rule for a report name (R72-16, S-104): 3 to 80 characters of plain text, no control, format or bidirectional characters,
// no markup, no URL scheme text, so a name cannot pose as a message in the tenant's own sender voice.
func ValidName(s string) error {
	if s != strings.TrimSpace(s) {
		return errors.New("a name has no leading or trailing space")
	}
	n := utf8.RuneCountInString(s)
	if n < minNameLen || n > maxNameLen {
		return errors.New("3 to 80 characters")
	}
	return plain(s)
}

// ValidDescription is the rule for a description: up to 500 characters of plain text.
func ValidDescription(s string) error {
	if utf8.RuneCountInString(s) > maxDescLen {
		return errors.New("at most 500 characters")
	}
	return plain(s)
}

func plain(s string) error {
	if !utf8.ValidString(s) {
		return errors.New("not valid text")
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || r == '<' || r == '>' {
			return errors.New("plain text only: no line breaks, markup or invisible characters")
		}
	}
	l := strings.ToLower(s)
	if strings.Contains(l, "://") || strings.Contains(l, "javascript:") || strings.Contains(l, "data:") || strings.Contains(l, "mailto:") {
		return errors.New("plain text only: no links")
	}
	return nil
}
