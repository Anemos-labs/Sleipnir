package translate

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/tui/state"
	"github.com/anemos-labs/sleipnir/internal/web/approvals"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// agentOut is what was last sent about one agent, and a state event held back by the rate limit.
type agentOut struct {
	st     *StateX // the last state sent
	lastT  float64
	pend   *StateX
	use    *UseX
	layers *[6]int
	tree   *wire.Agent // the last agent event sent (a child of the agent tree)
}

// holdInfo is a tool start seen through the sink and not yet in the log: until the log's tool.call of it is folded, the state the
// log implies for the agent is older than the one the sink gave, and is not sent.
type holdInfo struct {
	tid   string
	since float64
}

// openQ is an open question and when it was asked.
type openQ struct {
	q  wire.Question
	at time.Time
	// gone marks a question whose answer came before its ask (the bridge reports them in order; another caller may not): its ask, if
	// it comes, opens nothing.
	gone bool
}

// maxGone bounds the answers kept for asks that have not come.
const maxGone = 256

// stateGap is the least time between two state events of an agent (at most 20 a second).
const stateGap = 0.05

// agentOutOf returns the record of an agent.
func (t *Translator) agentOutOf(uid string) *agentOut {
	a := t.d.ags[uid]
	if a == nil {
		a = &agentOut{}
		t.d.ags[uid] = a
	}
	return a
}

// seen makes sure the roster names an agent of the log or the sink; it returns the agent's id in the vocabulary, and "" for an id
// that is nobody of the vocabulary.
func (t *Translator) seen(hid string) string {
	if nonAgent(hid) {
		return ""
	}
	uid := uiID(hid)
	t.ensureRoster(uid)
	return uid
}

// sameState reports whether two state events say the same thing.
func sameState(a, b *StateX) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.S != b.S || a.Doing != b.Doing {
		return false
	}
	if (a.ReqSince == nil) != (b.ReqSince == nil) || (a.ReqSince != nil && *a.ReqSince != *b.ReqSince) {
		return false
	}
	return (a.Down == nil) == (b.Down == nil) && (a.Down == nil || *a.Down == *b.Down)
}

// offerState sends a state event for an agent unless it says what the last one said; one that comes sooner than stateGap after the
// last is held back (a later one replaces it) and sent by the clock. force sends it whatever it says.
func (t *Translator) offerState(uid string, s *StateX, ts float64, force bool) {
	a := t.agentOutOf(uid)
	if !force && sameState(a.st, s) {
		a.pend = nil
		return
	}
	if !force && a.st != nil && ts-a.lastT < stateGap {
		a.pend = s
		return
	}
	t.sendState(uid, a, s, ts)
}

// sendState journals a state event.
func (t *Translator) sendState(uid string, a *agentOut, s *StateX, ts float64) {
	a.pend = nil
	s.ID = uid
	c := *s
	a.st = &c
	if t.d.history {
		return // the history's states are sent once, at its end
	}
	t.put(s, ts, 0, nil)
	a.lastT = t.j.lastT
}

// flushStates sends the held-back state events whose gap has passed.
func (t *Translator) flushStates(ts float64) {
	for _, uid := range sortedKeys(t.d.ags) {
		if a := t.d.ags[uid]; a.pend != nil && ts-a.lastT >= stateGap {
			t.sendState(uid, a, a.pend, ts)
		}
	}
}

// refreshAgent derives an agent's state from the State and offers it, unless a sink tool start holds it; a child of the agent tree
// also gets an agent event when its life in the tree changed.
func (t *Translator) refreshAgent(hid string, ts float64, force bool) {
	uid := uiID(hid)
	a, ok := t.st.AgentLite(hid)
	if !ok {
		return
	}
	t.syncAgent(uid, a, ts, force)
	if h, held := t.d.hold[uid]; held && !force {
		if ts-h.since < 2 {
			return
		}
		delete(t.d.hold, uid)
	}
	t.offerState(uid, t.stateOf(uid, a), ts, force)
}

