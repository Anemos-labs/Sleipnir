package inspect

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
)

// Event types the agent tree writes (internal/tree): a child's worktree was made, and a child's changes were merged
// into its parent's directory. The tree's spawn and state events are events.TypeAgentSpawn and events.TypeAgentState.
const (
	typeAgentWorktree = "agent.worktree"
	typeAgentMerge    = "agent.merge"
)

const (
	maxSpawns = 4000
	maxMerges = 300
)

// treeState accumulates the agent tree (spawns, worktrees, merges) and the request concurrency of all agents.
type treeState struct {
	spawns    []SpawnView
	nSpawns   int
	worktrees int
	merges    []MergeView
	nMerged   int
	conflicts int
	minutes   map[int64]*minuteBucket

	inflight     int
	peakInflight int
	errKinds     map[string]int
	retries      int
	rateLimited  int
	requests     int
}

// newTreeState allocates the per-minute and error indexes.
func newTreeState() treeState {
	return treeState{minutes: map[int64]*minuteBucket{}, errKinds: map[string]int{}}
}

// minute returns or creates the mutable aggregation bucket for a timestamp's Unix minute.
func (w *treeState) minute(ts time.Time) *minuteBucket {
	k := ts.Unix() / 60
	m := w.minutes[k]
	if m == nil {
		m = &minuteBucket{}
		w.minutes[k] = m
	}
	return m
}

// oneLine collapses whitespace and cuts to n runes: log strings are shown in
// single-line cells and must never be able to break the layout.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if n > 0 && len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// firstNonEmpty returns the earliest nonempty argument or empty when all are empty.
func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

// capStrings copies at most n entries into bounded single-line display strings; n must be
// nonnegative.
func capStrings(in []string, n int) []string {
	if len(in) > n {
		in = in[:n]
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = oneLine(s, 120)
	}
	return out
}

// onSpawn records a child agent the tree started: who started it, for what kind of work, on which model and how isolated.
func (s *Session) onSpawn(raw json.RawMessage, ts time.Time) {
	var p struct{ ID, Parent, Name, Work, Model, Isolation string }
	if json.Unmarshal(raw, &p) != nil || p.ID == "" {
		s.badPay++
		return
	}
	a := s.agentFor(p.ID, ts)
	if a == nil {
		return
	}
	a.spawned = ts
	a.parent, a.name, a.work = oneLine(p.Parent, 80), oneLine(p.Name, 60), oneLine(p.Work, 24)
	a.model = firstNonEmpty(p.Model, a.model)
	s.noteModel(p.Model)
	w := &s.tree
	w.nSpawns++
	w.minute(ts).spawns++
	w.spawns = append(w.spawns, SpawnView{T: ts, ID: p.ID, Name: a.name, Work: a.work, Parent: a.parent, Model: p.Model, Isolation: oneLine(p.Isolation, 24)})
	if len(w.spawns) > maxSpawns {
		w.spawns = w.spawns[len(w.spawns)-maxSpawns:]
	}
}

// onAgentState follows a child's state in the tree: queued and running are live, idle, failed and cancelled end a turn,
// closed ends the child. The line of an older log's state event is shown as the agent's activity.
func (s *Session) onAgentState(ev *events.Event, ts time.Time) {
	var p struct{ ID, State, Line string }
	_ = json.Unmarshal(ev.Data, &p)
	a := s.agentFor(firstNonEmpty(p.ID, ev.Agent), ts)
	if a == nil {
		return
	}
	if p.Line != "" {
		a.line = oneLine(p.Line, 160)
	}
	switch p.State {
	case "idle", "failed", "cancelled", "closed", "done":
		a.ended, a.endState, a.line = true, p.State, ""
	case "running", "queued", "waiting":
		a.ended, a.endState = false, ""
	}
}

// onWorktree counts a child's worktree.
func (s *Session) onWorktree(ev *events.Event, ts time.Time) {
	s.tree.worktrees++
	s.agentFor(ev.Agent, ts)
}

// onMerge records a merge of a child's changes into its parent's directory: the files applied, or the files that
// conflicted (nothing applied), or the error that stopped it.
func (s *Session) onMerge(ev *events.Event, ts time.Time) {
	var p struct {
		ID                 string
		Into               string
		Applied, Conflicts []string
		Error              string
	}
	if json.Unmarshal(ev.Data, &p) != nil {
		s.badPay++
		return
	}
	id := firstNonEmpty(p.ID, ev.Agent)
	s.agentFor(id, ts)
	w := &s.tree
	switch {
	case len(p.Conflicts) > 0:
		w.conflicts++
	case len(p.Applied) > 0:
		w.nMerged++
		w.minute(ts).merges++
	}
	w.merges = append(w.merges, MergeView{T: ts, Agent: oneLine(id, 80), Into: oneLine(p.Into, 80),
		Applied: capStrings(p.Applied, 50), Conflicts: capStrings(p.Conflicts, 50), Error: oneLine(p.Error, 240)})
	if len(w.merges) > maxMerges {
		w.merges = w.merges[len(w.merges)-maxMerges:]
	}
}
