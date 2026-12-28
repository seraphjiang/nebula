package scheduler

import (
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Schedule arithmetic (SCHEDULER 2, 7; ADR 0009 choice 14). Three forms: cron (five fields, IANA zone), interval (every N seconds
// from an anchor) and once (a timestamp). Everything is computed from the stored schedule and the core's clock: a provider's claim
// about when something was due is never an input. Bounds:
//   - Horizon: no search looks further than five years from the starting point; a schedule with no occurrence inside it is refused at
//     create (`0 0 31 2 *`).
//   - Missed occurrences are never enumerated: the newest K are found by walking backwards, the rest are counted by day arithmetic
//     (cron) or division (interval), so a three year gap with a 30 second interval costs O(K), not millions of items.
//   - DST: a local time inside a gap does not exist and is skipped; a local time inside a fold exists twice and runs once, at the
//     first instant. The run key is computed from the UTC instant, so a clock that steps back never re-runs an occurrence.

// Schedule types.
const (
	TypeCron     = "cron"
	TypeInterval = "interval"
	TypeOnce     = "once"
)

// MaxSchedules is the most schedules one job may have.
const MaxSchedules = 5

// maxExprLen bounds a cron expression so parsing cost is bounded.
const maxExprLen = 256

// Schedule is one rule that says when a job runs.
type Schedule struct {
	Type     string    `json:"type"`
	Expr     string    `json:"expr,omitempty"`     // cron: five fields
	EverySec int64     `json:"everySec,omitempty"` // interval
	At       time.Time `json:"at,omitempty"`       // once
	TZ       string    `json:"tz,omitempty"`       // IANA zone for cron; UTC when empty
	Anchor   time.Time `json:"anchor,omitempty"`   // interval: occurrences are anchor + k * every
}

// Horizon is how far ahead (and back, for counting) any search goes.
func horizonEnd(t time.Time) time.Time { return t.AddDate(5, 0, 0) }

// Errors of schedule validation. Messages are safe to show to the person who wrote the schedule.
var (
	ErrNoOccurrence = errors.New("scheduler: the schedule has no occurrence in the next five years")
	ErrBadSchedule  = errors.New("scheduler: invalid schedule")
)

func bad(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadSchedule, fmt.Sprintf(format, a...))
}

// Compiled is a validated schedule ready for arithmetic. It is immutable and safe for concurrent use.
type Compiled struct {
	S    Schedule
	loc  *time.Location
	mins uint64 // bit i: minute i
	hrs  uint64
	dom  uint64 // bit 1..31
	mon  uint64 // bit 1..12
	dow  uint64 // bit 0..6 (Sunday 0)
	// domStar and dowStar say whether the day fields were unrestricted: when both are restricted a day matches if EITHER does (cron).
	domStar, dowStar bool
	hours, minutes   []int
}

var monthNames = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
var dayNames = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

// parseField parses one cron field into a bit set. names maps symbolic values; dow also accepts 7 as Sunday.
func parseField(f string, lo, hi int, names map[string]int, dowField bool) (set uint64, star bool, err error) {
	if f == "" {
		return 0, false, bad("empty field")
	}
	num := func(s string) (int, error) {
		if v, ok := names[strings.ToLower(s)]; ok {
			return v, nil
		}
		if len(s) > 3 {
			return 0, bad("number %q too long", s)
		}
		v, err := strconv.Atoi(s)
		if err != nil || v < 0 {
			return 0, bad("%q is not a number", s)
		}
		return v, nil
	}
	for _, part := range strings.Split(f, ",") {
		step := 1
		rng := part
		if i := strings.IndexByte(part, '/'); i >= 0 {
			rng = part[:i]
			s, err := strconv.Atoi(part[i+1:])
			if err != nil || s < 1 || s > hi {
				return 0, false, bad("step %q out of range", part[i+1:])
			}
			step = s
		}
		var a, b int
		switch {
		case rng == "*":
			a, b = lo, hi
			if step == 1 && len(part) == 1 && f == "*" {
				star = true
			}
		case strings.Contains(rng, "-"):
			p := strings.SplitN(rng, "-", 2)
			if a, err = num(p[0]); err != nil {
				return
			}
			if b, err = num(p[1]); err != nil {
				return
			}
		default:
			if a, err = num(rng); err != nil {
				return
			}
			b = a
			if step > 1 { // "a/n" means a through the end
				b = hi
			}
		}
		if dowField {
			if a == 7 {
				a = 0
				if b == 7 {
					b = 0
				}
			}
			if b == 7 {
				b = 6
				set |= 1 // 7 is Sunday
			}
		}
		if a < lo || b > hi || a > b {
			return 0, false, bad("value out of range %d-%d in %q", lo, hi, f)
		}
		for v := a; v <= b; v += step {
			set |= 1 << uint(v)
		}
	}
	return set, star, nil
}

func setList(set uint64) []int {
	var out []int
	for set != 0 {
		i := bits.TrailingZeros64(set)
		out = append(out, i)
		set &^= 1 << uint(i)
	}
	return out
}

// Compile checks the syntax of a schedule and prepares it. It does not apply the interval floor or the horizon (see Validate).
func Compile(s Schedule) (*Compiled, error) {
	c := &Compiled{S: s}
	name := s.TZ
	if name == "" {
		name = "UTC"
	}
	if len(name) > 64 {
		return nil, bad("time zone name too long")
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, bad("unknown time zone %q", name)
	}
	c.loc = loc
	switch s.Type {
	case TypeCron:
		if len(s.Expr) == 0 || len(s.Expr) > maxExprLen {
			return nil, bad("a cron expression is 1 to %d characters", maxExprLen)
		}
		f := strings.Fields(s.Expr)
		if len(f) != 5 {
			return nil, bad("a cron expression has exactly five fields (minute hour day month weekday); seconds and macros are not supported")
		}
		if c.mins, _, err = parseField(f[0], 0, 59, nil, false); err != nil {
			return nil, err
		}
		if c.hrs, _, err = parseField(f[1], 0, 23, nil, false); err != nil {
			return nil, err
		}
		if c.dom, c.domStar, err = parseField(f[2], 1, 31, nil, false); err != nil {
			return nil, err
		}
		if c.mon, _, err = parseField(f[3], 1, 12, monthNames, false); err != nil {
			return nil, err
		}
		if c.dow, c.dowStar, err = parseField(f[4], 0, 7, dayNames, true); err != nil {
			return nil, err
		}
		c.hours, c.minutes = setList(c.hrs), setList(c.mins)
	case TypeInterval:
		if s.EverySec < 1 || s.EverySec > 366*24*3600 {
			return nil, bad("an interval is 1 second to one year")
		}
		if s.Anchor.IsZero() {
			return nil, bad("an interval needs an anchor time")
		}
	case TypeOnce:
		if s.At.IsZero() {
			return nil, bad("a once schedule needs a time")
		}
	default:
		return nil, bad("unknown schedule type %q", s.Type)
	}
	return c, nil
}

// Validate compiles s and applies the rules that need the clock and the level: the interval floor (the smallest gap between two
// occurrences), the five year horizon and, for once, that the time is ahead. minIntervalSec 0 means no floor.
func Validate(s Schedule, now time.Time, minIntervalSec int64) (*Compiled, error) {
	c, err := Compile(s)
	if err != nil {
		return nil, err
	}
	switch s.Type {
	case TypeInterval:
		if minIntervalSec > 0 && s.EverySec < minIntervalSec {
			return nil, bad("the interval is shorter than the %d second minimum", minIntervalSec)
		}
	case TypeOnce:
		if !s.At.After(now) {
			return nil, bad("a once schedule must be in the future")
		}
		if s.At.After(horizonEnd(now)) {
			return nil, ErrNoOccurrence
		}
	case TypeCron:
		first, ok := c.Next(now)
		if !ok {
			return nil, ErrNoOccurrence
		}
		if minIntervalSec > 0 {
			// the smallest gap among the next 400 occurrences: within a day the gaps repeat, so this sees every pattern of a day
			// and the pairs of neighbouring days that a day of month or weekday list allows
			prev := first
			for i := 0; i < 400; i++ {
				nx, ok := c.Next(prev)
				if !ok {
					break
				}
				if int64(nx.Sub(prev)/time.Second) < minIntervalSec {
					return nil, bad("the schedule runs more often than every %d seconds", minIntervalSec)
				}
				prev = nx
			}
		}
	}
	return c, nil
}

func (c *Compiled) dayMatches(y int, m time.Month, d int) bool {
	if c.mon&(1<<uint(m)) == 0 {
		return false
	}
	wd := time.Date(y, m, d, 12, 0, 0, 0, time.UTC).Weekday()
	domOK := c.dom&(1<<uint(d)) != 0
	dowOK := c.dow&(1<<uint(wd)) != 0
	switch {
	case c.domStar && c.dowStar:
		return true
	case c.domStar:
		return dowOK
	case c.dowStar:
		return domOK
	}
	return domOK || dowOK
}

// resolve turns a local wall clock time into the instant it names, or false when it does not exist (a DST gap). A time that exists
// twice (a fold) is the first instant.
func (c *Compiled) resolve(y int, m time.Month, d, h, mi int) (time.Time, bool) {
	t := time.Date(y, m, d, h, mi, 0, 0, c.loc)
	if t.Hour() != h || t.Minute() != mi || t.Day() != d {
		return time.Time{}, false
	}
	for _, back := range []time.Duration{time.Hour, 30 * time.Minute} {
		u := t.Add(-back)
		if u.Hour() == h && u.Minute() == mi && u.Day() == d {
			t = u
		}
	}
	return t.UTC(), true
}

// Next returns the first occurrence strictly after t, or false when there is none inside the horizon.
func (c *Compiled) Next(after time.Time) (time.Time, bool) {
	switch c.S.Type {
	case TypeOnce:
		if c.S.At.After(after) {
			return c.S.At.UTC(), true
		}
		return time.Time{}, false
	case TypeInterval:
		a := c.S.Anchor
		if after.Before(a) {
			return a.UTC(), true
		}
		step := time.Duration(c.S.EverySec) * time.Second
		n := int64(after.Sub(a)/step) + 1
		nx := a.Add(time.Duration(n) * step)
		if nx.After(horizonEnd(after)) {
			return time.Time{}, false
		}
		return nx.UTC(), true
	}
	limit := horizonEnd(after)
	l := after.In(c.loc)
	y, m, d := l.Date()
	// the first day to look at is the local day of `after` (a previous day cannot hold a later instant, except across a fold, which
	// resolve already puts on the first instant)
	for day := time.Date(y, m, d, 12, 0, 0, 0, c.loc); day.Before(limit.Add(48 * time.Hour)); day = day.AddDate(0, 0, 1) {
		dy, dm, dd := day.Date()
		if !c.dayMatches(dy, dm, dd) {
			continue
		}
		for _, h := range c.hours {
			for _, mi := range c.minutes {
				t, ok := c.resolve(dy, dm, dd, h, mi)
				if !ok || !t.After(after) {
					continue
				}
				if t.After(limit) {
					return time.Time{}, false
				}
				return t, true
			}
		}
	}
	return time.Time{}, false
}

// Prev returns the latest occurrence at or before t, looking back at most five years, or false.
func (c *Compiled) Prev(t time.Time) (time.Time, bool) {
	switch c.S.Type {
	case TypeOnce:
		if !c.S.At.After(t) {
			return c.S.At.UTC(), true
		}
		return time.Time{}, false
	case TypeInterval:
		a := c.S.Anchor
		if t.Before(a) {
			return time.Time{}, false
		}
		step := time.Duration(c.S.EverySec) * time.Second
		n := int64(t.Sub(a) / step)
		return a.Add(time.Duration(n) * step).UTC(), true
	}
	limit := t.AddDate(-5, 0, 0)
	l := t.In(c.loc)
	y, m, d := l.Date()
	for day := time.Date(y, m, d, 12, 0, 0, 0, c.loc); day.After(limit.Add(-48 * time.Hour)); day = day.AddDate(0, 0, -1) {
		dy, dm, dd := day.Date()
		if !c.dayMatches(dy, dm, dd) {
			continue
		}
		for i := len(c.hours) - 1; i >= 0; i-- {
			for j := len(c.minutes) - 1; j >= 0; j-- {
				o, ok := c.resolve(dy, dm, dd, c.hours[i], c.minutes[j])
				if !ok || o.After(t) {
					continue
				}
				if o.Before(limit) {
					return time.Time{}, false
				}
				return o, true
			}
		}
	}
	return time.Time{}, false
}

// IsOccurrence reports whether t is exactly an occurrence of the schedule (the check a trigger's `at` must pass).
func (c *Compiled) IsOccurrence(t time.Time) bool {
	t = t.UTC()
	if t.Nanosecond() != 0 && c.S.Type != TypeOnce {
		return false
	}
	n, ok := c.Next(t.Add(-time.Nanosecond))
	return ok && n.Equal(t)
}

// Count returns the number of occurrences in the open interval (after, before), looking back at most five years from before. It never
// enumerates occurrences: interval is a division, cron adds up per day (a day without a DST change holds exactly
// len(hours) x len(minutes) of them; only the two end days and days with a zone change are enumerated).
func (c *Compiled) Count(after, before time.Time) int64 {
	if !before.After(after) {
		return 0
	}
	if lo := before.AddDate(-5, 0, 0); after.Before(lo) {
		after = lo
	}
	switch c.S.Type {
	case TypeOnce:
		if c.S.At.After(after) && c.S.At.Before(before) {
			return 1
		}
		return 0
	case TypeInterval:
		a := c.S.Anchor
		step := time.Duration(c.S.EverySec) * time.Second
		// occurrences are a + k*step; count k with after < a+k*step < before
		firstK := int64(0)
		if after.After(a) || after.Equal(a) {
			firstK = int64(after.Sub(a)/step) + 1
		}
		if !before.After(a) {
			return 0
		}
		lastK := int64((before.Sub(a) - 1) / step) // largest k with a+k*step < before
		if lastK < firstK {
			return 0
		}
		return lastK - firstK + 1
	}
	var n int64
	l1, l2 := after.In(c.loc), before.In(c.loc)
	y1, m1, d1 := l1.Date()
	y2, m2, d2 := l2.Date()
	end := time.Date(y2, m2, d2, 12, 0, 0, 0, c.loc)
	perDay := int64(len(c.hours) * len(c.minutes))
	for day := time.Date(y1, m1, d1, 12, 0, 0, 0, c.loc); !day.After(end); day = day.AddDate(0, 0, 1) {
		dy, dm, dd := day.Date()
		if !c.dayMatches(dy, dm, dd) {
			continue
		}
		first, last := dy == y1 && dm == m1 && dd == d1, dy == y2 && dm == m2 && dd == d2
		if !first && !last && !c.zoneChanges(dy, dm, dd) {
			n += perDay
			continue
		}
		for _, h := range c.hours {
			for _, mi := range c.minutes {
				if t, ok := c.resolve(dy, dm, dd, h, mi); ok && t.After(after) && t.Before(before) {
					n++
				}
			}
		}
	}
	return n
}

// zoneChanges reports whether the UTC offset differs between the start and the end of the local day (a DST change inside it).
func (c *Compiled) zoneChanges(y int, m time.Month, d int) bool {
	_, a := time.Date(y, m, d, 0, 0, 0, 0, c.loc).Zone()
	_, b := time.Date(y, m, d, 23, 59, 0, 0, c.loc).Zone()
	_, e := time.Date(y, m, d, 12, 0, 0, 0, c.loc).Zone()
	return a != b || a != e
}

// Missed is the result of MissedOccurrences.
type Missed struct {
	Newest []time.Time // at most K, oldest first
	Count  int64       // all missed occurrences, K included
}

// MissedOccurrences finds the occurrences of the schedules in (last, now] (the core derives them, never a provider): the newest k as
// times and the total as a count. The work is O(k) per schedule plus the day arithmetic of Count.
func MissedOccurrences(cs []*Compiled, last, now time.Time, k int) Missed {
	var all []time.Time
	var total int64
	if !now.After(last) {
		return Missed{}
	}
	for _, c := range cs {
		var mine []time.Time
		cur := now
		for len(mine) < max(k, 0) {
			o, ok := c.Prev(cur)
			if !ok || !o.After(last) {
				cur = time.Time{}
				break
			}
			mine = append(mine, o)
			cur = o.Add(-time.Nanosecond)
		}
		n := int64(len(mine))
		if !cur.IsZero() && len(mine) > 0 {
			n += c.Count(last, mine[len(mine)-1])
		} else if len(mine) == 0 && k <= 0 {
			n = c.Count(last, now.Add(time.Nanosecond))
		}
		total += n
		all = append(all, mine...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].After(all[j]) })
	all = slices.CompactFunc(all, func(a, b time.Time) bool { return a.Equal(b) })
	if len(all) > k {
		all = all[:max(k, 0)]
	}
	slices.Reverse(all)
	return Missed{Newest: all, Count: total}
}

// Normalize returns the schedule in the form that is hashed and stored: times in UTC, an empty zone as UTC, the cron text with single
// spaces and lower case names.
func (s Schedule) Normalize() Schedule {
	n := s
	if n.TZ == "" {
		n.TZ = "UTC"
	}
	n.Expr = strings.ToLower(strings.Join(strings.Fields(n.Expr), " "))
	if !n.At.IsZero() {
		n.At = n.At.UTC()
	}
	if !n.Anchor.IsZero() {
		n.Anchor = n.Anchor.UTC()
	}
	return n
}
