package scheduler

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

var b64 = base64.RawURLEncoding

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

func mustCompile(t *testing.T, s Schedule) *Compiled {
	t.Helper()
	c, err := Compile(s)
	if err != nil {
		t.Fatalf("compile %+v: %v", s, err)
	}
	return c
}

func tm(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

// SCH-U1: cron across DST gaps and folds, half hour zones, leap days, month ends.
func TestCronNextTable(t *testing.T) {
	cases := []struct {
		name, expr, tz, after string
		want                  string // "" = none
	}{
		{"every minute", "* * * * *", "UTC", "2026-12-28T09:00:30Z", "2026-12-28T09:01:00Z"},
		{"strictly after", "0 9 * * *", "UTC", "2026-12-28T09:00:00Z", "2026-12-29T09:00:00Z"},
		{"spring forward gap skips 02:30", "30 2 * * *", "America/New_York", "2026-03-07T12:00:00Z", "2026-03-09T06:30:00Z"}, // 8 March has no 02:30 local: next is 9 March EDT
		{"fall back fold runs once at the first 01:30", "30 1 * * *", "America/New_York", "2026-11-01T00:00:00Z", "2026-11-01T05:30:00Z"},
		{"fall back fold second instant is not an occurrence", "30 1 * * *", "America/New_York", "2026-11-01T05:30:00Z", "2026-11-02T06:30:00Z"},
		{"half hour zone", "0 9 * * *", "Asia/Kolkata", "2026-12-28T00:00:00Z", "2026-12-28T03:30:00Z"},
		{"leap day", "0 0 29 2 *", "UTC", "2026-12-28T00:00:00Z", "2028-02-29T00:00:00Z"},
		{"month end 31", "0 0 31 * *", "UTC", "2026-04-01T00:00:00Z", "2026-05-31T00:00:00Z"},
		{"weekday names and list", "0 8 * * mon,fri", "UTC", "2026-12-28T09:00:00Z", "2027-01-01T08:00:00Z"}, // Monday 28 Dec, 08:00 passed: Friday
		{"dom and dow both restricted is OR", "0 0 13 * fri", "UTC", "2026-12-28T00:00:00Z", "2027-01-01T00:00:00Z"},
		{"step", "*/15 * * * *", "UTC", "2026-12-28T09:07:00Z", "2026-12-28T09:15:00Z"},
		{"range with step", "10-20/5 3 * * *", "UTC", "2026-12-28T03:11:00Z", "2026-12-28T03:15:00Z"},
		{"sunday as 7", "0 0 * * 7", "UTC", "2026-12-28T00:00:00Z", "2027-01-03T00:00:00Z"},
		{"never in the horizon", "0 0 31 2 *", "UTC", "2026-12-28T00:00:00Z", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cp := mustCompile(t, Schedule{Type: TypeCron, Expr: c.expr, TZ: c.tz})
			got, ok := cp.Next(tm(c.after))
			if c.want == "" {
				if ok {
					t.Fatalf("want none, got %v", got)
				}
				return
			}
			if !ok {
				t.Fatalf("no occurrence")
			}
			if !got.Equal(tm(c.want)) {
				t.Fatalf("got %s want %s", got.Format(time.RFC3339), c.want)
			}
		})
	}
}

func TestCronSyntaxRefused(t *testing.T) {
	for _, e := range []string{"", "* * * * * *", "* * * *", "@daily", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * 32 * *", "* * * 13 *", "* * * * 8", "*/0 * * * *", "5-1 * * * *", "a * * * *", "? * * * *", "L * * * *", "* * * * 1#2", "1,,2 * * * *", "* * * * * "[:0]} {
		if _, err := Compile(Schedule{Type: TypeCron, Expr: e}); err == nil {
			t.Errorf("expression %q was accepted", e)
		}
	}
	if _, err := Compile(Schedule{Type: TypeCron, Expr: "* * * * *", TZ: "Mars/Olympus"}); err == nil {
		t.Error("unknown zone accepted")
	}
	if _, err := Compile(Schedule{Type: TypeCron, Expr: string(make([]byte, 300))}); err == nil {
		t.Error("long expression accepted")
	}
}

