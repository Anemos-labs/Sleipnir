// The frame of a full-screen view: one rounded box round the whole screen, cut into bands by horizontal rules, and the bands cut
// into panels by vertical ones. A band knows its panels' widths and lines; the rules between bands get the
// right junction characters (┬ ┴ ┼) where the vertical lines of the band above and below meet them.

package widget

import (
	"strings"

	"github.com/anemos-labs/sleipnir/internal/tui/cell"
)

// dashBand is a horizontal band of a full-screen view: panels side by side.
type dashBand struct {
	// widths are the panels' widths; they add up, with one cell for each line between two panels, to the inner width of the box.
	widths []int
	// titles are the panels' names, drawn in the rule above the band (the first band has no rule above it: its panels title
	// themselves).
	titles []string
	// lines are each panel's lines, each at most the panel's width less its two cells of margin.
	lines [][]cell.Line
	// rule says whether there is a rule above the band.
	rule bool
}

// seps are the positions, inside the box, of the vertical lines between the panels.
func (b dashBand) seps() []int {
	var xs []int
	x := 0
	for i := 0; i+1 < len(b.widths); i++ {
		x += b.widths[i]
		xs = append(xs, x)
		x++
	}
	return xs
}

// tallest is the number of lines of the tallest panel.
func (b dashBand) tallest() int {
	h := 0
	for _, ls := range b.lines {
		h = max(h, len(ls))
	}
	return h
}

// render is the band's rows, each the width of the box: a line of the box at both ends and between the panels, and in each panel
// the line with a cell of margin on both sides.
func (b dashBand) render(p Palette) []cell.Line {
	edge := cell.Styled(p.faintSt(), "│")
	out := make([]cell.Line, b.tallest())
	for y := range out {
		var row showRowBuf
		row.addLine(edge)
		for i, w := range b.widths {
			if i > 0 {
				row.addLine(edge)
			}
			var l cell.Line
			if y < len(b.lines[i]) {
				l = b.lines[i][y]
			}
			row.space(1).addLine(showPadLine(l, max(0, w-2))).space(min(1, w-1))
		}
		row.addLine(edge)
		out[y] = row.line()
	}
	return out
}

// dashRule is a horizontal line of the box, width cells wide, from the corner or tee left to right. above and below are where
// the vertical lines of the band above and the band below meet it (positions inside the box); titles name the panels of the band
// below, which start at the given widths.
func dashRule(width int, left, right string, above, below []int, widths []int, titles []string, p Palette) cell.Line {
	c := newShowCanvas(width)
	faint := p.faintSt()
	c.put(0, left, faint)
	c.fill(1, width-2, "─", faint)
	c.put(width-1, right, faint)
	at := map[int][2]bool{} // x: [there is a line above, there is one below]
	for _, x := range above {
		v := at[x]
		v[0] = true
		at[x] = v
	}
	for _, x := range below {
		v := at[x]
		v[1] = true
		at[x] = v
	}
	for _, x := range append(append([]int{}, above...), below...) {
		switch v := at[x]; {
		case v[0] && v[1]:
			c.put(x+1, "┼", faint)
		case v[0]:
			c.put(x+1, "┴", faint)
		default:
			c.put(x+1, "┬", faint)
		}
	}
	start := 0
	for i, t := range titles {
		if i < len(widths) {
			if t = showClean(t); t != "" {
				c.put(start+2, showTrunc(" "+t+" ", max(0, widths[i]-3)), cell.Style{Attr: cell.Bold})
			}
			start += widths[i] + 1
		}
	}
	return c.line()
}

// dashSplit shares width among panels by weight, each at least its minimum, with one cell between neighbours taken off first.
// The result adds up to width minus the lines between the panels. A width that cannot give every panel its minimum gives the
// panels at the end none: the caller checks.
func dashSplit(width int, weights, mins []int) []int {
	n := len(weights)
	room := width - (n - 1)
	out := make([]int, n)
	if room <= 0 || n == 0 {
		return out
	}
	w := showShares(weights, room, false)
	for i := range w {
		if w[i] < mins[i] { // take it from the widest panel that can spare it
			need := mins[i] - w[i]
			for need > 0 {
				donor := -1
				for j := range w {
					if j != i && w[j] > mins[j] && (donor < 0 || w[j]-mins[j] > w[donor]-mins[donor]) {
						donor = j
					}
				}
				if donor < 0 {
					break
				}
				w[donor]--
				w[i]++
				need--
			}
		}
	}
	return w
}

