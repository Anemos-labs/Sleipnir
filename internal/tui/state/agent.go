package state

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
)

// runState is the coarse state of an agent's run; Status is derived from it, the tools and the stuck flag.
type runState uint8

const (
	runStarting runState = iota // spawned or given work, no request sent yet
	runThinking                 // a request is in flight, or its results are being turned into the next one
	runIdle
	runDone
	runError
)

// openTool is a tool call that has started and not returned.
type openTool struct {
	id, name, summary string
	t                 time.Time
	seq               uint64
	status            Status // what the agent shows while it runs
}

// openReq is a model request that has been sent and not answered.
type openReq struct {
	req   string
	t     time.Time
	seq   uint64
	side  bool
	model string
}

// planInfo is what the last compact.plan of an agent said about the moment.
type planInfo struct {
	known    bool
	warm     bool
	hitWorth bool // whether the previous request's cache hit was big enough that a cold rewrite is worth reporting; true when unknown
}

// touchInfo is the last time a prompt of the agent's was read from or written to the provider's cache.
type touchInfo struct {
	last time.Time
	how  string
	ttl  time.Duration
	dflt bool
	size int
}

// agentState is an Agent and the bookkeeping behind it.
type agentState struct {
	Agent
	run        runState
	tools      []openTool
	reqs       []openReq
	hits       ring[float64]
	marks      ring[Mark]
	compacts   ring[Compaction]
	anoms      ring[Anomaly]
	hitIdx     int // the main responses folded in: the index of the next sample
	mainReqs   int // the main requests sent
	plan       planInfo
	fallback   bool   // the compactor's patch was refused and the harness compacts mechanically: the next fork commit is that one
	fallbackOf string // why the patch was refused, when it said ("" when it did not)
	prefix     string // the prefix group it rides
	touch      touchInfo
	asks       int     // permission questions of this agent that are waiting for an answer (State.perms.pending holds them)
	failed     failure // its newest failed model request, until something else of its own happens
	reported   float64 // the cost the tree's agent.state last reported for it (Agent.CostUSD is the larger of it and its responses)
}

// newAgentState initializes bounded activity histories and marks an agent as starting at the
// supplied time.
func newAgentState(id string, t time.Time) *agentState {
	a := &agentState{
		hits: newRing[float64](HistCap), marks: newRing[Mark](MarkCap),
		compacts: newRing[Compaction](CompactCap), anoms: newRing[Anomaly](AnomalyCap),
	}
	a.ID, a.Status, a.LastActive = id, StatusStarting, t
	return a
}

// active marks the agent as having done something at t.
func (a *agentState) active(t time.Time) {
	if t.After(a.LastActive) {
		a.LastActive = t
	}
}

// refresh derives Status and the current tool from the run state, the open tools, the questions it waits on and the stuck flag. A
// run that ended (idle, done, error) shows that whatever else is recorded; a working agent shows asking while a permission
// question of its is unanswered (it is held, whatever its tool call looks like), else stuck while it has not got out of a
// repetition, else its newest tool, else thinking once it has sent a request, else starting.
func (a *agentState) refresh() {
	switch a.run {
	case runIdle:
		a.Status = StatusIdle
	case runDone:
		a.Status = StatusDone
	case runError:
		a.Status = StatusError
	default:
		switch {
		case a.asks > 0:
			a.Status = StatusAsking
		case a.Stuck.Active:
			a.Status = StatusStuck
		case len(a.tools) > 0:
			a.Status = a.tools[len(a.tools)-1].status
		case a.run == runThinking:
			a.Status = StatusThinking
		default:
			a.Status = StatusStarting
		}
	}
	if n := len(a.tools); n > 0 {
		top := a.tools[n-1]
		a.Tool, a.ToolSummary, a.ToolSince = top.name, top.summary, top.t
	} else {
		a.Tool, a.ToolSummary, a.ToolSince = "", "", time.Time{}
	}
	a.OpenTools, a.InFlight, a.Asking = len(a.tools), len(a.reqs), a.asks
	a.ReqSince = time.Time{}
	for _, r := range a.reqs {
		if !r.side {
			a.ReqSince = r.t
			break
		}
	}
	if a.Outage.Active() && !slices.ContainsFunc(a.reqs, func(r openReq) bool { return r.req == a.Outage.Req }) {
		a.Outage = Outage{} // the request is over, whatever became of it
	}
}

