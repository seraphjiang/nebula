package s3

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
)

const maxColumns = 1000

// capReader reads at most n bytes and records whether more data was available.
type capReader struct {
	r   io.Reader
	n   int64
	hit bool
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.n <= 0 {
		var one [1]byte
		if k, _ := c.r.Read(one[:]); k > 0 {
			c.hit = true
		}
		return 0, io.EOF
	}
	if int64(len(p)) > c.n {
		p = p[:c.n]
	}
	k, err := c.r.Read(p)
	c.n -= int64(k)
	return k, err
}

func (c *Connector) get(ctx context.Context, t *target, q query, limit int) (connector.Frame, error) {
	var f connector.Frame
	if err := t.bucketAllowed(q.Bucket); err != nil {
		return f, err
	}
	if err := validateKey(q.Key, false); err != nil {
		return f, apierr.Validation("query.key: "+err.Error(), "")
	}
	if err := t.prefixAllowed(q.Key); err != nil {
		return f, err
	}
	name := strings.ToLower(q.Key)
	gz := q.Compression == "gzip" || (q.Compression == "" || q.Compression == "auto") && strings.HasSuffix(name, ".gz")
	if q.Compression != "" && q.Compression != "auto" && q.Compression != "none" && q.Compression != "gzip" {
		return f, apierr.Validation("unknown compression "+strconv.Quote(q.Compression), "Use auto, none or gzip.")
	}
	format := q.Format
	if format == "" || format == "auto" {
		format = formatFromKey(strings.TrimSuffix(name, ".gz"))
	}
	delim := ','
	switch format {
	case "csv", "json", "ndjson":
	case "tsv":
		format, delim = "csv", '\t'
	case "parquet":
		return f, apierr.New(http.StatusUnprocessableEntity, "format_unsupported", "Parquet is not supported yet",
			"Export the data as CSV, JSON or NDJSON (optionally gzip). Parquet support is a planned follow-up.")
	default:
		return f, apierr.Validation("cannot infer the format from the key; set query.format", "Use csv, tsv, json or ndjson.")
	}
	if q.CSVDelimiter != "" {
		r := []rune(q.CSVDelimiter)
		if len(r) != 1 || r[0] == '"' || r[0] == '\n' || r[0] == '\r' {
			return f, apierr.Validation("csvDelimiter must be one character", "")
		}
		delim = r[0]
	}

	resp, err := c.do(ctx, t, t.buildURL(q.Bucket, q.Key, nil))
	if err != nil {
		return f, err
	}
	defer resp.Body.Close()
	if format == "json" && !gz && resp.ContentLength > t.cfg.MaxObjectBytes {
		return f, apierr.New(http.StatusUnprocessableEntity, "result_too_large",
			fmt.Sprintf("object is %d bytes, above the %d byte cap", resp.ContentLength, t.cfg.MaxObjectBytes),
			"Use NDJSON or CSV (read as a bounded stream) or raise config.maxObjectBytes.")
	}
	raw := &capReader{r: resp.Body, n: t.cfg.MaxObjectBytes}
	var data io.Reader = raw
	var inflated *capReader
	if gz {
		zr, err := gzip.NewReader(raw)
		if err != nil {
			return f, apierr.New(http.StatusUnprocessableEntity, "query_invalid", "object is not valid gzip", "Set compression to none.")
		}
		defer zr.Close()
		inflated = &capReader{r: zr, n: t.cfg.MaxObjectBytes} // bounds decompression bombs
		data = inflated
	}
	hit := func() bool { return raw.hit || (inflated != nil && inflated.hit) }

	var names []string
	var rows [][]any
	var truncated bool
	switch format {
	case "csv":
		hdr := q.CSVHeader == nil || *q.CSVHeader
		names, rows, truncated, err = readCSV(data, delim, hdr, limit, hit)
	case "ndjson":
		names, rows, truncated, err = readJSON(data, true, limit, hit)
	case "json":
		names, rows, truncated, err = readJSON(data, false, limit, hit)
	}
	if err != nil {
		return f, err
	}
	f = buildFrame(names, rows, format == "csv")
	f.Name = path.Base(q.Key)
	f.Meta.ExecutedQuery = fmt.Sprintf("GetObject s3://%s/%s", q.Bucket, q.Key)
	f.Meta.Truncated = truncated
	return f, nil
}