func TestValidateRules(t *testing.T) {
	now := tm("2026-12-28T09:00:00Z")
	if _, err := Validate(Schedule{Type: TypeCron, Expr: "0 0 31 2 *"}, now, 60); err == nil {
		t.Error("Feb 31 accepted")
	}
	if _, err := Validate(Schedule{Type: TypeCron, Expr: "* * * * *"}, now, 300); err == nil {
		t.Error("every minute accepted with a 300 s floor")
	}
	if _, err := Validate(Schedule{Type: TypeCron, Expr: "*/5 * * * *"}, now, 300); err != nil {
		t.Errorf("every five minutes refused: %v", err)
	}
	if _, err := Validate(Schedule{Type: TypeCron, Expr: "0,2 * * * *"}, now, 300); err == nil {
		t.Error("two minutes apart accepted with a 300 s floor")
	}
	if _, err := Validate(Schedule{Type: TypeInterval, EverySec: 30, Anchor: now}, now, 60); err == nil {
		t.Error("30 s interval accepted with a 60 s floor")
	}
	if _, err := Validate(Schedule{Type: TypeInterval, EverySec: 60}, now, 60); err == nil {
		t.Error("interval without anchor accepted")
	}
	if _, err := Validate(Schedule{Type: TypeOnce, At: now.Add(-time.Hour)}, now, 60); err == nil {
		t.Error("once in the past accepted")
	}
	if _, err := Validate(Schedule{Type: TypeOnce, At: now.AddDate(6, 0, 0)}, now, 60); err == nil {
		t.Error("once beyond the horizon accepted")
	}
	if _, err := Validate(Schedule{Type: TypeOnce, At: now.Add(time.Hour)}, now, 60); err != nil {
		t.Error(err)
	}
	if _, err := Validate(Schedule{Type: "weekly"}, now, 60); err == nil {
		t.Error("unknown type accepted")
	}
}

// Property: occurrences strictly increase, IsOccurrence agrees with Next, Prev agrees with Next, for many schedules and zones.
func TestOccurrenceProperties(t *testing.T) {
	exprs := []string{"* * * * *", "*/7 */3 * * *", "30 2 * * *", "30 1 * * *", "0 0 29 2 *", "15 4 1,15 * *", "0 12 * * mon-fri", "59 23 31 * *"}
	zones := []string{"UTC", "America/New_York", "Europe/London", "Asia/Kolkata", "Australia/Lord_Howe", "Pacific/Apia"}
	start := tm("2026-03-01T00:00:00Z")
	for _, ex := range exprs {
		for _, z := range zones {
			c := mustCompile(t, Schedule{Type: TypeCron, Expr: ex, TZ: z})
			prev := start
			for i := 0; i < 120; i++ {
				n, ok := c.Next(prev)
				if !ok {
					break
				}
				if !n.After(prev) {
					t.Fatalf("%s %s: %v not after %v", ex, z, n, prev)
				}
				if !c.IsOccurrence(n) {
					t.Fatalf("%s %s: %v not an occurrence", ex, z, n)
				}
				if c.IsOccurrence(n.Add(time.Second)) || (n.Sub(prev) > time.Second && c.IsOccurrence(n.Add(-time.Second))) {
					t.Fatalf("%s %s: neighbours of %v counted as occurrences", ex, z, n)
				}
				if p, ok := c.Prev(n); !ok || !p.Equal(n) {
					t.Fatalf("%s %s: Prev(%v) = %v", ex, z, n, p)
				}
				if p, ok := c.Prev(n.Add(-time.Nanosecond)); ok && !p.Before(n) {
					t.Fatalf("%s %s: Prev just before %v gave %v", ex, z, n, p)
				}
				prev = n
			}
		}
	}
}

