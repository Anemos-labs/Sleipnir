package state

import (
	"time"
)

// Snapshot is an immutable copy of a State: what a renderer goroutine draws one frame from. It shares no memory with the State
// it came from, so the State can go on folding events while the frame is drawn; it is immutable by convention, and its slices
// are not to be modified by the caller (several renderers may hold the same Snapshot).
type Snapshot struct {
	// Seq is the highest event seq applied; Clock the latest event time; First the earliest; Now the moment the snapshot was
	// made for (SnapshotAt), which is Clock for Snapshot. Figures that depend on time (the requests per minute, the TTL clocks)
	// are as of Now.
	Seq   uint64    `json:"seq"`
	Clock time.Time `json:"clock,omitzero"`
	First time.Time `json:"first,omitzero"`
	Now   time.Time `json:"now,omitzero"`

	Session Session `json:"session"`
	// Agents is the agent tree in display order: the main agent first, each agent followed by its children (depth-first, siblings in
	// the order they were started). Agent.Depth is the depth in this order, which is what a tree view indents by.
	Agents []Agent     `json:"agents,omitempty"`
	Totals Totals      `json:"totals"`
	Models []ModelInfo `json:"models,omitempty"`

	Governor Governor `json:"governor"`
	Perms    Perms    `json:"perms"`

	Feed []FeedLine `json:"feed,omitempty"`
	// TTL has one entry per prefix and per agent that has been read or written; Prefixes groups the agents that share one
	// prefix_key, the most ridden first.
	TTL      []TTLEntry `json:"ttl,omitempty"`
	Prefixes []Prefix   `json:"prefixes,omitempty"`
	// Anomalies is the session-wide ring of cache anomalies, oldest first.
	Anomalies []Anomaly `json:"anomalies,omitempty"`
	// Goal is the standing goal as the log last described it (nil: none was recorded); Checkpoints the last CheckpointLog
	// checkpoints of the project's files.
	Goal        *Goal        `json:"goal,omitempty"`
	Checkpoints []Checkpoint `json:"checkpoints,omitempty"`
	Stats       Stats        `json:"stats"`
}

// Snapshot copies the State as of its own clock, the time of the latest event.
func (s *State) Snapshot() *Snapshot { return s.SnapshotAt(time.Time{}) }

// SnapshotAt copies the State as of now. now matters only for what depends on time: the requests per minute. It is never taken to be earlier than the State's
// clock: an event that has been applied is not hidden. The zero time means the clock.
func (s *State) SnapshotAt(now time.Time) *Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if now.Before(s.clock) {
		now = s.clock
	}
	ags := s.sortedAgents()
	snap := &Snapshot{
		Seq: s.lastSeq, Clock: s.clock, First: s.first, Now: now,
		Session: s.sess, Totals: s.totals, Models: s.sortedModels(),
		Governor: s.govSnapshot(now), Perms: s.permSnapshot(), Feed: s.feed.slice(),
		TTL: s.ttlEntries(), Prefixes: s.sortedPrefixes(), Anomalies: s.anoms.slice(), Stats: s.stats,
		Goal: s.goalSnapshot(), Checkpoints: s.checkpointsSnapshot(),
	}
	snap.Stats.LastSeq = s.lastSeq
	snap.Stats.UnknownTypes = cloneCounts(s.stats.UnknownTypes)
	depths := treeDepths(ags)
	snap.Agents = make([]Agent, 0, len(ags))
	for _, a := range ags {
		snap.Agents = append(snap.Agents, a.view(depths[a.ID]))
	}
	return snap
}

