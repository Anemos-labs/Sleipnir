package translate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/plan"
	"github.com/anemos-labs/sleipnir/internal/tui/state"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// ActionOrigin is the web.action event that says what the conversation after it is a fork or a rewind of.
const ActionOrigin = "origin"

// maxHistoryBytes is the largest events.jsonl whose history is translated when a session is resumed; a longer one is shown by its
// resumed row alone (its history is in Replay).
const maxHistoryBytes = 256 << 20

// errStopScan ends a scan early.
var errStopScan = errors.New("translate: stop")

// Attach follows a session's log until the returned function is called; the history of an existing log is translated
// first. It subscribes before it reads the file, so an event written meanwhile is in both and applied once (by its seq).
func (t *Translator) Attach(log *events.Log, dir string) (detach func()) {
	if log == nil {
		return func() {}
	}
	ch, cancel := log.Subscribe(subscriptionBuffer)
	_ = log.Flush()
	path := filepath.Join(dir, "events.jsonl")
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		cancel()
		return func() {}
	}
	if t.started.IsZero() {
		t.started = t.now()
	}
	t.d.logPath, t.d.logFlush = path, log.Flush
	t.readExisting(path)
	t.d.detach = cancel
	t.mu.Unlock()
	select {
	case t.attach <- attachReq{ch: ch, cancel: cancel}:
	default:
		// a previous attach the loop has not taken yet is replaced
		select {
		case old := <-t.attach:
			old.cancel()
		default:
		}
		t.attach <- attachReq{ch: ch, cancel: cancel}
	}
	return cancel
}

// Follow translates a log that another process writes (a session watched read-only): every event comes from the file,
// which is polled; the run's start is its first event unless Config.StartedAt says otherwise. It returns the function that stops
// following.
func (t *Translator) Follow(path string) (stop func()) {
	t.follow(path)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.d.stopFollow == nil {
		return func() {}
	}
	return t.d.stopFollow
}

// readExisting translates what the log holds already: the history of earlier runs when the log has one (a session.start is in it),
// else the start of this run.
func (t *Translator) readExisting(path string) {
	fi, err := os.Stat(path)
	if err != nil {
		return
	}
	resumed := false
	if fi.Size() <= maxHistoryBytes {
		resumed = hasSessionStart(path)
	} else {
		t.d.noGapCheck = true
		t.put(&wire.Say{Who: "sys", Glyph: "↺", Text: "↺ resumed: its history is too long to show here; Replay of the recorded session has it"}, 0, 0, nil)
		return
	}
	if resumed {
		t.d.history, t.d.logOnly = true, true
	}
	_ = events.Scan(path, func(e events.Event) error {
		t.applyLog(e)
		return nil
	})
	if resumed {
		t.finishHistory()
	}
	t.publishRoster()
}

// hasSessionStart reports whether the log at path records the start of a run (a session.start event): the log of a session that
// ran before, whose events are history to this run.
func hasSessionStart(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<16)
	needle := []byte(`"type":"` + events.TypeSessionStart + `"`)
	for {
		l, err := r.ReadSlice('\n')
		if bytes.Contains(l, needle) {
			return true
		}
		switch {
		case err == nil:
		case errors.Is(err, bufio.ErrBufferFull):
			// a long line: the type comes early in the envelope, so the rest of it is skipped
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = r.ReadSlice('\n')
			}
			if err != nil && !errors.Is(err, io.EOF) {
				return false
			}
			if errors.Is(err, io.EOF) {
				return false
			}
		default:
			return false
		}
	}
}

// followEvent applies one event of the subscription; a gap in the seqs (the subscription dropped events) is filled from the file.
func (t *Translator) followEvent(e events.Event) {
	if e.Seq != 0 && e.Seq <= t.d.logSeq {
		return
	}
	if t.d.noGapCheck {
		t.d.noGapCheck = false
	} else if e.Seq > t.d.logSeq+1 && t.d.logPath != "" {
		t.rescan(t.d.logSeq, e.Seq)
	}
	t.applyLog(e)
	t.publishRoster()
}

// rescan applies the events of the file with a seq between from and to (both excluded; to 0 means to the end), after flushing the
// log.
func (t *Translator) rescan(from, to uint64) {
	if t.d.logFlush != nil {
		_ = t.d.logFlush()
	}
	_ = events.Scan(t.d.logPath, func(e events.Event) error {
		switch {
		case e.Seq <= from:
			return nil
		case to != 0 && e.Seq >= to:
			return errStopScan
		}
		t.applyLog(e)
		return nil
	})
}

