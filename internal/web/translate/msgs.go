package translate

import (
	"strconv"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/tui/state"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// A message is an answer being streamed (say for the main agent, stream for a child agent) or a file's content shown as it is written (a
// code stream). Its first event carries mid = "m" + its seq; the rest of its text follows as more events, at most one per message
// per 100 ms, cut where a secret cannot be split; end closes it. A message is capped at 64 KiB: past it, end is sent and the rest is
// dropped.
type message struct {
	uid       string
	mid       string
	opened    bool
	stream    bool // sent as stream events: a child agent's prose, or a code stream of any agent
	code      bool
	think     bool // the model's reasoning: a stream with Think set, for any agent
	pending   strings.Builder
	waitSince float64 // when the oldest pending text arrived
	lastFlush float64
	sent      int
	capped    bool
}

// moreGap is the least time between two more events of a message.
const moreGap = 0.1

// textDelta adds a delta to the agent's open message, opening one if needed.
func (t *Translator) textDelta(uid, delta string, ts float64) {
	m := t.d.msgs[uid]
	if m == nil {
		m = &message{uid: uid, stream: uid != mainID, lastFlush: ts}
		t.d.msgs[uid] = m
	}
	if m.capped {
		return
	}
	if m.pending.Len() == 0 {
		m.waitSince = ts
	}
	m.pending.WriteString(delta)
	if !m.opened {
		t.flushMsg(m, ts, false) // the first words open it at once
	}
}

// flushMsg sends a message's pending text: the opening event, or a more. force sends all of it (the message ends); otherwise text
// after the last white space waits for the next flush, unless it has waited a second.
func (t *Translator) flushMsg(m *message, ts float64, force bool) {
	p := m.pending.String()
	if p == "" {
		return
	}
	ready, rest := safeSplit(p, force || ts-m.waitSince >= 1)
	if ready == "" {
		return
	}
	m.pending.Reset()
	m.pending.WriteString(rest)
	m.waitSince = ts
	m.lastFlush = ts
	for ready != "" {
		chunk := cutBytes(ready, capEvent)
		if chunk == "" {
			chunk = ready
		}
		ready = ready[len(chunk):]
		if m.sent+len(chunk) > capMessage {
			chunk = cutBytes(chunk, max(capMessage-m.sent, 0))
			ready = ""
			m.capped = true
		}
		out := text(chunk, capEvent)
		m.sent += len(chunk)
		if !m.opened {
			t.openMsg(m, out, ts)
		} else if out != "" {
			t.put(&wire.More{Mid: m.mid, Text: out}, ts, 0, nil)
		}
		if m.capped {
			t.put(&wire.More{Mid: m.mid, End: true}, ts, 0, nil)
			m.pending.Reset()
			return
		}
	}
}

// openMsg sends a message's first event: say for the main agent, stream for a child agent.
func (t *Translator) openMsg(m *message, txt string, ts float64) {
	m.opened = true
	if m.think {
		e := &wire.Stream{ID: m.uid, Text: txt, Think: true}
		t.put(e, ts, 0, func(seq uint64) {
			m.mid = "m" + strconv.FormatUint(seq, 10)
			e.Mid = m.mid
		})
		return
	}
	if !m.stream {
		e := &wire.Say{Who: mainID, Text: txt, Stream: true, Rate: 240}
		t.put(e, ts, 0, func(seq uint64) {
			m.mid = "m" + strconv.FormatUint(seq, 10)
			e.Mid = m.mid
		})
		return
	}
	e := &wire.Stream{ID: m.uid, Text: txt, Rate: 240}
	t.put(e, ts, 0, func(seq uint64) {
		m.mid = "m" + strconv.FormatUint(seq, 10)
		e.Mid = m.mid
	})
}

// endMsg ends the agent's open prose message: what is pending is sent, then end (with reset: a retried request; the pending text is
// dropped).
func (t *Translator) endMsg(uid string, ts float64, reset bool) {
	m := t.d.msgs[uid]
	if m == nil {
		return
	}
	delete(t.d.msgs, uid)
	t.closeMsg(m, ts, reset)
}

// closeMsg ends a message.
func (t *Translator) closeMsg(m *message, ts float64, reset bool) {
	if !reset {
		t.flushMsg(m, ts, true)
	}
	if !m.opened || m.capped {
		return
	}
	t.put(&wire.More{Mid: m.mid, End: true, Reset: reset}, ts, 0, nil)
}

// thinkDelta adds a delta of the model's reasoning to the agent's open reasoning stream, opening one if needed.
func (t *Translator) thinkDelta(uid, delta string, ts float64) {
	m := t.d.thinks[uid]
	if m == nil {
		m = &message{uid: uid, stream: true, think: true, lastFlush: ts}
		t.d.thinks[uid] = m
	}
	if m.capped {
		return
	}
	if m.pending.Len() == 0 {
		m.waitSince = ts
	}
	m.pending.WriteString(delta)
	if !m.opened {
		t.flushMsg(m, ts, false)
	}
}

// heldThink is a reasoning stream a text boundary would close, held while the next item decides: a provider that emits the last
// chunk of a thought as its own delta right after the boundary (only the punctuation the sentence ends on) has that chunk join the
// thought it left, before any end is sent; a real answer or a new thought closes the held one first.
type heldThink struct {
	msg    *message
	heldAt float64
}

// holdThink holds the agent's open reasoning instead of closing it (applySink's text boundary).
func (t *Translator) holdThink(uid string, ts float64) {
	if m := t.d.thinks[uid]; m != nil && !m.capped {
		t.flushMsg(m, ts, true)
		delete(t.d.thinks, uid)
		t.d.heldThink = t.d.heldThink[:0]
		t.d.heldThink = append(t.d.heldThink, heldThink{msg: m, heldAt: ts})
	}
}

// closeHeldThink closes a held reasoning stream.
func (t *Translator) closeHeldThink(ts float64) {
	for _, h := range t.d.heldThink {
		t.closeMsg(h.msg, ts, false)
	}
	t.d.heldThink = nil
}

// joinHeldThink appends a reasoning delta to the held stream when it is only leftover punctuation of the thought it left: short,
// punctuation and white space only, within a short time of the boundary, and from the agent whose thought it is. It reports whether
// the delta joined.
func (t *Translator) joinHeldThink(uid, delta string, ts float64) bool {
	if len(t.d.heldThink) == 0 {
		return false
	}
	h := t.d.heldThink[len(t.d.heldThink)-1]
	if h.msg.uid != uid || h.msg.capped || !isThinkFragment(delta) || ts-h.heldAt > thinkFragmentGap {
		return false
	}
	h.msg.pending.WriteString(delta)
	t.flushMsg(h.msg, ts, true) // the fragment is the sentence's last word: send it at once, do not wait for a white space
	return true
}

const thinkFragmentGap = 2

// thinkFragment is the most a leftover fragment may be to join the thought it left: a few characters, never words.
const thinkFragment = 8

// isThinkFragment reports whether delta is a fragment of leftover punctuation of a thought that just ended: short, and only
// punctuation and white space, never a letter or a digit. Anything else is a thought of its own.
func isThinkFragment(delta string) bool {
	if delta == "" || len(delta) > thinkFragment {
		return false
	}
	for _, r := range delta {
		if r > ' ' && !strings.ContainsRune(".,!?;:\"')]}", r) {
			return false
		}
	}
	return true
}

// endThink ends the agent's open reasoning: its answer or its next tool call has begun, or its response ended.
func (t *Translator) endThink(uid string, ts float64) {
	t.closeHeldThink(ts)
	if m := t.d.thinks[uid]; m != nil {
		delete(t.d.thinks, uid)
		t.closeMsg(m, ts, false)
	}
}

// endAll ends every open message.
func (t *Translator) endAll(ts float64) {
	t.closeHeldThink(ts)
	for _, uid := range sortedKeys(t.d.thinks) {
		t.endThink(uid, ts)
	}
	for _, uid := range sortedKeys(t.d.msgs) {
		t.endMsg(uid, ts, false)
	}
	for _, key := range sortedKeys(t.d.codes) {
		m := t.d.codes[key]
		delete(t.d.codes, key)
		t.closeMsg(m, ts, false)
	}
}

// flushMessages sends the pending text of the messages whose gap has passed.
func (t *Translator) flushMessages(ts float64) {
	for _, uid := range sortedKeys(t.d.msgs) {
		if m := t.d.msgs[uid]; m.pending.Len() > 0 && ts-m.lastFlush >= moreGap {
			t.flushMsg(m, ts, false)
		}
	}
	for _, uid := range sortedKeys(t.d.thinks) {
		if m := t.d.thinks[uid]; m.pending.Len() > 0 && ts-m.lastFlush >= moreGap {
			t.flushMsg(m, ts, false)
		}
	}
}

// wholeMessage sends a whole message of an agent at once (a history answer): for the main agent a say with the first 16 KiB, then
// more events with the rest up to 64 KiB and end when there was more than one event; for a child a stream that names it and its
// message, then more events with the rest and always an end.
func (t *Translator) wholeMessage(uid, txt string, ts float64, at int64) {
	txt = text(txt, capMessage)
	if strings.TrimSpace(txt) == "" {
		return
	}
	first := cutBytes(txt, capEvent)
	rest := txt[len(first):]
	var mid string
	if uid == mainID {
		say := &wire.Say{Who: mainID, Text: first, Stream: false}
		t.put(say, ts, at, func(seq uint64) {
			if rest != "" {
				mid = "m" + strconv.FormatUint(seq, 10)
				say.Mid = mid
			}
		})
	} else {
		st := &wire.Stream{ID: uid, Text: first}
		t.put(st, ts, at, func(seq uint64) {
			mid = "m" + strconv.FormatUint(seq, 10)
			st.Mid = mid
		})
	}
	if rest == "" && uid == mainID {
		return
	}
	// The seq of a history event is given when the history is journalled, so the continuation names the message through the same
	// closure.
	for rest != "" {
		chunk := cutBytes(rest, capEvent)
		rest = rest[len(chunk):]
		more := &wire.More{Text: chunk}
		t.put(more, ts, at, func(uint64) { more.Mid = mid })
	}
	end := &wire.More{End: true}
	t.put(end, ts, at, func(uint64) { end.Mid = mid })
}

// toolRun is a tool call seen starting through the sink: when, and how long it has waited for an answer to a question.
type toolRun struct {
	agent  string
	start  time.Time
	waited time.Duration
}

// applySink translates one queued sink call.
func (t *Translator) applySink(it *sinkItem) {
	ts := t.sessT(it.at)
	uid := t.seen(it.agent)
	if uid == "" {
		uid = mainID // a notice of the session itself
	}
	t.publishRoster()
	switch it.op {
	case opText:
		// the answer begins: a trailing reasoning fragment of the sentence before it may still join, so the thought is held, not
		// closed; the next item decides (another fragment joins it, anything else closes it).
		t.closeHeldThink(ts)
		t.holdThink(uid, ts)
		t.textDelta(uid, it.text, ts)
	case opThink:
		if t.joinHeldThink(uid, it.text, ts) {
			break
		}
		t.closeHeldThink(ts)
		t.thinkDelta(uid, it.text, ts)
	case opResponse:
		t.endThink(uid, ts)
		t.endMsg(uid, ts, false)
	case opReset:
		t.endThink(uid, ts)
		t.endMsg(uid, ts, true)
	case opNotice:
		t.notice(uid, it.level, it.text, ts, true)
	case opToolStart:
		t.toolStart(uid, it, ts)
	case opToolEnd:
		t.toolEnd(uid, it, ts, 0)
	}
	t.publishRoster()
}

// nameJob resolves references on the translator loop even if the log lags behind the sink.
func (t *Translator) nameJob(it *sinkItem) {
	if it.tool == "bash" && it.op == opToolEnd && !it.isErr {
		t.jobs.Remember(it.job, it.arg, "")
	}
	if it.tool != "bash_output" && it.tool != "bash_kill" {
		return
	}
	label := t.jobs.Lookup(it.job)
	if label == "" {
		label = t.st.JobLabel(it.job)
	}
	if label != "" {
		action := "Output"
		if it.tool == "bash_kill" {
			action = "Stop"
		}
		it.arg = action + " · " + label
		it.summary = it.arg
	}
}

// toolStart ends the agent's prose, shows the agent at the tool at once, and opens the code stream of a write.
func (t *Translator) toolStart(uid string, it *sinkItem, ts float64) {
	t.nameJob(it)
	t.endThink(uid, ts)
	t.endMsg(uid, ts, false)
	t.runToolRow(uid, it, ts)
	if it.tid != "" {
		if len(t.d.runs) >= maxPend {
			for k := range t.d.runs {
				delete(t.d.runs, k)
				break
			}
		}
		t.d.runs[callKey(uid, it.tid)] = &toolRun{agent: uid, start: it.at}
	}
	s := "tool"
	switch state.ToolStatus(it.tool) {
	case state.StatusEditing:
		s = "edit"
	case state.StatusWaiting:
		s = "wait"
	}
	doing := strings.TrimSpace(displayName(it.tool) + " " + t.summaryLine(it.summary))
	if s == "wait" {
		if a, ok := t.st.AgentLite(uid); ok && a.Line != "" {
			doing = a.Line
		} else {
			doing = "waits"
		}
	}
	st := &StateX{State: wire.State{ID: uid, S: s, Doing: line(doing, capDoing)}}
	if q := t.openQuestionOf(uid); q != nil {
		st.S, st.Doing = "ask", line(wantsLine(q.Kind, q.Tool, firstNonEmpty(q.Path, q.Cmd)), capDoing)
	}
	t.offerState(uid, st, ts, false)
	t.d.hold[uid] = holdInfo{tid: it.tid, since: ts}
	if it.tool == "write" && it.content != nil && it.file != "" {
		m := &message{uid: uid, stream: true, code: true, lastFlush: ts}
		content := text(*it.content, capCode)
		e := &wire.Stream{ID: uid, Text: content, Rate: 400, Code: true, File: line(it.file, capPath)}
		t.put(e, ts, 0, func(seq uint64) {
			m.mid = "m" + strconv.FormatUint(seq, 10)
			e.Mid = m.mid
		})
		m.opened, m.sent = true, len(content)
		if it.tid != "" {
			t.d.codes[callKey(uid, it.tid)] = m
		} else {
			t.closeMsg(m, ts, false)
		}
	}
}

// runToolRow sends the tool row of a call that has started and not finished (Running: the page shows its name and argument with a
// running mark, and the call's end updates the same row by its TID). A call whose tool the sink cannot name for the page yet, or one
// without a call id to match its end by, is left to its end row.
func (t *Translator) runToolRow(uid string, it *sinkItem, ts float64) {
	if it.tid == "" || it.tool == "" || t.d.logOnly {
		return
	}
	name := displayName(it.tool)
	t.put(&ToolX{Tool: wire.Tool{ID: uid, Name: name, Arg: line(it.arg, capArg), TID: line(it.tid, capID), Running: true}}, ts, 0, nil)
}

// toolEnd sends a finished tool call: a tool row (or a refuse row when nobody could answer its question), the diff of each file a
// write, edit or patch completed, and the end of its code stream. at is the real time of a history row.
func (t *Translator) toolEnd(uid string, it *sinkItem, ts float64, at int64) {
	t.nameJob(it)
	if it.op == opToolEnd && !t.d.logOnly {
		// the state the tool's start gave is over: one still held back is not sent, and the log says what comes next
		if a := t.d.ags[uid]; a != nil && a.pend != nil && (a.pend.S == "tool" || a.pend.S == "edit" || a.pend.S == "wait") {
			a.pend = nil
		}
		if h, ok := t.d.hold[uid]; ok && h.tid == it.tid {
			delete(t.d.hold, uid)
		}
	}
	var ms, waited int64
	key := callKey(uid, it.tid)
	if r := t.d.runs[key]; r != nil && it.tid != "" {
		delete(t.d.runs, key)
		waited = r.waited.Milliseconds()
	}
	switch {
	case it.took > 0 && it.own:
		ms = it.took.Milliseconds()
	case it.took > 0:
		ms = max(it.took.Milliseconds()-waited, 0) // an older log: its time has the wait for the answer in it
	}
	if m := t.d.codes[key]; m != nil && it.tid != "" {
		delete(t.d.codes, key)
		t.closeMsg(m, ts, false)
	}
	name := displayName(it.tool)
	arg := line(it.arg, capArg)
	if it.nobody {
		t.put(&wire.Refuse{ID: uid, Name: name, Arg: arg, Reason: line(it.reason, capReason)}, ts, at, nil)
		return
	}
	row := &ToolX{Tool: wire.Tool{ID: uid, Name: name, Arg: arg, Out: line(it.out, capOut), OK: !it.isErr, TID: line(it.tid, capID)},
		Ms: ms, Waited: waited}
	if it.refused {
		row.Refused, row.Reason, row.Out = true, line(it.reason, capReason), ""
	}
	row.Mem = it.memory
	for _, ref := range it.images {
		if len(row.Images) < maxToolImages && events.ValidHash(core.Hash(ref)) {
			row.Images = append(row.Images, ref)
		}
	}
	if !it.isErr && it.file != "" {
		row.File, row.Add, row.Del = line(it.file, capPath), it.add, it.del
		if it.tool == "write" && !it.created {
			row.Del = 0 // the previous line count is not known
		}
	}
	t.put(row, ts, at, nil)
	if it.isErr || t.d.logOnly {
		return
	}
	switch it.tool {
	case "write", "edit":
		if it.file != "" {
			t.put(&wire.Diff{File: line(it.file, capPath), Done: true}, ts, 0, nil)
		}
	case "apply_patch":
		for _, f := range it.files {
			t.put(&wire.Diff{File: line(f, capPath), Done: true}, ts, 0, nil)
		}
	}
}
