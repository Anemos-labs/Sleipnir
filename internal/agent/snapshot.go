package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// snapshotVersion is the format of Snapshot. A snapshot of another version is
// refused rather than guessed at.
const snapshotVersion = 1

// Snapshot is what a later process needs to resume this agent: its thread, notes
// and spine, and the counters that keep request ids and cost totals continuous.
// It is written as a blob at the end of every Run, after every compaction commit,
// before requests when SnapshotEachStep is set, and otherwise between a turn's tool
// batches (midTurnSnapshotDue): after the first batch of an agent that has none,
// then at most once a minute, so a process killed mid-turn resumes from the work
// done. An agent.snapshot event references each distinct snapshot.
//
// The cached prefix is not part of it. A resumed agent renders the shared layers
// from the project as it is now, which may differ from the session's, so
// Restore is a declared rebase: thinking blocks bound to the old prefix are
// stripped where the route binds them, and the first request re-writes the
// prefix once. The file-read state is not kept either: after a resume an edit
// needs the file to be read again, which is what the staleness check exists to
// guarantee.
type Snapshot struct {
	Version     int         `json:"version"`
	Agent       string      `json:"agent"`
	Role        string      `json:"role"`
	Model       string      `json:"model"`
	Renderer    string      `json:"renderer"`
	Turns       []core.Turn `json:"turns"`
	NextTurn    core.TurnID `json:"next_turn"`
	ThreadEpoch uint64      `json:"thread_epoch"`
	Spine       *LayerState `json:"spine,omitempty"`
	Notes       *LayerState `json:"notes,omitempty"`
	Epoch       uint64      `json:"epoch"`
	Requests    int         `json:"requests"`
	Forks       int         `json:"forks"`
	Compactions int         `json:"compactions"`
	Usage       core.Usage  `json:"usage"`
	CostUSD     float64     `json:"cost_usd"`
	// ListUSD is the API list-price value of the usage a subscription plan covered (Agent.ListUSD), and PlanUsed says there was such
	// usage (Agent.PlanUsage).
	ListUSD  float64 `json:"list_usd,omitempty"`
	PlanUsed bool    `json:"plan_used,omitempty"`
	// PendingRequests have reserved IDs but their usage is not included above.
	PendingRequests []string `json:"pending_requests,omitempty"`
	// blob is the blob LatestSnapshot read it from: the agent restored from it drops it once a newer snapshot replaces it.
	blob core.Hash
}

// LayerState is a layer's content, enough to rebuild it.
type LayerState struct {
	ID       string       `json:"id"`
	Kind     kv.Kind      `json:"kind"`
	Version  uint64       `json:"version"`
	Segments []kv.Segment `json:"segments"`
}

// layerState snapshots a nonempty layer with an independent segment slice, returning nil for empty
// layers.
func layerState(l *kv.Layer) *LayerState {
	if l.Empty() {
		return nil
	}
	return &LayerState{ID: l.ID, Kind: l.Kind, Version: l.Version, Segments: append([]kv.Segment(nil), l.Segments...)}
}

// layer reconstructs a KV layer from persisted state, preserving nil state as a nil layer.
func (s *LayerState) layer() *kv.Layer {
	if s == nil {
		return nil
	}
	return kv.NewLayer(s.ID, s.Kind, s.Version, s.Segments)
}

// EmptySnapshot is the snapshot of an agent that has not run: restored, its conversation is empty.
func EmptySnapshot(id string) Snapshot { return Snapshot{Version: snapshotVersion, Agent: id} }

// Snapshot captures the agent at a quiescent point (between runs, or at a turn
// boundary).
func (a *Agent) Snapshot() Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	th := a.thread.Snapshot()
	return Snapshot{
		Version: snapshotVersion, Agent: a.cfg.ID, Role: a.cfg.Role, Model: a.cfg.Model.ID, Renderer: kv.RendererVersion,
		Turns: th.Turns, NextTurn: th.NextID, ThreadEpoch: th.Epoch,
		Spine: layerState(a.stack.Spine), Notes: layerState(a.stack.Notes),
		Epoch: a.epoch, Requests: a.reqN, Forks: a.forkN, Compactions: a.comp.count,
		Usage: a.usage, CostUSD: a.costUSD, ListUSD: a.listUSD, PlanUsed: a.planUsed,
		PendingRequests: slices.Sorted(maps.Keys(a.pendingRequests)),
	}
}

