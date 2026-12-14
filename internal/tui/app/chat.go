package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tui/cell"
	"github.com/anemos-labs/sleipnir/internal/tui/input"
	"github.com/anemos-labs/sleipnir/internal/tui/state"
	"github.com/anemos-labs/sleipnir/internal/tui/widget"
)

// RunChat is the inline chat: the program behind `sleipnir chat` on a terminal.
//
// It is the only writer to the terminal and the only owner of its input. Everything else that takes part reaches it through a
// channel: the keys, the window's size, the tick of the clock, the session itself (ChatConfig.Attach), what the session says
// while it works (the sink and the prompter of a ChatLink) and the session's log (ChatAttach.Events). That is what makes Ctrl-C,
// an approval and a line typed ahead coherent: they are all settled here, one event at a time, in the order they arrive, and no
// other goroutine prints. The turn itself runs on a goroutine the program starts and can cancel, and so does a slash command.
//
// Like the program of `watch`, it reads no clock (time is the tick, or ChatConfig.Now) and draws once after every event it
// handles, which is what a test waits on. It returns how the chat ended and, for ChatFailed, why. The screen is closed and the
// link ended whatever way it ends.
func RunChat(ctx context.Context, c ChatConfig) (end ChatEnd, err error) {
	m := newChatModel(ctx, c)
	defer func() {
		m.finish()
		if cerr := m.scr.Close(); err == nil {
			err = cerr
		}
		if end == ChatFailed && hungUp(err) {
			end, err = ChatInterrupted, nil // the terminal closed under the program: a hang-up, not a failure of the chat
		}
	}()
	if err = m.draw(); err != nil {
		return ChatFailed, err
	}
	keys, sizes, tick, attach := c.Keys, c.Sizes, c.Tick, c.Attach
	msgs := m.c.Link.msgs
	ctxDone := ctx.Done()
	for !m.over {
		logCh := m.events
		select {
		case <-ctxDone:
			ctxDone = nil
			m.quit(ChatInterrupted)
		case k, ok := <-keys:
			if !ok {
				keys = nil
				// the keys end with the context (mergeInterrupts: it was told to stop), or the terminal is gone (closed, hung up): either
				// way the person did not leave, the chat was interrupted
				m.quit(ChatInterrupted)
				break
			}
			m.key(k)
		case sz, ok := <-sizes:
			if !ok {
				sizes = nil
				continue
			}
			m.resize(sz.Width, sz.Height)
		case t, ok := <-tick:
			if !ok {
				tick = nil
				continue
			}
			m.tick(t)
		case a, ok := <-attach:
			attach = nil
			if ok {
				m.attach(a)
			}
		case e, ok := <-logCh:
			if !ok {
				m.events = nil
				continue
			}
			m.event(e)
			m.drainEvents()
		case msg := <-msgs:
			m.msg(msg)
			m.drainMsgs()
		case e := <-m.runDone:
			m.runEnded(e)
		case e := <-m.asideDone:
			m.asideEnded(e)
		}
		if m.over {
			break
		}
		if err = m.draw(); err != nil {
			m.end = ChatFailed
			break
		}
	}
	if m.failure != nil && err == nil {
		err = m.failure
	}
	return m.end, err
}

// placeOf is where the paths of a question of agent are shown from: the project, and the agent's own worktree when it has one.
func (m *chatModel) placeOf(agent string) place {
	at := place{cwd: m.info.Cwd, agent: m.k.agentTag(agent)}
	if a, ok := m.snapshot().Agent(agent); ok && a.Worktree != "" {
		at.tree = a.Worktree
	}
	return at
}

// hungUp reports whether a write to the terminal failed because the terminal is gone: its window closed, its connection lost.
func hungUp(err error) bool {
	return errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.EPIPE)
}

// runKind is what the program has running.
type runKind uint8

const (
	runTurn runKind = iota
	runCommand
)

// run is a turn or a slash command that is running on a goroutine of the program's.
type run struct {
	kind        runKind
	cancel      context.CancelFunc
	interrupted bool // cancellation can race with a successful turn already waiting in runDone
	started     time.Time
	label       string // the slash command's name
	base        totalsBase
	n           int
}

// runEnd is what a run's goroutine reports when it is over.
type runEnd struct {
	run  *run
	turn TurnResult
	cmd  CommandResult
	out  string
}

// totalsBase is what the session had used when a turn began, so that the status line can say what this turn has used. cost is the
// figure shown (state.Spend.Shown: the bill and what a subscription plan covered, at the API list price), list the plan's part of it:
// the turn's figure is marked as a plan's only when this turn's list-price value grew.
type totalsBase struct {
	prompt, output int64
	cost, list     float64
	calls          int // tool calls of every agent (chatModel.calls)
}

// queued is something typed ahead: a line, or a Ctrl-D (the end of the input), in the order it was typed.
type queued struct {
	text string
	eof  bool
}

// blockKind is what the last thing printed into the scrollback was, which decides the blank line before the next.
type blockKind uint8

const (
	bkNone blockKind = iota
	bkBanner
	bkPrompt
	bkText
	bkTool
	bkToolBody
	bkNote
	bkSummary
	bkChild // what a child agent said, under its id
)

// toolRun is a tool call that is in flight.
type toolRun struct {
	key    string
	id     string
	agent  string
	name   string
	input  json.RawMessage
	since  time.Time
	asking bool
}

// foldAnim is a compaction that is being folded, in the live region, before it is written into the scrollback.
type foldAnim struct {
	comp  state.Compaction
	who   string
	start int
}

// answerStream is the assistant's words of one message as they arrive: the markdown that is not final yet is in the live region,
// and what is final is printed once.
type answerStream struct {
	md      widget.MDStream
	printed int // lines of the message already in the scrollback
}

