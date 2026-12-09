package app

// A question the session asks, and the panels (agents, stats) a command opens on demand.

import (
	"fmt"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tui/cell"
	"github.com/anemos-labs/sleipnir/internal/tui/state"
	"github.com/anemos-labs/sleipnir/internal/tui/widget"
)

// ---- a question ----

// ask puts a question on the screen.
func (m *chatModel) ask(q *question) {
	opts, decisions := dialogOptions(q.req)
	d := &dialog{q: q, opts: opts, decisions: decisions, armAt: m.clock().Add(m.c.AnswerAfter), shownAt: m.clock()}
	if strings.EqualFold(q.req.Tool, "write") && m.c.ReadCurrent != nil {
		d.current = m.c.ReadCurrent(q.req.Paths)
	}
	m.dialogs = append(m.dialogs, d)
	if m.c.Bell != nil {
		m.c.Bell()
	}
	if t := m.callOf(q.req); t != nil {
		t.asking = true
		d.toolKey = t.key
	}
	// A request that is too tall for the live region is written into the scrollback whole, so that what was approved is on record
	// and can be read; the dialog shows its beginning and its end.
	w := widget.BoxInnerWidth(m.cols, widget.BoxHardWrap())
	title, body := m.k.requestBody(q.req, m.callOf(q.req), w, m.placeOf(q.req.Agent), d.current)
	if _, cut := m.k.fitBody(body, m.dialogRows(d.opts), w); cut > 0 {
		m.syncStream()
		rec := []cell.Line{cell.Styled(m.k.st.warn, m.k.g.ask+" "+title+": needs your answer")}
		m.block(bkNote, append(rec, indentLines(body, cell.Text("  "))...))
	}
}

// dialogRows is how many rows of the live region a question's body may take: what is left of the terminal (less the row liveLines
// keeps for the scrollback) when the box's edges, the blank row and its options as they wrap at this width, the hint, the status line,
// the prompt's box under it and the footer are taken out.
func (m *chatModel) dialogRows(opts []widget.DialogOption) int {
	frame := len(widget.Dialog("", []cell.Line{nil}, opts, 0, m.cols, m.k.Theme)) - 1
	return max(m.rows-1-frame-6, 3)
}

// callOf is the call in flight that a question is about: the same agent, the same tool. Nothing says which call of a tool asked,
// so of several the oldest that has not been asked about is taken.
func (m *chatModel) callOf(r perm.Request) *toolRun {
	var best *toolRun
	for _, key := range m.toolSeq {
		t := m.tools[key]
		if t == nil || t.agent != r.Agent || !strings.EqualFold(t.name, r.Tool) {
			continue
		}
		if best == nil || (best.asking && !t.asking) {
			best = t
		}
	}
	return best
}

// callOf projects the tool run's identity and input into a core block for presentation.
func callOf(t *toolRun) core.Block {
	return core.Block{ToolID: t.id, ToolName: t.name, Input: t.input}
}

// ---- panels on demand ----

// page opens live panels from session state without queuing a host command.
func (m *chatModel) page(line string) bool {
	f := strings.Fields(line)
	if len(f) != 1 || (f[0] != "/stats" && f[0] != "/agents") {
		return false
	}
	m.syncStream()
	if f[0] == "/stats" {
		m.statsOpen = !m.statsOpen
		m.statsOffset = 0
		if m.statsOpen {
			m.agentsOpen, m.agentsBack = false, false
		}
	} else {
		m.toggleAgents()
	}
	return true
}