// Barrier is what Config.Barrier needs: a reader-writer lock (sync.RWMutex).
type Barrier interface {
	RLock()
	RUnlock()
}

// noteRecoverable keeps the agent's current state as its recoverable snapshot,
// when a barrier is configured (savepoints are on). It is called where the
// thread ends in complete tool results or in fresh input: a state from which a
// later process can simply send the next request. It ends the pending batch.
func (a *Agent) noteRecoverable() {
	if a.cfg.Barrier == nil {
		return
	}
	snap := a.Snapshot()
	a.mu.Lock()
	a.recoverable, a.pending = &snap, nil
	a.mu.Unlock()
}

// InterruptedCall is the result a recoverable snapshot gives a call of a batch
// that was still running when the snapshot was taken (a wait for child agents).
const InterruptedCall = "Interrupted: the run stopped while this call was running and was resumed from a savepoint, so " +
	"its result is unknown. Check the state it was about (a child agent, the files) and call it again if you still need it."

// pendingBatch is a batch of calls that cannot write the work tree (reads,
// coordination) while it runs: a savepoint does not wait for it, and the
// recoverable state is then the thread with the results that came back and the
// other calls interrupted.
type pendingBatch struct {
	base    Snapshot // the state with the calls' turn last in the thread
	calls   []core.Block
	results []core.Block
	done    []bool
}

// beginPending marks the start of a batch that cannot write.
func (a *Agent) beginPending(calls []core.Block) {
	base := a.Snapshot()
	a.mu.Lock()
	a.pending = &pendingBatch{base: base, calls: calls, results: make([]core.Block, len(calls)), done: make([]bool, len(calls))}
	a.mu.Unlock()
}

// notePending records that call i of the pending batch returned r.
func (a *Agent) notePending(i int, r core.Block) {
	a.mu.Lock()
	if p := a.pending; p != nil && i < len(p.calls) {
		p.results[i], p.done[i] = r, true
	}
	a.mu.Unlock()
}

// snapshot is the pending batch's recoverable state: its base with a tool
// result turn in which the calls that did not return are interrupted.
func (p *pendingBatch) snapshot() Snapshot {
	s := p.base
	blocks := make([]core.Block, len(p.calls))
	for i, c := range p.calls {
		if p.done[i] {
			blocks[i] = p.results[i]
		} else {
			blocks[i] = core.ToolResult(c.ToolID, true, core.Text(InterruptedCall))
		}
	}
	s.Turns = append(append([]core.Turn(nil), s.Turns...),
		core.Turn{ID: s.NextTurn, Role: core.RoleUser, Origin: core.OriginTool, Blocks: blocks, At: time.Now().UTC()})
	s.NextTurn++
	return s
}

// Recoverable returns the newest snapshot taken at a tool-batch boundary, and
// false before the first one (or without Config.Barrier). While a batch that
// cannot write runs, it is the state with that batch interrupted where it has
// got to.
func (a *Agent) Recoverable() (Snapshot, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pending != nil {
		return a.pending.snapshot(), true
	}
	if a.recoverable == nil {
		return Snapshot{}, false
	}
	return *a.recoverable, true
}

// WriteRecoverable records the recoverable snapshot in the blob store and the
// log (an agent.snapshot event, unless it is the snapshot written last) and
// returns its blob. Without one it writes nothing and returns "".
func (a *Agent) WriteRecoverable() (core.Hash, error) {
	snap, ok := a.Recoverable()
	if !ok {
		return "", nil
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return "", err
	}
	h, err := a.cfg.Blobs.Put(b)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	same := a.lastSnap == h
	a.mu.Unlock()
	if !same {
		if _, err := a.cfg.Events.Emit(a.cfg.ID, events.TypeAgentSnapshot, map[string]any{"blob": h, "turns": len(snap.Turns), "bytes": len(b),
			"requests": snap.Requests, "savepoint": true}); err != nil {
			return "", err
		}
		a.mu.Lock()
		a.lastSnap, a.lastSnapAt = h, time.Now()
		a.mu.Unlock()
	}
	return h, nil
}

// dropSnapshot removes the agent's superseded snapshot blob prev once the log holds the snapshot that replaces it. A resume
// reads only an agent's newest snapshot, and many agents that snapshot every step write gigabytes of old ones. Training logs keep
// every snapshot, and so do savepoints (Barrier), whose resume may go back to an earlier one. The log is flushed first, so a
// crash never leaves it naming a snapshot whose blob is gone. A failure costs disk, never the run.
func (a *Agent) dropSnapshot(prev core.Hash) {
	if prev == "" || a.cfg.TrainingLogs || a.cfg.Barrier != nil {
		return
	}
	rm, ok := a.cfg.Blobs.(interface{ Remove(core.Hash) error })
	if !ok {
		return
	}
	if log, ok := a.cfg.Events.(interface{ Flush() error }); ok {
		if err := log.Flush(); err != nil {
			return
		}
	}
	_ = rm.Remove(prev)
}