type chatModel struct {
	c   ChatConfig
	ctx context.Context
	scr ChatScreen
	k   *chatLook

	cols, rows int
	now        time.Time
	frame      int

	ed      *input.Editor
	edWidth int

	st     *state.State
	snap   *state.Snapshot
	snapOK bool
	mem    *Memory
	events <-chan events.Event

	host     ChatHost
	info     ChatInfo
	attached bool
	complete input.Completer
	menus    map[string]bool       // the commands whose first argument is chosen from a menu: typed bare, they open it
	points   func() []input.Choice // ChatAttach.Points: `/rewind` alone opens its menu when there is anything to go back to

	running    *run
	runDone    chan runEnd
	asideDone  chan asideEnd // the output of a slash command that only looks, answered beside a turn that runs
	queue      []queued
	loopNext   string
	loopActive bool // the host's last turn or goal command belongs to an active loop
	turns      int
	// woken says that a child agent's report waits for the main agent (mWake): a turn on it starts once nothing runs or waits.
	woken bool

	last          blockKind
	stream        answerStream
	said          map[string]*strings.Builder // what each child agent has said of the message in progress (chat_feed.go)
	thought       map[string]*strings.Builder // the reasoning of each agent since its last words or tool call (chat_feed.go)
	tools         map[string]*toolRun
	jobs          state.JobLabels
	toolSeq       []string
	calls         int // the tool calls every agent has started, as the sink told them: a turn's record counts its own
	dialogs       []*dialog
	folds         []*foldAnim
	expand        []*expandable // collapsed tool output and child messages, newest last: what ctrl+o opens first
	expandThought []*expandable // collapsed reasoning, newest last: ctrl+o reaches it once expand is empty

	breaks      state.BreakNotices // which cache breaks the scrollback says (the endpoint's own are counted)
	compactSeen uint64
	anomalySeen uint64
	flashUntil  int

	quitArmed bool
	quitAt    time.Time
	hint      string
	hintUntil time.Time

	agentsOpen   bool // the page of the whole screen is up: the tree of agents above the prompt (chat_agents.go)
	agentsBack   bool // a question closed the page: it comes back when the question is answered
	agentsOffset int  // how far the page is scrolled, in lines
	statsOpen    bool
	statsOffset  int

	exiting ChatEnd // the chat is ending: it waits for the run that is still going
	over    bool
	end     ChatEnd
	failure error
}

func newChatModel(ctx context.Context, c ChatConfig) *chatModel {
	if c.Link == nil {
		c.Link = NewChatLink()
	}
	if c.QuitWindow <= 0 {
		c.QuitWindow = 2 * time.Second
	}
	if c.AnswerAfter == 0 {
		c.AnswerAfter = defaultAnswerAfter
	} else if c.AnswerAfter < 0 {
		c.AnswerAfter = 0
	}
	m := &chatModel{c: c, ctx: ctx, scr: c.Screen, k: newChatLook(c.Look), st: state.New(), mem: NewMemory(),
		tools: map[string]*toolRun{}, said: map[string]*strings.Builder{}, thought: map[string]*strings.Builder{}, runDone: make(chan runEnd, 1), asideDone: make(chan asideEnd, 8)}
	m.cols, m.rows = c.Screen.Size()
	m.now = m.clock()
	m.snap = m.st.SnapshotAt(m.now)
	prompt := m.k.g.prompt + " "
	m.ed = input.NewEditor(input.Options{History: c.History, Prompt: prompt, Placeholder: "Message Sleipnir, / for commands, @ for files", Theme: themePtr(m.k.inputTheme()),
		Completer: input.CompleterFunc(func(line string, cursor int) (int, []input.Candidate) {
			if m.complete == nil {
				return 0, nil
			}
			return m.complete.Complete(line, cursor)
		})})
	if c.Draft != "" {
		m.ed.SetText(c.Draft)
	}
	return m
}

// themePtr returns a pointer to a copy of the supplied input theme.
func themePtr(t input.Theme) *input.Theme { return &t }

// clock is the time the program goes by: the clock it was given, else the latest tick.
func (m *chatModel) clock() time.Time {
	if m.c.Now != nil {
		return m.c.Now()
	}
	return m.now
}

// finish ends the link, so that an agent that outlives the program never waits on it, and gives the last answer to a question
// that is still open.
func (m *chatModel) finish() {
	m.endStream()
	m.flushFolds()
	for _, d := range m.dialogs {
		d.answer(noAnswer)
	}
	m.dialogs = nil
	if m.running != nil {
		m.running.cancel()
	}
	m.c.Link.Close()
}

// answer attempts a nonblocking permission response and discards it when the answer channel cannot
// accept it.
func (d *dialog) answer(dec perm.Decision) {
	select {
	case d.q.ans <- dec:
	default:
	}
}

// ---- the session ----

// attach is the session arriving, or failing to.
func (m *chatModel) attach(a ChatAttach) {
	if a.Err != nil {
		m.failure = a.Err
		m.end = ChatFailed
		m.over = true
		return
	}
	m.host, m.info, m.attached, m.events = a.Host, a.Info, true, a.Events
	if a.State != nil {
		m.st = a.State
		m.markSeen() // what the session did before is on the pages, and none of it is news to print
		m.snapOK = false
	}
	var cs []input.Completer
	cs = append(cs, input.Choices("effort", func() []input.Choice {
		return []input.Choice{
			{Text: "default", Detail: "let the model choose"},
			{Text: "none"}, {Text: "minimal"}, {Text: "low"}, {Text: "medium"},
			{Text: "high"}, {Text: "xhigh"}, {Text: "max"},
		}
	}))
	m.menus = map[string]bool{}
	if a.Models != nil {
		m.menus["/model"] = true
		cs = append(cs, input.Choices("model", a.Models))
		if a.Roles != nil {
			cs = append(cs, input.RoleModels("roles", a.Roles, a.Models))
		}
	}
	if a.Sessions != nil {
		m.menus["/resume"] = true
		cs = append(cs, input.Choices("resume", a.Sessions))
	}
	if a.Points != nil && a.RewindTo != nil {
		m.points = a.Points
		cs = append(cs, input.ChoicesThen("rewind", a.Points, a.RewindTo))
	}
	if len(a.Commands) > 0 {
		cs = append(cs, input.SlashCommands(a.Commands))
	}
	if a.Root != "" {
		cs = append(cs, input.Paths(a.Root))
	}
	m.complete = firstCompleter(cs)
	m.block(bkBanner, m.k.bannerLines(a.Info, m.cols))
	if m.exiting != "" {
		m.over = true
		m.end = m.exiting
		return
	}
	m.drainQueue()
}

