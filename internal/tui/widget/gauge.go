package widget

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/tui/cell"
)

// Gauges and the formatting of the numbers the status line shows. All of it is pure: the same number always gives the same text.

// GaugeOpt changes how Gauge picks its colour.
type GaugeOpt func(*gaugeCfg)

type gaugeCfg struct {
	highIsGood bool
	fixed      bool
	style      cell.Style
}

var barEighths = [...]string{"", "▏", "▎", "▍", "▌", "▋", "▊", "▉"}

// Duration formats an elapsed time compactly: "0s", "<1ms", "812ms", "1.4s", "42s", "2m10s", "1h03m", "2d05h". It rounds to the unit it
// shows and carries (59.6 s is "1m00s", never "60s"). A negative duration is written with a leading "-".
func Duration(d time.Duration) string {
	if d < 0 {
		if d == math.MinInt64 {
			d = math.MaxInt64
		} else {
			d = -d
		}
		return "-" + Duration(d)
	}
	switch {
	case d == 0:
		return "0s"
	case d < time.Millisecond:
		return "<1ms"
	case d < time.Second:
		return strconv.Itoa(int(d/time.Millisecond)) + "ms"
	case d < 10*time.Second:
		tenths := int((d + 50*time.Millisecond) / (100 * time.Millisecond))
		if tenths >= 100 {
			return "10s"
		}
		return fmt.Sprintf("%d.%ds", tenths/10, tenths%10)
	case d < time.Hour:
		if s := int((d + 500*time.Millisecond) / time.Second); s < 60 {
			return strconv.Itoa(s) + "s"
		} else if s < 3600 {
			return fmt.Sprintf("%dm%02ds", s/60, s%60)
		}
	}
	if d < 24*time.Hour {
		if m := int((d + 30*time.Second) / time.Minute); m < 24*60 {
			return fmt.Sprintf("%dh%02dm", m/60, m%60)
		}
	}
	h := int64(d / time.Hour) // not d+30m: that overflows for the largest durations
	if d%time.Hour >= 30*time.Minute {
		h++
	}
	return fmt.Sprintf("%dd%02dh", h/24, h%24)
}

// Elapsed formats how long a turn took, in whole seconds as the chat of both interfaces says it under a turn: "0s", "4s", "45s",
// "2m05s", "1h03m".
func Elapsed(d time.Duration) string {
	if d = d.Round(time.Second); d < 10*time.Second && d >= 0 {
		return strconv.Itoa(int(d/time.Second)) + "s"
	}
	return Duration(d)
}

// Tokens formats a token count with a unit: "812", "1.2k", "12.1k", "999.9k", "1.2M", "3.4B". Above 999 it always has one
// decimal, so a column of counts keeps its shape. It rounds to the unit shown and carries (999,960 is "1.0M"). A negative
// count is written with a leading "-".
func Tokens(n int) string {
	if n < 0 {
		if n == math.MinInt {
			n = math.MaxInt
		} else {
			n = -n
		}
		return "-" + Tokens(n)
	}
	if n < 1000 {
		return strconv.Itoa(n)
	}
	v := min(int64(n), 9e18) // the rounding below must not overflow
	for _, u := range []struct {
		div    int64
		suffix string
	}{{1e3, "k"}, {1e6, "M"}, {1e9, "B"}} {
		tenths := (v + u.div/20) / (u.div / 10)
		if tenths < 10000 || u.suffix == "B" {
			return fmt.Sprintf("%d.%d%s", tenths/10, tenths%10, u.suffix)
		}
	}
	return strconv.Itoa(n) // not reached: the last unit always answers
}

// PlanTag is the word put beside a figure that includes usage a subscription plan covered, shown at the API list price (PlanUSD).
const PlanTag = "plan"

// PlanUSD formats a figure that includes usage a subscription plan covered, shown at the API list price: USD with a leading "≈", for it
// is what the usage would cost on the API, not what was billed. A view puts PlanTag beside it where there is room.
func PlanUSD(x float64) string { return "≈" + USD(x) }

// Spend formats a cost figure: USD, or for a figure that includes usage a subscription plan covered (plan), PlanUSD followed by
// PlanTag ("≈$0.12 plan").
func Spend(x float64, plan bool) string {
	if plan {
		return PlanUSD(x) + " " + PlanTag
	}
	return USD(x)
}

// USD formats a dollar amount for a cost display: "$0.0021" below a cent (four decimals), "$1.24" from a cent up (two decimals,
// thousands separated by commas: "$1,234.50"), "$0.00" for exactly zero and "<$0.0001" for anything positive but smaller than
// that, so a real cost is never shown as zero. A negative amount (a saving) has a leading "-". NaN is "$?" and infinity
// "$inf".
func USD(x float64) string {
	switch {
	case math.IsNaN(x):
		return "$?"
	case math.IsInf(x, 1):
		return "$inf"
	case math.IsInf(x, -1):
		return "-$inf"
	case x < 0:
		return "-" + USD(-x)
	case x == 0:
		return "$0.00"
	case x < 0.0001:
		return "<$0.0001"
	case x < 0.01:
		return fmt.Sprintf("$%.4f", x)
	case x >= 1e15:
		return fmt.Sprintf("$%.3g", x)
	}
	cents := int64(math.Round(x * 100))
	return fmt.Sprintf("$%s.%02d", usdGroupThousands(cents/100), cents%100)
}

func usdGroupThousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		return s
	}
	var sb strings.Builder
	lead := len(s) % 3
	if lead > 0 {
		sb.WriteString(s[:lead])
	}
	for i := lead; i < len(s); i += 3 {
		if sb.Len() > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(s[i : i+3])
	}
	return sb.String()
}

// Percent formats a fraction as a whole percentage: Percent(0.934) is "93%". It is honest at the ends: a positive value that
// would round to 0 is "<1%", and a value below 1 never reads "100%" (it is "99%"). It does not clamp: 2.5 is "250%" (above
// 9999% it is ">9999%"), a negative fraction has a leading "-", and NaN is "?%".
func Percent(frac float64) string {
	switch {
	case math.IsNaN(frac):
		return "?%"
	case frac < 0:
		return "-" + Percent(-frac)
	case frac == 0:
		return "0%"
	}
	p := frac * 100
	switch {
	case p > 9999:
		return ">9999%"
	case p < 0.5:
		return "<1%"
	case p < 100 && math.Round(p) >= 100:
		return "99%"
	}
	return strconv.Itoa(int(math.Round(p))) + "%"
}