// logTime is the t and at of a log event: its session time, or for a history event 0 and its real time.
func (t *Translator) logTime(ts time.Time) (float64, int64) {
	if t.d.history {
		if ts.IsZero() {
			return 0, 0
		}
		return 0, ts.UnixMilli()
	}
	return t.sessT(ts), 0
}

// finishHistory journals the history of a resumed log: its events at t 0 (the newest History of them), then the state the whole
// log folds to (the agents' token tables, ratio series, layers, states and lives in the agent tree) at t 0, then the resumed
// row.
func (t *Translator) finishHistory() {
	t.flushPend(time.Time{}, true)
	t.flushCkpts(0, true)
	t.d.history = false
	buf, dropped := t.d.histBuf, t.d.histDrop
	t.d.histBuf, t.d.histDrop = nil, 0
	if len(buf) > t.lim.History {
		dropped += len(buf) - t.lim.History
		buf = buf[len(buf)-t.lim.History:]
	}
	if dropped > 0 {
		t.put(&wire.Say{Who: "sys", Glyph: "◇", Text: fmt.Sprintf("◇ %d earlier events of the history are not shown; Replay of the recorded session has them", dropped)}, 0, 0, nil)
	}
	for _, h := range buf {
		if h.e != nil { // a tool row's place that its row never filled is skipped
			t.put(h.e, 0, h.at, h.pre)
		}
	}
	for _, hid := range t.st.AgentIDs() { // the constitution estimate of the whole log, before any layers are sent
		if a, ok := t.st.AgentLite(hid); ok && a.Stack.Unsectioned > 0 && (t.d.g0 == 0 || a.Stack.Unsectioned < t.d.g0) {
			t.d.g0 = a.Stack.Unsectioned
		}
	}
	for _, hid := range t.st.AgentIDs() {
		if nonAgent(hid) {
			continue
		}
		uid := uiID(hid)
		t.sendUse(hid, 0, true)
		t.sendLayers(hid, 0, true)
		hits := t.st.Hits(hid)
		for i, r := range hits.Ratios {
			var at []state.MarkKind
			for _, m := range hits.Marks {
				if m.At == hits.First+i {
					at = append(at, m.Kind)
				}
			}
			t.put(&ReqX{Req: wire.Req{ID: uid, Ratio: r, Hist: true}, Mark: reqMark(at)}, 0, 0, nil)
		}
		if a, ok := t.st.AgentLite(hid); ok {
			t.syncAgent(uid, a, 0, true)
			t.sendState(uid, t.agentOutOf(uid), t.stateOf(uid, a), 0)
		}
	}
	t.put(&wire.Say{Who: "sys", Glyph: "↺", Text: t.resumedText()}, 0, 0, nil)
	t.d.logOnly = false
}

// resumedText is the resumed row: the session, the date of its last run and the permissions it gets back (the last perm.state of the
// log: a mode other than the default, bypass and yolo, and the allow rules).
func (t *Translator) resumedText() string {
	s := "↺ resumed " + firstNonEmpty(t.st.Session().ID, "a recorded session")
	if !t.d.lastTS.IsZero() {
		s += " · " + t.d.lastTS.Local().Format("2006-01-02 15:04")
	}
	var back []string
	if m := t.d.permMode; m != "" && m != "default" && m != "bypass" && m != "yolo" {
		back = append(back, "the mode "+m)
	}
	if n := t.d.permRules; n > 0 {
		word := "allow rules"
		if n == 1 {
			word = "allow rule"
		}
		back = append(back, fmt.Sprintf("%d %s", n, word))
	}
	if len(back) > 0 {
		s += ". Back as they were: " + strings.Join(back, " and ")
	}
	return line(s, capReason)
}

// applyLog folds one log event into the State and sends what it means.
func (t *Translator) applyLog(e events.Event) {
	if e.Seq != 0 {
		if e.Seq <= t.d.logSeq {
			return
		}
		t.d.logSeq = e.Seq
	}
	if !e.TS.IsZero() && e.TS.After(t.d.lastTS) {
		t.d.lastTS = e.TS
	}
	ts, at := t.logTime(e.TS)
	t.chA = t.chA[:0]
	t.st.Apply(e)
	t.d.fed, t.d.feedN = t.st.FeedSince(t.d.feedN)
	agents := append([]string(nil), t.chA...)
	if model, known := t.rosterModel(uiID(e.Agent)); rosterEvent(e, model, known) {
		t.syncRoster()
	}
	for _, id := range agents {
		t.seen(id)
	}
	t.publishRoster()
	t.derive(e, ts, at)
	t.d.fed = nil
	for _, id := range agents {
		if !nonAgent(id) {
			t.refreshAgent(id, ts, false)
		}
	}
}