// ErrNotEmpty is returned by Restore for an agent that has already run.
var ErrNotEmpty = errors.New("agent: only a fresh agent can be restored")

// Restore brings a snapshot back before the agent's first Run. It is a declared
// rebase (see Snapshot): the epoch advances, thinking that the new prefix voids is
// stripped in the same critical section that installs the thread, and the hot
// notice bookkeeping is re-derived from the restored bytes, which are kept
// verbatim.
func (a *Agent) Restore(s Snapshot) error {
	if s.Version != snapshotVersion {
		return fmt.Errorf("agent: snapshot version %d is not supported (this build reads %d)", s.Version, snapshotVersion)
	}
	if s.Agent != a.cfg.ID {
		return fmt.Errorf("agent: snapshot belongs to %q, not %q", s.Agent, a.cfg.ID)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.reqN != 0 || len(a.thread.Snapshot().Turns) != 0 {
		return ErrNotEmpty
	}
	if err := a.thread.Restore(s.Turns, s.NextTurn, s.ThreadEpoch); err != nil {
		return err
	}
	if sp := s.Spine.layer(); sp != nil {
		a.stack.Spine = sp
	}
	if n := s.Notes.layer(); n != nil {
		a.stack.Notes = n
	}
	a.epoch = s.Epoch + 1
	a.reqN, a.forkN, a.comp.count = s.Requests, s.Forks, s.Compactions
	a.usage, a.costUSD, a.listUSD, a.planUsed = s.Usage, s.CostUSD, s.ListUSD, s.PlanUsed
	a.lastSnap, a.lastSnapAt = s.blob, time.Now()
	a.man = core.ManifestState{} // the next request is encoded in full: a new segment of the log
	if a.cfg.Provider.Profile().ReplayThinking && a.cfg.ApplyPolicy.StripThinking {
		a.thread.Rewrite(func(t core.Turn) (core.Turn, bool) { return kv.StripThinkingTurn(t) })
	}
	a.resyncHotLocked()
	a.emit(events.TypeAgentRestore, map[string]any{
		"turns": len(s.Turns), "requests": s.Requests, "spine": s.Spine != nil, "notes": s.Notes != nil, "model": a.cfg.Model.ID,
	})
	return nil
}

// midTurnSnapshotEvery is how often a long turn saves a snapshot between its tool batches.
const midTurnSnapshotEvery = time.Minute

// midTurnSnapshotDue says whether a turn should save a snapshot before its next request: before the first request when the agent has
// none yet (its first tool batch may change files, and a session killed during it must still be resumable, told what it lacks), then
// at most once a minute. Training logs keep every snapshot, so a rollout saves none here.
func (a *Agent) midTurnSnapshotDue() bool {
	if a.cfg.TrainingLogs {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastSnap == "" || time.Since(a.lastSnapAt) >= midTurnSnapshotEvery
}

// noSnapshot reports whether the agent has saved no snapshot yet.
func (a *Agent) noSnapshot() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastSnap == ""
}

// saveSnapshot records a snapshot in the blob store and the log, unless nothing
// changed since the last one. A failure is reported and never stops the agent: a
// missing snapshot costs a resume, not the work in hand.
func (a *Agent) saveSnapshot() {
	if err := a.writeSnapshot(false); err != nil {
		a.cfg.Sink.Notice(a.cfg.ID, "warn", "snapshot: "+err.Error())
	}
}

// writeSnapshot records a complete conversation boundary. With flush set, the
// disk log must persist it before another model request can lead to tool writes.
func (a *Agent) writeSnapshot(flush bool) error {
	snap := a.Snapshot()
	b, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	// The blob is synced before the log names it and the previous one is removed: after a power loss the newest snapshot the log
	// names is whole, or the log does not name it.
	put := a.cfg.Blobs.Put
	if d, ok := a.cfg.Blobs.(interface {
		PutDurable([]byte) (core.Hash, error)
	}); ok {
		put = d.PutDurable
	}
	h, err := put(b)
	if err != nil {
		return err
	}
	a.mu.Lock()
	prev := a.lastSnap
	a.mu.Unlock()
	if prev != h {
		if _, err := a.cfg.Events.Emit(a.cfg.ID, events.TypeAgentSnapshot, map[string]any{"blob": h, "turns": len(snap.Turns), "bytes": len(b), "requests": snap.Requests}); err != nil {
			return err
		}
		a.mu.Lock()
		a.lastSnap, a.lastSnapAt = h, time.Now()
		a.mu.Unlock()
		a.dropSnapshot(prev)
	}
	if flush {
		if log, ok := a.cfg.Events.(interface{ Flush() error }); ok {
			return log.Flush()
		}
	}
	return nil
}

// LatestSnapshot finds the newest snapshot of agentID in a session directory
// (its events.jsonl and blobs/), for resuming. A missing snapshot is an error
// naming the reason. Request counters and reported usage after that snapshot are
// recovered from the log without replaying partially completed tool batches.
func LatestSnapshot(dir, agentID string) (*Snapshot, error) {
	blobs, err := events.NewDirBlobs(filepath.Join(dir, "blobs"))
	if err != nil {
		return nil, err
	}
	var last core.Hash
	var requests, forks int
	var nextTurn core.TurnID
	responses := map[string]struct {
		Req     string     `json:"req"`
		Usage   core.Usage `json:"usage"`
		CostUSD float64    `json:"cost_usd"`
		ListUSD *float64   `json:"list_usd"` // present on a plan's response only
	}{}
	keep := func(h events.Head) bool {
		if h.Agent != agentID {
			return false
		}
		switch h.Type {
		case events.TypeTurnAppend:
			// only the id is wanted, and a turn is the largest event there is: read it from the line when it is where a turn
			// puts it, and decode the turn only when it is not
			if id, ok := h.TurnID(); ok && id <= math.MaxInt64-1 {
				nextTurn = max(nextTurn, core.TurnID(id)+1)
				return false
			}
			return true
		case events.TypeModelRequest, events.TypeModelResponse, events.TypeAgentSnapshot:
			return true
		}
		return false
	}
	err = events.ScanFilter(filepath.Join(dir, "events.jsonl"), keep, func(e events.Event) error {
		if e.Agent != agentID {
			return nil
		}
		switch e.Type {
		case events.TypeTurnAppend:
			var turn struct {
				ID core.TurnID `json:"id"`
			}
			if json.Unmarshal(e.Data, &turn) == nil {
				nextTurn = max(nextTurn, turn.ID+1)
			}
		case events.TypeModelRequest, events.TypeModelResponse:
			var response struct {
				Req     string     `json:"req"`
				Usage   core.Usage `json:"usage"`
				CostUSD float64    `json:"cost_usd"`
				ListUSD *float64   `json:"list_usd"` // present on a plan's response only
			}
			if err := json.Unmarshal(e.Data, &response); err != nil {
				return err
			}
			n, side := requestNumber(agentID, response.Req)
			if side {
				forks = max(forks, n)
			} else {
				requests = max(requests, n)
			}
			if e.Type == events.TypeModelResponse {
				responses[response.Req] = response
			}
		}
		if e.Type == events.TypeAgentSnapshot && e.Agent == agentID {
			var d struct {
				Blob core.Hash `json:"blob"`
			}
			if json.Unmarshal(e.Data, &d) == nil && d.Blob != "" {
				last = d.Blob
			}
		}
		return nil
	})
	var ce *events.CorruptError
	if err != nil && !errors.As(err, &ce) {
		return nil, err
	}
	if last == "" {
		return nil, fmt.Errorf("no snapshot of %s in %s: the session never finished a turn", agentID, dir)
	}
	raw, err := blobs.Get(last)
	if err != nil {
		return nil, fmt.Errorf("snapshot %s: %w", last.Short(), err)
	}
	s := Snapshot{blob: last}
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("snapshot %s: %w", last.Short(), err)
	}
	for _, id := range slices.Sorted(maps.Keys(responses)) {
		response := responses[id]
		n, side := requestNumber(agentID, response.Req)
		if slices.Contains(s.PendingRequests, response.Req) || (!side && n > s.Requests) || (side && n > s.Forks) {
			s.Usage = s.Usage.Add(response.Usage)
			s.CostUSD += response.CostUSD
			if response.ListUSD != nil {
				s.ListUSD += *response.ListUSD
				s.PlanUsed = true
			}
		}
	}
	s.Requests, s.Forks, s.NextTurn = max(s.Requests, requests), max(s.Forks, forks), max(s.NextTurn, nextTurn)
	s.PendingRequests = nil // no request from the old process will finish in this one
	return &s, nil
}

