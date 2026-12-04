package widget_test

// Properties every signature widget has, tried on random data at every width from -5 to 210 (and with hostile text): it never
// panics, no line is wider than the width it was given, no text holds a control character, the same input gives the same lines
// (styles included), and the plain text does not depend on the palette. Zero, negative and NaN inputs are in the random data.

import (
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/tui/cell"
	"github.com/anemos-labs/sleipnir/internal/tui/widget"
)

var showHostile = []string{
	"", "plain", "a\x1b[31mred\x1b[0m", "line\nbreak", "tab\there", "\x00nul", "\u202eRTL", "wide中文", "horse \U0001F40E\U0001F40E",
	"e\u0301\u0301", "\xff\xfe", strings.Repeat("long ", 40), "\u200b\u200d", "\x7f\u009b", "\u2028sep", "\x1b]0;title\x07", "\r\n",
}

func showText(r *rand.Rand) string { return showHostile[r.Intn(len(showHostile))] }

func showFloat(r *rand.Rand) float64 {
	switch r.Intn(9) {
	case 0:
		return math.NaN()
	case 1:
		return math.Inf(1 - 2*r.Intn(2))
	case 2:
		return -float64(r.Intn(5))
	case 3:
		return 1e18
	}
	return float64(r.Intn(1001)) / 1000
}

func showInt(r *rand.Rand) int {
	switch r.Intn(10) {
	case 0:
		return math.MaxInt
	case 1:
		return math.MinInt
	case 2:
		return -r.Intn(100)
	case 3:
		return 1 << 40
	case 4:
		return 0
	}
	return r.Intn(60000)
}

// showMonoShape says how a widget's mono text must relate to its coloured text.
type showMonoShape int

const (
	showSameText  showMonoShape = iota // the plain text is identical
	showSameShape                      // the same cells are blank
)

type showCase struct {
	name string
	mono showMonoShape
	draw func(r *rand.Rand, w int, p widget.Palette) []cell.Line
	// limit is the widest a line may be for a width; nil means the width itself.
	limit func(w int) int
}

func showCases() []showCase {
	return []showCase{
		{"StackBar", showSameText, func(r *rand.Rand, w int, p widget.Palette) []cell.Line {
			o := widget.NewStackOpts(w, showInt(r))
			o.Sweep, o.Warm, o.BreakAt = showFloat(r), showFloat(r), r.Intn(10)-2
			bar, labels := widget.StackBar(showRandLayers(r), o, p)
			return []cell.Line{bar, labels}
		}, nil},
		{"StackTable", showSameText, func(r *rand.Rand, w int, p widget.Palette) []cell.Line {
			o := widget.NewStackOpts(w, showInt(r))
			o.BreakAt = r.Intn(10) - 2
			return widget.StackTable(showRandLayers(r), o, p)
		}, nil},
		{"Spark", showSameText, func(r *rand.Rand, w int, p widget.Palette) []cell.Line {
			vals := make([]float64, r.Intn(300))
			for i := range vals {
				vals[i] = showFloat(r)
			}
			var marks []widget.Mark
			for k := r.Intn(8); k > 0; k-- {
				marks = append(marks, widget.Mark{At: r.Intn(len(vals)+5) - 2, Kind: widget.MarkKind(r.Intn(4))})
			}
			return widget.Spark(vals, w, marks, p)
		}, nil},
		{"TTL", showSameText, func(r *rand.Rand, w int, p widget.Palette) []cell.Line {
			return []cell.Line{widget.TTL(time.Duration(showInt(r))*time.Second, time.Duration(showInt(r))*time.Second, w, p)}
		}, nil},
		{"Fold", showSameText, func(r *rand.Rand, w int, p widget.Palette) []cell.Line {
			return widget.Fold(showInt(r), showInt(r), showFloat(r), w, p)
		}, nil},
	}
}

// showWidthsProps is every width from -5 up to 12, then a sweep of the layouts' thresholds up to 210.
func showWidthsProps() []int {
	ws := []int{-5, -1}
	return append(ws, showWidths()...)
}

func TestShowWidgetsProperties(t *testing.T) {
	for _, c := range showCases() {
		t.Run(c.name, func(t *testing.T) {
			for _, w := range showWidthsProps() {
				for seed := int64(1); seed <= 3; seed++ {
					seed := seed*7919 + int64(w)
					var lines [2][]cell.Line
					var plains [2]string
					for k, name := range []string{"default", "mono"} {
						p := showPalettes()[name]
						func() {
							defer func() {
								if e := recover(); e != nil {
									t.Fatalf("%s at width %d seed %d (%s palette) panicked: %v", c.name, w, seed, name, e)
								}
							}()
							lines[k] = c.draw(showRand(seed), w, p)
						}()
						plains[k] = showPlain(lines[k])
						limit := max(w, 0)
						if c.limit != nil {
							limit = c.limit(w)
						}
						showNoWider(t, fmt.Sprintf("%s w=%d seed=%d", c.name, w, seed), lines[k], limit)
						showNoControl(t, fmt.Sprintf("%s w=%d seed=%d", c.name, w, seed), lines[k])
						if name == "mono" {
							showNoColour(t, fmt.Sprintf("%s w=%d seed=%d (mono)", c.name, w, seed), lines[k])
						}
					}
					// the same input, the same lines: styles and all
					again := c.draw(showRand(seed), w, widget.DefaultPalette())
					if !reflect.DeepEqual(again, lines[0]) {
						t.Fatalf("%s at width %d seed %d is not deterministic", c.name, w, seed)
					}
					switch c.mono {
					case showSameText:
						if plains[0] != plains[1] {
							t.Fatalf("%s at width %d seed %d: the colours change the text:\n%s\n--\n%s", c.name, w, seed, plains[0], plains[1])
						}
					case showSameShape:
						a, b := strings.Split(plains[0], "\n"), strings.Split(plains[1], "\n")
						if len(a) != len(b) {
							t.Fatalf("%s at width %d: %d rows coloured, %d mono", c.name, w, len(a), len(b))
						}
						for y := range a {
							ra, rb := []rune(a[y]), []rune(b[y])
							if len(ra) != len(rb) {
								t.Fatalf("%s at width %d row %d: %d cells coloured, %d mono", c.name, w, y, len(ra), len(rb))
							}
							for x := range ra {
								if (ra[x] == ' ') != (rb[x] == ' ') {
									t.Fatalf("%s at width %d: cell (%d,%d) is %q coloured and %q mono", c.name, w, x, y, ra[x], rb[x])
								}
							}
						}
					}
				}
			}
		})
	}
}

// showPlain is the plain text of the lines, one to a row.
func showPlain(ls []cell.Line) string {
	rows := make([]string, len(ls))
	for i, l := range ls {
		rows[i] = l.Plain()
	}
	return strings.Join(rows, "\n")
}
