// Package sched runs the agent on a schedule: a job is a goal, a model and a cron expression, kept in a JSON file; the daemon
// (Tick and RunJob, run by `sleipnir daemon` and by `sleipnir web`) starts a headless `sleipnir run` for every job that is due, and
// one lock file (Lock) keeps two daemons from starting the same job. This file is the cron expression: five
// fields (minute hour day-of-month month day-of-week), each "*", a number, a range "a-b", a list "a,b", and "/n" steps ("*/15",
// "10-30/5"). Day-of-week is 0-6 with 0 Sunday (7 is Sunday too); a day matches when both day fields match, or, if both are
// restricted, when either does, as in cron. "@hourly", "@daily" and "@weekly" are shorthands. Times are in the location given.
package sched

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cron is a parsed expression.
type Cron struct {
	min, hour, dom, mon, dow uint64 // bit sets
	domStar, dowStar         bool
	// fixed is a job at fixed times of day (neither the minute nor the hour field starts with "*"): across a clock change it runs as
	// cron runs one, once on the night the clocks go back and right after the change when they go forward over its time
	fixed bool
}

var shorthand = map[string]string{"@hourly": "0 * * * *", "@daily": "0 0 * * *", "@weekly": "0 0 * * 0"}

// ParseCron parses an expression.
func ParseCron(expr string) (Cron, error) {
	expr = strings.TrimSpace(expr)
	if s, ok := shorthand[expr]; ok {
		expr = s
	}
	f := strings.Fields(expr)
	if len(f) != 5 {
		return Cron{}, fmt.Errorf("cron %q: want five fields (minute hour day-of-month month day-of-week) or @hourly, @daily, @weekly", expr)
	}
	var c Cron
	var err error
	spans := [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	sets := [5]*uint64{&c.min, &c.hour, &c.dom, &c.mon, &c.dow}
	names := [5]string{"minute", "hour", "day-of-month", "month", "day-of-week"}
	for i, field := range f {
		if *sets[i], err = parseField(field, spans[i][0], spans[i][1]); err != nil {
			return Cron{}, fmt.Errorf("cron %q: %s: %w", expr, names[i], err)
		}
	}
	if c.dow&(1<<7) != 0 { // 7 is Sunday
		c.dow = c.dow&^(1<<7) | 1
	}
	c.domStar, c.dowStar = f[2][0] == '*', f[4][0] == '*'
	c.fixed = f[0][0] != '*' && f[1][0] != '*'
	return c, nil
}

// parseField parses one field of an expression (lists, ranges, steps, *) into the bit set of the values it names within lo..hi.
func parseField(s string, lo, hi int) (uint64, error) {
	var set uint64
	for _, part := range strings.Split(s, ",") {
		step := 1
		if a, b, ok := strings.Cut(part, "/"); ok {
			n, err := strconv.Atoi(b)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("bad step %q", b)
			}
			part, step = a, n
		}
		from, to := lo, hi
		if part != "*" {
			a, b, isRange := strings.Cut(part, "-")
			var err error
			if from, err = strconv.Atoi(a); err != nil {
				return 0, fmt.Errorf("bad value %q", a)
			}
			to = from
			if isRange {
				if to, err = strconv.Atoi(b); err != nil {
					return 0, fmt.Errorf("bad value %q", b)
				}
			} else if step > 1 {
				to = hi // "5/10" means from 5 on, every 10
			}
		}
		if from < lo || to > hi || from > to {
			return 0, fmt.Errorf("%q is outside %d-%d", part, lo, hi)
		}
		for v := from; v <= to; v += step {
			set |= 1 << v
		}
	}
	return set, nil
}

// dayMatches uses cron's OR rule when both day fields are restricted and AND when either is a
// wildcard.
func (c Cron) dayMatches(t time.Time) bool {
	dom := c.dom&(1<<t.Day()) != 0
	dow := c.dow&(1<<int(t.Weekday())) != 0
	if !c.domStar && !c.dowStar {
		return dom || dow
	}
	return dom && dow
}

// repeated reports whether the wall-clock minute of t came round once already, earlier the same night: the hour the clocks go back
// (by an hour, or by half an hour where that is the rule).
func repeated(t time.Time) bool {
	for _, d := range []time.Duration{30 * time.Minute, time.Hour} {
		u := t.Add(-d)
		if u.Year() == t.Year() && u.YearDay() == t.YearDay() && u.Hour() == t.Hour() && u.Minute() == t.Minute() {
			return true
		}
	}
	return false
}

// skippedBetween reports whether the clocks went forward between the instants from and to (to > from) over a minute the expression
// names: a wall-clock time of that day that never happened.
func (c Cron) skippedBetween(from, to time.Time) bool {
	wall := func(t time.Time) time.Time {
		return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
	}
	wf, wt := wall(from), wall(to)
	if wt.Sub(wf) <= to.Sub(from) {
		return false // no wall-clock time went missing
	}
	for w := wf.Add(time.Minute); w.Before(wt); w = w.Add(time.Minute) {
		at := time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), 0, 0, from.Location())
		if at.Hour() == w.Hour() && at.Minute() == w.Minute() {
			continue // it happened: the search passed it because it does not match
		}
		if c.mon&(1<<int(w.Month())) != 0 && c.dayMatches(w) && c.hour&(1<<w.Hour()) != 0 && c.min&(1<<w.Minute()) != 0 {
			return true
		}
	}
	return false
}

// Next is the first minute after t that the expression names, in t's location; false when there is none within five years
// (an expression such as "0 0 31 2 *").
func (c Cron) Next(t time.Time) (time.Time, bool) {
	t = t.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	// Every step moves the instant forward: a local time that a clock change skips or repeats can make the calendar answer the
	// same instant (the hour after 01:00 on a night the clocks go forward), and the search then goes on a minute later. The step
	// count is bounded as well: five years of whole days and hours is far below it.
	for steps := 0; t.Before(limit) && steps < 1_000_000; steps++ {
		var n time.Time
		switch {
		case c.mon&(1<<int(t.Month())) == 0:
			n = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
		case !c.dayMatches(t):
			n = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
		case c.hour&(1<<t.Hour()) == 0:
			n = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, t.Location())
		case c.min&(1<<t.Minute()) == 0:
			n = t.Add(time.Minute)
		default:
			if c.fixed && repeated(t) {
				n = t.Add(time.Minute) // the second time this wall clock comes round tonight: it ran the first time
				break
			}
			return t, true
		}
		if !n.After(t) {
			n = t.Add(time.Minute)
		}
		if c.fixed && c.skippedBetween(t, n) {
			return n, true // the clocks went forward over one of its times: it runs at once, as cron runs it
		}
		t = n
	}
	return time.Time{}, false
}