// markSeen takes the compactions and the cache breaks the state already holds for ones that were printed: a resumed session's state is made
// of the events of the run before, and scanSnapshot prints what it has not seen.
func (m *chatModel) markSeen() {
	sn := m.st.SnapshotAt(m.clock())
	for i := range sn.Agents {
		for _, c := range sn.Agents[i].Compacts {
			m.compactSeen = max(m.compactSeen, c.Seq)
		}
		for _, an := range sn.Agents[i].Anomalies {
			m.anomalySeen = max(m.anomalySeen, an.Seq)
		}
	}
}

// firstCompleter asks each completer in turn and takes the first that has candidates: the slash commands answer a word that starts
// a line with "/", the paths one that starts with "@", and neither answers the other's.
func firstCompleter(cs []input.Completer) input.Completer {
	if len(cs) == 0 {
		return nil
	}
	return input.CompleterFunc(func(line string, cursor int) (int, []input.Candidate) {
		for _, c := range cs {
			if from, cands := c.Complete(line, cursor); len(cands) > 0 {
				return from, cands
			}
		}
		return 0, nil
	})
}

// ---- keys ----

func (m *chatModel) key(k input.Key) {
	if k.Kind == input.KindPaste && k.Text == "" {
		return // the decoder makes no empty paste: this is a test's way of asking whether the key before it has been handled
	}
	m.now = m.clock()
	if !k.IsRune('c', input.Ctrl) {
		m.quitArmed = false // a second Ctrl-C quits only when nothing was typed since the first
	}
	if d := m.question(); d != nil && m.dialogKey(d, k) {
		return
	}
	m.editorKey(k)
}

// question is the question that has the keys: the oldest one that waits.
func (m *chatModel) question() *dialog {
	if len(m.dialogs) == 0 {
		return nil
	}
	return m.dialogs[0]
}

// dialogKey gives a key to a question, if the question is to have it (see the notes at the top of chat_dialog.go), and reports
// whether it did. A key the question does not take goes on to the prompt, and starts the wait for a quiet keyboard again.
//
// The keys that answer are the numbers of the options, and (while the prompt is empty) enter on the choice the arrows made, esc for no and
// Ctrl-D for no answer. Letters never answer, and neither does enter when the person has typed something into the prompt: that
// enter is sending what they typed.
func (m *chatModel) dialogKey(d *dialog, k input.Key) bool {
	if k.IsRune('c', input.Ctrl) {
		return false // Ctrl-C can only cancel, and is the editor's to report
	}
	now := m.clock()
	if !d.armed(now) {
		d.armAt = now.Add(m.c.AnswerAfter)
		return false
	}
	switch {
	case isChoice(k, d.opts):
	case m.ed.Empty() && (k.Is(input.Esc, 0) || k.Is(input.Enter, 0) || isNavigation(k) || k.IsRune('d', input.Ctrl)):
	default:
		d.armAt = now.Add(m.c.AnswerAfter)
		return false
	}
	if k.IsRune('d', input.Ctrl) {
		m.answerQuestion(d, noAnswer)
		return true
	}
	if i, ok := d.choose(k); ok {
		m.answerQuestion(d, d.decision(i))
	}
	return true // a key that moved the choice
}

// isChoice reports whether k is the number of one of the options (widget.Number). Any other digit is part of what is being typed.
func isChoice(k input.Key, opts []widget.DialogOption) bool {
	if k.Kind != input.KindRune || k.Mod != 0 || k.R < '1' || k.R > '9' {
		return false
	}
	_, ok := widget.DialogKeys(string(k.R), opts)
	return ok
}

// isNavigation reports the keys that move the choice of a question and do nothing else.
func isNavigation(k input.Key) bool {
	return k.Is(input.Up, 0) || k.Is(input.Down, 0) || k.Is(input.Tab, 0) || k.Is(input.Tab, input.Shift) ||
		k.IsRune('p', input.Ctrl) || k.IsRune('n', input.Ctrl)
}

// answerQuestion gives the answer to whoever asked, and takes the question off the screen.
func (m *chatModel) answerQuestion(d *dialog, dec perm.Decision) {
	d.answer(dec)
	m.dropQuestion(d.q)
}

// dropQuestion removes dialogs that refer to the specified question object.
func (m *chatModel) dropQuestion(q *question) {
	m.removeQuestions(func(d *dialog) bool { return d.q == q })
}

// removeQuestions takes the questions drop says yes to off the screen (answering them is the caller's business).
func (m *chatModel) removeQuestions(drop func(*dialog) bool) {
	front := m.question()
	kept := make([]*dialog, 0, len(m.dialogs))
	for _, d := range m.dialogs {
		if !drop(d) {
			kept = append(kept, d)
			continue
		}
	}
	m.dialogs = kept
	if next := m.question(); next != nil && next != front {
		// The next question has been waiting behind this one, and the key that answered this one (pressed twice, say) was not meant
		// for it: it takes keys again only after the keyboard has been quiet, like any question that has just appeared.
		next.armAt = m.clock().Add(m.c.AnswerAfter)
	}
	for _, t := range m.tools {
		t.asking = false
	}
	for _, d := range m.dialogs { // the tool of a question that still waits is still asking
		if t := m.callOf(d.q.req); t != nil {
			t.asking = true
		}
	}
}