// rosterModel is the model the roster names for an agent, and whether it names the agent at all.
func (t *Translator) rosterModel(uid string) (string, bool) {
	for _, e := range t.d.ros.list {
		if e.ID == uid {
			return e.Model, true
		}
	}
	return "", false
}

// rosterEvent reports whether an event can change the roster: a child agent started, the session's start, an agent restored, or the
// first request of an agent whose model the roster does not know (model is what the roster names, known whether it names the agent).
// The roster is rebuilt only then, so that the work per event stays small.
func rosterEvent(e events.Event, model string, known bool) bool {
	switch e.Type {
	case events.TypeAgentSpawn, events.TypeSessionStart, events.TypeAgentRestore:
		return true
	case events.TypeModelRequest:
		return !known || model == ""
	}
	return false
}

// derive sends the events one log event means, by its type.
func (t *Translator) derive(e events.Event, ts float64, at int64) {
	hid := e.Agent
	// a turn is the largest event there is, and both the message mark and the row want it: it is decoded once, here
	var turn *core.Turn
	if e.Type == events.TypeTurnAppend && (isMain(e.Agent) || (t.d.logOnly && len(e.Data) <= maxTurnData)) {
		turn = decodeTurn(e.Data)
	}
	t.d.mark.see(e, turn)
	switch e.Type {
	case events.TypeUserInput:
		t.userInput(e, ts, at)
	case events.TypeTurnAppend:
		t.turnAppend(e, turn, ts, at)
	case events.TypeToolCall:
		t.toolCall(e, ts, at)
	case events.TypeToolResult:
		t.toolResult(e, ts, at)
	case typePlanClear, typeGoalStart:
		t.planCleared(e, ts, at)
	case events.TypeModelRequest:
		var p struct {
			Req   string `json:"req"`
			Agent string `json:"agent"`
			Kind  string `json:"kind"`
		}
		if json.Unmarshal(e.Data, &p) == nil {
			who := firstNonEmpty(p.Agent, hid)
			t.setSide(who+"|"+p.Req, p.Kind != "" && p.Kind != "main")
			if t.d.logOnly {
				t.flushPendOf(uiID(who), ts)
			}
		}
	case events.TypeModelResponse:
		t.response(e, ts, at)
	case events.TypeModelError:
		t.modelError(e, ts)
	case "notice":
		var p struct {
			Level   string `json:"level"`
			Msg     string `json:"msg"`
			Message string `json:"message"`
		}
		if json.Unmarshal(e.Data, &p) == nil {
			uid := uiID(hid)
			if nonAgent(hid) {
				uid = mainID
			}
			t.noticeAt(uid, p.Level, firstNonEmpty(p.Msg, p.Message), ts, at, false)
		}
	case events.TypeAgentEnd, events.TypeAgentCancel:
		if t.d.logOnly {
			t.flushPendOf(uiID(hid), ts)
		}
		if !nonAgent(hid) {
			if !t.d.history {
				t.applyQueued() // the reasoning and text the run sent before it ended, still queued, first: they end with it
			}
			t.endThink(uiID(hid), ts) // a run that ended or was cancelled mid-reasoning: its reasoning ends with it
		}
	case events.TypeAgentState:
		// A child's turn ends with its state, not with a request or an agent.end: its last tool rows are complete then.
		if t.d.logOnly {
			var p struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(e.Data, &p) == nil && p.ID != "" {
				t.flushPendOf(uiID(p.ID), ts)
			}
		}
		var st struct {
			ID    string `json:"id"`
			State string `json:"state"`
		}
		ended := json.Unmarshal(e.Data, &st) == nil && st.ID != "" && !nonAgent(st.ID) && st.State != "" && st.State != "queued" && st.State != "running"
		if ended && !t.d.history {
			// what the child sent before its turn ended, still queued, first: its reasoning and text precede the rows that end
			// the turn, and its reasoning ends with the turn too
			t.applyQueued()
		}
		if ended {
			// its prose still waiting for a word's end ("Done", with nothing after it) is sent now: the turn has no more words
			if m := t.d.msgs[uiID(st.ID)]; m != nil {
				t.flushMsg(m, ts, true)
			}
		}
		t.feedRows(e, ts, at)
		if ended {
			t.endThink(uiID(st.ID), ts) // a child's turn ended (done, failed, cancelled, closed): its reasoning ends with it
		}
		var c struct {
			Cost float64 `json:"cost_usd"`
		}
		if !t.d.history && !nonAgent(hid) && json.Unmarshal(e.Data, &c) == nil && c.Cost > 0 {
			// the cost a state reports (an external agent's, which makes no requests of the session's) reaches the agent's figures now
			t.sendUse(hid, ts, false)
		}
	case events.TypeAgentSpawn, state.TypeAgentMerge, events.TypeCompactReject, events.TypeLayerCommit, "sink.panic", events.TypeToolJob:
		t.feedRows(e, ts, at)
	case "agent.panic", "tool.panic", "supervisor.panic":
		var p struct {
			ID    string `json:"id"`
			Agent string `json:"agent"`
			Name  string `json:"name"`
			Panic string `json:"panic"`
		}
		if json.Unmarshal(e.Data, &p) == nil {
			who := uiID(firstNonEmpty(p.ID, p.Agent, hid))
			if nonAgent(who) {
				who = ""
			}
			what := firstNonEmpty(who, "the session")
			if e.Type == "tool.panic" {
				what = "tool " + firstNonEmpty(p.Name, "a tool")
			}
			t.sysRow(mainID, "⚠", "⚠ "+what+" crashed: "+firstLine(p.Panic), who, ts, at)
		}
	case events.TypeCacheAnomaly:
		var p struct {
			Kind         string `json:"kind"`
			ExpectedRead int    `json:"expected_read"`
			ActualRead   int    `json:"actual_read"`
			ImageTokens  int    `json:"image_tokens"`
		}
		if json.Unmarshal(e.Data, &p) == nil && !nonAgent(hid) {
			kind := firstNonEmpty(p.Kind, "unknown")
			b := &wire.Break{ID: uiID(hid), Kind: line(kind, capID), Read: max(p.ActualRead, 0), Expected: max(p.ExpectedRead, 0),
				Why: line(anomalyWhy(kind), capWhy), ImageTokens: p.ImageTokens}
			// the State has the anomaly with the cost of its miss; the rule of the terminal's chat decides whether a person is told
			an, ok := t.st.AnomalyAt(e.Seq)
			if !ok {
				an = state.Anomaly{Kind: kind}
			}
			b.Layer = line(an.Layer, capID)
			if an.MissKnown {
				b.MissUSD = an.MissUSD
			}
			show, capped := t.d.breaks.Say(an, false)
			b.Quiet = !show
			if capped {
				t.sysRow(mainID, "⚠", "⚠ "+state.EndpointBreaksCapped+" (the Cache view has each one)", "", ts, at)
			}
			t.put(b, ts, at, nil)
		}
	case events.TypeCompactCommit:
		t.compact(e, ts, at)
	case state.TypePlugins:
		var p struct {
			Profile string   `json:"profile"`
			Off     []string `json:"off"`
		}
		if json.Unmarshal(e.Data, &p) == nil && (len(p.Off) > 0 || p.Profile != "standard") {
			off := "none"
			if len(p.Off) > 0 {
				off = strings.Join(p.Off[:min(len(p.Off), 24)], ", ")
				if len(p.Off) > 24 {
					off += fmt.Sprintf(" and %d more", len(p.Off)-24)
				}
			}
			t.sysRow(mainID, "◇", line("plugins: profile "+firstNonEmpty(p.Profile, "standard")+"; off: "+off, capWhy), "", ts, at)
		}
	case state.TypePluginState:
		var p struct {
			ID, State, Reason string
		}
		if json.Unmarshal(e.Data, &p) == nil && p.ID != "" {
			t.sysRow(mainID, "⚠", line("plugin "+p.ID+" is "+p.State+": "+p.Reason, capWhy), "", ts, at)
		}
	case state.TypeGoalState:
		t.goalState(e, ts, at)
	case state.TypeGoalJudge:
		t.goalJudge(e, ts, at)
	case state.TypeCheckpoint:
		t.checkpoint(e, ts, at)
	case state.TypeCheckpointRestore:
		if t.d.logOnly {
			var p struct {
				ID    string   `json:"id"`
				Files []string `json:"files"`
			}
			if json.Unmarshal(e.Data, &p) == nil {
				t.sysRow(mainID, "↺", fmt.Sprintf("↺ restored %s: %d files", cidOf(p.ID), len(p.Files)), "", ts, at)
			}
		}
	case state.TypeWebAction:
		if t.d.logOnly {
			var p struct {
				Action      string  `json:"action"`
				Detail      string  `json:"detail"`
				Carried     float64 `json:"carried"`
				CarriedList float64 `json:"carried_list"`
				CarriedFrom string  `json:"carried_from"`
				Continues   string  `json:"continues"`
			}
			if json.Unmarshal(e.Data, &p) == nil && p.Action == ActionOrigin {
				t.put(&wire.Say{Who: "sys", Glyph: "⑂", Text: line(p.Detail, capReason), Origin: true, Carried: max(p.Carried, 0), CarriedList: max(p.CarriedList, 0),
					CarriedFrom: line(p.CarriedFrom, 100), Continues: line(p.Continues, 100)}, ts, at, nil)
			} else if p.Action != "" {
				t.sysRow(mainID, "❯", strings.TrimSpace(p.Action+": "+p.Detail), "", ts, at)
			}
		}
	case events.TypeUserSteer:
		if t.d.logOnly {
			var p struct {
				Text string `json:"text"`
				To   string `json:"to"`
			}
			if json.Unmarshal(e.Data, &p) == nil && p.Text != "" {
				t.put(&wire.Steer{To: uiID(firstNonEmpty(p.To, mainID)), Text: line(p.Text, capReason)}, ts, at, nil)
			}
		}
	case events.TypeSessionStart:
		t.d.ended = false
		var p struct {
			Root  string `json:"root"`
			Cwd   string `json:"cwd"`
			Model string `json:"model"`
		}
		if json.Unmarshal(e.Data, &p) == nil {
			if t.d.root == "" {
				t.d.root = firstNonEmpty(p.Root, p.Cwd)
			}
			if p.Model != "" {
				t.publishWatchedMeta(wire.MetaPatch{Model: &p.Model})
			}
		}
	case events.TypeSessionEnd:
		t.d.ended = true
	case events.TypePermState:
		var p struct {
			Mode  string   `json:"mode"`
			Allow []string `json:"allow"`
		}
		if json.Unmarshal(e.Data, &p) == nil {
			t.d.permMode, t.d.permRules = p.Mode, len(p.Allow)
			if p.Mode != "" {
				t.publishWatchedMeta(wire.MetaPatch{Mode: &p.Mode})
			}
		}
	}
}