// syncAgent sends the agent event of a child of the agent tree when what it says changed (or always, with force). The main agent, and
// any agent the tree does not manage, has none.
func (t *Translator) syncAgent(uid string, a state.Agent, ts float64, force bool) {
	if a.State == "" || uid == mainID {
		return // an older release's harness wrote agent.state for agents no tree managed, the main agent among them
	}
	ev := &wire.Agent{ID: uid, S: string(a.State), Turns: a.Turns, Stop: line(a.Stop, capID), Error: line(a.Error, capReason),
		Report: line(a.Report, capReport), Brief: line(a.Brief, capReason), Prompt: line(a.Prompt, capPrompt),
		Worktree: line(a.Worktree, capPath), Commit: line(a.Base, capID)}
	if m := a.Merge; m != nil {
		ev.Merge = &wire.AgentMerge{Into: uiID(line(m.Into, capID)), At: t.sessT(m.T), Applied: cleanLines(m.Applied, capPath),
			Files: m.Files, Conflicts: cleanLines(m.Conflicts, capPath), Conflicted: m.Conflicted, Error: line(m.Error, capReason)}
	}
	o := t.agentOutOf(uid)
	if !force && o.tree != nil && reflect.DeepEqual(o.tree, ev) {
		return
	}
	c := *ev
	o.tree = &c
	if t.d.history {
		return // sent once, at the history's end
	}
	t.put(ev, ts, 0, nil)
}

// cleanLines cleans a list of one-line texts.
func cleanLines(in []string, max int) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = line(s, max)
	}
	return out
}

// stateOf maps an agent of the State to its state event: its status becomes the page's state and the running tool or the wait its
// doing line. A child of the agent tree between turns says what its last turn came to.
func (t *Translator) stateOf(uid string, a state.Agent) *StateX {
	var s, doing string
	switch a.Status {
	case state.StatusStarting, state.StatusThinking:
		s, doing = "think", firstNonEmpty(a.Line, "thinking")
		if a.Compacting {
			doing = "folds its thread" // the terminal's words, while a compaction is worked out (compact.plan to its commit)
		}
	case state.StatusTool:
		s, doing = "tool", strings.TrimSpace(displayName(a.Tool)+" "+t.summaryLine(a.ToolSummary))
	case state.StatusEditing:
		s, doing = "edit", strings.TrimSpace(displayName(a.Tool)+" "+t.summaryLine(a.ToolSummary))
	case state.StatusWaiting:
		s, doing = "wait", firstNonEmpty(a.Line, "waits")
	case state.StatusAsking:
		s, doing = "ask", t.askLine(uid, a.ID)
	case state.StatusIdle:
		s, doing = "idle", "waits for work"
		if uid == mainID {
			doing = "waits at the prompt"
		} else if a.Line != "" {
			doing = a.Line
		}
	case state.StatusStuck:
		s, doing = "stuck", firstNonEmpty(a.Stuck.Note, "stuck")
	case state.StatusDone:
		s, doing = "done", firstNonEmpty(a.Line, "done")
	case state.StatusError:
		// The harness's line for the stop says why it stopped ("step limit reached", "stopped with an error: ..."); the last
		// guard note is older than the stop and about something else, and a provider error may have been recovered from since.
		s, doing = "stuck", "failed: "+firstNonEmpty(a.Error, a.Line, t.d.lastErr[uid], a.Stuck.Note, "the run stopped")
	default:
		s, doing = "idle", "waits for work"
	}
	switch a.State {
	case state.TreeQueued:
		if s == "idle" || s == "done" {
			s, doing = "wait", "queued: waits for a free slot"
		}
	case state.TreeClosed:
		s, doing = "done", "closed"
	}
	if q := t.openQuestionOf(uid); q != nil && s != "done" {
		s, doing = "ask", wantsLine(q.Kind, q.Tool, firstNonEmpty(q.Path, q.Cmd))
	}
	if o := a.Outage; o.Active() && s == "think" {
		doing = "waits: the model's provider " + o.Reason()
	}
	out := &StateX{State: wire.State{ID: uid, S: s, Doing: line(doing, capDoing)}}
	if o := a.Outage; o.Active() && s != "done" && s != "idle" {
		out.Down = &DownX{Why: o.Reason(), Since: t.sessT(o.Since), Next: t.sessT(o.Next), N: o.Attempts}
	}
	if !a.ReqSince.IsZero() && (s == "think" || s == "tool" || s == "edit") {
		rs := t.sessT(a.ReqSince)
		out.ReqSince = &rs
	}
	return out
}