// requestNumber parses the stable main and compactor request IDs used in the log.
func requestNumber(agentID, id string) (n int, side bool) {
	suffix, ok := strings.CutPrefix(id, agentID+".")
	if !ok {
		return 0, false
	}
	if rest, ok := strings.CutPrefix(suffix, "c"); ok {
		suffix, side = rest, true
	}
	n, _ = strconv.Atoi(suffix)
	return n, side
}

// markPendingLocked reserves a request for recovery accounting under a.mu.
func (a *Agent) markPendingLocked(id string) {
	if a.pendingRequests == nil {
		a.pendingRequests = map[string]bool{}
	}
	a.pendingRequests[id] = true
}

// clearPending drops an ended request that no longer needs recovery accounting.
func (a *Agent) clearPending(id string) {
	a.mu.Lock()
	delete(a.pendingRequests, id)
	a.mu.Unlock()
}

// RebuildArchive re-indexes every turn an agent appended to a session log, so that
// recall keeps working after a resume for the turns compaction folded away before
// it: the archive's index lives in memory, the turns themselves in the blob store.
// It returns how many turns it indexed. A damaged tail of the log is not an error
// (the same rule as LatestSnapshot). An agent that was forked (Fork) also holds the
// turns it inherited, which the agent it was forked from appended: they are indexed
// under agentID too, up to the fork, and so on up its ancestors.
func RebuildArchive(dir, agentID string, ar *kv.Archive) (int, error) {
	from, to := agentID, agentID
	n := 0
	below := core.TurnID(math.MaxInt64)
	for range maxForkDepth {
		var parent string
		var next core.TurnID
		err := events.ScanFilter(filepath.Join(dir, "events.jsonl"), events.AgentTypes(from, events.TypeTurnAppend, TypeFork), func(e events.Event) error {
			if e.Agent != from {
				return nil
			}
			switch e.Type {
			case events.TypeTurnAppend:
				var t core.Turn
				if json.Unmarshal(e.Data, &t) == nil && t.ID > 0 && t.ID < below {
					if ar.Put(to, t) == nil {
						n++
					}
				}
			case TypeFork:
				var f struct {
					From string      `json:"from"`
					Next core.TurnID `json:"next"`
				}
				if json.Unmarshal(e.Data, &f) == nil {
					parent, next = f.From, f.Next
				}
			}
			return nil
		})
		var ce *events.CorruptError
		if err != nil && !errors.As(err, &ce) {
			return n, err
		}
		if parent == "" || parent == from || next <= 0 {
			break
		}
		from, below = parent, min(below, next)
	}
	return n, nil
}