// publishWatchedMeta tells the read-only tab of a session another process runs (Follow) what the session runs on and how far it may
// go, as the log says it: the tab has no session of its own to ask. The history of a tab's own session says nothing: its meta is the
// session's now.
func (t *Translator) publishWatchedMeta(p wire.MetaPatch) {
	if t.d.logOnly && !t.d.history && t.cfg.Publish != nil {
		t.cfg.Publish(wire.Frame{Type: "meta", Tab: t.cfg.Tab, Data: wire.MetaFrame{Tab: t.cfg.Tab, Patch: p}, Critical: true})
	}
}

// setSide remembers whether a request was a side request, bounded.
func (t *Translator) setSide(key string, side bool) {
	if len(t.d.reqSide) >= 4096 {
		t.d.reqSide = map[string]bool{}
	}
	t.d.reqSide[key] = side
}

// isMain reports whether the agent is the one the person talks to ("mgr" is an older host's name for it).
func isMain(hid string) bool { return hid == "main" || hid == "mgr" }

// MessageMark finds where each message to the main agent starts in a session's log. A message is recorded as the beginning of the
// checkpoint of its turn (one that holds no file yet; the others tell of the files of an earlier turn), its turn and then its user.input: a rewind or fork "before the message" is before the first of them, as the host's own point is
// (a point at the user.input would leave the message itself in the conversation). See takes every event in order, and Point, at a
// user.input, ends the message.
type MessageMark struct {
	from uint64 // where the message being read starts, 0 between messages
}

