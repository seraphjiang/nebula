package sampledata

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

func init() { Register("clickhouse", func(c Conn) (Sink, error) { return &chSink{c: c}, nil }) }

type chSink struct{ c Conn }

const chDBPattern = `^([a-z][a-z0-9_]{0,30}_)?sample(_[a-z0-9_]{1,30})?$`

var chComment = MarkerName + ":" + ExtensionID

func (*chSink) Kind() string      { return "clickhouse" }
func (*chSink) Signals() []Signal { return AllSignals }
func (*chSink) Options() []OptionDef {
	return []OptionDef{{Name: "database", Label: "Database", Default: "nebula_sample", Pattern: chDBPattern,
		Description: "Database that receives the OTel tables (otel_logs, otel_traces, otel_metrics_gauge, otel_metrics_sum, otel_metrics_histogram). It is created when missing. The name must contain the word sample."}}
}

func (s *chSink) Targets(signals []Signal, opts map[string]string) ([]Target, error) {
	o, err := ResolveOptions(s.Options(), opts)
	if err != nil {
		return nil, err
	}
	db := o["database"]
	var out []Target
	for _, sg := range signals {
		switch sg {
		case Logs:
			out = append(out, Target{Signal: sg, Kind: "table", Name: db + "." + CHLogs})
		case Traces:
			out = append(out, Target{Signal: sg, Kind: "table", Name: db + "." + CHTraces})
		case Metrics:
			out = append(out, Target{Signal: sg, Kind: "table", Name: db + "." + CHGauge, Part: "gauge"},
				Target{Signal: sg, Kind: "table", Name: db + "." + CHSum, Part: "sum"},
				Target{Signal: sg, Kind: "table", Name: db + "." + CHHistogram, Part: "histogram"})
		}
	}
	return out, nil
}

func split(t Target) (db, table string) {
	db, table, _ = strings.Cut(t.Name, ".")
	return
}

// checkName: database matches the sample pattern and the table is one of the five known OTel tables.
func (s *chSink) checkName(t Target) (db, table string, err error) {
	db, table = split(t)
	ok := regexpMatch(chDBPattern, db)
	known := false
	for _, k := range CHTables {
		known = known || k == table
	}
	if !ok || !known {
		return "", "", fmt.Errorf("refusing table name %q: not a sample table", t.Name)
	}
	return db, table, nil
}

func (s *chSink) exec(ctx context.Context, sql string, params map[string]string, what string) ([]byte, error) {
	q := url.Values{}
	for k, v := range params {
		q.Set("param_"+k, v)
	}
	r, err := s.c.Do(ctx, "POST", "/", q, []byte(sql), nil)
	if err != nil {
		return nil, err
	}
	if err := r.OK(what, s.c); err != nil {
		return nil, err
	}
	return r.Body, nil
}

func (s *chSink) comment(ctx context.Context, sys, where string, params map[string]string) (State, error) {
	b, err := s.exec(ctx, "SELECT comment FROM system."+sys+" WHERE "+where+" FORMAT JSONEachRow", params, "inspect")
	if err != nil {
		return "", err
	}
	line := bytes.TrimSpace(b)
	if len(line) == 0 {
		return Absent, nil
	}
	var row struct{ Comment string }
	if err := json.Unmarshal(bytes.SplitN(line, []byte("\n"), 2)[0], &row); err != nil {
		return "", fmt.Errorf("inspect: unexpected response")
	}
	if strings.HasPrefix(row.Comment, MarkerName+":") {
		return Ours, nil
	}
	return Foreign, nil
}

func (s *chSink) Inspect(ctx context.Context, t Target) (State, error) {
	db, table, err := s.checkName(t)
	if err != nil {
		return "", err
	}
	return s.comment(ctx, "tables", "database = {db:String} AND name = {t:String}", map[string]string{"db": db, "t": table})
}

