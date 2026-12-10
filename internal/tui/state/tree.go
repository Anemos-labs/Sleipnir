package state

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
)

// The event types of the agent tree (internal/tree tree.go) that internal/events does not name. agent.spawn and agent.state are
// events.TypeAgentSpawn and events.TypeAgentState.
const (
	// TypeAgentMerge is a child's worktree merged into its parent's directory: {id, applied, conflicts, into}, or {id, error}.
	TypeAgentMerge = "agent.merge"
	// TypeAgentWorktree is a child's worktree made: {id, dir, base}.
	TypeAgentWorktree = "agent.worktree"
	// TypeAgentNarrate is the narration reminder an agent's loop gave it in older releases; a log that holds one shows nothing for it.
	TypeAgentNarrate = "agent.narrate"
)

// TreeState is an agent's life in the agent tree, as agent.state says it (internal/tree: the States of a node).
type TreeState string

// The states of a tree agent. Queued waits for a free slot under the session's caps; Running has a turn running; Idle finished its
// last turn and may be sent another; Failed's last turn failed (it may be sent another); Cancelled was stopped by its parent;
// Closed is gone.
const (
	TreeQueued    TreeState = "queued"
	TreeRunning   TreeState = "running"
	TreeIdle      TreeState = "idle"
	TreeFailed    TreeState = "failed"
	TreeCancelled TreeState = "cancelled"
	TreeClosed    TreeState = "closed"
)

// Working reports whether the state is one of an agent that has work in hand: queued or running.
func (s TreeState) Working() bool { return s == TreeQueued || s == TreeRunning }

// AgentMerge is what agent.merge said about a child's worktree: the files that were applied to its parent's directory, the ones that
// conflicted (left for the parent to resolve), whose directory it went into, or the error that kept the merge from happening.
type AgentMerge struct {
	Seq       uint64    `json:"seq"`
	T         time.Time `json:"t,omitzero"`
	Into      string    `json:"into,omitempty"`
	Applied   []string  `json:"applied,omitempty"` // at most MaxFiles, the producer's own "…" included
	Conflicts []string  `json:"conflicts,omitempty"`
	Error     string    `json:"error,omitempty"`
	// Files and Conflicted count the lists as the producer sent them, before MaxFiles cut them.
	Files      int `json:"files,omitempty"`
	Conflicted int `json:"conflicted,omitempty"`
}

// Clean reports whether the merge applied without a conflict or an error.
func (m *AgentMerge) Clean() bool { return m != nil && m.Error == "" && m.Conflicted == 0 }

// treeID is the id an agent.* event of the tree is about: its payload's "id", else the event's agent.
func treeID(id string, e events.Event) string { return firstOf(id, e.Agent) }

// onSpawn is agent.spawn (internal/tree Spawn): a child agent was created by its parent. It is queued until a slot is free.
func (s *State) onSpawn(e events.Event, t time.Time) {
	var p struct {
		ID        string `json:"id"`
		Parent    string `json:"parent"`
		Name      string `json:"name"`
		Work      string `json:"work"`
		Model     string `json:"model"`
		Depth     int    `json:"depth"`
		Isolation string `json:"isolation"`
		External  bool   `json:"external"`
		Brief     string `json:"brief"`
		Prompt    string `json:"prompt"`
		// A log of an older release names the parent "by" and gives a role instead of a kind of work.
		By   string `json:"by"`
		Role string `json:"role"`
	}
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	id := treeID(p.ID, e)
	a := s.agent(id, t)
	if a == nil {
		if nonAgents[clip(id, textID)] {
			s.bad()
		}
		return
	}
	if parent := clip(firstOf(p.Parent, p.By), textID); parent != "" && parent != a.ID {
		a.Parent = parent
	}
	a.Name = firstOf(clean(p.Name, textID), a.Name)
	a.Work = firstOf(clip(firstOf(p.Work, p.Role), textID), a.Work)
	a.Model = firstOf(clip(p.Model, textID), a.Model)
	a.Depth = min(max(p.Depth, 0), smallCount)
	a.Isolation = firstOf(clip(p.Isolation, textID), a.Isolation)
	a.External = a.External || p.External
	a.Brief, a.Prompt = clean(p.Brief, textLong), clean(p.Prompt, textLong)
	a.Spawned, a.SpawnSeq = t, e.Seq
	if a.Parent != "" {
		// A child waits for its first turn. A start record without a parent is the main agent's own (logs of an older release
		// wrote one): the main agent is never queued in the tree.
		a.State = TreeQueued
	}
	if a.Line == "" {
		a.Line = a.Prompt
	}
	if a.run != runThinking {
		a.run = runStarting
	}
	a.active(t)
	a.refresh()
	what := firstOf(a.Work, "agent")
	if a.Model != "" {
		what += ", " + a.Model
	}
	text := "started " + a.ID + " (" + what + ")"
	if a.Parent != "" && a.Parent != "main" {
		text += " for " + a.Parent
	}
	s.line(e.Seq, t, a.ID, FeedSpawn, GlyphSpawn, text, a.Prompt)
}