// cloneCounts returns an independent count map or nil for an empty map.
func cloneCounts(m map[string]int) map[string]int {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// lite copies an agent out at a depth, without its histories: the prompt stack's slices and the Hits, Compacts and Anomalies
// are the State's own, to be replaced or emptied by the caller.
func (a *agentState) lite(depth int) Agent {
	v := a.Agent
	v.Depth = depth
	v.CostUSD = max(v.CostUSD, a.reported)
	if a.Merge != nil {
		m := *a.Merge
		m.Applied, m.Conflicts = copyOf(m.Applied), copyOf(m.Conflicts)
		v.Merge = &m
	}
	return v
}

// view copies an agent out at its depth in the tree: every slice is its own.
func (a *agentState) view(depth int) Agent {
	v := a.lite(depth)
	st := &v.Stack
	st.Sections = copyOf(a.Stack.Sections)
	st.Breakpoints = copyOf(a.Stack.Breakpoints)
	st.SystemHashes = copyOf(a.Stack.SystemHashes)
	n := a.hits.len()
	v.Hits = Hits{First: a.hitIdx - n, Ratios: a.hits.slice(), Marks: a.marks.slice()}
	v.Compacts = a.compacts.slice()
	v.Anomalies = a.anoms.slice()
	return v
}

// copyOf returns an independent shallow slice copy or nil for empty input.
func copyOf[T any](in []T) []T {
	if len(in) == 0 {
		return nil
	}
	return append([]T(nil), in...)
}

// govSnapshot copies governor counters and computes the request rate at now.
func (s *State) govSnapshot(now time.Time) Governor {
	g := &s.gov
	return Governor{Episodes: g.episodes, RatePerMin: g.rate, PauseUntil: g.pauseUntil, LastAt: g.lastAt, Inflight: g.inflight, Queued: g.queued,
		RPM: g.rpm(now), RateLimited: g.rateLimited, Retries: g.retries}
}

func (s *State) permSnapshot() Perms {
	p := &s.perms
	out := Perms{Recent: p.recent.slice(), Asked: p.asked, Allowed: p.allowed, Denied: p.denied, ByUser: p.byUser, ByNoOne: p.byNoOne,
		ByPolicy: p.byPolicy, Canceled: p.canceled, Abandoned: p.abandoned}
	for _, q := range p.pending {
		out.Pending = append(out.Pending, q.detach())
	}
	for i := range out.Recent {
		out.Recent[i].Ask = out.Recent[i].Ask.detach()
	}
	return out
}

// ---- accessors on the State --------------------------------------------------------------------------------------------

// Agents returns a copy of the agents in tree order (see Snapshot.Agents).
func (s *State) Agents() []Agent { return s.Snapshot().Agents }

// Main is the id of the agent the stack bar shows by default: see Snapshot.Main.
func (s *State) Main() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if ags := s.sortedAgents(); len(ags) > 0 {
		return ags[0].ID
	}
	return ""
}

// Stats returns the counters of what the State did with the events it was given.
func (s *State) Stats() Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.stats
	st.LastSeq = s.lastSeq
	st.UnknownTypes = cloneCounts(s.stats.UnknownTypes)
	return st
}

// Clock is the time of the latest event applied (the zero time before the first).
func (s *State) Clock() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.clock
}

// LastSeq is the highest seq applied.
func (s *State) LastSeq() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastSeq
}

// TTLRemaining is how long each cached prefix has left at now: the prefixes that every rider reads, then the agents' own prompts.
// An entry whose events did not say how long the provider keeps it is flagged (TTLEntry.Default) and uses the default of five
// minutes; the list has no entry for a prefix that has not been read or written.
func (s *State) TTLRemaining(now time.Time) []TTLStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return statuses(s.ttlEntries(), now)
}

func statuses(es []TTLEntry, now time.Time) []TTLStatus {
	out := make([]TTLStatus, len(es))
	for i, e := range es {
		rem := e.Remaining(now)
		st := TTLStatus{TTLEntry: e, Remaining: rem, Cold: rem <= 0}
		if e.TTLSeconds > 0 {
			st.Frac = float64(rem) / float64(time.Duration(e.TTLSeconds)*time.Second)
		}
		out[i] = st
	}
	return out
}

// ---- accessors on the Snapshot -----------------------------------------------------------------------------------------

// TTLRemaining is State.TTLRemaining for the snapshot's entries.
func (sn *Snapshot) TTLRemaining(now time.Time) []TTLStatus { return statuses(sn.TTL, now) }

// Agent returns the agent with the id.
func (sn *Snapshot) Agent(id string) (Agent, bool) {
	for _, a := range sn.Agents {
		if a.ID == id {
			return a, true
		}
	}
	return Agent{}, false
}

// Main is the id of the agent the stack bar shows by default: the first of the tree, which is the main agent (the one that was
// never spawned), else the earliest spawned root. It is "" when there are no agents.
func (sn *Snapshot) Main() string {
	if len(sn.Agents) > 0 {
		return sn.Agents[0].ID
	}
	return ""
}