func (m *chatModel) editorKey(k input.Key) {
	if m.agentsOpen && m.agentsKey(k) {
		return
	}
	if m.statsOpen {
		switch {
		case k.IsRune('t', input.Ctrl), k.Is(input.Esc, 0):
			m.statsOpen = false
			return
		case k.Is(input.Down, 0):
			m.statsOffset++
			return
		case k.Is(input.Up, 0):
			m.statsOffset = max(0, m.statsOffset-1)
			return
		case k.Is(input.PgDn, 0):
			m.statsOffset += max(1, m.rows-3)
			return
		case k.Is(input.PgUp, 0):
			m.statsOffset = max(0, m.statsOffset-max(1, m.rows-3))
			return
		default:
			m.statsOpen = false
		}
	}
	m.syncEditorWidth()
	// The two pages of the footer, the keys that are the commands typed out. The editor would transpose two characters with ctrl+t, and a
	// person who wants that has the arrows.
	if k.IsRune('t', input.Ctrl) {
		m.pageKey("/stats")
		return
	}
	if k.IsRune('g', input.Ctrl) {
		m.pageKey("/agents")
		return
	}
	if m.queueKey(k) {
		return
	}
	if k.Is(input.Enter, 0) && m.menuIsExact() {
		// A command typed out in full is not completed, it is sent: enter would accept the one candidate (which is what was typed,
		// and a space), and the person would have to press it again.
		m.handle(k)
	}
	m.handle(k)
}

// pageKey is a footer key: the page, without the command typed out in front of it (nobody typed it, and the page names itself).
func (m *chatModel) pageKey(cmd string) {
	if m.attached && m.page(cmd) {
		return
	}
	m.submit(cmd)
}

// menuIsExact reports whether the completion menu is open on a candidate that is exactly the word that was typed.
func (m *chatModel) menuIsExact() bool {
	ms := m.ed.Completion()
	if !ms.Open || ms.Selected < 0 || ms.Selected >= len(ms.Candidates) {
		return false
	}
	cand := ms.Candidates[ms.Selected].Text
	if !strings.HasSuffix(cand, " ") { // a directory keeps the menu open on what is inside it
		return false
	}
	typed := m.ed.MenuTyped() // buffer indices: Text expands paste chips, and its runes would not line up with From
	return typed != "" && typed == strings.TrimRight(cand, " ")
}

// handle gives a key to the editor and acts on what it reports.
func (m *chatModel) handle(k input.Key) {
	for _, ev := range m.ed.Handle(k) {
		switch ev := ev.(type) {
		case input.Submit:
			m.submit(ev.Text)
		case input.Interrupt:
			m.interrupt()
		case input.EOF:
			m.eof()
		case input.Redraw:
			m.scr.SetLive(nil) // the terminal was scribbled on: take the live region off, and it is drawn again at once
			_ = m.scr.Flush()
		case input.Unhandled:
			m.unhandled(ev.Key)
		}
	}
}

// syncEditorWidth tells the editor how wide its text area is: the box's inner width.
func (m *chatModel) syncEditorWidth() {
	w := widget.BoxInnerWidth(m.cols)
	if w < 10 {
		w = m.cols
	}
	if w != m.edWidth {
		m.edWidth = w
		m.ed.SetWidth(w)
	}
}

// busy says whether something is running that Esc and Ctrl-C cancel: a turn, a slash command, or the making of the session.
func (m *chatModel) busy() bool { return m.running != nil || !m.attached }

// interrupt is Ctrl-C. While something runs it cancels that and nothing else: the turn (and so the question it asks, which takes no
// input after), a slash command, the making of the session. At the prompt the first press says how to quit, and a second within
// the window, with nothing typed between, quits.
func (m *chatModel) interrupt() {
	if m.busy() {
		m.cancelRun()
		return
	}
	now := m.clock()
	if m.quitArmed && now.Sub(m.quitAt) <= m.c.QuitWindow {
		m.quitArmed = false
		m.quit(ChatInterrupted)
		return
	}
	m.quitArmed, m.quitAt = true, now
	m.block(bkNote, []cell.Line{cell.Styled(m.k.st.dim, QuitHint)})
}

// cancelRun cancels what runs, and with it the questions it asks: the turn's, or the session's while it is being made (a tool server
// of the project asks whether it may start, and the start waits for the answer). A child agent outlives a turn, and so does the
// question it asks: that one is the child's to ask and the person's to answer (if the child is cancelled too, it takes its question
// back itself).
func (m *chatModel) cancelRun() {
	switch {
	case m.running != nil:
		m.running.interrupted = true
		m.running.cancel()
	case !m.attached && m.c.CancelStart != nil:
		m.c.CancelStart()
	default:
		return
	}
	m.removeQuestions(func(d *dialog) bool {
		mine := d.q.req.Agent == "" || m.isMain(d.q.req.Agent)
		if mine {
			d.answer(noAnswer)
		}
		return mine
	})
}

// eof is Ctrl-D on an empty prompt: quit, or (while something runs) quit when it is over, like a line typed ahead.
func (m *chatModel) eof() {
	if m.busy() || len(m.queue) > 0 {
		m.queue = append(m.queue, queued{eof: true})
		return
	}
	m.quit(ChatQuit)
}

// unhandled is a key the editor has no use for.
func (m *chatModel) unhandled(k input.Key) {
	switch {
	case k.Is(input.Esc, 0):
		if m.busy() && m.question() == nil {
			m.cancelRun()
		}
	case k.Is(input.Tab, input.Shift):
		m.cycleMode()
	case k.IsRune('o', input.Ctrl):
		m.expandLast()
	}
}

// modeCycle is the order shift+tab steps through the permission modes. bypass and yolo are never stepped into: they are asked for by name.
var modeCycle = map[string]string{"default": "accept-edits", "accept-edits": "plan", "plan": "default", "bypass": "default", "yolo": "default"}

func (m *chatModel) cycleMode() {
	if m.host == nil {
		return
	}
	next, ok := modeCycle[m.host.Mode()]
	if !ok {
		next = "default"
	}
	got := m.host.SetMode(next)
	m.setHint("mode: " + got)
}

