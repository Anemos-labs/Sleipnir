package app

import (
	"fmt"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/tools"
	"github.com/anemos-labs/sleipnir/internal/tui/cell"
)

// Everything the chat prints that somebody else wrote (a model, a tool, a file, a web page, another agent, the person's own
// paste) passes here or through a widget, which does the same, before it becomes a cell.Line. The renderer cleans again when it
// takes a line (render.Inline), so this is the second gate and not the only one: what it adds is that a line break is honoured
// as a break between lines (the renderer drops one inside a span) and that tabs have a width.

// textLines is text as the lines it shows: sanitised for a terminal (tools.SanitizeForTerminal: escape sequences of every family,
// control characters, bidi overrides, invalid UTF-8), split at newlines, with tabs expanded to stops of four cells and trailing
// white space cut. A text with nothing in it is no lines.
func textLines(s string) []string {
	s = tools.SanitizeForTerminal(s)
	if s == "" {
		return nil
	}
	s = strings.TrimRight(s, "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.IndexByte(l, '\t') >= 0 {
			l = expandTabs(l, 4)
		}
		lines[i] = strings.TrimRight(l, " ")
	}
	return lines
}

// expandTabs replaces each tab of a line with the spaces that reach the next tab stop.
func expandTabs(s string, tw int) string {
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			n := tw - col%tw
			b.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		}
		b.WriteRune(r)
		col += cell.RuneWidth(r)
	}
	return b.String()
}

// firstLine is the first line of s with a mark that there is more, cut to n cells.
func firstLine(s string, n int, ellipsis string) string {
	lines := textLines(s)
	if len(lines) == 0 {
		return ""
	}
	out := strings.TrimSpace(lines[0])
	if len(lines) > 1 {
		out += " " + ellipsis
	}
	return cutCells(out, n, ellipsis)
}

// cutCells cuts s to at most n cells, ending in the ellipsis when it had to cut.
func cutCells(s string, n int, ellipsis string) string {
	if n <= 0 {
		return ""
	}
	if cell.StringWidth(s) <= n {
		return s
	}
	return cell.Text(s).Truncate(n, ellipsis).Plain()
}

// indentLines puts pad in front of every line.
func indentLines(lines []cell.Line, pad cell.Line) []cell.Line {
	out := make([]cell.Line, len(lines))
	for i, l := range lines {
		if len(l) == 0 {
			out[i] = nil
			continue
		}
		out[i] = cell.Join(pad, l)
	}
	return out
}

// fit cuts a line to w cells, with the look's ellipsis (three dots where only ASCII is trusted) when something was cut.
func (k *chatLook) fit(l cell.Line, w int) cell.Line {
	if w <= 0 {
		return nil
	}
	return l.Truncate(w, k.g.ellipsis)
}

// asciiGlyphs are the pictures the signature widgets draw (bars, marks, the clock), each with the one ASCII character that stands in
// for it, so that a table keeps its columns where only ASCII is trusted.
var asciiGlyphs = strings.NewReplacer("█", "#", "▓", "=", "▒", ":", "░", "-", "▏", "|", "⚠", "!", "…", ".", "◕", "o", "◔", "o", "▰", "#", "▱", "-",
	"▶", ">", "▷", ">", "▹", ">", "·", "-", "◆", "*", "↻", "~", "▁", "_", "▂", ".", "▃", ":", "▄", "-", "▅", "=", "▆", "+", "▇", "*")

// asciiLine is l with those pictures replaced.
func asciiLine(l cell.Line) cell.Line {
	out := make(cell.Line, len(l))
	for i, sp := range l {
		out[i] = cell.Span{Text: asciiGlyphs.Replace(sp.Text), Style: sp.Style}
	}
	return out
}

// agentTag is an agent's name as it stands in front of a line. The ids of child agents are short; one that is not is cut, so that it
// cannot take the whole of a line.
func (k *chatLook) agentTag(name string) string { return cutCells(clean(name), 16, k.g.ellipsis) }

// childGutter is what stands in front of a line of a child agent in the scrollback: its id and a chevron, dim, so that the lines of
// several children that work at once can be told apart and the main agent's own words stand out.
func (k *chatLook) childGutter(agent string) string {
	chevron := "›"
	if !k.Unicode {
		chevron = ">"
	}
	return k.agentTag(agent) + " " + chevron + " "
}

// thoughtLine is the faint line an agent's reasoning leaves in the scrollback (behind a child's id), with its word count, and the
// reasoning itself for ctrl+o.
func (k *chatLook) thoughtLine(agent, text string, width int, child bool) (cell.Line, *expandable) {
	n := len(strings.Fields(text))
	lead := k.g.ellipsis + " "
	if child {
		lead = k.childGutter(agent)
	}
	var lines []string
	for _, para := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(para) != "" {
			lines = append(lines, clean(para))
		}
	}
	if len(lines) > expandLimit {
		lines = lines[:expandLimit]
	}
	words := "words"
	if n == 1 {
		words = "word"
	}
	return k.fit(cell.Styled(k.st.dim, fmt.Sprintf("%sthought, %d %s (ctrl+o to read)", lead, n, words)), width), &expandable{title: agent + " thought", lines: lines, wrap: true}
}

// childLines lays out a complete message of a child agent for the scrollback: at most maxChildRows lines of it, wrapped at width
// under the gutter, the first one behind its id. When there is more, the last line says how much and the whole message is the
// second result, for ctrl+o.
func (k *chatLook) childLines(agent, text string, width int) (lines []cell.Line, exp *expandable) {
	gutter := k.childGutter(agent)
	gw := cell.StringWidth(gutter)
	avail := max(width-gw, 1)
	var rows []string
	var whole []string
	for _, para := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(para) == "" {
			continue
		}
		whole = append(whole, clean(para))
		for _, l := range paragraph(cell.Style{}, para, avail) {
			rows = append(rows, l.Plain())
		}
	}
	shown := rows
	if len(rows) > maxChildRows {
		shown = rows[:maxChildRows]
		exp = &expandable{title: agent + " said", lines: whole}
		if len(exp.lines) > expandLimit {
			exp.lines = exp.lines[:expandLimit]
		}
	}
	pad := strings.Repeat(" ", gw)
	for i, r := range shown {
		lead := pad
		if i == 0 {
			lead = gutter
		}
		lines = append(lines, k.fit(cell.Join(cell.Styled(k.st.dim, lead), cell.Text(r)), width))
	}
	if exp != nil {
		more := fmt.Sprintf("%s +%d lines (ctrl+o to expand)", k.g.ellipsis, len(rows)-maxChildRows)
		lines = append(lines, k.fit(cell.Styled(k.st.dim, pad+more), width))
	}
	return lines, exp
}