// maxForkDepth bounds how many ancestors RebuildArchive follows.
const maxForkDepth = 16

// RebuildHandles mints again the recall handles (out_...) that earlier runs of the
// session issued for truncated and spilled tool output, from the log, in the order
// they were issued: handles are a function of the blob hashes and that order, so the
// ones the restored thread mentions resolve to the same blobs as before.
func RebuildHandles(dir string, h *tools.Handles) (int, error) {
	n := 0
	err := events.ScanFilter(filepath.Join(dir, "events.jsonl"), events.Types(events.TypeToolResult, "tool.spill"), func(e events.Event) error {
		if e.Type != events.TypeToolResult && e.Type != "tool.spill" {
			return nil
		}
		var d struct {
			Handle    string    `json:"handle"`
			Ref       core.Hash `json:"ref"`
			Chars     int       `json:"chars"`      // tool.spill: the whole result
			FullChars int       `json:"full_chars"` // tool.result: the whole output behind a truncated one
		}
		if json.Unmarshal(e.Data, &d) != nil || d.Handle == "" || d.Ref == "" {
			return nil
		}
		size := d.FullChars
		if e.Type == "tool.spill" {
			size = d.Chars
		}
		if h.Add(d.Ref, size) == d.Handle {
			n++
		}
		return nil
	})
	var ce *events.CorruptError
	if err != nil && !errors.As(err, &ce) {
		return n, err
	}
	return n, nil
}