// Count must equal brute force enumeration (the production code never enumerates, the test may).
func TestCountMatchesEnumeration(t *testing.T) {
	cases := []Schedule{
		{Type: TypeCron, Expr: "*/20 * * * *", TZ: "America/New_York"},
		{Type: TypeCron, Expr: "30 2 * * *", TZ: "America/New_York"},
		{Type: TypeCron, Expr: "30 1 * * *", TZ: "America/New_York"},
		{Type: TypeCron, Expr: "0 0,12 * * *", TZ: "Europe/London"},
		{Type: TypeCron, Expr: "5 4 * * mon", TZ: "Asia/Kolkata"},
		{Type: TypeInterval, EverySec: 90, Anchor: tm("2026-01-01T00:00:07Z")},
	}
	from, to := tm("2026-03-05T10:00:00Z"), tm("2026-04-02T17:20:00Z")
	for _, s := range cases {
		c := mustCompile(t, s)
		var n int64
		for cur := from; ; {
			nx, ok := c.Next(cur)
			if !ok || !nx.Before(to) {
				break
			}
			n++
			cur = nx
		}
		if got := c.Count(from, to); got != n {
			t.Errorf("%+v: Count=%d enumeration=%d", s, got, n)
		}
	}
}

// SCH-U1: missed occurrences after a 3 year clock jump are computed in O(K) with a count.
func TestMissedAfterLongGapIsBounded(t *testing.T) {
	now := tm("2026-12-28T09:00:00Z")
	last := now.AddDate(-3, 0, 0)
	c30 := mustCompile(t, Schedule{Type: TypeInterval, EverySec: 30, Anchor: tm("2020-01-01T00:00:00Z")})
	cc := mustCompile(t, Schedule{Type: TypeCron, Expr: "* * * * *", TZ: "Europe/Berlin"})
	start := time.Now()
	m := MissedOccurrences([]*Compiled{c30, cc}, last, now, 3)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
	if len(m.Newest) != 3 {
		t.Fatalf("newest %v", m.Newest)
	}
	for i := 1; i < len(m.Newest); i++ {
		if !m.Newest[i].After(m.Newest[i-1]) {
			t.Fatal("not oldest first")
		}
	}
	if m.Newest[2].After(now) || m.Newest[2].Equal(time.Time{}) {
		t.Fatal("newest in the future")
	}
	// 3 years of 30 s intervals alone is about 3.15 million
	if m.Count < 3_000_000 {
		t.Fatalf("count %d", m.Count)
	}
	// a window with no occurrence
	if m := MissedOccurrences([]*Compiled{c30}, now, now, 3); len(m.Newest) != 0 || m.Count != 0 {
		t.Fatalf("empty window: %+v", m)
	}
}

func TestMissedNeverMoreThanKAndNeverFuture(t *testing.T) {
	now := tm("2026-12-28T09:00:20Z")
	c := mustCompile(t, Schedule{Type: TypeCron, Expr: "*/10 * * * *"})
	for k := 0; k <= 5; k++ {
		m := MissedOccurrences([]*Compiled{c}, now.Add(-2*time.Hour), now, k)
		if len(m.Newest) > k {
			t.Fatalf("k=%d got %d", k, len(m.Newest))
		}
		for _, o := range m.Newest {
			if o.After(now) {
				t.Fatal("future occurrence")
			}
		}
		if m.Count != 12 { // 07:10 .. 09:00
			t.Fatalf("k=%d count %d", k, m.Count)
		}
	}
}

func TestIntervalAndOnce(t *testing.T) {
	a := tm("2026-12-28T00:00:10Z")
	c := mustCompile(t, Schedule{Type: TypeInterval, EverySec: 60, Anchor: a})
	if n, _ := c.Next(tm("2026-12-27T00:00:00Z")); !n.Equal(a) {
		t.Fatal(n)
	}
	if n, _ := c.Next(a); !n.Equal(a.Add(time.Minute)) {
		t.Fatal(n)
	}
	if !c.IsOccurrence(a.Add(5*time.Minute)) || c.IsOccurrence(a.Add(5*time.Minute+time.Second)) {
		t.Fatal("IsOccurrence")
	}
	o := mustCompile(t, Schedule{Type: TypeOnce, At: a})
	if n, ok := o.Next(a.Add(-time.Second)); !ok || !n.Equal(a) {
		t.Fatal("once next")
	}
	if _, ok := o.Next(a); ok {
		t.Fatal("once repeats")
	}
}

