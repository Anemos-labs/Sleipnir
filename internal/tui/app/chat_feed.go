package app

// What the session says while a turn runs (text, tool calls, notices) and how the answer reaches the scrollback.

import (
	"strings"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/tui/cell"
)

// ---- what the session says while it works ----

// isMain accepts every agent when MainAgent is unset, otherwise only that agent's feed.
func (m *chatModel) isMain(agent string) bool { return m.c.MainAgent == "" || agent == m.c.MainAgent }

func (m *chatModel) msg(x chatMsg) {
	switch x.kind {
	case mThink:
		m.thinks(x.agent, x.text)
	case mText:
		m.thoughtEnds(x.agent)
		if m.isMain(x.agent) {
			m.stream.md.Append(x.text)
		} else {
			m.childSays(x.agent, x.text)
		}
	case mReset:
		m.thoughtEnds(x.agent) // the reasoning of the attempt that failed stays one faint line, as on the web page
		if m.isMain(x.agent) {
			m.stream.md.Reset() // what was final stays in the scrollback; the attempt that failed leaves no more
			m.stream.printed = 0
		} else {
			delete(m.said, x.agent)
		}
	case mResponse:
		m.thoughtEnds(x.agent)
		if m.isMain(x.agent) {
			m.endStream()
		} else {
			m.childSaid(x.agent)
		}
	case mToolStart:
		m.thoughtEnds(x.agent)
		m.toolStart(x)
	case mToolEnd:
		m.toolEnd(x)
	case mNotice:
		m.notice(x)
	case mQuestion:
		m.ask(x.q)
	case mQuestionGone:
		m.dropQuestion(x.q)
	case mLine:
		m.queue = append(m.queue, queued{text: x.text}) // as a line typed ahead: it runs when the turn ends
		if !m.busy() {
			m.drainQueue()
		}
	case mWake:
		m.woken = true
		if !m.busy() {
			m.drainQueue()
		}
	}
}

// settle takes everything the run said and logged before it returned. The run's goroutine sends a message, or emits an event,
// before it reports that it is over, and both are in their channels by then; but the program chooses among the channels that are
// ready, and could take the end first, and show a tool that has finished as one that never did.
func (m *chatModel) settle() {
	// What the run sent is in the channel already, and at most as much as it holds: a bound keeps a producer that never stops (an
	// child agent that is still talking) from keeping the program here.
	for i := 0; i < 2*linkBuffer; i++ {
		select {
		case x := <-m.c.Link.msgs:
			m.msg(x)
			continue
		default:
		}
		break
	}
	for i := 0; i < 2*eventBuffer && m.events != nil; i++ {
		select {
		case e, ok := <-m.events:
			if !ok {
				m.events = nil
				return
			}
			m.event(e)
			continue
		default:
		}
		break
	}
}

// eventBuffer is how many events the session's log holds for a subscriber before it drops one (cmd/sleipnir subscribes with it).
const eventBuffer = 4096

// drainMsgs takes what the session has said that is already waiting, so that a burst of it costs one frame.
func (m *chatModel) drainMsgs() {
	for i := 0; i < 128 && !m.over; i++ {
		select {
		case x := <-m.c.Link.msgs:
			m.msg(x)
		default:
			return
		}
	}
}

// drainQueued takes every message queued on the link now, and no more: what was sent before an event that is handled now (a child's
// turn that ended) is applied before it. It is bounded by the link's capacity, so it cannot be held up by an agent that keeps sending.
func (m *chatModel) drainQueued() {
	for n := len(m.c.Link.msgs); n > 0 && !m.over; n-- {
		select {
		case x := <-m.c.Link.msgs:
			m.msg(x)
		default:
			return
		}
	}
}

func (m *chatModel) drainEvents() {
	for i := 0; i < 512; i++ {
		select {
		case e, ok := <-m.events:
			if !ok {
				m.events = nil
				return
			}
			m.event(e)
		default:
			return
		}
	}
}