// hintFor is how long a line of the program's own stays in the footer.
const hintFor = 2 * time.Second

// setHint replaces the transient hint and restarts its display lifetime using the model clock.
func (m *chatModel) setHint(s string) {
	m.hint, m.hintUntil = s, m.clock().Add(hintFor)
}

// ---- submit, dispatch, the queue ----

// stopsGoal identifies controls that preempt a turn and discard automatic continuations.
func stopsGoal(text string) bool {
	f := strings.Fields(text)
	if len(f) != 2 || (f[0] != "/goal" && f[0] != "/loop") {
		return false
	}
	action := strings.ToLower(f[1])
	return action == "pause" || action == "clear" || (f[0] == "/loop" && action == "stop")
}

// submit is Enter on a prompt that has something in it.
func (m *chatModel) submit(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if f := strings.Fields(text); f[0] == "/exit" || f[0] == "/quit" { // the same command, as the help and the host have it
		m.quit(ChatQuit)
		return
	}
	// Only a person's prompt opts in, never the expansion of a skill or an automatic continuation.
	if goal.IsLoop(text) {
		text = "/goal " + text
	}
	if r := m.running; r != nil && stopsGoal(text) && (r.kind == runTurn || r.label == "/goal" || r.label == "/loop" || m.loopNext != "") {
		// A loop-only control cannot interrupt unrelated work, or displace a
		// finite goal's next turn by entering its queue.
		if strings.Fields(text)[0] == "/loop" && !m.loopActive {
			m.setHint("no active loop")
			return
		}
		// Stop immediately, then change goal state after Turn and its judge have
		// returned. Calling the host concurrently would race with the judge.
		m.queue = append([]queued{{text: text}}, m.queue...)
		m.cancelRun()
		return
	}
	if IsQueueCommand(text) {
		m.queueCommand(text) // the queue is the program's own: it answers at once, beside the turn
		return
	}
	if m.attached && m.page(text) {
		return
	}
	if (m.menus[text] || text == "/rewind" && m.points != nil && len(m.points()) > 0) && !m.busy() && len(m.queue) == 0 {
		// `/model` and `/resume` alone would only print where the menu is (or, for /resume, start the last session at once): the person
		// is shown the menu, as if they had typed the space that opens it.
		for _, r := range text + " " {
			m.handle(input.RuneKey(r, 0))
		}
		return
	}
	if m.busy() || len(m.queue) > 0 {
		if m.attached && m.busy() && isLookCommand(text) {
			m.aside(text) // a cost that is told when the turn is over is told too late
			return
		}
		m.queue = append(m.queue, queued{text: text}) // typed ahead: sent when the turn ends, and never the answer to a question
		return
	}
	m.dispatch(text)
}

// isLookCommand reports whether a line is a slash command that answers at once, beside the turn that runs, where every other line waits
// for that turn to end: one that only looks, and /allow, which changes the rules of the session and is typed when questions pile up.
// /effort safely updates subsequent requests. /mode and /mcp only look without arguments.
func isLookCommand(line string) bool {
	f := strings.Fields(line)
	if len(f) == 0 {
		return false
	}
	switch f[0] {
	case "/cost", "/stats", "/context", "/agents", "/help", "/?", "/skills", "/recon", "/status", "/permissions", "/trust", "/allow", "/steer", "/jobs", "/effort":
		return true
	case "/browser": // a pointing is a message, which waits for the turn
		return len(f) < 2 || strings.ToLower(f[1]) != "point"
	case "/mode", "/mcp":
		return len(f) == 1
	}
	return false
}

// asideEnd is what a command that was answered beside a turn wrote.
type asideEnd struct{ out string }

// aside answers a slash command that only looks while a turn runs: it is written into the scrollback as it was asked, and its output
// follows when it has it. It is not a run: nothing is cancelled by it and nothing waits for it.
func (m *chatModel) aside(line string) {
	m.syncStream()
	m.block(bkPrompt, m.k.promptLines(line, m.cols))
	ctx, host := m.ctx, m.host
	go func() {
		var out lockedBuffer
		defer func() {
			if p := recover(); p != nil {
				fmt.Fprintf(&out, "%s: panicked: %v\n", strings.Fields(line)[0], p)
			}
			select {
			case m.asideDone <- asideEnd{out: out.String()}:
			default: // eight answers are waiting and the program is not taking them: the person has gone
			}
		}()
		host.Command(ctx, line, &out)
	}()
}

// asideEnded writes what a command that was answered beside a turn said.
func (m *chatModel) asideEnded(e asideEnd) {
	if e.out == "" {
		return
	}
	var lines []cell.Line
	for _, l := range textLines(e.out) {
		lines = append(lines, cell.Text(l))
	}
	m.syncStream()
	m.block(bkNote, lines)
}

// dispatch sends a line: a slash command runs, anything else is a goal.
func (m *chatModel) dispatch(text string) {
	m.block(bkPrompt, m.k.promptLines(text, m.cols))
	if strings.HasPrefix(text, "/") {
		m.startCommand(text)
		return
	}
	m.startTurn(text)
}

// drainQueue sends what was typed ahead, in order, for as long as nothing runs.
func (m *chatModel) drainQueue() {
	for m.running == nil && m.attached && len(m.queue) > 0 && m.exiting == "" {
		q := m.queue[0]
		m.queue = m.queue[1:]
		if q.eof {
			m.quit(ChatQuit)
			return
		}
		m.dispatch(q.text)
	}
	if m.woken && m.running == nil && m.attached && len(m.queue) == 0 && m.exiting == "" {
		m.woken = false
		if h, ok := m.host.(ChatInboxHost); ok {
			m.startInbox(h)
		}
	}
}