// statsLines reports provider usage and estimated list-price savings.
func (m *chatModel) statsLines() []cell.Line {
	sn := m.snapshot()
	t, st := sn.Totals, m.k.st
	// Statistics are reading content; reserve muted colors for decorative hints.
	st.dim = cell.Style{}
	if t.Responses == 0 {
		return []cell.Line{cell.Styled(st.dim, "  stats"), cell.Styled(st.dim, "  nothing has been sent yet")}
	}
	pad := func(label string) string { return fmt.Sprintf("  %-7s", label) }
	var cost, cache row
	sp := sn.Spend()
	if sp.Plan {
		// what a subscription plan covered, at the API list price: the plan bills it, not the tokens (the line under it says so)
		cost.add(st.dim, pad("cost")).add(cell.Style{}, widget.PlanUSD(sp.Shown())+" ").add(st.dim, widget.PlanTag)
	} else {
		cost.add(st.dim, pad("cost")).add(cell.Style{}, widget.USD(t.CostUSD))
	}
	cost.add(st.dim, " "+m.k.g.dot+" "+widget.Tokens(int(t.Tokens.Prompt()))+" in, "+widget.Tokens(int(t.Tokens.Output))+" out "+m.k.g.dot+" "+count(t.Responses, "request", "requests"))
	cache.add(st.dim, pad("cache")).add(hitStyle(st, t.HitRatio()), widget.Percent(t.HitRatio())).add(st.dim, " of the prompts came from the provider's cache")
	if s := t.Savings; s.Known() && s.SavedUSD > 0 {
		lead := " " + m.k.g.dot + " saved " + m.k.g.approx + " "
		if !s.Complete() {
			lead = " " + m.k.g.dot + " saved at least "
		}
		cache.add(st.dim, lead).add(st.good, widget.USD(s.SavedUSD)).add(st.dim, " at list price")
	}
	out := []cell.Line{cell.Styled(st.dim, "  "+m.k.g.compact+" stats"), m.k.fit(cost.line(), m.cols)}
	if sp.Plan {
		out = append(out, m.k.fit(cell.Styled(st.dim, pad("")+state.PlanHelp), m.cols))
	}
	out = append(out, m.k.fit(cache.line(), m.cols))
	if a := stackAgent(&liveView{snap: sn}); a != nil {
		layers := promptLayers(a, m.mem.g0est())
		o := widget.NewStackOpts(max(m.cols-4, 20), a.Stack.Read)
		if !a.Stack.Answered {
			o.CachedTokens = 0
		}
		o.BreakAt = breakLayer(a, layers)
		palette := m.k.Palette
		if !palette.Mono && palette.Dim != (cell.Color{}) {
			palette.Dim = cell.Hex("#9aa5ce")
		}
		table := widget.StackTable(layers, o, palette)
		if left, total, ok := ttlOf(sn, "agent", a.ID); ok {
			label := cell.Text("estimated reuse window: ")
			table = append(table, append(label, m.k.ttlLine(left, total, max(m.cols-4-label.Width(), 1))...))
		}
		out = append(out, cell.Styled(st.dim, "  estimated prompt distribution by layer"))
		out = append(out, indentLines(table, cell.Text("  "))...)
	}
	if !m.k.Unicode {
		for i := range out {
			out[i] = asciiLine(out[i])
		}
	}
	return out
}

// drawStats refreshes from the log without adding snapshots to the transcript.
// Approval dialogs always take precedence over a read-only page.
func (m *chatModel) drawStats() bool {
	if m.question() != nil {
		m.statsOpen = false
	}
	if !m.statsOpen {
		return false
	}
	lines := m.statsLines()
	height := max(1, m.rows-2)
	m.statsOffset = min(m.statsOffset, max(0, len(lines)-height))
	page := append([]cell.Line(nil), lines[m.statsOffset:min(len(lines), m.statsOffset+height)]...)
	for len(page) < height {
		page = append(page, cell.Line{})
	}
	page = append(page, cell.Line{}, m.k.fit(cell.Text("  Esc / Ctrl+T back to chat | Up/Down scroll"), m.cols))
	page = page[:min(len(page), max(1, m.rows))]
	m.scr.SetFull(page)
	m.scr.SetCursor(-1, 0)
	return true
}

// expandLast is ctrl+o: the whole of the newest tool output or child message that was collapsed, written into the scrollback.
// Collapsed reasoning is reached only when no such output is left, newest first too.
func (m *chatModel) expandLast() {
	var e *expandable
	switch {
	case len(m.expand) > 0:
		e, m.expand = m.expand[len(m.expand)-1], m.expand[:len(m.expand)-1]
	case len(m.expandThought) > 0:
		e, m.expandThought = m.expandThought[len(m.expandThought)-1], m.expandThought[:len(m.expandThought)-1]
	default:
		m.setHint("nothing is collapsed")
		return
	}
	out := []cell.Line{cell.Styled(m.k.st.dim, "  "+m.k.g.result+" "+clean(e.title)+" (whole output)")}
	for _, l := range e.lines {
		if e.wrap {
			out = append(out, wrapWithPrefix(cell.Text("    "), "    ", cell.Text(l), m.cols)...)
			continue
		}
		out = append(out, cell.Join(cell.Text("    "), cell.Text(cutCells(l, max(m.cols-4, 1), m.k.g.ellipsis))))
	}
	m.syncStream()
	m.block(bkToolBody, out)
}