// notice filters nonverbose info messages and duplicate cache-miss notices, then finishes
// streaming text before rendering the notice.
func (m *chatModel) notice(x chatMsg) {
	if strings.EqualFold(x.level, "info") && !m.c.Verbose {
		return
	}
	if strings.HasPrefix(x.text, agent.CacheMissNoticePrefix) {
		return // the log's cache.anomaly is drawn as a break (anomalyLines), with the same numbers and the cause: twice is noise
	}
	m.syncStream()
	m.block(bkNote, m.k.noticeLines(x.agent, x.level, x.text, m.cols, m.isMain(x.agent) || x.agent == ""))
}

// ---- the model's reasoning ----

// thinks keeps a piece of an agent's reasoning, up to maxSaid: it is not printed as it comes (it is often noise), but as one faint
// line when the agent goes on to its words or a tool call, with the whole of it for ctrl+o.
func (m *chatModel) thinks(agent, text string) {
	b := m.thought[agent]
	if b == nil {
		b = &strings.Builder{}
		m.thought[agent] = b
	}
	if b.Len() < maxSaid {
		b.WriteString(text[:min(len(text), maxSaid-b.Len())])
	}
}

// thoughtEnds prints the agent's reasoning so far as one faint line, its words for ctrl+o; nothing when it did not reason.
func (m *chatModel) thoughtEnds(agent string) {
	b := m.thought[agent]
	delete(m.thought, agent)
	if b == nil || strings.TrimSpace(b.String()) == "" {
		return
	}
	line, exp := m.k.thoughtLine(agent, b.String(), m.cols, !m.isMain(agent))
	m.expandThought = pushExpandable(m.expandThought, exp) // its own stack: a thought printed after a tool call does not hide that call's output from ctrl+o
	m.syncStream()
	m.block(bkChild, []cell.Line{line})
}

// maxExpandable is how many collapsed items each ctrl+o stack keeps; the oldest is dropped past it.
const maxExpandable = 16

// pushExpandable appends e to a ctrl+o stack, dropping the oldest item past maxExpandable.
func pushExpandable(stack []*expandable, e *expandable) []*expandable {
	stack = append(stack, e)
	if len(stack) > maxExpandable {
		stack = stack[1:]
	}
	return stack
}

// ---- what a child agent says ----

// maxSaid bounds what is kept of one message of a child agent while it is in progress; maxChildRows is how many lines of it the
// scrollback shows (the whole of it is a ctrl+o away).
const (
	maxSaid      = 64 << 10
	maxChildRows = 3
)

// childSays keeps a piece of a child agent's message: it is not streamed into the scrollback, where several children would
// interleave their words character by character, but printed whole when the message is complete.
func (m *chatModel) childSays(agent, text string) {
	b := m.said[agent]
	if b == nil {
		b = &strings.Builder{}
		m.said[agent] = b
	}
	if b.Len() < maxSaid {
		b.WriteString(text[:min(len(text), maxSaid-b.Len())])
	}
}

// childSaid prints a child agent's message that is complete: a few lines in the scrollback under its id, the whole of it for ctrl+o
// when it is longer.
func (m *chatModel) childSaid(agent string) {
	b := m.said[agent]
	delete(m.said, agent)
	if b == nil || strings.TrimSpace(b.String()) == "" {
		return
	}
	lines, exp := m.k.childLines(agent, b.String(), m.cols)
	if exp != nil {
		m.expand = pushExpandable(m.expand, exp)
	}
	m.syncStream()
	m.block(bkChild, lines)
}

// toolKey separates agent and call IDs with a NUL byte to form a composite lookup key.
func toolKey(agent, id string) string { return agent + "\x00" + id }

// toolStart creates or replaces tracked tool execution state and preserves first-seen display
// order for duplicate IDs.
func (m *chatModel) toolStart(x chatMsg) {
	key := toolKey(x.agent, x.call.ToolID)
	t := &toolRun{key: key, id: x.call.ToolID, agent: x.agent, name: x.call.ToolName, input: x.call.Input, since: m.clock()}
	if _, dup := m.tools[key]; !dup {
		m.toolSeq = append(m.toolSeq, key)
		m.calls++
	}
	m.tools[key] = t
}