func formatFromKey(k string) string {
	switch path.Ext(k) {
	case ".csv":
		return "csv"
	case ".tsv":
		return "tsv"
	case ".json":
		return "json"
	case ".ndjson", ".jsonl":
		return "ndjson"
	case ".parquet":
		return "parquet"
	}
	return ""
}

func badObject(msg string) error {
	return apierr.New(http.StatusUnprocessableEntity, "query_invalid", msg, "Check the object format and the query.format / csvDelimiter / csvHeader options.")
}

func readCSV(r io.Reader, delim rune, header bool, limit int, hit func() bool) (names []string, rows [][]any, truncated bool, err error) {
	br := bufio.NewReader(r)
	if b, _ := br.Peek(3); bytes.Equal(b, []byte{0xEF, 0xBB, 0xBF}) {
		br.Discard(3)
	}
	cr := csv.NewReader(br)
	cr.Comma = delim
	cr.FieldsPerRecord = -1
	cr.ReuseRecord = false
	first := true
	partial := false // the byte cap ended the stream, so the last record may be incomplete
	for {
		rec, rerr := cr.Read()
		if rerr == io.EOF {
			partial = hit()
			break
		}
		if rerr != nil {
			if hit() {
				partial = true
				break
			}
			return nil, nil, false, badObject("malformed CSV: " + rerr.Error())
		}
		if first {
			first = false
			if len(rec) > maxColumns {
				return nil, nil, false, badObject("too many columns")
			}
			if header {
				names = append([]string(nil), rec...)
				continue
			}
			for i := range rec {
				names = append(names, "col"+strconv.Itoa(i+1))
			}
		}
		if len(rows) >= limit {
			truncated = true
			break
		}
		row := make([]any, len(names))
		for i := range row {
			if i < len(rec) && rec[i] != "" {
				row[i] = rec[i]
			}
		}
		rows = append(rows, row)
	}
	if partial {
		truncated = true
		if len(rows) > 0 {
			rows = rows[:len(rows)-1]
		}
	}
	return dedupe(names), rows, truncated, nil
}

func dedupe(names []string) []string {
	seen := map[string]int{}
	out := make([]string, len(names))
	for i, n := range names {
		if n == "" {
			n = "col" + strconv.Itoa(i+1)
		}
		if c := seen[n]; c > 0 {
			seen[n]++
			n = n + "_" + strconv.Itoa(c+1)
		} else {
			seen[n] = 1
		}
		out[i] = n
	}
	return out
}

// readJSON reads NDJSON (stream of values) or a JSON document (array of records, or one record).
func readJSON(r io.Reader, ndjson bool, limit int, hit func() bool) (names []string, rows [][]any, truncated bool, err error) {
	dec := json.NewDecoder(r)
	dec.UseNumber()
	idx := map[string]int{}
	var recs []map[string]any
	push := func(v any) error {
		var m map[string]any
		switch x := v.(type) {
		case map[string]any:
			m = x
		default:
			m = map[string]any{"value": v}
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys) // Go maps lose document order; new columns are appended alphabetically per record
		for _, k := range keys {
			if _, ok := idx[k]; !ok {
				if len(names) >= maxColumns {
					return badObject("too many distinct fields")
				}
				idx[k] = len(names)
				names = append(names, k)
			}
		}
		recs = append(recs, m)
		return nil
	}
	fail := func(e error) error {
		if hit() {
			truncated = true
			return nil
		}
		return badObject("malformed JSON: " + e.Error())
	}
	stream := ndjson
	if !ndjson {
		tok, terr := dec.Token()
		switch {
		case terr != nil:
			return nil, nil, false, badObject("malformed JSON: " + terr.Error())
		case tok == json.Delim('['):
			stream = true
		case tok == json.Delim('{'):
			m := map[string]any{}
			for dec.More() {
				kt, kerr := dec.Token()
				if kerr != nil {
					return nil, nil, false, badObject("malformed JSON: " + kerr.Error())
				}
				var v any
				if derr := dec.Decode(&v); derr != nil {
					return nil, nil, false, badObject("malformed JSON: " + derr.Error())
				}
				m[kt.(string)] = v
			}
			if perr := push(m); perr != nil {
				return nil, nil, false, perr
			}
			return names, project(recs, names), false, nil
		default:
			return nil, nil, false, badObject("JSON document must be an array of records or an object")
		}
	}
	if stream {
		for (ndjson || dec.More()) && len(recs) <= limit {
			var v any
			if derr := dec.Decode(&v); derr != nil {
				if errors.Is(derr, io.EOF) && ndjson && !hit() {
					break
				}
				if e := fail(derr); e != nil {
					return nil, nil, false, e
				}
				break
			}
			if perr := push(v); perr != nil {
				return nil, nil, false, perr
			}
		}
	}
	if len(recs) > limit {
		recs, truncated = recs[:limit], true
	}
	if hit() {
		truncated = true
	}
	return names, project(recs, names), truncated, nil
}

