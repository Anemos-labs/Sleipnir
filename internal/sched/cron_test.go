package sched

import (
	"fmt"
	"testing"
	"time"
)

func TestCronNext(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct{ expr, from, want string }{
		{"* * * * *", "2026-10-01 12:00", "2026-10-01 12:01"},
		{"*/15 * * * *", "2026-10-01 12:14", "2026-10-01 12:15"},
		{"*/15 * * * *", "2026-10-01 12:45", "2026-10-01 13:00"},
		{"30 9 * * *", "2026-10-01 09:30", "2026-10-02 09:30"},
		{"0 9 * * 1-5", "2026-10-02 10:00", "2026-10-05 09:00"}, // Friday after nine: Monday
		{"0 0 1 * *", "2026-10-15 00:00", "2026-11-01 00:00"},
		{"0 0 29 2 *", "2026-10-01 00:00", "2028-02-29 00:00"},
		{"10-30/10 8,20 * * *", "2026-10-01 08:20", "2026-10-01 08:30"},
		{"@hourly", "2026-12-31 23:59", "2027-01-01 00:00"},
		{"@weekly", "2026-10-01 00:00", "2026-10-04 00:00"},
		{"0 12 * * 7", "2026-10-01 00:00", "2026-10-04 12:00"},   // 7 is Sunday
		{"0 12 13 * 5", "2026-10-01 00:00", "2026-10-02 12:00"},  // both day fields restricted: either matches (Friday the 2nd)
		{"5/20 * * * *", "2026-10-01 00:06", "2026-10-01 00:25"}, // from 5 on, every 20
	} {
		c, err := ParseCron(tc.expr)
		if err != nil {
			t.Fatalf("%s: %v", tc.expr, err)
		}
		got, ok := c.Next(at(tc.from))
		if !ok || !got.Equal(at(tc.want)) {
			t.Errorf("%s after %s: got %v %v, want %s", tc.expr, tc.from, got, ok, tc.want)
		}
	}
	c, _ := ParseCron("0 0 31 2 *")
	if _, ok := c.Next(at("2026-10-01 00:00")); ok {
		t.Error("February 31st never comes")
	}
}

func TestCronRefusesWhatItCannotRead(t *testing.T) {
	for _, bad := range []string{"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "* * * * 8", "a * * * *", "*/0 * * * *", "5-1 * * * *", "@yearly"} {
		if _, err := ParseCron(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// Across a clock change a job at fixed times runs as cron runs it: once on the night the clocks go back, and right after the change on
// the night they go forward over its time. A job on every hour keeps running every hour as the clock reads it.
func TestAJobAtAFixedTimeRunsOnceAcrossAClockChange(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	daily, _ := ParseCron("30 1 * * *")
	first, _ := daily.Next(time.Date(2026, 11, 1, 0, 0, 0, 0, ny)) // 02:00 EDT becomes 01:00 EST that night
	second, _ := daily.Next(first)
	if want := time.Date(2026, 11, 2, 1, 30, 0, 0, ny); !second.Equal(want) {
		t.Errorf("fall back: %v then %v, want the next run at %v", first, second, want)
	}
	early, _ := ParseCron("30 2 * * *")
	got, _ := early.Next(time.Date(2026, 3, 8, 0, 0, 0, 0, ny)) // 02:00 EST becomes 03:00 EDT: 02:30 never happens
	if want := time.Date(2026, 3, 8, 3, 0, 0, 0, ny); !got.Equal(want) {
		t.Errorf("spring forward: next %v, want %v (right after the change)", got, want)
	}
	if after, _ := early.Next(got); !after.Equal(time.Date(2026, 3, 9, 2, 30, 0, 0, ny)) {
		t.Errorf("the day after: %v", after)
	}
	hourly, _ := ParseCron("0 * * * *")
	h := time.Date(2026, 11, 1, 0, 30, 0, 0, ny)
	var runs []string
	for i := 0; i < 4; i++ {
		h, _ = hourly.Next(h)
		runs = append(runs, h.Format("15:04 MST"))
	}
	if fmt.Sprint(runs) != "[01:00 EDT 01:00 EST 02:00 EST 03:00 EST]" {
		t.Errorf("hourly across fall back: %v", runs)
	}
	quarter, _ := ParseCron("*/15 * * * *")
	if q, _ := quarter.Next(time.Date(2026, 3, 8, 1, 50, 0, 0, ny)); !q.Equal(time.Date(2026, 3, 8, 3, 0, 0, 0, ny)) {
		t.Errorf("every 15 minutes across spring forward: %v", q)
	}
}