func (m *chatModel) toolEnd(x chatMsg) {
	key := toolKey(x.agent, x.call.ToolID)
	if _, ok := m.tools[key]; ok {
		delete(m.tools, key)
		for i, k := range m.toolSeq {
			if k == key {
				m.toolSeq = append(m.toolSeq[:i:i], m.toolSeq[i+1:]...)
				break
			}
		}
	}
	// The chat sink can arrive before the job event. Read the id from the result metadata,
	// never from command output, and change only the chat's copy of the receipt.
	if id, _ := x.res.Meta["job"].(string); id != "" && !x.res.IsError {
		switch x.call.ToolName {
		case "bash":
			desc, _ := stringField(x.call.Input, "description")
			cmd, _ := stringField(x.call.Input, "command")
			m.jobs.Remember(id, desc, cmd)
			receipt := "started"
			if strings.TrimSpace(desc) != "" {
				receipt += ": " + oneLineOf(cmd)
			}
			x.res.Text = strings.Replace(x.res.Text, "job "+id+" started", receipt, 1)
		case "bash_kill":
			x.res.Text = strings.TrimPrefix(x.res.Text, "job "+id+" ")
		}
	}
	m.printTool(doneTool{agent: x.agent, call: x.call, res: x.res, took: x.took, cwd: m.info.Cwd, child: !m.isMain(x.agent)})
}

// printTool writes a finished call into the scrollback.
func (m *chatModel) printTool(t doneTool) {
	m.syncStream()
	t.summary = m.callSummary(t.call.ToolName, t.call.Input)
	lines, exp := m.k.toolLines(t, m.cols)
	if exp != nil {
		m.expand = pushExpandable(m.expand, exp)
	}
	kind := bkTool
	if len(lines) > 1 {
		kind = bkToolBody
	}
	m.block(kind, lines)
}

// flushTools writes the calls of the turn's own agent that never ended (the turn was cancelled under them) as cancelled, so that the
// scrollback does not lose them. The calls of child agents go on: a child outlives the main agent's turn, and says itself when its
// call has ended.
func (m *chatModel) flushTools(cancelled bool) {
	kept := m.toolSeq[:0:0]
	for _, key := range m.toolSeq {
		t := m.tools[key]
		if t == nil {
			continue
		}
		if !m.isMain(t.agent) {
			kept = append(kept, key)
			continue
		}
		res := toolResult{Failed: true, IsError: true, Text: "cancelled"}
		if !cancelled {
			res = toolResult{Text: ""}
		}
		m.printTool(doneTool{agent: t.agent, call: callOf(t), res: res, took: m.since(t.since), cwd: m.info.Cwd})
		delete(m.tools, key)
	}
	m.toolSeq = kept
}

// ---- the answer ----

// syncStream prints what of the answer is final and returns the rest, to be drawn in the live region.
func (m *chatModel) syncStream() []cell.Line {
	if m.stream.md.Len() == 0 {
		return nil
	}
	stable, tail := m.stream.md.Render(max(m.cols-2, 1), m.k.Theme)
	if len(stable) > m.stream.printed {
		m.printAnswer(m.k.answerLines(stable, m.stream.printed))
		m.stream.printed = len(stable)
	}
	if len(tail) == 0 {
		return nil
	}
	all := append(stable[:len(stable):len(stable)], tail...)
	return m.k.answerLines(all, m.stream.printed)
}

// endStream prints the rest of the answer: the message is over.
func (m *chatModel) endStream() {
	if m.stream.md.Len() == 0 {
		m.stream.printed = 0
		return
	}
	stable, tail := m.stream.md.Render(max(m.cols-2, 1), m.k.Theme)
	all := append(stable[:len(stable):len(stable)], tail...)
	lines := m.k.answerLines(all, m.stream.printed)
	for len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	m.printAnswer(lines)
	m.stream.md.Reset()
	m.stream.printed = 0
}

// printAnswer prints lines of the answer: a blank line before the first of a message, none inside it.
func (m *chatModel) printAnswer(lines []cell.Line) {
	if m.stream.printed > 0 {
		m.print(bkText, lines)
		return
	}
	m.block(bkText, lines)
}