// Children returns the agents id started, in the order they were started.
func (sn *Snapshot) Children(id string) []Agent {
	var out []Agent
	for _, a := range sn.Agents {
		if a.Parent == id && a.ID != id {
			out = append(out, a)
		}
	}
	return out
}

// TreeCounts counts the child agents of the session (every agent that was spawned) by what they are doing: Working are queued or
// running, Failed's last turn failed, and Total is all of them, closed ones included.
type TreeCounts struct {
	Total, Working, Queued, Running, Idle, Failed, Cancelled, Closed int
}

// Tree counts the child agents of the snapshot (see TreeCounts).
func (sn *Snapshot) Tree() TreeCounts {
	var c TreeCounts
	for _, a := range sn.Agents {
		if a.SpawnSeq == 0 && a.State == "" {
			continue // the main agent, or an agent the tree does not manage
		}
		c.Total++
		switch a.State {
		case TreeQueued:
			c.Queued++
		case TreeRunning:
			c.Running++
		case TreeIdle:
			c.Idle++
		case TreeFailed:
			c.Failed++
		case TreeCancelled:
			c.Cancelled++
		case TreeClosed:
			c.Closed++
		}
	}
	c.Working = c.Queued + c.Running
	return c
}

// Resolve is the agent the UI focuses: focus when it names an agent of the snapshot, else Main. A focus on an agent that has
// been evicted, or that never existed, falls back to the main agent instead of to nothing.
func (sn *Snapshot) Resolve(focus string) string {
	if _, ok := sn.Agent(focus); ok && focus != "" {
		return focus
	}
	return sn.Main()
}

// Focused returns the focused agent: Resolve(focus), as an Agent.
func (sn *Snapshot) Focused(focus string) (Agent, bool) { return sn.Agent(sn.Resolve(focus)) }

// Cycle returns the agent delta places after focus in tree order (before it for a negative delta), wrapping round. A focus that is not an agent starts from the main agent. It is "" when there are no agents.
func (sn *Snapshot) Cycle(focus string, delta int) string {
	var ids []string
	at := -1
	cur := sn.Resolve(focus)
	for _, a := range sn.Agents {
		if a.ID == cur {
			at = len(ids)
		}
		ids = append(ids, a.ID)
	}
	if len(ids) == 0 {
		return ""
	}
	if at < 0 {
		at = 0
	}
	n := len(ids)
	return ids[((at+delta)%n+n)%n]
}

// CacheHistory returns the hit-ratio history and markers of an agent, for a sparkline; the zero Hits when there is no such agent.
func (sn *Snapshot) CacheHistory(id string) Hits {
	a, _ := sn.Agent(id)
	return a.Hits
}

// ModelOf is what the snapshot knows about the model an agent runs: the model of its latest request, else the one it was spawned
// with, else the session's. ok is false when none of them is a model the snapshot has heard of.
func (sn *Snapshot) ModelOf(a Agent) (ModelInfo, bool) {
	for _, id := range []string{a.Stack.Model, a.Model, sn.Session.Model} {
		if id == "" {
			continue
		}
		for _, m := range sn.Models {
			if m.ID == id {
				return m, true
			}
		}
	}
	return ModelInfo{}, false
}

// ContextFill is how full the agent's context window was at its latest answered request: the tokens of that prompt over the
// window of its model, from 0 to 1 (a prompt over the window counts as 1). ok is false when there is no answered request yet or
// the window is not known (the events did not say and the price table does not have the model).
func (sn *Snapshot) ContextFill(a Agent) (fill float64, ok bool) {
	m, found := sn.ModelOf(a)
	if !found || m.ContextTokens <= 0 || a.Stack.Prompt <= 0 {
		return 0, false
	}
	return min(float64(a.Stack.Prompt)/float64(m.ContextTokens), 1), true
}

// Elapsed is how long the session has been running at now: since session.start, else since the first event.
func (sn *Snapshot) Elapsed(now time.Time) time.Duration {
	from := sn.Session.Started
	if from.IsZero() {
		from = sn.First
	}
	if from.IsZero() || now.Before(from) {
		return 0
	}
	return now.Sub(from)
}