// onAgentState is agent.state (internal/tree): a tree agent's state changed. A turn starts (running, with its number), ends (idle,
// failed or cancelled, with the stop reason, the report, the cost so far and any error), waits for a slot (queued) or the agent is
// closed. A log of an older release writes agent.state with a harness line and no tree state; that line is kept.
func (s *State) onAgentState(e events.Event, t time.Time) {
	var p struct {
		ID      string  `json:"id"`
		State   string  `json:"state"`
		Turn    int     `json:"turn"`
		Stop    string  `json:"stop"`
		Report  string  `json:"report"`
		CostUSD float64 `json:"cost_usd"`
		Error   string  `json:"error"`
		Line    string  `json:"line"`
	}
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	a := s.agent(treeID(p.ID, e), t)
	if a == nil {
		return
	}
	if l := clean(p.Line, textShort); l != "" {
		a.Line = l
	}
	a.reported = max(a.reported, usd(p.CostUSD))
	state := TreeState(clip(p.State, textID))
	switch state {
	case TreeQueued:
		a.State = state
		if a.run != runThinking {
			a.run = runStarting
		}
		a.refresh()
	case TreeRunning:
		a.State = state
		a.Turns = max(a.Turns, clampInt(p.Turn))
		a.Stop, a.Error = "", ""
		if a.run == runIdle || a.run == runDone || a.run == runError {
			a.run = runStarting
		}
		a.refresh()
	case TreeIdle, TreeFailed, TreeCancelled:
		a.State = state
		a.Turns = max(a.Turns, clampInt(p.Turn))
		a.Stop, a.Error = clip(p.Stop, textID), clean(p.Error, textLong)
		if r := clean(p.Report, textLong); r != "" || state == TreeIdle {
			a.Report = r
		}
		end := runIdle
		if state == TreeFailed {
			end = runError
		}
		s.endRun(a, stopped(end, a.run), t)
		s.turnLine(e, t, a)
	case TreeClosed:
		a.State = state
		s.endRun(a, runDone, t)
		s.line(e.Seq, t, a.ID, FeedEnd, GlyphEnd, a.ID+" was closed", "")
	default:
		// An older release's harness states: running, waiting, idle, done, failed.
		switch p.State {
		case "waiting":
			if a.run == runIdle || a.run == runDone || a.run == runError {
				a.run = runStarting
			}
			a.refresh()
		case "done":
			s.endRun(a, runDone, t)
		}
	}
	a.active(t)
}

// stopped is the run state of an agent whose run ended as end: as end says, unless it had ended for good already (a cancel that
// arrives after a close, or after a failure, does not bring the agent back).
func stopped(end, was runState) runState {
	if was == runDone || was == runError {
		return was
	}
	return end
}

// turnLine writes the feed line of a finished turn and sets the agent's line to what the turn came to.
func (s *State) turnLine(e events.Event, t time.Time, a *agentState) {
	var glyph, text, detail string
	switch a.State {
	case TreeFailed:
		glyph, text, detail = GlyphFail, a.ID+" failed", a.Error
		a.Line = firstOf(a.Error, a.Line)
	case TreeCancelled:
		glyph, text = GlyphEnd, a.ID+" was cancelled"
	default:
		glyph, text, detail = GlyphOK, a.ID+" finished", a.Report
		if a.Report != "" {
			a.Line = a.Report
		}
	}
	if a.Turns > 1 {
		text += " (turn " + strconv.Itoa(a.Turns) + ")"
	}
	s.line(e.Seq, t, a.ID, FeedEnd, glyph, text, detail)
}

