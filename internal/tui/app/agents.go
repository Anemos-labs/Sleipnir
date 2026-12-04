package app

// The agents page: the session's tree of agents, one entry per agent, indented under the agent that started it. The chat opens it
// on ctrl+g (chat_agents.go), watch and replay show it as their agents view (scene.go); both draw it with agentTree from the same
// snapshot.

import (
	"strconv"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/tui/cell"
	"github.com/anemos-labs/sleipnir/internal/tui/state"
	"github.com/anemos-labs/sleipnir/internal/tui/widget"
)

// workOf is the kind of work an agent is shown with: what it was started for, "main" for the agent the person talks to (never
// spawned, no parent), "agent" for an agent the log says nothing about.
func workOf(a state.Agent) string {
	switch {
	case a.Work != "":
		return a.Work
	case a.Parent == "" && a.SpawnSeq == 0:
		return "main"
	}
	return "agent"
}

// workStyle is the style of the name of an agent that does the kind of work.
func workStyle(p widget.Palette, work string) cell.Style {
	if p.Mono || p == (widget.Palette{}) {
		return cell.Style{Attr: cell.Bold}
	}
	return p.WorkStyle(work)
}

// agentMark is what an agent's entry starts with: a glyph that says how it stands (with an ASCII twin), its style and the word for
// it. Colour never says it alone: the glyph and the word say the same.
type agentMark struct {
	glyph, ascii string
	style        cell.Style
	word         string
}

// markOf says how an agent stands: from the tree's word for a child (queued, idle, failed, cancelled, closed) and, while it works,
// from what it is doing (thinking, a tool, editing, waiting for its children, asking the person, stuck).
func markOf(a state.Agent, st styles) agentMark {
	switch a.State {
	case state.TreeQueued:
		if !a.Status.Active() || a.Status == state.StatusStarting {
			return agentMark{"○", "o", st.dim, "queued"}
		}
	case state.TreeIdle:
		return agentMark{"✓", "+", st.good, "idle"}
	case state.TreeFailed:
		return agentMark{"✗", "x", st.bad, "failed"}
	case state.TreeCancelled:
		return agentMark{"■", "-", st.warn, "cancelled"}
	case state.TreeClosed:
		return agentMark{"·", ".", st.dim, "closed"}
	}
	if a.Outage.Active() && a.Status.Active() {
		return agentMark{"⚠", "!", st.warn, "its provider " + a.Outage.Reason()}
	}
	switch a.Status {
	case state.StatusStarting:
		return agentMark{"●", "*", st.info, "starting"}
	case state.StatusThinking:
		return agentMark{"●", "*", st.info, "thinking"}
	case state.StatusTool:
		if a.Tool == "agent" {
			return agentMark{"●", "*", st.info, "delegating"}
		}
		return agentMark{"●", "*", st.info, "running " + clean(a.Tool)}
	case state.StatusEditing:
		return agentMark{"●", "*", st.info, "editing"}
	case state.StatusWaiting:
		return agentMark{"◔", "~", st.info, "waiting for its agents"}
	case state.StatusAsking:
		return agentMark{"?", "?", st.warn, "asking you"}
	case state.StatusStuck:
		return agentMark{"⚠", "!", st.warn, "stuck"}
	case state.StatusError:
		return agentMark{"✗", "x", st.bad, "failed"}
	case state.StatusDone:
		return agentMark{"·", ".", st.dim, "done"}
	}
	return agentMark{"○", "o", st.dim, "idle"}
}

// agentTree draws the snapshot's agents as an indented tree, two lines an agent: its mark, id, kind of work and model, how it
// stands (with its turn) and its cost (agentCost) on the first; on the second, dim, the last thing it did or said, and its merge when it had
// one. Every line is at most width cells; ascii draws the branches and marks with ASCII alone. The agent sel (none when "") is
// drawn reversed, and at is the index of its first line (-1 when it is not drawn).
func agentTree(sn *state.Snapshot, width int, p widget.Palette, ascii bool, sel string) (out []cell.Line, at int) {
	at = -1
	if sn == nil || width <= 0 {
		return nil, at
	}
	st := stylesOf(p)
	ags := sn.Agents
	for i, a := range ags {
		lead, cont := treeLead(ags, i, ascii)
		m := markOf(a, st)
		glyph := m.glyph
		if ascii {
			glyph = m.ascii
		}
		var head row
		idStyle := workStyle(p, workOf(a))
		if a.ID == sel {
			idStyle.Attr |= cell.Reverse
			at = len(out)
		}
		head.add(st.faint, lead).add(m.style, glyph+" ").add(idStyle, clean(a.ID))
		var meta []string
		if w := workOf(a); w != "main" {
			meta = append(meta, w)
		}
		if a.Model != "" {
			meta = append(meta, clean(a.Model))
		} else if a.Stack.Model != "" {
			meta = append(meta, clean(a.Stack.Model))
		}
		if a.External {
			meta = append(meta, "external")
		}
		if len(meta) > 0 {
			head.add(st.dim, "  "+strings.Join(meta, " "))
		}
		word := m.word
		if a.Turns > 1 {
			word += " · turn " + strconv.Itoa(a.Turns)
		}
		cost := agentCost(ags, i)
		right := word
		if cost != "" {
			right += "  " + cost
		}
		// the state and the cost stand at the right of the row, but no further than a row a person reads at once
		gap := min(width, maxTreeRow) - head.w - cell.StringWidth(right)
		switch {
		case gap >= 2:
			head.space(gap).add(m.style, word)
			if cost != "" {
				head.add(st.dim, "  "+cost)
			}
		case width-head.w >= 4:
			head.add(cell.Style{}, "  ").add(m.style, word)
		}
		out = append(out, fitWith(head.line(), width, ascii))

		detail := agentDetail(a)
		var sub row
		sub.add(st.faint, cont)
		indent := cell.StringWidth(cont) + 2
		sub.space(2)
		if a.Merge != nil {
			mt, ms := mergeText(a.Merge), st.good
			if !a.Merge.Clean() {
				ms = st.warn
			}
			sub.add(ms, mt)
			if detail != "" {
				sub.add(st.dim, "  "+detail)
			}
		} else if detail != "" {
			sub.add(st.dim, detail)
		}
		if sub.w > indent {
			out = append(out, fitWith(sub.line(), width, ascii))
		}
	}
	return out, at
}