// summaryLine shows a tool summary with paths under the project made relative. A summary the State cut ends in the middle of a
// word, which might be the start of a secret the masker can no longer recognise: that word is dropped.
func (t *Translator) summaryLine(s string) string {
	if root := t.root(); root != "" {
		s = strings.ReplaceAll(s, strings.TrimSuffix(root, "/")+"/", "")
	}
	if cut, ok := strings.CutSuffix(s, "…"); ok {
		if i := strings.LastIndexByte(cut, ' '); i >= 0 {
			s = cut[:i] + " …"
		} else {
			s = "…"
		}
	}
	return s
}

// askLine is what the agent does while its oldest open question waits (wantsLine): the bridge's question, else the log's.
func (t *Translator) askLine(uid, hid string) string {
	if q := t.openQuestionOf(uid); q != nil {
		return wantsLine(q.Kind, q.Tool, firstNonEmpty(q.Path, q.Cmd))
	}
	if q, ok := t.st.PendingAsk(hid); ok {
		kind := "other"
		switch strings.ToLower(q.Tool) {
		case "bash":
			kind = "command"
		case "write", "edit", "apply_patch":
			kind = "edit"
		case "read", "glob", "grep", "ls":
			kind = "read"
		case "web_fetch", "web_search":
			kind = "web"
		}
		return wantsLine(kind, q.Tool, firstNonEmpty(q.Command, strings.Join(q.Paths, ", "), q.Summary))
	}
	return "asks before an action that needs approval"
}

// wantsLine is what an agent that waits for an answer is doing, worded for the kind of its question (wire.Question.Kind) as the
// question's card words it: it runs a command, writes, edits or patches a file, reads, fetches a page or searches the web. what is
// the command, the file or the address.
func wantsLine(kind, tool, what string) string {
	q := func(verb string) string {
		if what == "" {
			return verb
		}
		return verb + " `" + what + "`"
	}
	switch kind {
	case "command":
		return q("wants to run")
	case "edit":
		switch strings.ToLower(tool) {
		case "write":
			return q("wants to write")
		case "apply_patch":
			return q("wants to apply a patch to")
		}
		return q("wants to edit")
	case "read":
		return q("wants to read")
	case "web":
		if strings.EqualFold(tool, "web_search") {
			return q("wants to search the web for")
		}
		return q("wants to fetch")
	case "trust":
		return "wants to use this project's files"
	case "mcp":
		return "wants to start a tool server"
	}
	return q("wants to use " + displayName(firstNonEmpty(tool, "a tool")) + ":")
}

// openQuestionOf is the agent's oldest open question from the bridge.
func (t *Translator) openQuestionOf(uid string) *wire.Question {
	for _, id := range t.d.qorder {
		if q := t.d.qs[id]; q != nil && q.q.Agent == uid {
			return &q.q
		}
	}
	return nil
}

// sendUse sends an agent's token table when it changed (or always, with force).
func (t *Translator) sendUse(hid string, ts float64, force bool) {
	uid := uiID(hid)
	o := t.agentOutOf(uid)
	a, ok := t.st.AgentLite(hid)
	if !ok {
		return
	}
	u := &UseX{Use: wire.Use{ID: uid, Rd: a.Tokens.CacheRead, Un: a.Tokens.Input + a.Tokens.CacheWrite, Out: a.Tokens.Output,
		Wr: a.Tokens.CacheWrite, Cost: a.CostUSD, Saved: a.SavedUSD}, SavedPartial: a.UnpricedReadTokens > 0, Unpriced: a.UnpricedReadTokens,
		List: a.ListUSD, Plan: a.Plan}
	if !force && o.use != nil && *o.use == *u {
		return
	}
	c := *u
	o.use = &c
	t.put(u, ts, 0, nil)
}

// sendLayers sends an agent's latest prompt by layer when it changed (or always, with force).
func (t *Translator) sendLayers(hid string, ts float64, force bool) {
	uid := uiID(hid)
	o := t.agentOutOf(uid)
	a, ok := t.st.AgentLite(hid)
	if !ok || (len(a.Stack.Sections) == 0 && a.Stack.Unsectioned == 0) {
		return
	}
	if u := a.Stack.Unsectioned; u > 0 && (t.d.g0 == 0 || u < t.d.g0) {
		t.d.g0 = u
	}
	toks := state.LayerSplit(a, t.d.g0)
	if !force && o.layers != nil && *o.layers == toks {
		return
	}
	o.layers = &toks
	t.put(&wire.Layers{ID: uid, Toks: toks}, ts, 0, nil)
}