func (s *chSink) Prepare(ctx context.Context, t Target) error {
	db, table, err := s.checkName(t)
	if err != nil {
		return err
	}
	// The database is ours when we create it or it already carries the marker; an existing foreign database is
	// fine to share as long as none of our table names is taken.
	if _, err := s.exec(ctx, "CREATE DATABASE IF NOT EXISTS `"+db+"` COMMENT '"+chComment+"'", nil, "create database "+db); err != nil {
		return err
	}
	st, err := s.Inspect(ctx, t)
	if err != nil {
		return err
	}
	switch st {
	case Foreign:
		return fmt.Errorf("%w: table %s", ErrCollision, t.Name)
	case Ours:
		_, err = s.exec(ctx, "TRUNCATE TABLE `"+db+"`.`"+table+"`", nil, "reset "+t.Name)
		return err
	}
	_, err = s.exec(ctx, CHCreate(table, "`"+db+"`.`"+table+"`", chComment), nil, "create "+t.Name)
	return err
}

const chBatch = 5000

func (s *chSink) Write(ctx context.Context, t Target, b Batch) error {
	db, table, err := s.checkName(t)
	if err != nil {
		return err
	}
	var rows []map[string]any
	switch t.Signal {
	case Logs:
		for _, l := range b.Logs {
			rows = append(rows, CHLogRow(l))
		}
	case Traces:
		for _, sp := range b.Spans {
			rows = append(rows, CHSpanRow(sp))
		}
	case Metrics:
		for _, m := range b.Metrics {
			if m.Infra {
				continue
			}
			if tb, r := CHMetricRows(m); tb == table {
				rows = append(rows, r...)
			}
		}
	}
	for off := 0; off < len(rows); off += chBatch {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		for _, r := range rows[off:min(off+chBatch, len(rows))] {
			enc.Encode(r)
		}
		q := url.Values{"query": {"INSERT INTO `" + db + "`.`" + table + "` FORMAT JSONEachRow"}, "date_time_input_format": {"best_effort"}}
		r, err := s.c.Do(ctx, "POST", "/", q, buf.Bytes(), nil)
		if err != nil {
			return err
		}
		if err := r.OK("insert "+t.Name, s.c); err != nil {
			return err
		}
	}
	return nil
}

func (s *chSink) Count(ctx context.Context, t Target) (int64, error) {
	db, table, err := s.checkName(t)
	if err != nil {
		return 0, err
	}
	if st, err := s.Inspect(ctx, t); err != nil || st == Absent {
		return 0, err
	}
	b, err := s.exec(ctx, "SELECT count() FROM `"+db+"`.`"+table+"`", nil, "count "+t.Name)
	if err != nil {
		return 0, err
	}
	var n int64
	fmt.Sscan(strings.TrimSpace(string(b)), &n)
	return n, nil
}

func (s *chSink) Remove(ctx context.Context, t Target) error {
	db, table, err := s.checkName(t)
	if err != nil {
		return err
	}
	st, err := s.Inspect(ctx, t)
	if err != nil {
		return err
	}
	switch st {
	case Absent:
	case Foreign:
		return fmt.Errorf("%w: table %s has no %s marker, not dropping it", ErrCollision, t.Name, MarkerName)
	default:
		if _, err := s.exec(ctx, "DROP TABLE IF EXISTS `"+db+"`.`"+table+"`", nil, "drop "+t.Name); err != nil {
			return err
		}
	}
	// Drop the database only when it is ours (marker comment) and now empty.
	dbState, err := s.comment(ctx, "databases", "name = {db:String}", map[string]string{"db": db})
	if err != nil || dbState != Ours {
		return err
	}
	b, err := s.exec(ctx, "SELECT count() FROM system.tables WHERE database = {db:String}", map[string]string{"db": db}, "inspect database")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(b)) == "0" {
		_, err = s.exec(ctx, "DROP DATABASE IF EXISTS `"+db+"`", nil, "drop database "+db)
	}
	return err
}