// quit ends the chat: at once when nothing runs, else when what runs has been cancelled and has ended.
func (m *chatModel) quit(reason ChatEnd) {
	if m.exiting != "" {
		return
	}
	m.exiting = reason
	if m.running != nil {
		m.cancelRun()
		return
	}
	if !m.attached && m.c.CancelStart != nil {
		m.c.CancelStart()
	}
	m.end, m.over = reason, true
}

// ---- runs ----

func (m *chatModel) startTurn(goal string) {
	m.loopNext = ""
	m.turns++
	ctx, cancel := context.WithCancel(m.ctx)
	r := &run{kind: runTurn, cancel: cancel, started: m.clock(), base: m.totalsNow(), n: m.turns}
	m.running = r
	host := m.host
	go func() {
		var res TurnResult
		defer func() {
			if p := recover(); p != nil {
				res = TurnResult{Err: fmt.Errorf("the turn panicked: %v", p)}
			}
			cancel()
			m.runDone <- runEnd{run: r, turn: res}
		}()
		res = host.Turn(ctx, goal)
	}()
}

// startInbox runs a turn of the main agent on what waits in its inbox (a child agent's report): a turn like a typed one, with no
// prompt of the person's above it.
func (m *chatModel) startInbox(h ChatInboxHost) {
	m.turns++
	ctx, cancel := context.WithCancel(m.ctx)
	r := &run{kind: runTurn, cancel: cancel, started: m.clock(), base: m.totalsNow(), n: m.turns}
	m.running = r
	go func() {
		var res TurnResult
		defer func() {
			if p := recover(); p != nil {
				res = TurnResult{Err: fmt.Errorf("the turn panicked: %v", p)}
			}
			cancel()
			m.runDone <- runEnd{run: r, turn: res}
		}()
		res = h.Inbox(ctx)
	}()
}

func (m *chatModel) startCommand(line string) {
	if stopsGoal(line) {
		m.loopNext = ""
	}
	ctx, cancel := context.WithCancel(m.ctx)
	name := strings.Fields(line)[0]
	// A stop can arrive before the host returns from setting up the loop.
	if name == "/loop" || name == "/goal" && goal.IsLoop(strings.TrimPrefix(line, name)) {
		m.loopActive = true
	}
	r := &run{kind: runCommand, cancel: cancel, started: m.clock(), label: name}
	m.running = r
	host := m.host
	go func() {
		var res CommandResult
		var out lockedBuffer
		defer func() {
			if p := recover(); p != nil {
				fmt.Fprintf(&out, "%s: panicked: %v\n", name, p)
			}
			cancel()
			m.runDone <- runEnd{run: r, cmd: res, out: out.String()}
		}()
		res = host.Command(ctx, line, &out)
	}()
}

// lockedBuffer collects what a slash command writes; it may write from more than one goroutine.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

// Write appends bytes under the buffer lock and returns the underlying write result.
func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// String reads the accumulated text under the buffer lock.
func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// runEnded is a turn or a command coming back.
func (m *chatModel) runEnded(e runEnd) {
	r := e.run
	m.settle()
	m.snapshot() // may bring a fold
	m.running = nil
	m.endMainThoughts()
	m.endStream()
	m.flushFolds()
	m.flushTools(e.turn.Err != nil)
	// A successful result can already be waiting when Esc arrives. Pause the
	// saved loop as well as suppressing its next turn, unless a stop is queued.
	if r.interrupted && (e.turn.Loop || e.cmd.Loop || m.loopNext != "") {
		m.loopNext, e.cmd.Send = "", ""
		if m.exiting == "" && (len(m.queue) == 0 || !stopsGoal(m.queue[0].text)) {
			m.queue = append([]queued{{text: "/loop pause"}}, m.queue...)
		}
	}
	switch r.kind {
	case runTurn:
		m.loopActive = e.turn.Loop
		m.turnEnded(r, e.turn)
	case runCommand:
		if r.label == "/loop" || r.label == "/goal" || e.cmd.Loop {
			m.loopActive = e.cmd.Loop || (m.loopNext != "" && e.cmd.Send == "")
		}
		m.commandEnded(e)
	}
	if m.exiting != "" {
		m.end, m.over = m.exiting, true
		return
	}
	// A goal that is not met sends the agent on, and so does one whose turn failed on a provider outage (session.GoalJudged):
	// the host gives a Next only when the goal goes on, so the turn's error does not stop it. What the person typed meanwhile
	// goes first.
	if r.kind == runTurn && !r.interrupted && (e.turn.Loop || len(m.queue) == 0) {
		m.loopNext = e.turn.Next
	}
	if m.loopNext != "" && m.running == nil && len(m.queue) == 0 && m.ctx.Err() == nil {
		m.startTurn(m.loopNext)
		return
	}
	m.drainQueue()
}

// endMainThoughts prints the reasoning the main agent left unfinished when its turn ended (cancelled, or failed before its words or a
// tool call) as its faint line, so that it does not join the next turn's; a child agent that is still working keeps its own.
func (m *chatModel) endMainThoughts() {
	agents := make([]string, 0, len(m.thought))
	for a := range m.thought {
		if m.isMain(a) {
			agents = append(agents, a)
		}
	}
	sort.Strings(agents)
	for _, a := range agents {
		m.thoughtEnds(a)
	}
}

// longTurn is how long a turn takes before its end rings the terminal's bell, as a question does.
const longTurn = 30 * time.Second

func (m *chatModel) turnEnded(r *run, res TurnResult) {
	m.statsOpen = false
	// a turn that was cancelled before the model answered did nothing worth a record (its cost is the session's, never zero after a first turn)
	if res.Steps > 0 {
		calls := max(m.totalsNow().calls-r.base.calls, 0)
		m.block(bkSummary, []cell.Line{m.k.turnSummary(m.since(r.started), calls, res, m.cols)})
	}
	if res.Err == nil && m.since(r.started) >= longTurn && m.c.Bell != nil {
		m.c.Bell() // a turn of half a minute or more: whoever went to another window hears that it is over
	}
	if res.Note != "" {
		m.block(bkNote, paragraph(m.k.st.dim, "  "+res.Note, m.cols))
	}
	switch {
	case res.Err == nil:
	case errors.Is(res.Err, context.Canceled):
		m.block(bkNote, []cell.Line{cell.Styled(m.k.st.dim, "(cancelled)")})
	case res.Message != "":
		m.block(bkNote, m.k.noticeLines("", "warn", res.Message, m.cols, true))
	default:
		m.block(bkNote, m.k.noticeLines("", "error", "error: "+res.Err.Error(), m.cols, true))
	}
}