// agentCost is what the agent at index i of ags (in tree order) cost itself, and, when it has children that cost something, what it
// and every agent below it cost together, labelled: "$0.10 · $0.42 with children". The web page's Agents tab and cards say the same.
// "" when nothing was spent.
func agentCost(ags []state.Agent, i int) string {
	own := ags[i].Spend()
	all := own
	for j := i + 1; j < len(ags) && ags[j].Depth > ags[i].Depth; j++ {
		sp := ags[j].Spend()
		all.Billed, all.List, all.Plan = all.Billed+sp.Billed, all.List+sp.List, all.Plan || sp.Plan
	}
	if all.Shown() <= 0 {
		return ""
	}
	out := widget.Spend(own.Shown(), own.Plan)
	if all.Shown() > own.Shown() {
		out += " · " + widget.Spend(all.Shown(), all.Plan) + " with children"
	}
	return out
}

// maxTreeRow is the widest the first line of an agent's entry is laid out at: on a wide terminal its state and cost stay near its name.
const maxTreeRow = 96

// agentDetail is the second line of an agent's entry: what it does now, else what its last turn came to, else what it was asked.
func agentDetail(a state.Agent) string {
	switch {
	case a.State == state.TreeFailed && a.Error != "":
		return clean(a.Error)
	case a.Line != "":
		return clean(a.Line)
	case a.Report != "":
		return clean(a.Report)
	}
	return clean(a.Prompt)
}

// mergeText says what came of the merge of an agent's worktree.
func mergeText(m *state.AgentMerge) string {
	switch {
	case m.Error != "":
		return "merge failed"
	case m.Conflicted > 0:
		return "merged " + strconv.Itoa(m.Files) + ", " + count(m.Conflicted, "conflict", "conflicts")
	}
	return "merged " + count(m.Files, "file", "files")
}

// treeLead is the branch drawing in front of the agent at index i (its first line) and in front of its second line: the rails of
// the agents above it that have siblings still to come, and its own branch.
func treeLead(ags []state.Agent, i int, ascii bool) (lead, cont string) {
	a := ags[i]
	if a.Depth <= 0 {
		return "", ""
	}
	rail, tee, elbow, blank := "│  ", "├─ ", "└─ ", "   "
	if ascii {
		rail, tee, elbow = "|  ", "|- ", "`- "
	}
	var b strings.Builder
	// for each depth above the agent's own: is there a later agent at that depth before the tree goes shallower?
	for d := 1; d < a.Depth; d++ {
		if moreAt(ags, i, d) {
			b.WriteString(rail)
		} else {
			b.WriteString(blank)
		}
	}
	prefix := b.String()
	if moreAt(ags, i, a.Depth) {
		return prefix + tee, prefix + rail
	}
	return prefix + elbow, prefix + blank
}

// moreAt reports whether an agent after index i sits at depth d before the tree comes back above d: a sibling still to come at
// that depth, whose rail runs past i.
func moreAt(ags []state.Agent, i, d int) bool {
	for j := i + 1; j < len(ags); j++ {
		switch {
		case ags[j].Depth < d:
			return false
		case ags[j].Depth == d:
			return true
		}
	}
	return false
}

// fitWith cuts a line to w cells, with an ellipsis when something was cut, and in ASCII replaces what is not ASCII.
func fitWith(l cell.Line, w int, ascii bool) cell.Line {
	if l = fit(l, w); ascii {
		return asciiLine(l)
	}
	return l
}

// agentsSummary is the head of the page: how many agents work, wait, finished or failed, and what they cost together.
func agentsSummary(sn *state.Snapshot) string {
	c := sn.Tree()
	if c.Total == 0 {
		return "no child agents yet: the main agent starts them with its agent tool"
	}
	var parts []string
	parts = append(parts, count(c.Total, "child agent", "child agents"))
	if c.Running > 0 {
		parts = append(parts, strconv.Itoa(c.Running)+" working")
	}
	if c.Queued > 0 {
		parts = append(parts, strconv.Itoa(c.Queued)+" queued")
	}
	if c.Idle > 0 {
		parts = append(parts, strconv.Itoa(c.Idle)+" idle")
	}
	if c.Failed > 0 {
		parts = append(parts, strconv.Itoa(c.Failed)+" failed")
	}
	if c.Cancelled > 0 {
		parts = append(parts, strconv.Itoa(c.Cancelled)+" cancelled")
	}
	if c.Closed > 0 {
		parts = append(parts, strconv.Itoa(c.Closed)+" closed")
	}
	return strings.Join(parts, " · ")
}