// SCH-U2: run key determinism, disjoint classes, person id.
func TestRunKeys(t *testing.T) {
	at := tm("2026-12-28T09:00:00Z")
	if SchedKey("t", "j", at) != SchedKey("t", "j", at.In(time.FixedZone("x", 3600))) {
		t.Fatal("the key depends on the zone of the time value")
	}
	if SchedKey("t", "j", at) == SchedKey("t2", "j", at) || SchedKey("t", "j", at) == SchedKey("t", "j2", at) || SchedKey("t", "j", at) == SchedKey("t", "j", at.Add(time.Second)) {
		t.Fatal("collision")
	}
	// a manual key built from the text of an occurrence is still not the key of that occurrence
	for _, text := range []string{at.Format(time.RFC3339Nano), "sched", "sched" + at.Format(time.RFC3339Nano), "", "|"} {
		if ManKey("t", "j", "p", text) == SchedKey("t", "j", at) {
			t.Fatalf("manual key with text %q equals the scheduled key", text)
		}
	}
	if ManKey("t", "j", "alice", "k") == ManKey("t", "j", "bob", "k") {
		t.Fatal("two people share a manual key")
	}
	if ManKey("t", "j", "alice", "k") != ManKey("t", "j", "alice", "k") {
		t.Fatal("not deterministic")
	}
	// separator injection: ("a|b","c") vs ("a","b|c")
	if keyHash("a|b", "c") == keyHash("a", "b|c") {
		t.Fatal("parts run together")
	}
}

func TestJobHash(t *testing.T) {
	j := &Job{Kind: KindHeartbeat, Params: json.RawMessage(`{"b":1,"a":2}`), Schedules: []Schedule{{Type: TypeCron, Expr: "0  9 * * *"}}, Identity: IdentityRef{Type: IdentityNone}}
	h := HashJob(j, "")
	j2 := *j
	j2.Params = json.RawMessage(`{"a":2,"b":1}`)
	j2.Schedules = []Schedule{{Type: TypeCron, Expr: "0 9 * * *", TZ: "UTC"}}
	if HashJob(&j2, "") != h {
		t.Fatal("equivalent jobs hash differently")
	}
	for name, mod := range map[string]func(*Job){
		"params":     func(x *Job) { x.Params = json.RawMessage(`{"a":3,"b":1}`) },
		"schedule":   func(x *Job) { x.Schedules = []Schedule{{Type: TypeCron, Expr: "0 10 * * *"}} },
		"identity":   func(x *Job) { x.Identity = IdentityRef{Type: IdentityService, ID: "s1"} },
		"recipients": func(x *Job) { x.Recipients = []string{"a@example.com"} },
		"kind":       func(x *Job) { x.Kind = KindReportRun },
	} {
		x := *j
		mod(&x)
		if HashJob(&x, "") == h {
			t.Errorf("a change of %s does not change the hash", name)
		}
	}
	if HashJob(j, "wf-hash-2") == h {
		t.Error("the workflow hash is not in the job hash")
	}
}

func FuzzCronNext(f *testing.F) {
	for _, s := range []string{"* * * * *", "0 0 29 2 *", "*/5 1-3 1,15 jan-mar mon", "59 23 31 12 sun", "0 0 31 2 *", "5-1/2 * * * *"} {
		f.Add(s, "UTC", int64(1_800_000_000))
		f.Add(s, "America/New_York", int64(1_700_000_000))
	}
	f.Fuzz(func(t *testing.T, expr, tz string, sec int64) {
		c, err := Compile(Schedule{Type: TypeCron, Expr: expr, TZ: tz})
		if err != nil {
			return
		}
		if sec < 0 || sec > 4_000_000_000 {
			return
		}
		after := time.Unix(sec, 0).UTC()
		start := time.Now()
		n, ok := c.Next(after)
		if time.Since(start) > 5*time.Second {
			t.Fatalf("Next took %v for %q", time.Since(start), expr)
		}
		if ok {
			if !n.After(after) || n.After(after.AddDate(5, 0, 1)) {
				t.Fatalf("Next(%v) = %v out of bounds", after, n)
			}
			if !c.IsOccurrence(n) {
				t.Fatalf("%v is not an occurrence of %q", n, expr)
			}
		}
		_ = c.Count(after.AddDate(-1, 0, 0), after)
		_ = fmt.Sprint(MissedOccurrences([]*Compiled{c}, after.AddDate(-1, 0, 0), after, 3))
	})
}