// Fork makes an empty agent continue from another agent's snapshot: the same notes, history and conversation, so that it knows
// what the other knew, while its own accounting starts at zero. A conversation that ends with tool calls still running (the call
// that started this agent among them) gets their results now, each saying note, so that it stays valid for every provider. When
// this agent runs on the same model with the same stable layers as the other, its first request repeats the other's prompt
// byte for byte up to that point, and a provider serves that part from its cache.
func (a *Agent) Fork(s Snapshot, note string) error { return a.ForkAt(s, "", note) }

// ForkAt is Fork for a child that one of the snapshot's pending calls started: that call (by its id) gets note as its result, and
// the other pending calls, whose results the child never sees, say so. An empty call gives every pending call note.
func (a *Agent) ForkAt(s Snapshot, call, note string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.reqN != 0 || len(a.thread.Snapshot().Turns) != 0 {
		return ErrNotEmpty
	}
	turns := append([]core.Turn(nil), s.Turns...)
	next := s.NextTurn
	if n := len(turns); n > 0 && turns[n-1].Role == core.RoleAssistant {
		if calls := turns[n-1].ToolCalls(); len(calls) > 0 {
			var results []core.Block
			for _, c := range calls {
				text := note
				if call != "" && c.ToolID != call {
					text = forkOtherCall
				}
				results = append(results, core.ToolResult(c.ToolID, false, core.Text(text)))
			}
			turns = append(turns, core.Turn{ID: next, Role: core.RoleUser, Origin: core.OriginTool, Blocks: results})
			next++
		}
	}
	if err := kv.Validate(turns); err != nil {
		return fmt.Errorf("agent: the conversation to fork is not valid: %w", err)
	}
	if err := a.thread.Restore(turns, next, s.ThreadEpoch); err != nil {
		return err
	}
	if sp := s.Spine.layer(); sp != nil {
		a.stack.Spine = sp
	}
	if n := s.Notes.layer(); n != nil {
		a.stack.Notes = n
	}
	a.epoch = s.Epoch + 1
	a.man = core.ManifestState{}
	if a.cfg.Provider.Profile().ReplayThinking && a.cfg.ApplyPolicy.StripThinking {
		a.thread.Rewrite(func(t core.Turn) (core.Turn, bool) { return kv.StripThinkingTurn(t) })
	}
	a.resyncHotLocked()
	a.hotAge = a.cfg.HotMinRequests // the persisted view in the thread is the parent's: this agent's own is due at its first turn
	a.inheritArchiveLocked(s.Agent, turns, s.NextTurn)
	a.forked = true
	if s.Model == a.cfg.Model.ID {
		a.lastStart = a.cfg.Now() // the prompt it repeats is in the provider's cache: its parent has just sent it
	}
	// The parent's images are the child's current run: its first request keeps what the parent's last one attached, rather
	// than retiring every inherited image and rewriting the shared prefix there.
	a.imgs.mu.Lock()
	a.imgs.forked = true
	a.imgs.mu.Unlock()
	a.emit(TypeFork, map[string]any{"from": s.Agent, "next": s.NextTurn, "turns": len(turns), "notes": s.Notes != nil, "spine": s.Spine != nil, "model": a.cfg.Model.ID})
	return nil
}

// inheritArchiveLocked copies the parent's archived turns under this agent's id, with the turns the fork restored, so that the
// recall placeholders and spine lines it inherited ("recall t12") find their turns when this agent recalls them.
func (a *Agent) inheritArchiveLocked(parent string, live []core.Turn, parentNext core.TurnID) {
	if a.cfg.Archive == nil {
		return
	}
	if parent != "" && parent != a.cfg.ID {
		from := core.TurnID(0)
		for {
			got, more, err := a.cfg.Archive.RangeLimit(parent, from, core.TurnID(math.MaxInt64), 0, 0)
			if err != nil || len(got) == 0 {
				break
			}
			for _, t := range got {
				_ = a.cfg.Archive.Put(a.cfg.ID, t)
			}
			if !more {
				break
			}
			from = got[len(got)-1].ID + 1
		}
	}
	if n := len(live); n > 0 && live[n-1].ID >= parentNext {
		_ = a.cfg.Archive.Put(a.cfg.ID, live[n-1]) // the answers to the parent's pending calls, when the fork added them
	}
}

// forkOtherCall is the result a forked child sees of a call its parent made together with the one that started it.
const forkOtherCall = "[harness] Your parent made this call in the same response that started you; its result is not part of your context."

// Forked reports whether the agent's conversation was forked from another's (Fork).
func (a *Agent) Forked() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.forked
}

// TypeFork is the event of an agent that continues from another's snapshot (Fork).
const TypeFork = "agent.fork"