// onAgentMerge is agent.merge (internal/tree mergeNode): a child's worktree was merged into its parent's directory, or could not be.
func (s *State) onAgentMerge(e events.Event, t time.Time) {
	var p struct {
		ID        string   `json:"id"`
		Applied   []string `json:"applied"`
		Conflicts []string `json:"conflicts"`
		Into      string   `json:"into"`
		Error     string   `json:"error"`
	}
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	a := s.agent(treeID(p.ID, e), t)
	if a == nil {
		return
	}
	m := &AgentMerge{Seq: e.Seq, T: t, Into: clip(firstOf(p.Into, a.Parent), textID), Applied: clipList(p.Applied, MaxFiles, textPath),
		Conflicts: clipList(p.Conflicts, MaxFiles, textPath), Error: clean(p.Error, textLong), Files: min(len(p.Applied), smallCount),
		Conflicted: min(len(p.Conflicts), smallCount)}
	a.Merge = m
	a.active(t)
	into := firstOf(m.Into, "its parent")
	switch {
	case m.Error != "":
		s.line(e.Seq, t, a.ID, FeedMerge, GlyphFail, a.ID+"'s changes could not be merged into "+into, m.Error)
	case m.Conflicted > 0:
		s.line(e.Seq, t, a.ID, FeedMerge, GlyphWarn, a.ID+"'s merge into "+into+" left "+count(m.Conflicted, "conflict"),
			strings.Join(m.Conflicts, ", "))
	default:
		s.line(e.Seq, t, a.ID, FeedMerge, GlyphMerge, "merged "+count(m.Files, "file")+" of "+a.ID+" into "+into, strings.Join(m.Applied, ", "))
	}
}

// count is "1 file", "3 files".
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// onAgentWorktree is agent.worktree: a child's worktree was made.
func (s *State) onAgentWorktree(e events.Event, t time.Time) {
	var p struct {
		ID   string `json:"id"`
		Dir  string `json:"dir"`
		Base string `json:"base"`
	}
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	if a := s.agent(treeID(p.ID, e), t); a != nil {
		a.Worktree, a.Base = clip(p.Dir, textPath), clip(p.Base, textID)
		a.active(t)
	}
}

// sortedAgents returns the agents in tree order: every root (the main agent first, then any other agent without a known parent,
// by id) followed depth-first by its children, siblings in the order they were spawned. An agent whose parent is not tracked
// (evicted, or never introduced) is a root. A cycle in the parents, which no producer writes, cannot hide an agent: every agent
// is listed exactly once.
func (s *State) sortedAgents() []*agentState {
	kids := map[string][]*agentState{}
	var roots []*agentState
	for _, a := range s.agents {
		if p := s.agents[a.Parent]; a.Parent != "" && p != nil && p != a {
			kids[a.Parent] = append(kids[a.Parent], a)
		} else {
			roots = append(roots, a)
		}
	}
	sort.Slice(roots, func(i, j int) bool { return rootLess(roots[i], roots[j]) })
	for _, k := range kids {
		sort.Slice(k, func(i, j int) bool { return siblingLess(k[i], k[j]) })
	}
	out := make([]*agentState, 0, len(s.agents))
	seen := make(map[*agentState]bool, len(s.agents))
	var walk func(a *agentState)
	walk = func(a *agentState) {
		if seen[a] {
			return
		}
		seen[a] = true
		out = append(out, a)
		for _, c := range kids[a.ID] {
			walk(c)
		}
	}
	for _, r := range roots {
		walk(r)
	}
	if len(out) < len(s.agents) { // a cycle: the rest by id
		var rest []*agentState
		for _, a := range s.agents {
			if !seen[a] {
				rest = append(rest, a)
			}
		}
		sort.Slice(rest, func(i, j int) bool { return idLess(rest[i].ID, rest[j].ID) })
		for _, a := range rest {
			walk(a)
		}
	}
	return out
}

// rootLess orders the roots of the tree: the main agent (never spawned) first, then by spawn order, then by id.
func rootLess(a, b *agentState) bool {
	if (a.SpawnSeq == 0) != (b.SpawnSeq == 0) {
		return a.SpawnSeq == 0
	}
	return siblingLess(a, b)
}

// siblingLess orders siblings by the seq of their agent.spawn, then by id (digits compare as numbers: be-2 before be-10).
func siblingLess(a, b *agentState) bool {
	if a.SpawnSeq != b.SpawnSeq {
		return a.SpawnSeq < b.SpawnSeq
	}
	return idLess(a.ID, b.ID)
}

// treeDepths gives every agent its depth in tree order: its parent's plus one, 0 for a root. agent.spawn carries the depth too;
// the one computed here is what the display indents by, so that an evicted parent cannot leave a child indented under nothing.
func treeDepths(ags []*agentState) map[string]int {
	d := make(map[string]int, len(ags))
	for _, a := range ags {
		if pd, ok := d[a.Parent]; ok && a.Parent != "" && a.Parent != a.ID {
			d[a.ID] = pd + 1
		} else {
			d[a.ID] = 0
		}
	}
	return d
}