// endRun closes every open span and sets the run state: the agent has stopped.
func (a *agentState) endRun(r runState) {
	a.run = r
	a.tools, a.reqs = a.tools[:0], a.reqs[:0]
	a.Stuck.Active = false
	a.Compacting = false
	a.refresh()
}

// endRun is agentState.endRun for an agent that has stopped for good or for now: what it waited for is over as well, so the
// permission questions it had put are no longer pending (the engine answers them "canceled" before a run ends, but a log may be
// cut short, and a question must not outlive its asker).
func (s *State) endRun(a *agentState, r runState, t time.Time) {
	s.touchAgent(a.ID)
	s.dropAsks(a)
	a.endRun(r)
}

// halt sets the run state of an agent that has stopped working by a way that closes its spans itself (a final answer, a request
// that failed or was cancelled): what it waited for is over as well, so its questions are not pending any more.
func (s *State) halt(a *agentState, r runState) {
	s.touchAgent(a.ID)
	s.dropAsks(a)
	a.run = r
}

// removeTool takes the open tool call with the id off the list.
func (a *agentState) removeTool(id string) (openTool, bool) {
	for i := len(a.tools) - 1; i >= 0; i-- {
		if a.tools[i].id == id {
			t := a.tools[i]
			a.tools = append(a.tools[:i], a.tools[i+1:]...)
			return t, true
		}
	}
	return openTool{}, false
}

// takeReq takes the open request with the id off the list. A response that names no request, or one that is not open, takes
// nothing: it must not close the span of another request.
func (a *agentState) takeReq(id string) (openReq, bool) {
	if id == "" {
		return openReq{}, false
	}
	for i := range a.reqs {
		if a.reqs[i].req == id {
			r := a.reqs[i]
			a.reqs = append(a.reqs[:i], a.reqs[i+1:]...)
			return r, true
		}
	}
	return openReq{}, false
}

// ---- lifecycle events -------------------------------------------------------------------------------------------------

// sentBack says why the loop gave an agent that is not stuck a note (most often: why its answer was sent back), by the
// phase of the agent.stuck that records it.
var sentBack = map[string]string{
	"plan":   "the answer was sent back: the plan still has open steps",
	"verify": "the answer was sent back: code changed and no tests ran",
	"leak":   "the message was sent back: it was a tool call written as text",
	"loop":   "the answer was sent back: the model said the same thing again and again",
	"steps":  "told to wrap up: the run is near its step limit and its last window changed little",
}

func (s *State) onStuck(e events.Event, t time.Time) {
	var p struct {
		Phase string `json:"phase"`
		Note  string `json:"note"`
		Error string `json:"error"`
	}
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	note := clean(firstOf(p.Note, p.Error), textLine)
	if text, ok := sentBack[p.Phase]; ok {
		// The loop gave a note that is not about a failing call, so the agent is not stuck. An answer sent back (every phase but
		// the wrap-up's) also says it stopped repeating a call: the model answered instead. The wrap-up note comes with the
		// results of a batch whose call may have failed again, so it leaves that as it was.
		if a := s.agent(e.Agent, t); a != nil && a.Stuck.Active && p.Phase != "steps" {
			a.Stuck.Active = false
			a.refresh()
		}
		s.line(e.Seq, t, e.Agent, FeedNote, GlyphInfo, text, note)
		return
	}
	a := s.agent(e.Agent, t)
	if a != nil {
		a.Stuck.Phase = clip(p.Phase, textID)
		a.Stuck.Note, a.Stuck.At = note, t
		if p.Phase == "stop" {
			a.Stuck.Stops++
		} else {
			a.Stuck.Nudges++
		}
		if a.run != runIdle && a.run != runDone && a.run != runError {
			a.Stuck.Active = true
		}
		a.active(t)
		a.refresh()
	}
	text := "stuck: the same call failed again and again"
	if p.Phase == "stop" {
		text = "stuck: the run was ended"
	}
	s.line(e.Seq, t, e.Agent, FeedStuck, GlyphWarn, text, note)
}

