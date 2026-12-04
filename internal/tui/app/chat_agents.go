package app

// The agents page of the chat: the session's tree of agents (agents.go) drawn on the alternate screen from what the chat already
// knows, with the prompt under it, so that a message can be sent to the main agent meanwhile. ctrl+g (or /agents) opens and closes
// it, Esc closes it, the arrows and the page keys scroll it. It never opens by itself: the chat's scrollback stays the place where
// the work is followed, and a question closes the page until it is answered.

import (
	"github.com/anemos-labs/sleipnir/internal/tui/cell"
	"github.com/anemos-labs/sleipnir/internal/tui/input"
	"github.com/anemos-labs/sleipnir/internal/tui/widget"
)

// toggleAgents is ctrl+g and /agents.
func (m *chatModel) toggleAgents() {
	m.agentsOpen = !m.agentsOpen
	m.agentsOffset = 0
	if m.agentsOpen {
		m.statsOpen = false
	}
}

// agentsKey is a key while the page is up; it reports whether the page took it. The arrows and the page keys scroll, ctrl+g and Esc
// close the page; everything else goes on to the prompt.
func (m *chatModel) agentsKey(k input.Key) bool {
	page := max(1, m.rows-6)
	switch {
	case k.IsRune('g', input.Ctrl), k.Is(input.Esc, 0):
		m.agentsOpen = false
	case k.Is(input.Down, 0):
		m.agentsOffset++
	case k.Is(input.Up, 0):
		m.agentsOffset = max(0, m.agentsOffset-1)
	case k.Is(input.PgDn, 0):
		m.agentsOffset += page
	case k.Is(input.PgUp, 0):
		m.agentsOffset = max(0, m.agentsOffset-page)
	case k.Is(input.Home, 0):
		m.agentsOffset = 0
	default:
		return false
	}
	return true
}

// agentsPageLines is the page above the prompt, exactly height lines: its head (the counts and the cost), the tree scrolled to
// the page's offset, and the keys.
func (m *chatModel) agentsPageLines(height int) []cell.Line {
	sn := m.snapshot()
	st, w := m.k.st, m.cols
	ascii := !m.k.Unicode
	var head row
	head.add(st.accent, "  agents").add(st.dim, "  "+m.k.g.dot+" "+agentsSummary(sn))
	if sp := sn.Spend(); sp.Shown() > 0 {
		head.add(st.dim, "  "+m.k.g.dot+" ").add(cell.Style{}, widget.Spend(sp.Shown(), sp.Plan))
	}
	body, _ := agentTree(sn, max(w-2, 1), m.k.Palette, ascii, "")
	keys := "  ctrl+g back to the chat " + m.k.g.dot + " " + upDown(ascii) + " scroll " + m.k.g.dot + " type to message the main agent"
	room := max(height-3, 1) // the head, a blank line, the keys
	m.agentsOffset = min(m.agentsOffset, max(0, len(body)-room))
	page := []cell.Line{fitWith(head.line(), w, ascii), nil}
	shown := room
	if len(body)-m.agentsOffset > room && room > 1 {
		shown = room - 1 // the last row says how much is below
	}
	for _, l := range body[m.agentsOffset:min(len(body), m.agentsOffset+shown)] {
		page = append(page, cell.Join(cell.Text("  "), l))
	}
	if more := len(body) - m.agentsOffset - shown; more > 0 {
		page = append(page, fitWith(cell.Styled(st.dim, "  "+m.k.g.ellipsis+" "+count(more, "more line", "more lines")), w, ascii))
	}
	for len(page) < height-1 {
		page = append(page, nil)
	}
	page = append(page[:min(len(page), height-1)], fitWith(cell.Styled(st.dim, keys), w, ascii))
	return page
}

// upDown is the name of the arrow keys.
func upDown(ascii bool) string {
	if ascii {
		return "up/down"
	}
	return "↑↓"
}

// drawAgents draws the page, when it is up, and reports whether it did. A question closes it: the dialog is in the live region, and
// the request it asks about may have been written into the scrollback.
func (m *chatModel) drawAgents() bool {
	switch {
	case m.question() != nil:
		if m.agentsOpen {
			m.agentsOpen, m.agentsBack = false, true
		}
	case m.agentsBack:
		m.agentsOpen, m.agentsBack = true, false // the question is answered: the page comes back
	}
	if !m.agentsOpen {
		return false
	}
	v := m.liveView(nil)
	v.tools, v.fold, v.tail = nil, nil, nil // the page shows what the agents do
	bottom := m.k.liveLines(&v)
	height := max(m.rows-len(bottom.lines), 3)
	top := m.agentsPageLines(height)
	page := append(top, bottom.lines...)
	m.scr.SetFull(page)
	if bottom.curRow >= 0 {
		m.scr.SetCursor(len(top)+bottom.curRow, bottom.curCol)
	} else {
		m.scr.SetCursor(-1, 0)
	}
	return true
}