// fellBehind reports that sink calls were dropped, and sends every agent's state, tree life, token table and layers again.
func (t *Translator) fellBehind(ts float64) {
	t.put(&wire.Say{Who: "sys", Glyph: "⚠", Text: "the page fell behind: some activity rows were skipped"}, ts, 0, nil)
	for _, hid := range t.st.AgentIDs() {
		if nonAgent(hid) {
			continue
		}
		delete(t.d.hold, uiID(hid))
		t.sendUse(hid, ts, true)
		t.sendLayers(hid, ts, true)
		t.refreshAgent(hid, ts, true)
	}
}

// The bounds of a question's fields: the bridge's limits (internal/web/approvals), four times over for the escapes it writes for
// control and invisible characters (one byte becomes at most four).
const (
	capQuestionCmd   = 4 * approvals.MaxCommand
	capQuestionField = 4 * (16 << 10)
	capQuestionRule  = capQuestionCmd + capQuestionField // an exact rule is as long as the command it names
)

// question records an open question of the bridge and sends its ask.
func (t *Translator) question(q wire.Question, now time.Time) {
	q.Agent = uiID(q.Agent)
	// What a question shows is what the person agrees to. The bridge has already made every field whole and visible, free of anything
	// shaped like a secret (or refused to ask), so its text passes unchanged: nothing here masks, strips, shortens or folds it. The
	// byte bounds hold only for a caller other than the bridge, and are the bridge's own limits with room for every byte to be written
	// as an escape.
	q.Cmd = cutBytes(q.Cmd, capQuestionCmd)
	q.Why = cutBytes(q.Why, capQuestionField)
	q.Scope = cutBytes(q.Scope, capQuestionField)
	q.What = cutBytes(q.What, capQuestionField)
	q.Rule = cutBytes(q.Rule, capQuestionRule)
	q.Cwd = cutBytes(q.Cwd, capQuestionField)
	if q.ID == "" {
		return
	}
	if o := t.d.qs[q.ID]; o != nil && o.gone {
		delete(t.d.qs, q.ID) // answered already: a card that nobody can answer is not opened
		return
	}
	if _, ok := t.d.qs[q.ID]; !ok {
		t.d.qorder = append(t.d.qorder, q.ID)
	}
	t.d.qs[q.ID] = &openQ{q: q, at: now}
	ts := t.sessT(now)
	t.ensureRoster(q.Agent)
	t.publishRoster()
	t.put(&wire.Ask{Q: q}, ts, 0, nil)
	t.refreshAgent(q.Agent, ts, false)
}

// answered closes a question and sends its answer; the time it waited is not counted in its agent's running tool call.
func (t *Translator) answered(a wire.Answer, now time.Time) {
	ts := t.sessT(now)
	q := t.d.qs[a.QID]
	if q == nil || q.gone {
		// the answer of a question that was never asked here creates nothing; its ask, if it comes later, is ignored
		if q == nil && a.QID != "" && len(t.d.qs) < maxGone+len(t.d.qorder) {
			t.d.qs[a.QID] = &openQ{gone: true}
		}
		return
	}
	who := q.q.Agent
	waited := now.Sub(q.at)
	for _, r := range t.d.runs {
		if r.agent == who && waited > 0 {
			r.waited += waited
		}
	}
	delete(t.d.qs, a.QID)
	t.d.qorder = remove(t.d.qorder, a.QID)
	a.Note = line(a.Note, capReason)
	a.Rule = line(a.Rule, capPath)
	if a.By == "" {
		a.By = "you"
	}
	t.put(&a, ts, 0, nil)
	if who != "" {
		t.refreshAgent(who, ts, false)
	}
}

// rosterOut is the roster as last published: the agents the State knows, in tree order, then the ones only the sink or the host has
// named so far (their agent.spawn is not folded yet), in the order they were first seen.
type rosterOut struct {
	list  []wire.RosterEntry
	known map[string]bool // the ids in list
	extra []string        // ids seen before the State knew them
	last  []byte
	dirty bool // the roster may have changed since it was last published
}