// See takes the next event of the log.
func (m *MessageMark) See(e events.Event) {
	var turn *core.Turn
	if e.Type == events.TypeTurnAppend && isMain(e.Agent) {
		turn = decodeTurn(e.Data)
	}
	m.see(e, turn)
}

// decodeTurn reads the turn of a turn.append, nil when it is not one.
func decodeTurn(data []byte) *core.Turn {
	var turn core.Turn
	if json.Unmarshal(data, &turn) != nil {
		return nil
	}
	return &turn
}

// maxTurnData is the largest turn a translation reads into rows.
const maxTurnData = 16 << 20

// see is See with the event's turn already decoded (nil when it is not a turn.append of the main agent or does not decode).
func (m *MessageMark) see(e events.Event, turn *core.Turn) {
	first := func() {
		if m.from == 0 {
			m.from = e.Seq
		}
	}
	switch {
	case e.Type == state.TypeCheckpoint:
		var c struct {
			Count int `json:"count"`
		}
		if json.Unmarshal(e.Data, &c) == nil && c.Count == 0 {
			m.from = e.Seq
		}
	case !isMain(e.Agent):
	case e.Type == events.TypeTurnAppend:
		if turn != nil && turn.Role == core.RoleUser && !slices.ContainsFunc(turn.Blocks, func(b core.Block) bool { return b.Kind == core.BlockToolResult }) {
			first()
		} else {
			m.from = 0
		}
	case e.Type != events.TypeUserInput:
		m.from = 0
	}
}