// onCancel is agent.cancel (internal/agent agent.go run): the run ended because its context was cancelled, and the event says what
// the run was doing (phase) and how far it had got (steps). The producer writes it as the last thing the run does, after the
// results of the tools that were interrupted and after the model.error that reports a request cancelled, so the agent has stopped:
// it is idle, unless it had ended for good already. A child agent's agent.state follows and says what it is now.
func (s *State) onCancel(e events.Event, t time.Time) {
	var p struct {
		Phase string `json:"phase"`
		Cause string `json:"cause"`
		Steps int    `json:"steps"`
	}
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	phase, cause := clip(p.Phase, textID), clip(p.Cause, textID)
	s.totals.RunsCancelled++
	if a := s.agent(e.Agent, t); a != nil {
		if a.failed.ok && !a.failed.side && phase == CancelModel {
			// The run ended inside a request, and the request is what failed, just before: it failed because the run was cancelled.
			s.reclassify(a)
		}
		a.failed = failure{}
		a.Cancel = Cancel{Count: a.Cancel.Count + 1, Phase: phase, Cause: cause, Steps: clampInt(p.Steps), At: t}
		s.endRun(a, stopped(runIdle, a.run), t)
		a.active(t)
	}
	who := "a run"
	if e.Agent != "" {
		who = clip(e.Agent, textID) + "'s run"
	}
	text := who + " was cancelled"
	switch phase {
	case CancelModel:
		text += " while it waited for the model"
	case CancelTools:
		text += " while its tools ran"
	}
	detail := "before its first answer"
	switch {
	case p.Steps == 1:
		detail = "after 1 step"
	case p.Steps > 1:
		detail = "after " + strconv.Itoa(clampInt(p.Steps)) + " steps"
	}
	if cause == CauseDeadline {
		detail += ", a time limit passed"
	}
	s.line(e.Seq, t, e.Agent, FeedCancel, GlyphEnd, text, detail)
}

// onFault is a panic, a timeout or an abandoned run: a line for the feed, and for an abandoned run the agent's status.
func (s *State) onFault(e events.Event, t time.Time) {
	var p struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Panic   string `json:"panic"`
		Where   string `json:"where"`
		In      string `json:"in"`
		Agent   string `json:"agent"`
		LimitMs int64  `json:"limit_ms"`
	}
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	id := firstOf(p.ID, p.Agent, e.Agent)
	var text, detail string
	switch e.Type {
	case "agent.abandon":
		text = id + " did not stop when asked: its run was abandoned"
		if a := s.agent(id, t); a != nil {
			s.endRun(a, runError, t)
			a.active(t)
		}
	case "tool.timeout":
		text = "tool " + clip(p.Name, textID) + " ran too long and was stopped"
		detail = "limit " + fmtDur(p.LimitMs)
	case "tool.panic":
		text = "tool " + clip(p.Name, textID) + " crashed"
	case "agent.panic":
		text = id + " crashed"
		detail = clean(strings.TrimSpace(p.Panic+" "+p.Where+" "+p.In), textShort)
	case "sink.panic":
		text = "a panic in " + firstOf(id, "an agent") + "'s output sink was recovered"
		detail = clean(p.Panic, textShort)
	default:
		text = e.Type
		detail = clean(p.Panic, textShort)
	}
	s.line(e.Seq, t, id, FeedError, GlyphFail, text, detail)
}