// maxExtra bounds the agents the roster names before the State knows them.
const maxExtra = 256

// ensureRoster makes sure the roster names an agent, adding it at the end until the State says where it belongs in the tree.
func (t *Translator) ensureRoster(uid string) {
	r := &t.d.ros
	if uid == "" || r.known[uid] || hasString(r.extra, uid) || len(r.extra) >= maxExtra {
		return
	}
	r.extra = append(r.extra, uid)
	r.list = append(r.list, t.entryOf(uid, state.Agent{ID: uid}, false))
	r.known[uid] = true
	r.dirty = true
}

// entryOf is the roster entry of an agent of the State; known says the State has it.
func (t *Translator) entryOf(uid string, a state.Agent, known bool) wire.RosterEntry {
	e := wire.RosterEntry{ID: uid, Name: line(a.Name, capID), Work: line(a.Work, capID), Isolation: line(a.Isolation, capID),
		External: a.External, Model: line(firstNonEmpty(a.Model, a.Stack.Model), capID)}
	if uid != mainID {
		e.Parent = uiID(firstNonEmpty(line(a.Parent, capID), mainID))
		e.Depth = 1
		if known && !a.Spawned.IsZero() {
			e.Spawn = t.sessT(a.Spawned)
		}
	} else {
		e.Model = firstNonEmpty(e.Model, line(t.st.Session().Model, capID))
	}
	return e
}

// setDepths sets each entry's depth from its parent's, in a list in tree order (a parent before its children): the main agent is at
// 0, an agent whose parent is not listed before it at 1.
func setDepths(list []wire.RosterEntry) {
	depth := make(map[string]int, len(list))
	for i := range list {
		e := &list[i]
		switch d, ok := depth[e.Parent]; {
		case e.ID == mainID:
			e.Depth = 0
		case ok:
			e.Depth = d + 1
		default:
			e.Depth = 1
		}
		depth[e.ID] = e.Depth
	}
}

// syncRoster rebuilds the roster from the State (the tree, the models, the start times) and publishes it when it changed.
func (t *Translator) syncRoster() {
	r := &t.d.ros
	list := []wire.RosterEntry{t.entryOf(mainID, state.Agent{ID: mainID}, false)}
	known := map[string]bool{mainID: true}
	for _, a := range t.st.Roster() {
		if nonAgent(a.ID) {
			continue
		}
		uid := uiID(a.ID)
		if uid == mainID {
			list[0] = t.entryOf(uid, a, true)
			continue
		}
		if known[uid] {
			continue
		}
		known[uid] = true
		list = append(list, t.entryOf(uid, a, true))
	}
	extra := r.extra[:0]
	for _, uid := range r.extra {
		if known[uid] {
			continue // the State knows it now: its place is in the tree
		}
		known[uid] = true
		extra = append(extra, uid)
		list = append(list, t.entryOf(uid, state.Agent{ID: uid}, false))
	}
	setDepths(list)
	r.list, r.known, r.extra, r.dirty = list, known, extra, true
	t.publishRoster()
}

// rosterList is the roster in order: the main agent first, then the tree depth first.
func (t *Translator) rosterList() []wire.RosterEntry {
	return append([]wire.RosterEntry(nil), t.d.ros.list...)
}

// publishRoster sends a roster frame when the roster differs from the one last sent. It is called before the events of an agent the
// roster did not name, so that a page knows every agent an event names.
func (t *Translator) publishRoster() {
	if !t.d.ros.dirty {
		return
	}
	t.d.ros.dirty = false
	list := t.rosterList()
	b, err := json.Marshal(list)
	if err != nil || bytes.Equal(b, t.d.ros.last) {
		return
	}
	t.d.ros.last = b
	if t.cfg.Publish != nil {
		t.cfg.Publish(wire.Frame{Type: "roster", Tab: t.cfg.Tab, Data: wire.RosterFrame{Tab: t.cfg.Tab, Roster: list}, Critical: true})
	}
}

// hasString reports whether s holds x.
func hasString(s []string, x string) bool {
	for _, v := range s {
		if v == x {
			return true
		}
	}
	return false
}