// Point is the point of the message whose user.input e is, and ends the message.
func (m *MessageMark) Point(e events.Event) uint64 {
	if !isMain(e.Agent) {
		return e.Seq
	}
	point := m.from
	m.from = 0
	if point == 0 {
		point = e.Seq
	}
	return point
}

// userInput is user.input: the person's line to the main agent (a say you row in a log-only translation; always a line of the
// composer's history) and, in a followed log, the start of a turn.
func (t *Translator) userInput(e events.Event, ts float64, at int64) {
	point := t.d.mark.Point(e)
	var p struct {
		Text   string   `json:"text"`
		Origin string   `json:"origin"`
		Images []string `json:"images"`
	}
	if json.Unmarshal(e.Data, &p) != nil || (p.Origin != "" && p.Origin != "user") || !isMain(e.Agent) {
		return
	}
	t.d.addHist(text(p.Text, capEvent))
	if !t.d.logOnly {
		return
	}
	say := text(p.Text, capEvent)
	for _, ref := range p.Images {
		if events.ValidHash(core.Hash(ref)) {
			say += " " + agent.ImageToken(core.Hash(ref), "") // the page shows the picture the person attached
		}
	}
	t.put(&wire.Say{Who: "you", Text: say, Point: point}, ts, at, nil)
	if !t.d.history {
		t.put(&wire.Turn{S: "start"}, ts, at, nil)
		t.d.turnOpen = true
	}
}

// turnAppend is turn.append: in a log-only translation, the main agent's answer (a say row), a child agent's message (a stream that
// names it) and the output of tool calls (the rows waiting for it).
func (t *Translator) turnAppend(e events.Event, turn *core.Turn, ts float64, at int64) {
	if !t.d.logOnly || turn == nil || len(e.Data) > maxTurnData {
		return
	}
	uid := uiID(e.Agent)
	switch turn.Role {
	case core.RoleAssistant:
		if nonAgent(e.Agent) {
			return
		}
		var b strings.Builder
		calls := false
		for _, blk := range turn.Blocks {
			switch {
			case blk.Kind == core.BlockText && blk.Text != "":
				if b.Len() > 0 {
					b.WriteString("\n\n")
				}
				b.WriteString(blk.Text)
			case blk.Kind == core.BlockToolUse:
				calls = true
			}
		}
		if !isMain(e.Agent) {
			t.wholeMessage(uid, b.String(), ts, at)
			return
		}
		t.wholeMessage(mainID, b.String(), ts, at)
		if !calls {
			// an answer that calls no tool ends the turn
			t.put(&wire.Final{Spent: t.spentNow()}, ts, at, nil)
			if !t.d.history && t.d.turnOpen {
				t.put(&wire.Turn{S: "end"}, ts, at, nil)
				t.d.turnOpen = false
			}
		}
	case core.RoleUser:
		for _, blk := range turn.Blocks {
			if blk.Kind != core.BlockToolResult {
				continue
			}
			if p := t.d.pend[callKey(uid, blk.ToolID)]; p != nil {
				var b strings.Builder
				for _, r := range blk.Result {
					if r.Kind == core.BlockText {
						b.WriteString(r.Text)
					}
					if b.Len() > 1<<16 {
						break
					}
				}
				p.text, p.hasText = b.String(), true
				if blk.IsError {
					p.isErr = true
				}
			}
		}
		t.flushPendOf(uid, ts)
	}
}

// pendTool is a tool row of a log-only translation, waiting for the output its turn.append carries.
type pendTool struct {
	uid, tid, name string
	input          json.RawMessage
	ts             float64
	at             int64
	hasResult      bool
	isErr          bool
	refused        bool
	meta           map[string]any
	ms             int64
	own            bool // ms is the tool's own time (sinkItem.own)
	text           string
	hasText        bool
	images         []string  // the blob references of the pictures the call returned (tool.result images)
	slot           int       // the history place kept for the row, or -1
	rw             time.Time // when its result was read (the translator's clock)
}