func (m *chatModel) commandEnded(e runEnd) {
	if e.out != "" {
		var lines []cell.Line
		for _, l := range textLines(e.out) {
			lines = append(lines, cell.Text(l))
		}
		m.block(bkNote, lines)
	}
	if e.cmd.Model != "" {
		m.info.Model = e.cmd.Model
	}
	switch e.cmd.Verbose {
	case "on":
		m.c.Verbose = true
	case "off":
		m.c.Verbose = false
	}
	switch e.cmd.Anim {
	case "on":
		m.k.Anim = m.c.AnimAllowed // the terminal's own wish (NO_COLOR, REDUCE_MOTION, SLEIPNIR_ANIM=0) still stands
	case "off":
		m.k.Anim = false
	}
	if e.cmd.Restart != nil && m.c.RestartTo != nil {
		*m.c.RestartTo = e.cmd.Restart
		m.quit(ChatRestart)
		return
	}
	if e.cmd.Quit {
		m.quit(ChatQuit)
		return
	}
	// A chat on its way out starts nothing: runEnded ends it next. Its context may already be cancelled while the select took the
	// command's end before the cancellation: the chat is then ended here, so neither the command's prompt nor a queued message
	// starts a turn on a cancelled context.
	if m.exiting == "" && m.ctx != nil && m.ctx.Err() != nil {
		m.quit(ChatInterrupted)
		return
	}
	if e.cmd.Send != "" && m.exiting == "" {
		if e.cmd.LoopResume && len(m.queue) > 0 {
			// A resumed loop's automatic turn yields to an already queued
			// message, just as Next does after a normal turn.
			m.loopNext = e.cmd.Send
			return
		}
		m.startTurn(e.cmd.Send) // a custom command or a skill, expanded into a prompt
	}
}

// since is how long ago t was by the program's clock: nothing for a moment the clock had not started yet.
func (m *chatModel) since(t time.Time) time.Duration {
	now := m.clock()
	if t.IsZero() || now.IsZero() || now.Before(t) {
		return 0
	}
	return now.Sub(t)
}

// totalsNow is what the session has used so far.
func (m *chatModel) totalsNow() totalsBase {
	sn := m.snapshot()
	t := sn.Totals
	return totalsBase{prompt: t.Tokens.Prompt(), output: t.Tokens.Output, cost: sn.Spend().Shown(), list: t.ListUSD, calls: m.calls}
}

// ---- the scrollback ----

// block prints a block into the scrollback, with the blank line it needs after what came before.
func (m *chatModel) block(kind blockKind, lines []cell.Line) {
	if len(lines) == 0 {
		return
	}
	if m.gapBefore(kind) {
		m.scr.Print(nil)
	}
	m.print(kind, lines)
}

// print writes styled lines to the chat screen and records their block kind for subsequent layout.
func (m *chatModel) print(kind blockKind, lines []cell.Line) {
	m.scr.Print(lines...)
	m.last = kind
}

// gapBefore says whether a block of this kind is set off from the last one by a blank line. A one-line tool call follows another
// without one, and so do the few lines of what a child agent said; anything with a body, a prompt and the words of the answer stand
// apart.
func (m *chatModel) gapBefore(kind blockKind) bool {
	switch m.last {
	case bkNone:
		return false
	}
	switch kind {
	case bkPrompt, bkToolBody, bkSummary, bkBanner:
		return true
	case bkText:
		return m.last != bkText
	case bkTool, bkChild:
		return m.last != bkTool && m.last != bkNote && m.last != bkChild
	}
	return false
}

// ---- size and time ----

func (m *chatModel) resize(cols, rows int) {
	if cols == m.cols && rows == m.rows {
		return
	}
	fence := ""
	if cols != m.cols {
		fence = m.stream.md.OpenFence()
		m.endStream() // what is final was laid out for the old width: the message goes on in pieces, at the new one
	}
	m.scr.Resize(cols, rows)
	m.cols, m.rows = m.scr.Size()
	m.snapOK = false
	if fence != "" {
		// the piece at the new width starts inside the code block the old one ended in: without its fence the code would read as
		// prose, and its closing fence would open a block of the prose after it. The fence's own label was printed already.
		m.stream.md.Append(fence + "\n")
		stable, _ := m.stream.md.Render(max(m.cols-2, 1), m.k.Theme)
		m.stream.printed = max(len(stable), 1)
	}
}

func (m *chatModel) tick(t time.Time) {
	m.now = t
	if m.c.Now != nil {
		m.now = m.c.Now()
	}
	if m.k.Anim {
		m.frame++
	}
	if m.hint != "" && !m.now.Before(m.hintUntil) {
		m.hint = ""
	}
	m.snapOK = false
}

// ---- drawing ----

// draw puts the screen on the terminal: the scrollback that has become final, then the live region, then the cursor.
func (m *chatModel) draw() error {
	m.now = m.clock()
	m.syncEditorWidth()
	m.snapshot() // may print what the log has added; before the tail is taken, which depends on what is printed
	m.stepFolds()
	tail := m.syncStream()
	if m.drawStats() {
		return m.scr.Flush()
	}
	if m.drawAgents() {
		return m.scr.Flush()
	}
	m.scr.SetFull(nil)
	v := m.liveView(tail)
	out := m.k.liveLines(&v)
	m.scr.SetLive(out.lines)
	m.scr.SetCursor(out.curRow, out.curCol)
	return m.scr.Flush()
}