// dashMeasure is how many lines the bands take in the box: the top and the bottom, the bands, and the rules between them.
func dashMeasure(bands []dashBand) int {
	n := 2 + bands[0].tallest()
	sep := len(bands[0].widths) > 1
	for _, b := range bands[1:] {
		if b.rule || sep {
			n++
		}
		n += b.tallest()
		sep = len(b.widths) > 1
	}
	return n
}

// frameTitleBar is the top border of a full-screen view: SLEIPNIR and the task on the left, the stats on the right, dropped from
// the end when they do not fit.
func frameTitleBar(task string, stats []string, width int, below []int, p Palette) cell.Line {
	c := newShowCanvas(width)
	faint := p.faintSt()
	c.put(0, "╭", faint)
	c.fill(1, width-2, "─", faint)
	c.put(width-1, "╮", faint)
	for _, x := range below {
		c.put(x+1, "┬", faint)
	}

	// leave out what does not fit: the last stat first (a stat may carry text from outside, so it is cleaned like every other text)
	clean := make([]string, 0, len(stats))
	for _, s := range stats {
		if s = showClean(s); s != "" {
			clean = append(clean, s)
		}
	}
	right := ""
	for n := len(clean); n > 0; n-- {
		if r := " " + strings.Join(clean[:n], " · ") + " "; cell.StringWidth(r) <= width-14 {
			right = r
			break
		}
	}
	rw := cell.StringWidth(right)
	c.put(width-1-rw-1, right, cell.Style{})

	room := width - 2 - rw - 1
	head := " SLEIPNIR "
	if room > cell.StringWidth(head)+2 {
		c.put(1, head, p.accentSt().With(cell.Bold))
		task := showClean(task)
		if task != "" {
			c.put(1+cell.StringWidth(head), "▸ ", p.dimSt())
			c.put(1+cell.StringWidth(head)+2, showTrunc(task, room-cell.StringWidth(head)-3)+" ", cell.Style{})
		}
	} else if room > 2 {
		c.put(1, showTrunc(" SLEIPNIR ", room), p.accentSt().With(cell.Bold))
	}
	return c.line()
}

// Hint is one entry of the row of keys at the bottom of a full-screen view: the text as shown ("p pause") and how long it is kept when the
// row is too narrow for all of them (a higher Rank is dropped sooner; 1 is the last to go).
type Hint struct {
	Text string
	Rank int
}

// dashHints is the row of keys at the bottom. Whatever does not fit is left out whole, the least important first.
func dashHints(hints []Hint, w int, p Palette) cell.Line {
	// a hint may name something that came from outside (an agent), so it is cleaned like every other text; the caller's slice is left alone
	cleaned := make([]Hint, len(hints))
	for i, h := range hints {
		cleaned[i] = Hint{Text: showClean(h.Text), Rank: h.Rank}
	}
	hints = cleaned
	keep := make([]bool, len(hints))
	for i := range keep {
		keep[i] = true
	}
	width := func() int {
		n, sep := 0, 0
		for i, h := range hints {
			if keep[i] {
				n += cell.StringWidth(h.Text) + sep
				sep = 3
			}
		}
		return n
	}
	for width() > w {
		worst := -1
		for i, h := range hints {
			if keep[i] && (worst < 0 || h.Rank > hints[worst].Rank) {
				worst = i
			}
		}
		if worst < 0 {
			break
		}
		keep[worst] = false
	}
	var b showRowBuf
	for i, h := range hints {
		if !keep[i] {
			continue
		}
		if b.w > 0 {
			b.add(p.dimSt(), " · ")
		}
		b.add(p.dimSt(), h.Text)
	}
	return showFit(b.line(), w)
}