// pendGrace is how long a followed log's step may go without the turn.append that carries its output, after the last result of
// its calls, before its rows are sent with what the log has.
const pendGrace = 2 * time.Second

// toolCall is tool.call: the plan of the main agent (any translation), a tool row waiting for its result (log-only), and the end of
// a sink hold (the log has caught up with the tool start the sink showed).
func (t *Translator) toolCall(e events.Event, ts float64, at int64) {
	var p struct {
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		As    string          `json:"as"`
		Input json.RawMessage `json:"input"`
	}
	if len(e.Data) > maxDecodedInput || json.Unmarshal(e.Data, &p) != nil {
		return
	}
	name := firstNonEmpty(p.As, p.Name)
	uid := uiID(e.Agent)
	if h, ok := t.d.hold[uid]; ok && (h.tid == "" || h.tid == p.ID) {
		delete(t.d.hold, uid)
	}
	if name == "plan" && isMain(e.Agent) {
		t.planCall(e.Agent, p.ID, p.Input, ts, at)
	}
	if !t.d.logOnly || nonAgent(e.Agent) || p.ID == "" {
		return
	}
	if len(t.d.pend) >= maxPend {
		t.flushPend(time.Time{}, true)
	}
	pt := &pendTool{uid: uid, tid: p.ID, name: name, input: p.Input, ts: ts, at: at, slot: -1}
	if t.d.history {
		pt.slot = t.d.histPut(histEntry{}, t.lim.History) // the row's place: the transcript keeps the order of the calls
	}
	t.d.pend[callKey(uid, p.ID)] = pt
}

// planCall is a call of the plan tool by the main agent: the whole plan, normalized as the tool does.
func (t *Translator) planCall(agent, id string, input json.RawMessage, ts float64, at int64) {
	var in struct {
		Items []plan.Item `json:"items"`
	}
	if json.Unmarshal(input, &in) != nil {
		return
	}
	items, err := plan.NormalizeSaved(in.Items, false)
	if err != nil {
		return
	}
	uid := uiID(agent)
	pp := t.d.plans[uid]
	items, _ = plan.KeepDone(pp.items, items) // as the plan tool keeps them
	ev := &wire.Plan{Steps: make([]string, 0, len(items)), St: make([]string, 0, len(items))}
	eff, ms := make([]float64, len(items)), make([]string, len(items))
	for i, it := range items {
		eff[i], ms[i] = float64(it.Effort), it.Milestone
		if it.Effort > 0 {
			ev.Eff = eff
		}
		if it.Milestone != "" {
			ev.Mile = ms
		}
		ev.Steps = append(ev.Steps, line(it.Step, capPlan))
		st := "pending"
		switch it.Status {
		case plan.Doing:
			st = "act"
		case plan.Done:
			st = "done"
		}
		ev.St = append(ev.St, st)
	}
	t.d.plans[uid] = pendPlan{id: id, shown: ev, prev: pp.shown, items: items, prevItems: pp.items}
	t.put(ev, ts, at, nil)
}

// The events that start the main agent's plan over (session.TypePlanClear, the person's clear; a goal's start), as the session's
// restorePlans reads them.
const (
	typePlanClear = "plan.clear"
	typeGoalStart = "goal.start"
)

// planCleared is a plan the person cleared, or a goal's start, which clears the main agent's: the page shows no plan, and the next
// call's finished steps are not merged with the old one's.
func (t *Translator) planCleared(e events.Event, ts float64, at int64) {
	ids := []string{e.Agent}
	if e.Type == typeGoalStart {
		ids = []string{"main", "mgr"}
	}
	shown := false
	for _, a := range ids {
		uid := uiID(a)
		if _, had := t.d.plans[uid]; had {
			shown = true
		}
		delete(t.d.plans, uid)
	}
	if shown && e.Type == typePlanClear {
		t.put(&wire.Plan{Steps: []string{}, St: []string{}}, ts, at, nil)
	}
}

// pendPlan is the plan the page shows for an agent: the last call's, and the one before it, which the page goes back to when the
// tool refuses the call (planResult).
type pendPlan struct {
	id          string
	shown, prev *wire.Plan
	// items and prevItems are the plans shown and prev stand for, which the next call's finished steps are kept against.
	items, prevItems []plan.Item
}