func project(recs []map[string]any, names []string) [][]any {
	rows := make([][]any, len(recs))
	for i, m := range recs {
		row := make([]any, len(names))
		for j, n := range names {
			row[j] = m[n]
		}
		rows[i] = row
	}
	return rows
}

// buildFrame infers a type per column. fromText means cells are CSV strings that may hold numbers.
func buildFrame(names []string, rows [][]any, fromText bool) connector.Frame {
	f := connector.Frame{Fields: make([]connector.Field, len(names)), Values: make([][]any, len(names))}
	for j, n := range names {
		col := make([]any, len(rows))
		for i := range rows {
			col[i] = rows[i][j]
		}
		ft, conv := inferColumn(col, fromText)
		for i := range col {
			col[i] = conv(col[i])
		}
		f.Fields[j] = connector.Field{Name: n, Type: ft}
		f.Values[j] = col
	}
	return f
}

func looksNumeric(s string) bool {
	if s == "" {
		return false
	}
	c := s[0]
	if !(c >= '0' && c <= '9' || c == '-' || c == '+' || c == '.') {
		return false // rejects "NaN", "inf"
	}
	body := strings.TrimLeft(s, "+-")
	if len(body) > 1 && body[0] == '0' && body[1] >= '0' && body[1] <= '9' {
		return false // identifiers like 007 stay strings
	}
	_, err := strconv.ParseFloat(s, 64)
	return err == nil
}

func inferColumn(col []any, fromText bool) (connector.FieldType, func(any) any) {
	var nums, bools, strs, times, other, n int
	for _, v := range col {
		switch x := v.(type) {
		case nil:
			continue
		case json.Number:
			nums++
		case bool:
			bools++
		case string:
			switch {
			case fromText && looksNumeric(x):
				nums++
			case fromText && (x == "true" || x == "false"):
				bools++
			default:
				strs++
				if _, err := time.Parse(time.RFC3339Nano, x); err == nil && len(x) >= 20 {
					times++
				}
			}
		default:
			other++
		}
		n++
	}
	identity := func(v any) any {
		if jn, ok := v.(json.Number); ok {
			if f, err := jn.Float64(); err == nil {
				return f
			}
			return jn.String()
		}
		return v
	}
	switch {
	case n == 0:
		return connector.TypeString, identity
	case nums == n:
		return connector.TypeNumber, func(v any) any {
			switch x := v.(type) {
			case string:
				f, _ := strconv.ParseFloat(x, 64)
				return f
			case nil:
				return nil
			}
			return identity(v)
		}
	case bools == n:
		return connector.TypeBool, func(v any) any {
			if s, ok := v.(string); ok {
				return s == "true"
			}
			return v
		}
	case strs == n && times == n:
		return connector.TypeTime, func(v any) any {
			if s, ok := v.(string); ok {
				if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
					return t.UTC().Format(time.RFC3339Nano)
				}
			}
			return v
		}
	case strs == n:
		return connector.TypeString, identity
	}
	return connector.TypeJSON, func(v any) any { return normalizeJSON(v) }
}

func normalizeJSON(v any) any {
	switch x := v.(type) {
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	case []any:
		for i := range x {
			x[i] = normalizeJSON(x[i])
		}
	case map[string]any:
		for k := range x {
			x[k] = normalizeJSON(x[k])
		}
	}
	return v
}