// liveView gathers what the live region shows.
func (m *chatModel) liveView(tail []cell.Line) liveView {
	sn := m.snapshot()
	v := liveView{cols: m.cols, rows: m.rows, frame: m.frame, tail: tail, snap: sn, agent: "", agents: sn.Tree().Total > 0,
		ed: m.ed.View(m.edWidthOr()), queue: m.queueTexts(), hint: m.hint}
	if m.host != nil {
		v.mode = m.host.Mode()
	}
	v.model, v.session = m.info.Model, m.info.SessionID
	v.status = m.statusView(sn)
	for _, key := range m.toolSeq {
		if t := m.tools[key]; t != nil {
			v.tools = append(v.tools, toolView{agent: t.agent, title: toolTitle(t.name), summary: m.callSummary(t.name, t.input),
				elapsed: m.since(t.since), asking: t.asking, child: !m.isMain(t.agent)})
		}
	}
	if len(m.folds) > 0 {
		f := m.folds[0]
		v.fold = &foldView{who: f.who, before: f.comp.Before, after: f.comp.After, progress: float64(m.frame-f.start) / foldFrames}
	}
	if d := m.question(); d != nil {
		v.dlg = m.dialogView(d)
	}
	return v
}

// edWidthOr uses the measured editor width when positive and otherwise the terminal width.
func (m *chatModel) edWidthOr() int {
	if m.edWidth > 0 {
		return m.edWidth
	}
	return m.cols
}

func (m *chatModel) queueTexts() []string {
	var out []string
	for _, q := range m.queue {
		if q.eof {
			out = append(out, "(quit when this is done)")
			continue
		}
		out = append(out, q.text)
	}
	return out
}

// dialogView renders the selected permission question within available width and height and
// captures its current options and armed state.
func (m *chatModel) dialogView(d *dialog) *dialogView {
	w := widget.BoxInnerWidth(m.cols, widget.BoxHardWrap())
	title, body := m.k.requestBody(d.q.req, m.callOf(d.q.req), w, m.placeOf(d.q.req.Agent), d.current)
	body, _ = m.k.fitBody(body, m.dialogRows(d.opts), w)
	cancels := m.busy() && (d.q.req.Agent == "" || m.isMain(d.q.req.Agent)) // as cancelRun takes them
	return &dialogView{title: title, body: body, options: d.opts, sel: d.sel, armed: d.armed(m.clock()), more: len(m.dialogs) - 1, cancels: cancels}
}

// statusView is what the status line says: what the agent is doing, for how long, and what this turn has used.
func (m *chatModel) statusView(sn *state.Snapshot) statusView {
	var s statusView
	switch {
	case !m.attached:
		s.kind = statusStarting
		return s
	case m.running == nil:
		if n := sn.Tree().Working; n > 0 { // children outlive the turn that started them
			s.kind, s.agents = statusAgents, n
		}
		return s
	}
	s.agents = sn.Tree().Working
	r := m.running
	s.seed = r.n
	s.elapsed = m.since(r.started)
	s.flash = m.frame < m.flashUntil
	if r.kind == runCommand {
		s.kind, s.detail = statusCommand, r.label
		return s
	}
	t := sn.Totals
	s.tokIn, s.tokOut = max(t.Tokens.Prompt()-r.base.prompt, 0), max(t.Tokens.Output-r.base.output, 0)
	s.cost, s.plan = max(sn.Spend().Shown()-r.base.cost, 0), t.ListUSD-r.base.list > 0 // a plan's usage in this turn, not an earlier one
	s.kind = statusThinking
	if a, ok := sn.Focused(""); ok {
		switch {
		case a.Stuck.Active:
			s.kind = statusStuck
		case a.Compacting:
			s.kind = statusCompacting
		case a.Status == state.StatusAsking:
			s.kind = statusAsking
		case a.Status == state.StatusWaiting:
			s.kind = statusWaiting
		case a.Status == state.StatusTool || a.Status == state.StatusEditing:
			s.kind = statusTool
		}
	}
	if len(m.tools) > 0 {
		s.kind = statusTool
		s.detail = m.toolDetail()
		if m.waitingForChildren() {
			s.kind, s.detail = statusWaiting, ""
		}
	}
	if m.question() != nil || len(sn.Perms.Pending) > 0 {
		s.kind = statusAsking
	}
	if a, ok := sn.Focused(""); ok && s.kind == statusThinking && !a.ReqSince.IsZero() {
		if d := m.clock().Sub(a.ReqSince); d >= slowRequest { // an endpoint that has not answered: say so, it is not thinking
			s.waiting = d
		}
	}
	if a, ok := sn.Focused(""); ok && a.Outage.Active() && (s.kind == statusThinking || s.kind == statusCompacting) {
		now := m.clock()
		s.kind, s.down, s.waiting, s.retry = statusDown, a.Outage.Reason(), max(now.Sub(a.Outage.Since), 0), max(a.Outage.Next.Sub(now), 0)
	}
	return s
}

// waitingForChildren reports whether every call of the main agent that runs is a wait of the agent tool: the main agent waits for
// its children, which is what the status line says, not that a tool runs.
func (m *chatModel) waitingForChildren() bool {
	n := 0
	for _, key := range m.toolSeq {
		t := m.tools[key]
		if t == nil || !m.isMain(t.agent) {
			continue
		}
		if t.name != "agent" || agentAction(t.input) != "wait" {
			return false
		}
		n++
	}
	return n > 0
}

// toolDetail names what is running: the tool, or how many.
func (m *chatModel) toolDetail() string {
	var main []*toolRun
	for _, key := range m.toolSeq {
		if t := m.tools[key]; t != nil && m.isMain(t.agent) {
			main = append(main, t)
		}
	}
	switch len(main) {
	case 0:
		return ""
	case 1:
		return toolTitle(main[0].name)
	}
	return fmt.Sprintf("%d tools", len(main))
}
