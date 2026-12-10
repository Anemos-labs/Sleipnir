package widget

import (
	"math"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/tui/cell"
)

func TestDuration(t *testing.T) {
	ms, s, m, h := time.Millisecond, time.Second, time.Minute, time.Hour
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"}, {1, "<1ms"}, {999 * time.Microsecond, "<1ms"}, {ms, "1ms"}, {812 * ms, "812ms"}, {999 * ms, "999ms"},
		{999*ms + 900*time.Microsecond, "999ms"}, {s, "1.0s"}, {1400 * ms, "1.4s"}, {1449 * ms, "1.4s"}, {1450 * ms, "1.5s"},
		{1960 * ms, "2.0s"}, {9940 * ms, "9.9s"}, {9950 * ms, "10s"}, {10 * s, "10s"}, {42 * s, "42s"}, {59*s + 400*ms, "59s"},
		{59*s + 500*ms, "1m00s"}, {m, "1m00s"}, {2*m + 10*s, "2m10s"}, {2*m + 5*s, "2m05s"}, {59*m + 59*s, "59m59s"},
		{59*m + 59*s + 600*ms, "1h00m"}, {h, "1h00m"}, {h + 3*m, "1h03m"}, {h + 3*m + 29*s, "1h03m"}, {h + 3*m + 30*s, "1h04m"},
		{23*h + 59*m, "23h59m"}, {23*h + 59*m + 40*s, "1d00h"}, {24 * h, "1d00h"}, {49 * h, "2d01h"}, {-1400 * ms, "-1.4s"},
		{-time.Duration(0), "0s"},
	}
	for _, c := range cases {
		if got := Duration(c.d); got != c.want {
			t.Errorf("Duration(%v) = %q, want %q", c.d, got, c.want)
		}
	}
	for _, d := range []time.Duration{math.MinInt64, math.MaxInt64, math.MaxInt64 - 1, math.MinInt64 + 1} {
		if got := Duration(d); got == "" || strings.ContainsAny(got, " \n") {
			t.Errorf("Duration(%d) = %q", d, got)
		}
	}
	// never "60s", never "60m": rounding carries into the next unit
	carry := regexp.MustCompile(`(^|\D)(60s|60m($|\d)|100s)`)
	check := func(d time.Duration) {
		if got := Duration(d); carry.MatchString(got) {
			t.Fatalf("Duration(%v) = %q does not carry", d, got)
		}
	}
	for d := time.Duration(0); d < 2*h; d += 331*ms + 7*time.Microsecond {
		check(d)
	}
	for _, edge := range []time.Duration{s, 10 * s, m, h, 24 * h} { // every unit boundary, a little either side, finely
		for d := edge - 2*s; d <= edge+2*s; d += 10 * ms {
			check(max(d, 0))
		}
	}
}

func TestTokens(t *testing.T) {
	cases := []struct {
		n    int
		want string
	}{
		{0, "0"}, {812, "812"}, {999, "999"}, {1000, "1.0k"}, {1234, "1.2k"}, {12100, "12.1k"}, {48300, "48.3k"}, {99999, "100.0k"},
		{123456, "123.5k"}, {999949, "999.9k"}, {999950, "1.0M"}, {1_200_000, "1.2M"}, {999_949_999, "999.9M"}, {999_950_000, "1.0B"},
		{3_400_000_000, "3.4B"}, {-812, "-812"}, {-12100, "-12.1k"},
	}
	for _, c := range cases {
		if got := Tokens(c.n); got != c.want {
			t.Errorf("Tokens(%d) = %q, want %q", c.n, got, c.want)
		}
	}
	for _, n := range []int{math.MaxInt, math.MinInt, math.MaxInt - 1} {
		if got := Tokens(n); got == "" || got[len(got)-1] != 'B' && got != "-"+Tokens(-(n+1)) {
			t.Errorf("Tokens(%d) = %q", n, got)
		}
	}
}

func TestUSD(t *testing.T) {
	cases := []struct {
		x    float64
		want string
	}{
		{0, "$0.00"}, {1e-9, "<$0.0001"}, {0.00009999, "<$0.0001"}, {0.0001, "$0.0001"}, {0.0021, "$0.0021"}, {0.00999, "$0.0100"},
		{0.01, "$0.01"}, {0.31, "$0.31"}, {1.24, "$1.24"}, {1, "$1.00"}, {999.999, "$1,000.00"}, {1234.5, "$1,234.50"},
		{1e6, "$1,000,000.00"}, {-0.31, "-$0.31"}, {-1e-9, "-<$0.0001"}, {math.NaN(), "$?"}, {math.Inf(1), "$inf"},
		{math.Inf(-1), "-$inf"}, {1e15, "$1e+15"}, {math.MaxFloat64, "$1.8e+308"},
	}
	for _, c := range cases {
		if got := USD(c.x); got != c.want {
			t.Errorf("USD(%v) = %q, want %q", c.x, got, c.want)
		}
	}
	// A real cost is never shown as zero.
	for _, x := range []float64{1e-300, 5e-324, 0.00001} {
		if USD(x) == "$0.00" || USD(x) == "$0.0000" {
			t.Errorf("USD(%v) shows a real cost as zero", x)
		}
	}
}

func TestPercent(t *testing.T) {
	cases := []struct {
		f    float64
		want string
	}{
		{0, "0%"}, {0.001, "<1%"}, {0.0049, "<1%"}, {0.005, "1%"}, {0.934, "93%"}, {0.935, "94%"}, {0.994, "99%"}, {0.996, "99%"},
		{0.99999, "99%"}, {1, "100%"}, {1.004, "100%"}, {2.5, "250%"}, {-0.12, "-12%"}, {math.NaN(), "?%"},
		{math.Inf(1), ">9999%"}, {math.Inf(-1), "->9999%"}, {99.99, "9999%"}, {100, ">9999%"}, {99, "9900%"},
	}
	for _, c := range cases {
		if got := Percent(c.f); got != c.want {
			t.Errorf("Percent(%v) = %q, want %q", c.f, got, c.want)
		}
	}
}

func gaugeFill(l cell.Line) (on, off int) {
	for _, sp := range l {
		on += strings.Count(sp.Text, "▰") + strings.Count(sp.Text, "#")
		off += strings.Count(sp.Text, "▱") + strings.Count(sp.Text, "-")
	}
	return
}