// planResult takes back a plan the tool refused: the page shows the one before it again.
func (t *Translator) planResult(agent, id string, isErr bool, ts float64, at int64) {
	uid := uiID(agent)
	pp, ok := t.d.plans[uid]
	if !ok || id == "" || pp.id != id || !isErr {
		return
	}
	prev := pp.prev
	if prev == nil {
		prev = &wire.Plan{Steps: []string{}, St: []string{}}
	}
	t.d.plans[uid] = pendPlan{shown: prev, items: pp.prevItems}
	t.put(prev, ts, at, nil)
}

// toolResult is tool.result: in a log-only translation, the outcome of a waiting tool row.
func (t *Translator) toolResult(e events.Event, ts float64, at int64) {
	var p struct {
		ID      string         `json:"id"`
		Error   bool           `json:"error"`
		Refused bool           `json:"refused"`
		Ms      int64          `json:"ms"`
		Waited  *int64         `json:"waited_ms"`
		Meta    map[string]any `json:"meta"`
		Images  []string       `json:"images"`
	}
	if json.Unmarshal(e.Data, &p) != nil {
		return
	}
	if isMain(e.Agent) {
		t.planResult(e.Agent, p.ID, p.Error, ts, at)
	}
	if !t.d.logOnly {
		return
	}
	if pt := t.d.pend[callKey(uiID(e.Agent), p.ID)]; pt != nil {
		pt.hasResult, pt.isErr, pt.refused, pt.meta, pt.ms, pt.own = true, p.Error, p.Refused, p.Meta, p.Ms, p.Waited != nil
		pt.images = p.Images
		pt.rw = t.now()
	}
}

// flushPendOf sends the agent's tool rows that have their result.
func (t *Translator) flushPendOf(uid string, ts float64) {
	var ready []*pendTool
	for id, p := range t.d.pend {
		if p.uid == uid && p.hasResult {
			delete(t.d.pend, id)
			ready = append(ready, p)
		}
	}
	sortPend(ready)
	for _, p := range ready {
		t.sendPend(p)
	}
}

// flushPend sends the waiting tool rows of the steps that are over and whose output has not come: every call of the agent's step
// has its result and the last one was read pendGrace ago (a turn.append normally follows at once; one that does not, because the
// writer was stopped, must not hold the rows for ever). A call of the step that is still running keeps the rows of its quicker
// siblings waiting, since their output comes with the step's. A translation that reads a whole log (Replay) waits for nothing:
// its rows are sent when their output comes, or at the log's end. all sends every row that has its result now.
func (t *Translator) flushPend(now time.Time, all bool) {
	var ready []*pendTool
	switch {
	case all:
		for id, p := range t.d.pend {
			delete(t.d.pend, id)
			if p.hasResult {
				ready = append(ready, p)
			}
		}
	case !t.d.exactPend:
		last, running := map[string]time.Time{}, map[string]bool{}
		for _, p := range t.d.pend {
			switch {
			case !p.hasResult:
				running[p.uid] = true
			case p.rw.After(last[p.uid]):
				last[p.uid] = p.rw
			}
		}
		for id, p := range t.d.pend {
			if p.hasResult && !running[p.uid] && now.Sub(last[p.uid]) >= pendGrace {
				delete(t.d.pend, id)
				ready = append(ready, p)
			}
		}
	}
	sortPend(ready)
	for _, p := range ready {
		t.sendPend(p)
	}
}

// sortPend orders tool rows by their time, then their call id.
func sortPend(ps []*pendTool) {
	for i := 1; i < len(ps); i++ {
		for j := i; j > 0 && (ps[j].ts < ps[j-1].ts || (ps[j].ts == ps[j-1].ts && ps[j].tid < ps[j-1].tid)); j-- {
			ps[j], ps[j-1] = ps[j-1], ps[j]
		}
	}
}

// sendPend sends a log-only tool row, at the time of its call.
func (t *Translator) sendPend(p *pendTool) {
	in := decodeInput(p.input)
	it := sinkItem{op: opToolEnd, tid: p.tid, tool: p.name, isErr: p.isErr, took: time.Duration(p.ms) * time.Millisecond, own: p.own}
	if p.name == "agent" && !p.isErr {
		it.spawned = str(p.meta["id"])
	}
	it.arg = rowArg(t.root(), p.name, &in, it.spawned)
	resultDetails(&it, t.root(), p.name, &in, p.text, p.meta)
	if p.refused && p.isErr {
		it.refused = true
	}
	it.images = p.images
	if t.d.history && p.slot >= 0 {
		t.d.histSlot = p.slot
	}
	t.toolEnd(p.uid, &it, p.ts, p.at)
	t.d.histSlot = -1
}
