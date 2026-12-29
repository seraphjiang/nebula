package alerting

import (
	"context"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
)

// R93-01: data cannot choose the severity that routes and silences match on. A column or label named `severity` in a result is data, not the
// rule's severity.

func TestASeriesLabelNamedSeverityDoesNotMoveARoute(t *testing.T) {
	p := Policy{Receivers: []Receiver{{ID: "inbox"}, {ID: "pager"}}, Routes: []Route{{Match: []Matcher{eq("severity", "critical")}, Receiver: "pager"}}, Default: "inbox"}
	got := RouteInstance(p, map[string]string{"severity": "info", "host": "a"}, "critical")
	if len(got) != 1 || got[0].ID != "pager" {
		t.Fatalf("a data label moved a critical alert out of the paging route: %+v", got)
	}
	got = RouteInstance(p, map[string]string{"severity": "critical"}, "info")
	if len(got) != 1 || got[0].ID != "inbox" {
		t.Fatalf("a data label paged an info alert: %+v", got)
	}
}

func TestResultColumnsNamedSeverityAreKeptUnderAnotherKey(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	fr := []connector.Frame{{Fields: []connector.Field{{Name: "t", Type: connector.TypeTime}, {Name: "v", Type: connector.TypeNumber, Labels: map[string]string{"severity": "info", "host": "a"}}},
		Values: [][]any{{"2026-12-28T09:59:00Z"}, {9.0}}}}
	ss, err := framesToSeries(fr)
	if err != nil || len(ss) != 1 {
		t.Fatal(err)
	}
	r := Rule{Severity: "critical", Condition: Condition{Op: "gt", Value: 3, Reduce: "last"}}
	obs := observations(r, ss, now)
	if len(obs) != 1 {
		t.Fatalf("%+v", obs)
	}
	if _, ok := obs[0].Labels["severity"]; ok || obs[0].Labels["series_severity"] != "info" || obs[0].Labels["host"] != "a" {
		t.Fatalf("%+v", obs[0].Labels)
	}
	// a table column does the same
	tb := []connector.Frame{{Fields: []connector.Field{{Name: "severity", Type: connector.TypeString}, {Name: "n", Type: connector.TypeNumber}}, Values: [][]any{{"info"}, {9.0}}}}
	ts, err := framesToSeries(tb)
	if err != nil || len(ts) != 1 {
		t.Fatal(err)
	}
	if o := observations(r, ts, now); len(o) != 1 || o[0].Labels["severity"] != "" || o[0].Labels["series_severity"] != "info" {
		t.Fatalf("%+v", o)
	}
}

func TestASilenceOnSeverityIsNotSatisfiedByASeriesLabel(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	e.know(ed)
	r, lb := e.firing(ed, "api")
	row, err := e.svc.db.rule(context.Background(), "A", r.ID)
	if err != nil {
		t.Fatal(err)
	}
	sev := row.Body.Severity
	other := "info"
	if sev == other {
		other = "critical"
	}
	v, err := e.silence(ed, 1, "planned maintenance", []Matcher{eq("severity", other)}, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	lie := map[string]string{"instance": lb["instance"], "severity": other}
	if ids := e.svc.Suppression(context.Background(), "A", r.ID, lie); len(ids) != 0 {
		t.Fatalf("a series label satisfied a silence on severity: %v (%s)", ids, v.ID)
	}
	if _, err := e.silence(ed, 1, "planned maintenance", []Matcher{eq("severity", sev)}, r.ID); err != nil {
		t.Fatal(err)
	}
	if ids := e.svc.Suppression(context.Background(), "A", r.ID, lie); len(ids) != 1 {
		t.Fatalf("the rule's own severity must still match: %v", ids)
	}
}

// R93-02: `last` is the point with the latest time, whatever order the frame lists them in; a point without a usable time is an error, not a
// silent change of the window.
func TestLastIsTheLatestPointNotTheFinalRow(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	fr := []connector.Frame{{Fields: []connector.Field{{Name: "t", Type: connector.TypeTime}, {Name: "v", Type: connector.TypeNumber}},
		Values: [][]any{{"2026-12-28T09:59:00Z", "2026-12-28T09:58:00Z", "2026-12-28T09:57:00Z"}, {100.0, 2.0, 1.0}}}} // newest first
	ss, err := framesToSeries(fr)
	if err != nil || len(ss) != 1 {
		t.Fatal(err)
	}
	if v, ok := reduce(ss[0], Condition{Op: "gt", Value: 50, Reduce: "last", Window: Duration(5 * time.Minute)}, now); !ok || v != 100 {
		t.Fatalf("last of a descending frame: %v %v", v, ok)
	}
	if v, ok := reduce(ss[0], Condition{Op: "gt", Value: 50, Reduce: "last"}, now); !ok || v != 100 {
		t.Fatalf("last without a window: %v %v", v, ok)
	}
	bad := []connector.Frame{{Fields: []connector.Field{{Name: "t", Type: connector.TypeTime}, {Name: "v", Type: connector.TypeNumber}},
		Values: [][]any{{"2026-12-28T09:59:00Z", "not a time"}, {1.0, 100.0}}}}
	if _, err := framesToSeries(bad); err == nil {
		t.Fatal("a point without a time was accepted")
	}
	short := []connector.Frame{{Fields: []connector.Field{{Name: "t", Type: connector.TypeTime}, {Name: "v", Type: connector.TypeNumber}},
		Values: [][]any{{"2026-12-28T09:59:00Z"}, {1.0, 100.0}}}}
	if _, err := framesToSeries(short); err == nil {
		t.Fatal("a point with no time cell was accepted")
	}
}
