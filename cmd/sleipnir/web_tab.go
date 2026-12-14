package main

// A tab of `sleipnir web`: one hosted harness session, its translator and journal, and the person's actions on it. The session of a
// tab changes on a restart (a new generation, with a new translator, a new journal and possibly a new session id); the tab's id does
// not. Turns, queued lines and the commands that change the session run one at a time on the tab's turn goroutine (loop), the way
// the terminal chat runs them; what only looks (the "look" commands, the mode, the rules, a steer, an interrupt) runs beside a turn.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/catalog"
	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/mcp"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/sandbox"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tree"
	"github.com/anemos-labs/sleipnir/internal/trust"
	"github.com/anemos-labs/sleipnir/internal/tui/app"
	"github.com/anemos-labs/sleipnir/internal/tui/state"
	"github.com/anemos-labs/sleipnir/internal/web/approvals"
	"github.com/anemos-labs/sleipnir/internal/web/seam"
	"github.com/anemos-labs/sleipnir/internal/web/settings"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// Limits of the person's input: the length of a name, a rule, a goal and a steering message, and the lines of input history a tab keeps.
const (
	maxNameLen = maxSessionName
	maxRuleLen = 500
	maxGoalLen = 32000
	// goalBodyMax is the body cap of the routes that carry a goal: the longest goal at twelve bytes a character (the widest a character
	// gets in JSON, a character beyond the basic plane written as two \uXXXX escapes) and the room the other fields always had.
	goalBodyMax = int64(maxGoalLen)*12 + 64<<10
	// maxCommandLen bounds a slash line in bytes: the longest goal in four-byte characters with room for its command ("/goal ..."),
	// so the line reaches the goal's own check, which counts characters.
	maxCommandLen = maxGoalLen*4 + 64<<10
	maxSteerLen   = 4000
	maxHist       = 200
	// closeLimit bounds the end of an isolated run when a tab closes or restarts (Session.Finish's own limit).
	closeLimit = 5 * time.Minute
)

// werr is a refusal as the routes send it.
func werr(status int, code, msg string) *wire.Error {
	return &wire.Error{Status: status, Code: code, Msg: msg}
}

// queued is a line typed while something runs, or an action that waits for its turn: a message (prompt, display), a slash
// command (line), or a host action (op).
type queued struct {
	// delivery is the composer's switches when a message from the page was sent: a named switch sets its value, a nil one keeps the
	// state it has; nil itself when the line carries no switch state (a command, an action, a send that names neither).
	delivery *[2]*bool
	loop     *goal.State // an explicit request from the composer, never a steer or a peer message
	id       string
	text     string // what meta.queued shows
	prompt   string // a message: what reaches the agent
	display  string // a message: what the transcript shows
	echo     bool   // a message: echo display as the person's row
	line     string // a slash command
	op       func(ctx context.Context, s *session.Session)
}

// webTab is a tab: see the top of this file. Its methods are safe for concurrent use.
type webTab struct {
	h         *webHostImpl
	id        string
	createdAt int64
	order     int
	base      session.Options // what a restart keeps that flags cannot say (an injected provider of the fixture backend)
	loopNext  string          // turn goroutine only: a continuation deferred behind queued commands

	mu         sync.Mutex
	cond       *sync.Cond // signalled when an item ends, an exclusive section ends or a restart ends
	name       string
	gen        uint64
	s          *session.Session
	reloadWhy  string // what the reload the agent asked for applies (webHarnessHost.Reload), until the restart reads it
	tr         seam.Translator
	detach     func()
	startedAt  time.Time
	starting   bool
	startErr   string     // why the last start failed ("" while a start runs and once one succeeded)
	origin     originLine // what the next start says the conversation is a fork or a rewind of, no text for neither (setOrigin)
	restarting bool
	closed     bool
	args       []string // the chat arguments of the current generation
	staged     wire.LaunchPatch
	startCwd   string // the folder the tab was added for: what it shows until its flags and its session say one (addTab)
	// agents is the delegation policy the page gave the session (the New session dialog, or one staged for its next start); nil
	// leaves the configuration's, with the server's own --agents-* flags over it.
	agents     *tree.Policy
	queue      []queued
	nq         int
	active     bool
	goalTurn   bool                   // the running turn reads the person's messages as steering (Send steers it): the goal's (its start, a resume or a continuation), or a turn on another session's message or a child's report
	turning    bool                   // a turn of the agent runs (the person's, the goal's or one on another session's message): a peer's message joins it
	parent     string                 // the tab whose agent started this one (sessions op spawn; "" when the person did)
	peerSent   map[string]int         // messages sent to each other tab since the person last wrote (peerSendLimit)
	peerInTurn bool                   // another session's message was handed to the running turn (readStranded)
	answering  string                 // the tab whose message the running turn answers (mailTurn; "" for none)
	awaiting   map[string]bool        // the tabs this one wrote to and has had no answer from (PeerWait)
	unread     map[string][]string    // answers that reached the running turn as mail while no wait was there (PeerWait)
	waiters    map[string]chan string // the waits of this tab's agent for the answer of each tab (PeerWait)
	excl       int
	cancel     context.CancelFunc // cancels the running item
	cancelOp   context.CancelFunc // cancels a running compaction
	hist       []string
	origins    map[string]string // "allow Bash(x)" -> where a session rule came from
	resumed    *wire.RecordedSession
	prevSID    string           // the session the tab had before its restart (sessionIDs)
	trusted    *trust.Footprint // the project files the person confirmed for trustedDir, which the session uses (nil: none)
	trustedDir string
	pinned     bool   // the tab's session is pinned (web_pins.go); pinMu covers a change of it with the pin list's
	runKind    string // research, scan or pentest: the first such run started in the tab (wire.TabSummary.Run), "" for none
	pinnedSID  string // the session pinned was last read or set for
	lastMeta   wire.MetaPatch
	lastRoster []wire.RosterEntry
	metaV      uint64        // the version of the last meta frame sent (seqMu)
	rosterV    uint64        // the version of the last roster frame sent (seqMu)
	view       sessView      // the model, effort and budget the session has, as the tab last read them
	endReason  string        // why the session ends when the tab closes (session.EndExit unless the server is interrupted)
	closedDone chan struct{} // closed when the tab's close has ended

	// sessMu serialises the calls that change the session (a model switch, a compaction, the budget, the effort, a slash command run
	// against it): a model switch replaces the agent, the provider and the model without a lock of the session's own. Nothing that only
	// reads takes it: meta and a restart read the tab's view instead.
	sessMu sync.Mutex
	// pinMu serialises the changes of the tab's pin (web_pins.go): the pin list's edit and pinned change together. It is taken before
	// mu, never under it.
	pinMu sync.Mutex
	// pubMu makes the computing, the diffing and the sending of the tab's meta or roster frame one step: two of them cannot reach the
	// pages in the opposite order of what they describe. A snapshot computes its meta under it too.
	pubMu sync.Mutex
	// seqMu gives each meta and roster frame its version and hands it to the hub, so that the versions reach the pages in order (the
	// translator's roster frames included). Nothing is locked under it.
	seqMu sync.Mutex
	calls callLog // the tool call each agent started last
	goals goalLoop
	// ends are what announces the end of the turns the item being run has run (final and turn end); the loop sends them once the tab
	// is idle, so that a page that takes "turn end" for the end of the work finds nothing running.
	ends []func()
	wake chan struct{}
	ctx  context.Context
	stop context.CancelFunc
	done chan struct{}
}

// newTab makes a tab and starts its turn goroutine; the caller starts its first generation.
func newTab(h *webHostImpl, id, name string, base session.Options) *webTab {
	t := &webTab{h: h, id: id, name: name, base: base, createdAt: time.Now().UnixMilli(), origins: map[string]string{},
		wake: make(chan struct{}, 1), done: make(chan struct{}), closedDone: make(chan struct{}), endReason: session.EndExit,
		starting: true} // the caller starts the first generation: a request that comes first waits for it (readySession)
	t.cond = sync.NewCond(&t.mu)
	t.ctx, t.stop = context.WithCancel(context.WithoutCancel(h.ctx))
	t.goals.yield = func() bool {
		t.mu.Lock()
		defer t.mu.Unlock()
		return len(t.queue) > 0
	}
	go t.loop()
	return t
}

// ---- reading -----------------------------------------------------------------------------------------------------------------

// Summary describes the tab.
func (t *webTab) Summary() wire.TabSummary {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.summaryLocked()
}

// summaryLocked is Summary under the lock.
func (t *webTab) summaryLocked() wire.TabSummary {
	sum := wire.TabSummary{ID: t.id, Name: t.name, Gen: t.gen, CreatedAt: t.createdAt, Order: t.order, Cwd: t.cwdLocked(), Headless: t.base.AskTimeout > 0,
		Pinned: t.pinned, Run: t.runKind}
	if t.s != nil && !t.starting {
		sum.SID = t.s.ID // a tab is ready, and takes requests, once its start is over
	}
	return sum
}

// markRun records that a run of kind (research, scan or pentest) started in the tab, when none did before, and tells every page:
// the sidebar marks the session with it.
func (t *webTab) markRun(kind string) {
	t.mu.Lock()
	first := t.runKind == ""
	if first {
		t.runKind = kind
	}
	t.mu.Unlock()
	if first {
		t.h.Publish(wire.Frame{Type: "tab", Data: wire.TabFrame{Op: "update", Tab: t.Summary()}, Critical: true})
	}
}

// sessionIDs are the session directories the tab holds, or is about to hold: its session's, and while it starts or restarts the one
// it had and the one its arguments resume. Between the close of one generation and the start of the next no lock holds them, and a
// delete or a prune of the page must not remove what the start resumes (internal/web/tools reads them through HostedSessions).
func (t *webTab) sessionIDs() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []string
	if t.s != nil {
		out = append(out, t.s.ID)
	}
	if t.starting || t.restarting {
		if t.prevSID != "" {
			out = append(out, t.prevSID)
		}
		if f, err := parseChatFlags(t.args); err == nil && session.ValidID(f.resume) {
			out = append(out, f.resume)
		}
	}
	return out
}

// cwdLocked is the directory the tab works in.
func (t *webTab) cwdLocked() string {
	if t.s != nil {
		return t.s.Cwd()
	}
	if f, err := parseChatFlags(t.args); err == nil && f.cwd != "" {
		return f.cwd
	}
	if t.startCwd != "" {
		return t.startCwd
	}
	return t.h.d.Cwd
}

// session returns the current harness session (nil while the tab starts or restarts).
func (t *webTab) session() *session.Session {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.s
}

// startWait bounds how long a request that arrives while the tab's session starts (or starts again) waits for it.
const startWait = 3 * time.Minute

// readySession is the tab's session once it has started: a request that arrives while the session is starting or starting again
// (the first goal or the effort that the page sends right after New session, a command typed at once) waits for it instead of
// being refused, up to startWait. It returns nil when the start failed, the tab was closed, the wait ran out or ctx ended.
func (t *webTab) readySession(ctx context.Context) *session.Session {
	wake := func() {
		t.mu.Lock()
		t.cond.Broadcast()
		t.mu.Unlock()
	}
	stop := context.AfterFunc(ctx, wake)
	defer stop()
	timer := time.AfterFunc(startWait, wake)
	defer timer.Stop()
	deadline := time.Now().Add(startWait)
	t.mu.Lock()
	defer t.mu.Unlock()
	for !t.closed && (t.starting || t.restarting) && ctx.Err() == nil && time.Now().Before(deadline) {
		t.cond.Wait()
	}
	if t.closed || t.starting || t.restarting {
		return nil
	}
	return t.s
}

// translator returns the current generation's translator.
func (t *webTab) translator() seam.Translator {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.tr
}

// emit adds host-originated events to the current generation's journal.
func (t *webTab) emit(evs ...wire.Event) {
	if tr := t.translator(); tr != nil {
		tr.Emit(evs...)
	}
}

// sys emits a sys row of the main agent's channel.
func (t *webTab) sys(glyph, text string) {
	t.emit(&wire.Sys{Ch: session.RootAgent, Glyph: glyph, Text: clip(text, 2000)})
}

// note emits a host status line in the transcript.
func (t *webTab) note(glyph, text string) {
	t.emit(&wire.Say{Who: "sys", Glyph: glyph, Text: clip(text, 16<<10)})
}

// tabSnapshot is the snapshot of a tab as the routes send it: wire.TabSnapshot and the versions of the meta and roster frames it
// already holds (metaFrame, rosterFrame): a patch of a later version is newer than the snapshot, one of that version or earlier is in it.
type tabSnapshot struct {
	wire.TabSnapshot
	MetaV   uint64 `json:"metaV"`
	RosterV uint64 `json:"rosterV"`
}

// Snapshot returns the tab's state for a late joiner.
func (t *webTab) Snapshot(ctx context.Context) (wire.TabSnapshot, error) {
	snap, err := t.snapshot(ctx)
	return snap.TabSnapshot, err
}

// snapshot is Snapshot with the versions of its meta and roster. Its meta is computed as a meta frame is (under pubMu), and the roster's
// version is read before the roster: each is at least as new as its version.
func (t *webTab) snapshot(ctx context.Context) (tabSnapshot, error) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return tabSnapshot{}, werr(http.StatusNotFound, "not_found", "no such session")
	}
	tr, sum := t.tr, t.summaryLocked()
	hist := append([]string{}, t.hist...)
	t.mu.Unlock()
	t.pubMu.Lock()
	meta := t.meta()
	metaV, rosterV := t.versions()
	t.pubMu.Unlock()
	snap := wire.TabSnapshot{Tab: sum, Gen: sum.Gen, Meta: meta, Hist: hist, Keyframe: []wire.Raw{}, Events: []wire.Raw{}, Roster: []wire.RosterEntry{}}
	if tr != nil {
		kf, evs, seq, now := tr.Journal()
		snap.Keyframe, snap.Events, snap.Seq, snap.Now = kf, evs, seq, now
		if r := tr.Roster(); r != nil {
			snap.Roster = r
		}
	}
	if snap.Keyframe == nil {
		snap.Keyframe = []wire.Raw{}
	}
	if snap.Events == nil {
		snap.Events = []wire.Raw{}
	}
	snap.Questions = t.h.bridge.OpenFor(t.id)
	return tabSnapshot{TabSnapshot: snap, MetaV: metaV, RosterV: rosterV}, nil
}

// Access gives the workspace and settings routes the current harness session of the tab.
func (t *webTab) Access() seam.SessionAccess { return tabAccess{t} }

// ---- the turn goroutine ----------------------------------------------------------------------------------------------------

// kick wakes the turn goroutine.
func (t *webTab) kick() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// idleLocked says whether nothing runs and nothing waits: a message sent now starts at once.
func (t *webTab) idleLocked() bool {
	return !t.active && t.excl == 0 && len(t.queue) == 0 && t.s != nil && !t.restarting && !t.starting
}

// loop runs the queued items, one at a time, until the tab closes.
func (t *webTab) loop() {
	defer close(t.done)
	for {
		it, ctx, ok := t.next()
		if !ok {
			return
		}
		t.run(ctx, it)
		t.mu.Lock()
		if ctx.Err() != nil {
			t.loopNext = ""
		}
		if t.cancel != nil {
			t.cancel() // the item's context ends with it
		}
		t.active, t.cancel = false, nil
		ends := t.ends
		t.ends = nil
		t.cond.Broadcast()
		t.mu.Unlock()
		for _, end := range ends {
			end() // the end of a turn is announced once the tab is idle: what the page sees as over is over
		}
		t.publishMeta()
	}
}

// next waits for an item that may run now and marks it running.
func (t *webTab) next() (queued, context.Context, bool) {
	for {
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			return queued{}, nil, false
		}
		if !t.active && t.excl == 0 && t.s != nil && !t.restarting && !t.starting && (len(t.queue) > 0 || t.loopNext != "") {
			var it queued
			if len(t.queue) > 0 {
				it, t.queue = t.queue[0], t.queue[1:]
			} else {
				prompt := t.loopNext
				t.loopNext = ""
				it.op = func(ctx context.Context, s *session.Session) {
					if g := t.goals.State(); g != nil && g.Loop && g.Paused == "" {
						t.turn(ctx, s, prompt, "", false)
					}
				}
			}
			ctx, cancel := context.WithCancel(t.ctx)
			t.active, t.cancel = true, cancel
			t.mu.Unlock()
			t.publishMeta()
			return it, ctx, true
		}
		t.mu.Unlock()
		select {
		case <-t.wake:
		case <-t.ctx.Done():
			return queued{}, nil, false
		}
	}
}

// enqueue adds an item behind what waits and reports its id, its place (1 is next) and whether it starts at once.
func (t *webTab) enqueue(it queued) (id string, pos int, now bool, err error) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return "", 0, false, werr(http.StatusNotFound, "not_found", "this session was closed")
	}
	now = t.idleLocked()
	t.nq++
	if it.id == "" {
		it.id = "q" + strconv.Itoa(t.nq)
	}
	t.queue = append(t.queue, it)
	id, pos = it.id, len(t.queue)
	t.mu.Unlock()
	t.kick()
	if !now {
		t.publishMeta()
	}
	return id, pos, now, nil
}

// enqueueFront puts an item before everything that waits (/goal pause and clear go first, as in the terminal chat).
func (t *webTab) enqueueFront(it queued) {
	t.mu.Lock()
	t.nq++
	it.id = "q" + strconv.Itoa(t.nq)
	t.queue = append([]queued{it}, t.queue...)
	t.mu.Unlock()
	t.kick()
}

// run runs one item on the turn goroutine.
func (t *webTab) run(ctx context.Context, it queued) {
	s := t.session()
	if s == nil {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			t.sys("⚠", fmt.Sprintf("the host stopped an action that crashed: %v", p))
		}
	}()
	switch {
	case it.op != nil:
		it.op(ctx, s)
	case it.line != "":
		res, err := t.runCommand(ctx, s, it.line)
		if err != nil {
			res.Output = err.Error()
		}
		if res.Output != "" {
			t.note("◇", strings.TrimRight(res.Output, "\n"))
		}
	default:
		if it.delivery != nil {
			fix, merge := s.DeliverySettings() // a switch the message left out keeps the state it has
			if it.delivery[0] != nil {
				fix = *it.delivery[0]
			}
			if it.delivery[1] != nil {
				merge = *it.delivery[1]
			}
			s.SetDelivery(fix, merge)
			// the message became the standing state when it is taken: publish it before its turn runs, or the page would still
			// show the old one while the message runs
			t.publishMeta()
		}
		if it.loop != nil {
			start, err := t.goals.Set(ctx, s, it.loop)
			if err != nil {
				t.note("⚠", err.Error())
				return
			}
			webAction(s, "goal", "set")
			t.emit(goalWire(t.goals.State()))
			it.prompt = start
		}
		t.turn(ctx, s, it.prompt, it.display, it.echo)
	}
}

// turn runs a turn of the agent the person talks to, with the goal's continuations, and reports it as the page expects: the
// person's row, turn start, the run's events and the goal's verdicts; final and turn end are left to the loop, which sends them when the
// tab is idle (t.ends).
func (t *webTab) turn(ctx context.Context, s *session.Session, prompt, display string, echo bool) {
	t.loopNext = ""
	if echo {
		t.emit(&wire.Say{Who: "you", Text: clip(display, 16<<10), Point: logPoint(s)})
		t.addHist(display)
	}
	t.mu.Lock()
	t.goalTurn, t.turning = !echo, true
	if echo {
		t.peerSent = nil // the person wrote: the sessions this one writes to may hear from it again (peerSendLimit)
	}
	t.mu.Unlock()
	t.emit(&wire.Turn{S: "start"})
	t.publishMeta()
	err := t.goals.Turn(ctx, s, prompt, func(e goalEvent) {
		switch e.Kind {
		case "deferred":
			t.loopNext = e.Prompt
		case "ran": // no run reads a steer while the judge rules: a message then waits, and the goal yields to it
			t.mu.Lock()
			t.goalTurn = false
			t.mu.Unlock()
		case "next":
			t.mu.Lock()
			t.goalTurn = true
			t.mu.Unlock()
		}
		t.goalEvent(s, e)
	})
	_ = err
	t.mu.Lock()
	t.goalTurn, t.turning = false, false
	t.ends = append(t.ends, func() {
		t.emit(&wire.Final{}, &wire.Turn{S: "end"})
		t.publishRoster()
	})
	t.mu.Unlock()
	t.readStranded(s) // another session's message that reached the agent as the turn ended (web_peers.go)
}

// addHist records a sent line for the history (ctrl+r, up arrow).
func (t *webTab) addHist(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	t.mu.Lock()
	t.hist = append(t.hist, clip(line, 4000))
	if len(t.hist) > maxHist {
		t.hist = append([]string(nil), t.hist[len(t.hist)-maxHist:]...)
	}
	t.mu.Unlock()
}

// goalEvent turns what the goal loop reports into the page's events.
func (t *webTab) goalEvent(s *session.Session, e goalEvent) {
	switch e.Kind {
	case "ran":
		t.runEnded(s, e.Result, e.Err)
	case "judging":
		t.emit(&wire.Verdict{Kind: "checking", Text: "checking: the judge reads the evidence of this turn"})
	case "judged":
		j := e.Judgment
		switch {
		case j.Judged:
			reason := clip(j.Verdict.Reason, 300)
			text := "not yet: " + reason
			switch j.Verdict.Kind {
			case goal.Done:
				text = "met: " + reason
			case goal.Blocked:
				text = "blocked: " + reason
			}
			left := make([]string, 0, len(j.Verdict.Left))
			for _, l := range j.Verdict.Left {
				left = append(left, clip(l, 160))
			}
			t.emit(&wire.Verdict{Kind: j.Verdict.Kind, Text: text, Left: left})
		case j.Err != nil:
			t.emit(&wire.Verdict{Kind: goal.Continue, Text: "not yet: the judge could not be asked (" + clip(j.Err.Error(), 100) + ")"})
		}
		if e.Note != "" {
			t.note("◇", e.Note)
		}
	case "state":
		t.emit(goalWire(e.Goal))
		t.publishMeta()
	}
}

// runEnded reports how a run of the session ended when it did not end well.
func (t *webTab) runEnded(s *session.Session, res *session.Result, err error) {
	switch {
	case err == nil, errors.Is(err, context.Canceled):
	case errors.Is(err, agent.ErrBudget):
		t.sys("⚠", "budget reached: "+t.budgetStopped(s, res))
	default:
		msg := "error: " + err.Error()
		if hint := providerHint(err, "Settings › Connections"); hint != "" {
			msg += "\n" + hint
		}
		t.emit(hintRow(msg, err))
	}
}

// budgetStopped is budgetStopped of the terminal, with the budget the tab's view holds (the session's own is not read beside a call
// that changes it).
func (t *webTab) budgetStopped(s *session.Session, res *session.Result) string {
	t.mu.Lock()
	budget := t.view.budget
	t.mu.Unlock()
	spent := ""
	if res != nil {
		spent = " (" + cost.Dollars(res.CostUSD) + " spent)"
	}
	return fmt.Sprintf("stopped: the budget of %s is exhausted%s; raise it with --budget-usd", cost.Dollars(budget), spent)
}

// hintRow is a warning row that, when it is about a provider's key or a model, names the Settings page that sets it ("providers" or
// "models", the page's "open" field: a button that opens it).
func hintRow(text string, err error) *wire.Sys {
	return &wire.Sys{Ch: session.RootAgent, Glyph: "⚠", Text: clip(text, 2000), Open: settingsFor(err)}
}

// settingsFor is the Settings page that fixes an error of a provider or of the model ("" for any other error).
func settingsFor(err error) string {
	if err == nil {
		return ""
	}
	if pe, ok := provider.AsError(err); ok {
		switch {
		case pe.Kind == provider.ErrAuth:
			return "providers"
		case pe.Kind == provider.ErrBadRequest && pe.Status == http.StatusNotFound:
			return "models"
		}
	}
	msg := err.Error()
	switch {
	case errors.Is(err, session.ErrNoModel):
		return "models"
	case strings.Contains(msg, "has no key") || strings.Contains(msg, " to be set (`sleipnir login") || strings.Contains(msg, "is not signed in") || strings.Contains(msg, "unknown provider"):
		return "providers"
	}
	return ""
}

// goalWire is the page's goal event of a goal state (nil: cleared).
func goalWire(g *goal.State) *wire.Goal {
	if g == nil {
		return &wire.Goal{S: "cleared"}
	}
	ev := &wire.Goal{S: "active", Objective: clip(g.Objective, maxGoalLen), Turns: g.Turns, Max: g.Max, Paused: clip(g.Paused, 300), Reason: clip(g.Reason, 300), Spec: clip(g.Spec, 300), Rubric: clip(g.Rubric, 300)}
	ev.Loop = g.Loop
	for _, m := range g.Milestones {
		ev.Milestones = append(ev.Milestones, wire.GoalMilestone{ID: m.ID, Text: m.Text, Met: m.Met, Evidence: m.Evidence})
	}
	switch {
	case g.Done:
		ev.S = "met"
	case g.Paused != "":
		ev.S = "paused"
	}
	return ev
}

// ---- chat ------------------------------------------------------------------------------------------------------------------

// Send delivers a message now, or queues it behind the running turn.
func (t *webTab) Send(ctx context.Context, req wire.MessageRequest) (wire.SendResult, error) {
	if strings.TrimSpace(req.Text) == "" {
		return wire.SendResult{}, werr(http.StatusBadRequest, "empty", "the message is empty")
	}
	display := req.Display
	if strings.TrimSpace(display) == "" {
		display = req.Text
	}
	if t.startFailed() {
		return wire.SendResult{}, t.noSession() // nothing would ever run it: the tab has no session until it starts again
	}
	var loop *goal.State
	if goal.IsLoop(display) && goal.IsLoop(req.Text) {
		s := t.readySession(ctx)
		if s == nil {
			return wire.SendResult{}, t.noSession()
		}
		if msg, off := s.SlashOff("/loop"); off {
			return wire.SendResult{}, werr(http.StatusConflict, "plugin_off", msg)
		}
		if utf8.RuneCountInString(req.Text) > maxGoalLen {
			return wire.SendResult{}, werr(http.StatusBadRequest, "bad_goal", "the goal is longer than 32,000 characters")
		}
		var err error
		loop, err = goal.Prepare(req.Text, s.Cwd(), s.Root())
		if err != nil {
			return wire.SendResult{}, werr(http.StatusBadRequest, "bad_goal", err.Error())
		}
	} else if t.steersContinuation(ctx, req) {
		return wire.SendResult{Steered: true}, nil
	}
	var dlv *[2]*bool
	if req.AutoFix != nil || req.AutoMerge != nil {
		dlv = &[2]*bool{req.AutoFix, req.AutoMerge} // each switch is named or left out: a left-out one keeps the state it has
	}
	it := queued{loop: loop, delivery: dlv, text: oneLineCLI(display, 200), prompt: req.Text, display: display, echo: true}
	id, pos, now, err := t.enqueue(it)
	if err != nil {
		return wire.SendResult{}, err
	}
	if now {
		return wire.SendResult{ID: id}, nil
	}
	return wire.SendResult{Queued: true, Position: pos, ID: id}, nil
}

// steersContinuation delivers a message as a steer when the running turn is the goal's own (or a turn on another session's message or
// a child's report): the goal yields to the person only between turns. A message that changes the delivery state, is too long for a
// steer, is sent while the judge rules, or is sent during a turn on the person's own message, waits in the queue as before. The
// composer's sticky switches ride with every message; a message that leaves them as they are changes nothing and steers as before.
// The comparison is against the standing delivery state, which Run does not consume: a goal's turn in flight does not change it.
func (t *webTab) steersContinuation(ctx context.Context, req wire.MessageRequest) bool {
	if t.deliveryChanges(req) || utf8.RuneCountInString(strings.TrimSpace(req.Text)) > maxSteerLen {
		return false
	}
	t.mu.Lock()
	on := t.goalTurn && t.active && len(t.queue) == 0
	t.mu.Unlock()
	return on && t.steer(ctx, req.Text, req.Display) == nil
}

// deliveryChanges reports whether a message's delivery state differs from the session's standing state. A message with no switch
// state never changes it; one that names a switch the session does not already hold does.
func (t *webTab) deliveryChanges(req wire.MessageRequest) bool {
	if req.AutoFix == nil && req.AutoMerge == nil {
		return false
	}
	s := t.session()
	if s == nil {
		return true // nothing to compare with yet
	}
	fix, merge := s.DeliverySettings()
	if req.AutoFix != nil && *req.AutoFix != fix {
		return true
	}
	return req.AutoMerge != nil && *req.AutoMerge != merge
}

// kind is what a queued item is, as wire.QueuedLine says it: a message, a slash command, or an action of the host.
func (q queued) kind() string {
	switch {
	case q.op != nil:
		return "action"
	case q.line != "":
		return "command"
	}
	return "message"
}

// full is the whole text of a queued message or command, as it would be sent: what an edit puts back in the message box.
func (q queued) full() string {
	if q.line != "" {
		return q.line
	}
	return q.prompt
}

// takeQueued removes the queued item id and reports it with the place it had (0 is next). An action stays (409 not_droppable): it is
// the page's own request, a goal change or a restart, and has its own control; an id that is not queued (it ran, or was dropped) is
// 404 not_queued.
func (t *webTab) takeQueued(id string) (queued, int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, q := range t.queue {
		if q.id != id {
			continue
		}
		if q.kind() == "action" {
			return queued{}, 0, werr(http.StatusConflict, "not_droppable", "this is an action of the session, not a line: it runs when the turn is over")
		}
		t.queue = append(t.queue[:i:i], t.queue[i+1:]...)
		return q, i, nil
	}
	return queued{}, 0, werr(http.StatusNotFound, "not_queued", "that line is no longer queued: it ran or was removed")
}

// putQueued puts an item back in the queue at place i (or at its end, when the queue is shorter now).
func (t *webTab) putQueued(it queued, i int) {
	t.mu.Lock()
	i = min(max(i, 0), len(t.queue))
	t.queue = append(t.queue[:i:i], append([]queued{it}, t.queue[i:]...)...)
	t.mu.Unlock()
	t.kick()
}

// DropQueued removes a queued message or slash line (DELETE /api/sessions/{id}/queue/{qid}) and returns it, so that the page can put
// its text back in the message box.
func (t *webTab) DropQueued(id string) (wire.QueuedDrop, error) {
	it, _, err := t.takeQueued(id)
	if err != nil {
		return wire.QueuedDrop{}, err
	}
	t.publishMeta()
	return wire.QueuedDrop{ID: it.id, Text: it.full(), Kind: it.kind()}, nil
}

// SendQueuedNow takes a queued message out of the queue and delivers it at once (POST /api/sessions/{id}/queue/{qid}/now): to the
// running turn as a steer, which the agent reads with its next step, or, when no turn runs (the line waited for a restart or a
// command), as a turn that starts at once. A slash line cannot steer (409 not_message). A steer the turn refuses (too long) puts the
// line back where it was. The answer says which happened: Steered when the line joined the running turn, Started when it started its
// own turn at once; when neither is true the line waits in the queue — retained because its delivery switches would change the
// session's standing state, or because the tab took work between the idle check and the start.
func (t *webTab) SendQueuedNow(ctx context.Context, id string) (wire.QueuedDrop, error) {
	t.mu.Lock()
	for _, q := range t.queue {
		if q.id == id && q.kind() != "message" {
			t.mu.Unlock()
			return wire.QueuedDrop{}, werr(http.StatusConflict, "not_message", "only a message can be sent now; a command waits for the turn, or can be removed")
		}
	}
	t.mu.Unlock()
	it, at, err := t.takeQueued(id)
	if err != nil {
		return wire.QueuedDrop{}, err
	}
	res := wire.QueuedDrop{ID: it.id, Text: it.full(), Kind: it.kind()}
	t.mu.Lock()
	running := t.active && t.cancel != nil
	idle := t.idleLocked()
	t.mu.Unlock()
	// A steer joins the running turn and never reaches run(), where a queued item's delivery switches would be applied: an item
	// whose switches would change the session's standing delivery state is retained for its own turn instead. An item with no
	// switches, or with the ones the session already holds, steers as before.
	steerReq := wire.MessageRequest{}
	if it.delivery != nil {
		steerReq.AutoFix, steerReq.AutoMerge = it.delivery[0], it.delivery[1]
	}
	if running && it.loop == nil && !t.deliveryChanges(steerReq) {
		serr := t.Steer(ctx, it.prompt)
		if serr == nil {
			res.Steered = true
			t.publishMeta()
			return res, nil
		}
		var we *wire.Error
		if !errors.As(serr, &we) || we.Code != "idle" {
			t.putQueued(it, at)
			t.publishMeta()
			return wire.QueuedDrop{}, serr
		}
		// the turn ended meanwhile: when nothing else runs or waits now, the line starts its own turn at once, as below
		t.mu.Lock()
		idle = t.idleLocked()
		t.mu.Unlock()
		running = false
	}
	if !running && idle {
		// nothing runs and nothing waits: the line is the next thing to run, and "now" starts its turn at once. The line keeps its
		// queue id so the queue controls still address it, and enqueue put it in the queue exactly once: when the tab took work
		// between the idle check and here, it waits under that id (no second copy is inserted).
		_, _, now, err := t.enqueue(it)
		if err != nil {
			t.putQueued(it, at)
			t.publishMeta()
			return wire.QueuedDrop{}, err
		}
		if !now {
			// the tab took work meanwhile: enqueue already queued the line, so it waits for the tab and keeps its id
			t.publishMeta()
			return res, nil
		}
		res.Started = true
		t.publishMeta()
		return res, nil
	}
	t.putQueued(it, 0)
	t.publishMeta()
	return res, nil
}

// queueLine answers /queue on the page as the terminal's chat does (app.QueueCommand), over the messages and slash lines that wait;
// the actions of the session are not lines and stay.
func (t *webTab) queueLine(line string) string {
	t.mu.Lock()
	var texts, ids []string
	for _, q := range t.queue {
		if q.kind() != "action" {
			texts, ids = append(texts, q.full()), append(ids, q.id)
		}
	}
	t.mu.Unlock()
	out, drop := app.QueueCommand(line, texts)
	for _, d := range drop {
		_, _, _ = t.takeQueued(ids[d]) // one that ran meanwhile is gone already
	}
	if len(drop) > 0 {
		t.publishMeta()
	}
	return out
}

// isLookLine reports whether a slash line answers at once, beside a running turn (internal/tui/app/chat.go isLookCommand); everything
// else waits for the turn.
func isLookLine(line string) bool {
	f := strings.Fields(line)
	if len(f) == 0 {
		return false
	}
	switch f[0] {
	case "/cost", "/stats", "/context", "/agents", "/help", "/?", "/skills", "/recon", "/status", "/permissions", "/trust", "/allow", "/steer", "/jobs", "/effort", "/queue":
		return true
	case "/browser": // a look, or the person's own use of the browser; a pointing waits for the turn like any message
		return len(f) < 2 || strings.ToLower(f[1]) != "point"
	case "/mode", "/mcp":
		return len(f) == 1
	}
	return false
}

// Command runs a slash line the page has no handler for: a look command at once, anything else when nothing runs (or queued behind
// the running turn, its output then shown as a row).
func (t *webTab) Command(ctx context.Context, req wire.CommandRequest) (wire.CommandResult, error) {
	line := strings.TrimSpace(req.Line)
	if !strings.HasPrefix(line, "/") || len(line) < 2 {
		return wire.CommandResult{}, werr(http.StatusBadRequest, "empty", "a command starts with /")
	}
	if len(line) > maxCommandLen {
		return wire.CommandResult{}, werr(http.StatusBadRequest, "empty", "the command is too long")
	}
	s := t.readySession(ctx)
	if s == nil {
		return wire.CommandResult{}, t.noSession()
	}
	name := strings.Fields(line)[0]
	if !knownCommand(s, name) {
		return wire.CommandResult{}, werr(http.StatusNotFound, "unknown_command", "unknown command "+clip(name, 60)+": "+didYouMean(name)+"/ lists them")
	}
	if isLookLine(line) || isImmediateLine(line) || isGoalStop(line) {
		return t.runCommand(ctx, s, line)
	}
	var res wire.CommandResult
	err := t.exclusive(ctx, func(s *session.Session) error {
		var rerr error
		res, rerr = t.runCommand(ctx, s, line)
		return rerr
	})
	if errors.Is(err, errTabBusy) {
		_, pos, _, qerr := t.enqueue(queued{text: oneLineCLI(line, 200), line: line})
		if qerr != nil {
			return wire.CommandResult{}, qerr
		}
		return wire.CommandResult{Output: fmt.Sprintf("queued (%d): it runs when the turn is over", pos)}, nil
	}
	return res, err
}

// isGoalStop reports whether a slash line pauses or clears the goal: it acts at once, before what waits (the running turn stops
// first, as in the terminal chat); it never waits behind the turn, where it would interrupt itself.
func isGoalStop(line string) bool {
	f := strings.Fields(strings.ToLower(line))
	return len(f) == 2 && ((f[0] == "/goal" || f[0] == "/loop") && (f[1] == "pause" || f[1] == "clear") || f[0] == "/loop" && f[1] == "stop")
}

// isImmediateLine reports whether a slash line acts at once, beside a running turn, instead of waiting for it: a mode it names (as the
// mode menu does) and the restart family (which ends the running turn, as Run settings do), and /pentest, whose goal waits for the turn by itself. These are the lines that can raise
// privilege, so they are confirmed by the request that sent them and never run later on its behalf.
func isImmediateLine(line string) bool {
	f := strings.Fields(line)
	if len(f) == 0 {
		return false
	}
	switch f[0] {
	case "/restart", "/new", "/clear", "/resume", "/pentest":
		return true
	case "/mode":
		return len(f) > 1
	}
	return false
}

// knownCommand says whether a slash command exists in the tab: the chat's own, the custom commands, the skills and the prompts of the
// tool servers.
func knownCommand(s *session.Session, name string) bool {
	n := strings.TrimPrefix(name, "/")
	if n == "?" || n == "quit" {
		return true
	}
	for _, c := range chatCommands {
		if c.name == n {
			return true
		}
	}
	if reg := s.Commands(); reg != nil {
		if _, ok := reg.Get(n); ok {
			return true
		}
	}
	if s.Skills != nil {
		if _, ok := s.Skills.Get(n); ok {
			return true
		}
	}
	for _, p := range s.MCPPrompts() {
		if p.Command == name {
			return true
		}
	}
	return false
}

// webBuffer collects what a command writes while it may run beside a turn (the terminal chat's lockedBuffer).
type webBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

// Write appends p.
func (l *webBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.b.Len() > 256<<10 {
		return len(p), nil
	}
	return l.b.Write(p)
}

// String is what was written.
func (l *webBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// runCommand runs a slash command against the session and returns what it said: the host's own commands (the goal, the restart
// family, the terminal's display settings) and then slashTo. A command that expands to a prompt (a custom command, a skill, a tool
// server's prompt, /plan with a prompt) sends it as a message. The error is only a refusal for want of a confirmation (what the
// command would raise is authorized as the dedicated routes authorize it) or by policy (403); any other failure is the command's
// output.
func (t *webTab) runCommand(ctx context.Context, s *session.Session, line string) (wire.CommandResult, error) {
	f := strings.Fields(line)
	var out webBuffer
	res := wire.CommandResult{Title: f[0]}
	arg := strings.TrimSpace(strings.TrimPrefix(line, f[0]))
	failed := func(err error, prefix string) (wire.CommandResult, error) {
		var we *wire.Error
		if isAuthErr(err) || errors.As(err, &we) && we.Status == http.StatusForbidden {
			return res, err // a refusal by policy is the request's answer, as on the dedicated routes
		}
		res.Output = prefix + err.Error()
		return res, nil
	}
	if msg, off := s.SlashOff(f[0]); off {
		res.Output = msg
		return res, nil
	}
	switch f[0] {
	case "/plugins":
		res.Output = pluginsSlash(s, strings.TrimSpace(strings.TrimPrefix(line, "/plugins")))
		return res, nil
	case "/delivery":
		res.Output = s.DeliveryCommand(strings.TrimSpace(strings.TrimPrefix(line, "/delivery")))
		return res, nil
	case "/goal", "/loop":
		if f[0] == "/loop" {
			g := t.goals.State()
			if arg == "" && g == nil && (s.Main() == nil || len(s.Main().Stack().Thread.Turns) == 0) {
				res.Output = "no task yet: /loop TEXT starts one"
				return res, nil
			}
			arg = loopArg(arg, g)
		}
		act := strings.ToLower(arg)
		req := wire.GoalRequest{Action: act}
		switch act {
		case "":
			goalCommandStatus(s, t.goals.State(), &out)
			res.Output = out.String()
			return res, nil
		case "pause", "resume", "clear":
		case "clear-plan":
			res.Output = clearPlan(s)
			return res, nil
		default:
			req = wire.GoalRequest{Action: "set", Text: arg}
		}
		if _, err := t.goalAction(ctx, s, req, false); err != nil {
			return failed(err, "")
		}
		return res, nil
	case "/research":
		goalText, msg := s.ResearchCommand(arg)
		res.Output = msg
		if goalText == "" {
			return res, nil
		}
		if _, err := t.goalAction(ctx, s, wire.GoalRequest{Action: "set", Text: goalText}, false); err != nil {
			return failed(err, msg)
		}
		t.markRun("research")
		return res, nil
	case "/scan":
		goalText, msg := s.ScanCommand(ctx, arg)
		res.Output = msg
		if goalText == "" {
			return res, nil
		}
		if _, err := t.goalAction(ctx, s, wire.GoalRequest{Action: "set", Text: goalText}, false); err != nil {
			return failed(err, msg)
		}
		t.markRun("scan")
		return res, nil
	case "/pentest":
		goalText, msg, err := s.PentestCommand(ctx, arg, t.confirmPentest)
		if err != nil {
			return failed(err, "test not started: ")
		}
		res.Output = msg
		if goalText == "" {
			return res, nil
		}
		if _, err := t.goalAction(ctx, s, wire.GoalRequest{Action: "set", Text: goalText}, false); err != nil {
			return failed(err, msg)
		}
		t.markRun("pentest")
		return res, nil
	case "/new", "/clear":
		if err := t.Restart(ctx, wire.RestartRequest{Kind: "new", Fresh: true}); err != nil {
			return failed(err, "")
		}
		return res, nil
	case "/resume":
		flags := []string{"--continue"}
		if arg != "" {
			flags = []string{"--resume", f[1]}
		}
		if err := s.CheckResume(arg); err != nil {
			res.Output = "resume: " + clip(err.Error(), 400)
			return res, nil
		}
		if err := t.restart(ctx, "resume", flags, true); err != nil {
			return failed(err, "")
		}
		return res, nil
	case "/restart":
		if err := t.Restart(ctx, wire.RestartRequest{Kind: "restart", Flags: splitArgs(arg)}); err != nil {
			return failed(err, "")
		}
		return res, nil
	case "/roles":
		if len(f) > 1 {
			// As the terminal does: every role checked, then one restart that carries them all (--role-model role=model each).
			rm := map[string]string{}
			for _, kv := range f[1:] {
				role, ref, ok := strings.Cut(kv, "=")
				if !ok || role == "" || ref == "" {
					res.Output = "usage: /roles [role=provider/model ...]: show the table, or change service roles (e.g. /roles compactor=provider/model judge=provider/model)"
					return res, nil
				}
				if !session.ServiceRole(role) {
					res.Output = "roles: " + clip(role, 40) + " is not a service role: the main agent's model is /model's, child agents' the delegation policy's (Settings › Agents); the service roles are " + strings.Join(serviceRoles, ", ")
					return res, nil
				}
				if _, err := s.CheckModel(ref); err != nil {
					res.Output = "roles: " + role + "=" + ref + ": " + clip(err.Error(), 300)
					return res, nil
				}
				rm[role] = ref
			}
			if err := t.Restart(ctx, wire.RestartRequest{Kind: "roles", RoleModels: rm}); err != nil {
				return failed(err, "")
			}
			return res, nil
		}
		fmt.Fprintln(&out, "which model each service role runs on:")
		t.sessMu.Lock()
		roles := s.RoleModels()
		t.sessMu.Unlock()
		for _, r := range roles {
			fmt.Fprintf(&out, "  %-10s %-44s %s\n", r.Role, r.Model, r.From)
		}
		res.Output = out.String()
		return res, nil
	case "/model":
		if len(f) > 1 {
			if err := t.SetModel(ctx, wire.ModelRequest{Ref: f[1]}); err != nil {
				return failed(err, "")
			}
			return res, nil
		}
	case "/verbose", "/anim":
		res.Output = f[0] + " is a setting of this page: Settings › Appearance"
		return res, nil
	case "/login":
		res.Output = "sign in from Settings › Connections, or run `sleipnir login` in a terminal"
		return res, nil
	case "/exit", "/quit":
		res.Output = "close this session with × on its tab, or from the session menu"
		return res, nil
	case "/mode":
		if len(f) > 1 {
			if err := t.SetMode(ctx, wire.ModeRequest{Mode: f[1]}); err != nil {
				return failed(err, "")
			}
			return res, nil
		}
	case "/budget":
		if len(f) > 1 {
			usd, err := parseBudget(f[1])
			if err == nil {
				_, err = t.setBudget(ctx, usd)
			}
			if err != nil {
				return failed(err, "budget: ")
			}
			return res, nil
		}
	case "/effort":
		if len(f) > 1 {
			if _, err := t.SetEffort(ctx, wire.EffortRequest{Level: arg}); err != nil {
				return failed(err, "")
			}
			return res, nil
		}
	case "/allow":
		if len(f) > 1 {
			// one confirmation for the whole line: the rules it allows are authorized together
			if _, err := t.addRules(ctx, "allow", f[1:], "/allow"); err != nil {
				return failed(err, "")
			}
			return res, nil
		}
	case "/steer":
		if err := t.Steer(ctx, arg); err != nil {
			return failed(err, "")
		}
		return res, nil
	case "/queue":
		res.Output = t.queueLine(line)
		return res, nil
	case "/rename":
		// as the terminal's /rename: alone it says the name; with one it renames the tab (its sidecar, its pin, the tab frame)
		if strings.TrimSpace(arg) == "" {
			t.mu.Lock()
			name := t.name
			t.mu.Unlock()
			res.Output = "this session is named " + name + "; /rename NAME renames it"
			return res, nil
		}
		if err := t.Rename(ctx, arg); err != nil {
			return failed(err, "")
		}
		res.Output = "renamed: " + strings.TrimSpace(arg)
		return res, nil
	case "/rewind":
		if len(f) > 1 {
			// A restore puts files back as they were, so it needs the confirmation the Workspace's restore route asks for. That names
			// every file, so it stands for the terminal's /rewind yes.
			scope, why, plan := "restore.undo:"+t.id, []string{"undo the last restore of files"}, ""
			if f[1] != "undo" {
				scope, why = "restore:"+t.id+":"+f[1], []string{"restore the files of checkpoint " + clip(f[1], 40)}
				if lines, _, _, err := filesPlan(s, f[1]); err == nil && len(lines) > 0 {
					plan = strings.Join(lines, "\n")
					scope, why = scope+":"+d16(lines), append(why, lines...)
				}
			}
			if err := authorize(ctx, scope, why); err != nil {
				return failed(err, "")
			}
			t.sessMu.Lock()
			if f[1] == "undo" {
				undoRewind(&out, s)
			} else {
				rewindFiles(&out, s, f[1], f[1:], plan)
			}
			t.sessMu.Unlock()
			res.Output = out.String()
			return res, nil
		}
	case "/compact":
		r, err := t.compact(ctx, s, arg)
		if err != nil {
			res.Output = err.Error()
		} else {
			res.Output = fmt.Sprintf("compacted: %d → %d tokens", r.TokensBefore, r.TokensAfter)
		}
		return res, nil
	}
	t.sessMu.Lock()
	quit, send := slashTo(ctx, s, line, &out, &out)
	t.refreshView(s)
	t.sessMu.Unlock()
	_ = quit
	res.Output = out.String()
	if send != "" {
		if _, _, _, err := t.enqueue(queued{text: oneLineCLI(line, 200), prompt: send, display: line, echo: true}); err == nil {
			res.Sent = true
		}
	}
	t.publishMeta()
	return res, nil
}

// goalCommandStatus writes where the goal stands, as /goal alone does in the terminal.
func goalCommandStatus(s *session.Session, g *goal.State, out io.Writer) {
	gp := g
	goalCommandTo(context.Background(), s, &gp, "", out)
}

// Steer tells the running turn of the main agent something without stopping it.
func (t *webTab) Steer(ctx context.Context, text string) error { return t.steer(ctx, text, "") }

// steer is Steer with what the transcript shows when it differs from the text the agent reads (a message's display: a paste chip).
func (t *webTab) steer(ctx context.Context, text, display string) error {
	text = strings.TrimSpace(text)
	if strings.TrimSpace(display) == "" {
		display = text
	}
	switch {
	case text == "":
		return werr(http.StatusBadRequest, "empty", "/steer needs text: what the agent should read with its next step")
	case utf8.RuneCountInString(text) > maxSteerLen:
		return werr(http.StatusBadRequest, "empty", "the steer is longer than 4,000 characters")
	}
	t.mu.Lock()
	running, s := t.active && t.cancel != nil, t.s
	t.mu.Unlock()
	if !running || s == nil {
		return werr(http.StatusConflict, "idle", "no turn is running: send it as a message")
	}
	t.sessMu.Lock()
	a := s.Main()
	if a != nil {
		a.Steer(text)
	}
	t.sessMu.Unlock()
	if a == nil {
		return werr(http.StatusConflict, "idle", "no turn is running: send it as a message")
	}
	_, _ = s.Log.Emit("", "user.steer", map[string]any{"text": text})
	t.emit(&wire.Steer{To: session.RootAgent, Text: clip(display, maxSteerLen)})
	return nil
}

// mainAgent is the harness id of the agent the person talks to.
func mainAgent(*session.Session) string { return session.RootAgent }

// Interrupt cancels the running turn (target "turn"), refuses the questions of the agent the person talks to, and with them a
// compaction that runs; the goal pauses ("you interrupted it").
func (t *webTab) Interrupt(ctx context.Context, target string) error {
	if target != "" && target != "turn" && target != session.RootAgent {
		return werr(http.StatusBadRequest, "bad_request", "only the turn can be interrupted")
	}
	t.mu.Lock()
	cancel, cancelOp, s := t.cancel, t.cancelOp, t.s
	running := t.active && cancel != nil
	t.mu.Unlock()
	if cancelOp != nil {
		cancelOp()
		t.sys("◇", "compaction cancelled")
		if !running {
			return nil
		}
	}
	if !running {
		return werr(http.StatusConflict, "idle", "nothing is running to interrupt")
	}
	cancel()
	t.h.bridge.CancelAgent(t.id, mainAgent(s), approvals.ByCanceled)
	t.emit(&wire.Interrupt{ID: "turn"})
	return nil
}

// StopAll stops the run of the tab (POST /api/sessions/{id}/stop): the main agent's turn, when one runs, and every child agent that
// works, with everything below it. It returns the line that says what was stopped; with nothing running that is 409 idle.
func (t *webTab) StopAll(ctx context.Context) (string, error) {
	t.mu.Lock()
	s, running := t.s, t.active && t.cancel != nil
	t.mu.Unlock()
	stopped := stopChildren(s)
	if running {
		if err := t.Interrupt(ctx, "turn"); err != nil {
			return "", err
		}
	}
	switch {
	case len(stopped) > 0 && running:
		return "stopped the turn and " + plural(len(stopped), "a child agent", fmt.Sprintf("%d child agents", len(stopped))), nil
	case len(stopped) > 0:
		return "stopped " + plural(len(stopped), "a child agent", fmt.Sprintf("%d child agents", len(stopped))), nil
	case running:
		return "stopped the turn", nil
	}
	return "", werr(http.StatusConflict, "idle", "nothing is running to stop")
}

// ---- exclusive sections ----------------------------------------------------------------------------------------------------

// errNoSession is the refusal of a request to a tab whose session did not start: the tab's rows say why. One whose start outlasted
// startWait is refused with errStarting.
var errNoSession = werr(http.StatusConflict, "no_session", "the session did not start: its rows say why")

// startFailed says whether the tab's last start failed: it has no session and none is starting.
func (t *webTab) startFailed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.s == nil && !t.starting && !t.restarting && !t.closed
}

// errStarting is the refusal of a request that waited startWait for a start still under way: a resumed session restores every
// agent's conversation and checkout first, which can take minutes for a session of many agents. The request is
// worth sending again; "did not start" sent a client that resumed the goal on that answer, and the person reading it, the wrong way.
var errStarting = werr(http.StatusServiceUnavailable, "starting", "the session is still starting (a resumed session restores its conversation and tool servers first, which can take minutes): send this again shortly")

// noSession is errNoSession with the reason the last start failed, when the tab has one, or errStarting while a start is still
// under way.
func (t *webTab) noSession() error {
	t.mu.Lock()
	why, starting := t.startErr, !t.closed && (t.starting || t.restarting)
	t.mu.Unlock()
	if starting {
		return errStarting
	}
	if why == "" {
		return errNoSession
	}
	return werr(http.StatusConflict, "no_session", clip("the session did not start: "+why, 600))
}

// restartFailed starts again, on the models named (role to model; "" is the main agent's model, any other a service role's), a tab
// whose last start failed: a session that could not start for want of a model, or on one it could not use, is given one this way
// instead of being refused as "starting" for good. The models are checked by the start itself, which says in a row why it fails.
func (t *webTab) restartFailed(ctx context.Context, roles map[string]string) (bool, error) {
	if !t.startFailed() {
		return false, werr(http.StatusConflict, "busy", "the session is starting: try again in a moment")
	}
	req := wire.RestartRequest{Kind: "model", RoleModels: map[string]string{}}
	for role, ref := range roles {
		role, ref = strings.TrimSpace(role), strings.TrimSpace(ref)
		if ref == "" || len(ref) > 300 {
			return false, werr(http.StatusUnprocessableEntity, "model", "name a model for "+firstNonEmpty(role, "the session")+": provider/model")
		}
		if role == "" {
			req.Model = ref
		} else {
			req.RoleModels[role] = ref
		}
	}
	if len(req.RoleModels) > 0 {
		req.Kind = "roles"
	} else if req.Model == "" {
		return false, werr(http.StatusUnprocessableEntity, "model", "name a model: provider/model")
	}
	return true, t.Restart(ctx, req)
}

// errTabBusy is the refusal of an exclusive section while a turn runs.
var errTabBusy = werr(http.StatusConflict, "busy", "a turn is running: try again when it is over")

// exclusive runs fn while no turn starts and no queued item runs; it fails with busy when one runs or the session is not there.
func (t *webTab) exclusive(ctx context.Context, fn func(s *session.Session) error) error {
	t.mu.Lock()
	switch {
	case t.closed:
		t.mu.Unlock()
		return werr(http.StatusNotFound, "not_found", "this session was closed")
	case t.s == nil || t.restarting || t.starting:
		t.mu.Unlock()
		return werr(http.StatusConflict, "busy", "the session is starting: try again in a moment")
	case t.active || len(t.queue) > 0:
		t.mu.Unlock()
		return errTabBusy
	}
	t.excl++
	s := t.s
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.excl--
		t.cond.Broadcast()
		t.mu.Unlock()
		t.kick()
	}()
	return fn(s)
}

// whenIdle runs op now, exclusively, when nothing runs; otherwise it queues it behind the turn (shown as text in the queue). It
// reports whether it waits.
func (t *webTab) whenIdle(ctx context.Context, text string, op func(ctx context.Context, s *session.Session)) (bool, error) {
	err := t.exclusive(ctx, func(s *session.Session) error {
		op(ctx, s)
		return nil
	})
	if errors.Is(err, errTabBusy) {
		_, _, _, qerr := t.enqueue(queued{text: text, op: op})
		return true, qerr
	}
	return false, err
}

// ---- rename, goal ----------------------------------------------------------------------------------------------------------

// validName checks a tab name: 1 to 60 characters, no control characters.
func validName(name string) error {
	if why := sessionNameProblem(name); why != "" {
		return werr(http.StatusBadRequest, "bad_name", why)
	}
	return nil
}

// Rename changes the tab's name, kept in the session's sidecar.
func (t *webTab) Rename(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if err := validName(name); err != nil {
		return err
	}
	t.mu.Lock()
	s := t.s
	t.mu.Unlock()
	if s != nil {
		// the sidecar first: a name that could not be saved is not shown as the tab's, or /resume and the lists would disagree
		if err := session.UpdateMeta(s.Dir, func(m *session.Meta) { m.Name = name }); err != nil {
			return werr(http.StatusInternalServerError, "rename_failed", "the name was not saved: "+clip(err.Error(), 300))
		}
	}
	t.mu.Lock()
	t.name = name
	sum := t.summaryLocked()
	t.mu.Unlock()
	if s != nil {
		webAction(s, "rename", name)
		t.renamePin(s)
	}
	t.h.Publish(wire.Frame{Type: "tab", Data: wire.TabFrame{Op: "update", Tab: sum}, Critical: true})
	return nil
}

// adoptName takes a start's name as the tab's. A name read while the start ran (from the tab or the sidecar) is older than a
// rename that landed meanwhile: the rename owns the tab's name then, and the read name is not written back over it. The name the
// person gave when the session was made is the start's own and takes as it is (given is true).
func (t *webTab) adoptName(name, before string, given bool) {
	if name == "" || validName(name) != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if name == t.name {
		return // already the tab's name
	}
	if given || t.name == before {
		t.name = name
		return
	}
	// A rename landed while the start read its name: it owns the tab's name.
}

// webAction records a person's action in the session's log (web.action): what was done, never a secret or a file's content.
func webAction(s *session.Session, action, detail string) {
	if s == nil || s.Log == nil {
		return
	}
	_, _ = s.Log.Emit("", "web.action", map[string]any{"action": action, "detail": clip(detail, 300)})
}

// Goal sets, pauses, resumes or clears the standing goal.
func (t *webTab) Goal(ctx context.Context, req wire.GoalRequest) error {
	_, err := t.goalRoute(ctx, req)
	return err
}

// goalRoute is Goal, reporting whether the action waits to run (set and resume always run as the tab's next item; pause and clear
// wait while a turn stops): the goal's state then is still the one before it.
func (t *webTab) goalRoute(ctx context.Context, req wire.GoalRequest) (waits bool, err error) {
	s := t.readySession(ctx)
	if s == nil {
		return false, t.noSession()
	}
	return t.goalAction(ctx, s, req, true)
}

// goalState is the goal's state word for the goal route's answer.
func (t *webTab) goalState() string {
	g := t.goals.State()
	if g == nil {
		return "none"
	}
	return goalWire(g).S
}

// goalAction does a goal request (set, pause, resume or clear; wire.GoalRequest) and reports whether it waits to run. pause and clear
// interrupt the running turn first and take effect when it has stopped; set and resume start a turn as the tab's next item.
func (t *webTab) goalAction(ctx context.Context, s *session.Session, req wire.GoalRequest, fromRoute bool) (waits bool, err error) {
	return t.goalActionShown(ctx, s, req, fromRoute, "")
}

// goalActionShown is goalAction whose set shows shown as the person's message instead of "/goal TEXT": the first goal of the New
// session dialog is shown as the words the person typed, since they typed no command.
func (t *webTab) goalActionShown(ctx context.Context, s *session.Session, req wire.GoalRequest, fromRoute bool, shown string) (waits bool, err error) {
	if msg, off := s.SlashOff("/goal"); off && req.Action == "set" {
		return false, werr(http.StatusConflict, "plugin_off", msg)
	}
	switch req.Action {
	case "set":
		text := strings.TrimSpace(req.Text)
		switch {
		case text == "":
			return false, werr(http.StatusBadRequest, "empty", "/goal needs text")
		case utf8.RuneCountInString(text) > maxGoalLen:
			return false, werr(http.StatusBadRequest, "bad_goal", "the goal is longer than 32,000 characters")
		}
		text, err := s.ResearchGoal(text)
		if err != nil {
			return false, werr(http.StatusBadRequest, "bad_goal", "goal not set: "+err.Error())
		}
		prepared, err := goal.Prepare(text, s.Cwd(), s.Root())
		if err != nil {
			return false, werr(http.StatusBadRequest, "bad_goal", "goal not set: "+err.Error())
		}
		_, _, _, err = t.enqueue(queued{text: oneLineCLI("/goal "+text, 200), op: func(ctx context.Context, s *session.Session) {
			start, err := t.goals.Set(ctx, s, prepared)
			if err != nil {
				return
			}
			if req.AutoFix || req.AutoMerge {
				s.SetDelivery(req.AutoFix, req.AutoMerge)
			}
			webAction(s, "goal", "set")
			said := "/goal " + text
			if shown != "" {
				said = shown
			}
			t.emit(&wire.Say{Who: "you", Text: clip(said, 16<<10), Point: logPoint(s)})
			t.addHist("/goal " + text)
			t.emit(goalWire(t.goals.State()))
			t.emit(&wire.Say{Who: "sys", Glyph: "◇", Text: "goal set; plan:", Plan: true})
			t.publishMeta()
			t.turn(ctx, s, start, "", false)
		}})
		return err == nil, err
	case "clear-plan":
		webAction(s, "goal", "clear-plan")
		t.emit(&wire.Say{Who: "sys", Glyph: "◇", Text: clearPlan(s)})
		return false, nil
	case "pause", "clear":
		g := t.goals.State()
		switch {
		case g == nil:
			return false, werr(http.StatusConflict, "no_goal", "there is no goal: /goal TEXT sets one")
		case req.Action == "pause" && g.Paused != "":
			return false, werr(http.StatusConflict, "not_active", "the goal is already paused")
		}
		apply := func(_ context.Context, s *session.Session) {
			if req.Action == "clear" {
				if t.goals.Clear(s) == nil {
					webAction(s, "goal", "clear")
					t.emit(goalWire(nil))
				}
			} else {
				_ = t.goals.Pause(s, "you paused it")
				webAction(s, "goal", "pause")
				t.emit(goalWire(t.goals.State()))
			}
			t.publishMeta()
		}
		t.mu.Lock()
		running, cancel := t.active, t.cancel
		t.mu.Unlock()
		if running && cancel != nil {
			t.enqueueFront(queued{text: "/goal " + req.Action, op: apply})
			cancel()
			t.h.bridge.CancelAgent(t.id, mainAgent(s), approvals.ByCanceled)
			t.emit(&wire.Interrupt{ID: "turn"})
			return true, nil
		}
		return t.whenIdle(ctx, "/goal "+req.Action, apply)
	case "resume":
		g := t.goals.State()
		switch {
		case g == nil:
			return false, werr(http.StatusConflict, "no_goal", "there is no goal: /goal TEXT sets one")
		case g.Paused == "":
			return false, werr(http.StatusConflict, "not_paused", "the goal is not paused")
		}
		err := t.resumeGoal("")
		return err == nil, err
	}
	return false, werr(http.StatusBadRequest, "bad_request", "the action is set, pause, resume or clear")
}

// resumeGoal queues the resume of the paused goal. before, when set, goes ahead of the goal's next prompt in the same turn (what a
// reload the agent asked for tells it), or is a turn of its own when the goal ends as it resumes.
func (t *webTab) resumeGoal(before string) error {
	_, _, _, err := t.enqueue(queued{text: "/goal resume", op: func(ctx context.Context, s *session.Session) {
		next, err := t.goals.Resume(ctx, s, func(e goalEvent) { t.goalEvent(s, e) })
		if err != nil {
			return
		}
		webAction(s, "goal", "resume")
		switch {
		case next != "" && before != "":
			t.turn(ctx, s, before+"\n\n"+next, "", false)
		case next != "":
			t.turn(ctx, s, next, "", false)
		case before != "": // the goal ended as it resumed (its last turn met it): the agent is still told
			t.turn(ctx, s, before, "", false)
		}
	}})
	return err
}

// ---- session settings ------------------------------------------------------------------------------------------------------

// modeText is the acknowledgment of a mode change.
func modeText(m perm.Mode) (glyph, text string) {
	switch m {
	case perm.ModePlan:
		return "◇", "mode: plan (read-only)"
	case perm.ModeBypass:
		return "⚠", "mode: bypass (dangerous: everything is allowed but hard denies, deny rules and the high-risk commands, which still ask)"
	case perm.ModeYolo:
		return "⚠", "mode: yolo (dangerous: nothing asks; only hard denies and deny rules refuse)"
	}
	return "◇", "mode: " + string(m)
}

// SetMode changes the permission mode; bypass and yolo need the request's confirmation (scope "mode:<mode>:<tab>").
func (t *webTab) SetMode(ctx context.Context, req wire.ModeRequest) error {
	m := perm.Mode(req.Mode)
	switch m {
	case perm.ModeDefault, perm.ModeAcceptEdits, perm.ModePlan, perm.ModeBypass, perm.ModeYolo:
	default:
		return werr(http.StatusBadRequest, "bad_mode", "the mode is default, accept-edits, plan, bypass or yolo")
	}
	s := t.session()
	if s == nil {
		return werr(http.StatusConflict, "busy", "the session is starting: try again in a moment")
	}
	if (m == perm.ModeBypass || m == perm.ModeYolo) && s.Perm.Mode() != m {
		if err := authorize(ctx, "mode:"+string(m)+":"+t.id, []string{"permission mode " + string(m)}); err != nil {
			return err
		}
	}
	s.SetMode(m)
	_ = session.UpdateMeta(s.Dir, func(meta *session.Meta) {
		if meta.Launch != nil {
			meta.Launch.Mode = string(s.Perm.Mode())
		}
	})
	webAction(s, "mode", string(m))
	g, text := modeText(m)
	t.sys(g, text)
	t.publishMeta()
	return nil
}

// SetModel changes the main agent's model, which moves its conversation, or a service role's, with which the session starts again.
func (t *webTab) SetModel(ctx context.Context, req wire.ModelRequest) error {
	_, err := t.setModel(ctx, req)
	return err
}

// setModel is SetModel, reporting whether the session starts again.
func (t *webTab) setModel(ctx context.Context, req wire.ModelRequest) (bool, error) {
	// Roles (the page's Apply) carries several models at once (the session's own under "default"); Ref/Role names one change.
	if len(req.Roles) > 0 {
		return t.setRoles(ctx, req)
	}
	ref := strings.TrimSpace(req.Ref)
	if ref == "" || len(ref) > 300 {
		return false, werr(http.StatusUnprocessableEntity, "model", "name a model: provider/model")
	}
	s := t.session()
	if s == nil {
		role := strings.TrimSpace(req.Role)
		if role == "default" {
			role = "" // restartFailed reads "" as the main agent's model (--model), not a service role's
		}
		return t.restartFailed(ctx, map[string]string{role: ref})
	}
	role := strings.TrimSpace(req.Role)
	if role == "default" {
		role = ""
	}
	resolved, err := s.CheckModel(ref)
	if err != nil {
		return false, werr(http.StatusUnprocessableEntity, "model", clip(err.Error(), 400))
	}
	if why := roleKindRefuses(ctx, s, role, ref, resolved); why != "" {
		return false, werr(http.StatusUnprocessableEntity, "model", why)
	}
	switch {
	case role == "":
		if req.Now && t.switchNow("/model "+ref, t.switchOp(ref)) {
			return false, nil
		}
		_, err := t.whenIdle(ctx, "/model "+ref, t.switchOp(ref))
		return false, err
	case !session.ServiceRole(role):
		return false, werr(http.StatusUnprocessableEntity, "model", clip(role, 40)+" is not a service role: the service roles are "+strings.Join(serviceRoles, ", ")+"; the models child agents may use are the delegation policy's (Settings › Agents)")
	}
	return true, t.Restart(ctx, wire.RestartRequest{Kind: "roles", RoleModels: map[string]string{role: ref}})
}

// setRoles applies the Roles map of a ModelRequest: several models at once. The page's Apply sends every pending change in one
// request, so the map may carry the main agent's model (the role "default", which the catalogue's "choose for" stages) beside the
// service roles'. The session restarts once carrying all of them. It refuses a role that is not a service role or a model the session
// cannot use, so the page's Apply never reports success for a change that did not happen.
func (t *webTab) setRoles(ctx context.Context, req wire.ModelRequest) (bool, error) {
	s := t.session()
	roles := make(map[string]string, len(req.Roles))
	mainRef := ""
	for role, ref := range req.Roles {
		role, ref = strings.TrimSpace(role), strings.TrimSpace(ref)
		shown := role
		if role == "default" {
			shown = "the session"
		}
		if role == "" {
			return false, werr(http.StatusUnprocessableEntity, "model", "the main agent's model is named \"default\" or by a service role: "+strings.Join(serviceRoles, ", "))
		}
		if ref == "" || len(ref) > 300 {
			return false, werr(http.StatusUnprocessableEntity, "model", "name a model for "+shown+": provider/model")
		}
		if role != "default" && !session.ServiceRole(role) {
			return false, werr(http.StatusUnprocessableEntity, "model", clip(role, 40)+" is not a service role: the service roles are "+strings.Join(serviceRoles, ", ")+"; the models child agents may use are the delegation policy's (Settings › Agents)")
		}
		if s != nil {
			resolved, err := s.CheckModel(ref)
			if err != nil {
				return false, werr(http.StatusUnprocessableEntity, "model", shown+": "+clip(err.Error(), 300))
			}
			if why := roleKindRefuses(ctx, s, role, ref, resolved); why != "" {
				return false, werr(http.StatusUnprocessableEntity, "model", why)
			}
		}
		if role == "default" {
			mainRef = ref
			continue
		}
		roles[role] = ref
	}
	if s == nil {
		if mainRef != "" {
			roles[""] = mainRef // restartFailed reads "" as the main agent's model
		}
		return t.restartFailed(ctx, roles)
	}
	if mainRef != "" && len(roles) == 0 {
		// The session's own model alone moves in place, as the catalogue's single change does; Now stops a running turn for it.
		if req.Now && t.switchNow("/model "+mainRef, t.switchOp(mainRef)) {
			return false, nil
		}
		return false, t.switchModel(ctx, mainRef)
	}
	return true, t.Restart(ctx, wire.RestartRequest{Kind: "roles", Model: mainRef, RoleModels: roles})
}

// roleKindRefuses says why a service role cannot run on a model, "" when it can: the embedder, reranker and vision roles take only
// the models the Models page lists for them (settings.RoleRefuses). The catalogue is read from the copies kept on disk, as the Models
// page last fetched them: the check reaches no network, and a model no kept catalogue lists is not refused.
func roleKindRefuses(ctx context.Context, s *session.Session, role string, refs ...string) string {
	if !settings.KindedRole(role) {
		return ""
	}
	info := s.SettingsInfo()
	res := catalog.FetchResult(ctx, catalog.Options{Home: info.Home, Cwd: info.Cwd, Config: info.Config, Offline: true})
	return settings.RoleRefuses(role, res.Entries, refs...)
}

// switchOp is the operation that moves the session to ref in place: the conversation carries over, the prompt cache starts over, and
// the change is shown in the chat and the roster.
func (t *webTab) switchOp(ref string) func(context.Context, *session.Session) {
	return func(ctx context.Context, s *session.Session) {
		t.sessMu.Lock()
		got, err := s.SwitchModel(ctx, ref)
		unpriced, plan := false, false
		if err == nil {
			shown := s.Model.Price // a subscription plan's model is shown at the API list price of the same model
			if s.Model.Plan {
				shown, plan = s.Model.ListPrice, true
			}
			unpriced = shown.InputPerM == 0 && shown.OutputPerM == 0
			t.refreshView(s)
			t.recordLaunch(s)
		}
		t.sessMu.Unlock()
		if err != nil {
			t.sys("⚠", "model: "+err.Error())
			return
		}
		webAction(s, "model", got)
		text := "model: " + got + " (the conversation carries over; the prompt cache starts over)"
		switch {
		case unpriced:
			text += " (price unknown)"
		case plan:
			text += " (plan: costs are shown " + state.PlanHelp + ")"
		}
		t.sys("◇", text)
		t.publishMeta()
		t.publishRoster()
	}
}

// switchModel moves the session to ref in place, when nothing runs (queued behind the turn otherwise): the conversation carries over.
func (t *webTab) switchModel(ctx context.Context, ref string) error {
	_, err := t.whenIdle(ctx, "/model "+ref, t.switchOp(ref))
	return err
}

// goOnPrompt is what the agent is told when its turn was stopped to move it to another model.
const goOnPrompt = "The turn was stopped to move this conversation to another model, because the last one's provider did not answer. Go on with what you were doing."

// switchNow stops the running turn, runs op (the switch of the model, shown as text in the queue) as the next thing, and has the agent
// go on: its goal, when it has one, else the turn it was in. It reports false, having done nothing, when no turn runs.
func (t *webTab) switchNow(text string, op func(context.Context, *session.Session)) bool {
	t.mu.Lock()
	cancel, running, s := t.cancel, t.active && t.cancel != nil, t.s
	t.mu.Unlock()
	if !running {
		return false
	}
	g := t.goals.State()
	resume := g != nil && g.Paused == "" // a goal the person had paused stays paused
	t.enqueueFront(queued{text: text, op: func(ctx context.Context, s *session.Session) {
		op(ctx, s)
		// Read the goal when the switch runs, not when it was asked for: the interruption usually pauses it, but a turn that failed on
		// the outage just before the interruption arrived leaves it active, and a resume of a goal that is not paused does nothing.
		// An active goal goes on through the turn below, which runs under it.
		if g := t.goals.State(); resume && g != nil && g.Paused != "" && t.resumeGoal("") == nil {
			return
		}
		t.turn(ctx, s, goOnPrompt, "", false)
	}})
	cancel()
	t.h.bridge.CancelAgent(t.id, mainAgent(s), approvals.ByCanceled)
	t.emit(&wire.Interrupt{ID: "turn"})
	return true
}

// effortLevels are the levels of /effort.
var effortLevels = []string{"default", "none", "minimal", "low", "medium", "high", "xhigh", "max"}

// effortLevelsText is what a level that is none of effortLevels is refused with, in the chat and on the page.
const effortLevelsText = "the level is default, none, minimal, low, medium, high, xhigh or max"

// effortLevel reports whether a word names a reasoning effort: one of effortLevels, or a spelling provider.NormalizeEffort reads as one
// (off, min, ultra).
func effortLevel(word string) bool {
	lv := strings.ToLower(strings.TrimSpace(word))
	return slices.Contains(effortLevels, lv) || provider.NormalizeEffort(lv) != ""
}

// SetEffort changes the reasoning effort for the requests that follow.
func (t *webTab) SetEffort(ctx context.Context, req wire.EffortRequest) (wire.EffortResult, error) {
	lv := strings.ToLower(strings.TrimSpace(req.Level))
	if !effortLevel(lv) {
		return wire.EffortResult{}, werr(http.StatusBadRequest, "bad_level", effortLevelsText)
	}
	s := t.readySession(ctx)
	if s == nil {
		return wire.EffortResult{}, t.noSession()
	}
	t.sessMu.Lock()
	s.SetEffort(lv)
	wanted, applied := s.Effort()
	t.refreshView(s)
	t.sessMu.Unlock()
	recordEffort(s) // the setting the session now runs with goes into the sidecar: a resume runs it back
	if wanted == "" {
		wanted = "default"
	}
	if applied == "" {
		applied = "provider default"
	}
	webAction(s, "effort", wanted)
	t.sys("◇", "reasoning effort: "+wanted+" (this model: "+applied+"; child agents use their closest supported level)")
	t.publishMeta()
	return wire.EffortResult{Requested: wanted, Applied: applied}, nil
}

// SetBudget changes the budget of the session, child agents included, for the turns from now on.
func (t *webTab) SetBudget(ctx context.Context, req wire.BudgetRequest) error {
	_, err := t.budgetRoute(ctx, req)
	return err
}

// budgetRoute is SetBudget, reporting whether the goal was paused because the spend is already over the new budget.
func (t *webTab) budgetRoute(ctx context.Context, req wire.BudgetRequest) (bool, error) {
	usd := req.USD
	if req.Off {
		usd = 0
	}
	if usd < 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		return false, werr(http.StatusBadRequest, "bad_budget", "a budget is a number of dollars, or off")
	}
	return t.setBudget(ctx, usd)
}

// setBudget sets the budget and reports whether the goal was paused for it.
func (t *webTab) setBudget(ctx context.Context, usd float64) (bool, error) {
	s := t.session()
	if s == nil {
		return false, werr(http.StatusConflict, "busy", "the session is starting: try again in a moment")
	}
	t.sessMu.Lock()
	err := s.SetBudget(usd)
	if err == nil {
		t.refreshView(s)
		t.recordLaunch(s)
	}
	spent := s.Cost()
	t.sessMu.Unlock()
	switch {
	case err != nil:
		return false, werr(http.StatusBadRequest, "bad_budget", clip(err.Error(), 300))
	case usd == 0:
		t.sys("◇", "budget: removed")
	default:
		t.sys("◇", fmt.Sprintf("budget: $%.2f for the turns from now on (spent so far $%.4f)", usd, spent))
	}
	webAction(s, "budget", strconv.FormatFloat(usd, 'f', 2, 64))
	paused := false
	if g := t.goals.State(); usd > 0 && g != nil && g.Paused == "" && spent >= usd {
		if t.goals.Pause(s, budgetReached) == nil {
			paused = true
			t.emit(goalWire(t.goals.State()))
			t.sys("⚠", "budget reached: the goal is paused")
		}
	}
	t.publishMeta()
	return paused, nil
}

// Compact folds the main agent's thread now.
func (t *webTab) Compact(ctx context.Context, req wire.CompactRequest) error {
	_, _, err := t.CompactNow(ctx, req.Focus)
	return err
}

// CompactNow folds the thread now and returns the tokens before and after; it is refused while a turn runs.
func (t *webTab) CompactNow(ctx context.Context, focus string) (from, to int, err error) {
	err = t.exclusive(ctx, func(s *session.Session) error {
		rep, cerr := t.compact(ctx, s, focus)
		from, to = rep.TokensBefore, rep.TokensAfter
		return cerr
	})
	return from, to, err
}

// compact runs a compaction under a context that an interrupt cancels.
func (t *webTab) compact(ctx context.Context, s *session.Session, focus string) (agent.CompactReport, error) {
	cctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	t.mu.Lock()
	if t.cancelOp != nil {
		t.mu.Unlock()
		cancel()
		return agent.CompactReport{}, werr(http.StatusConflict, "busy", "a compaction is running")
	}
	t.cancelOp = cancel
	t.mu.Unlock()
	defer func() {
		cancel()
		t.mu.Lock()
		t.cancelOp = nil
		t.mu.Unlock()
	}()
	t.sessMu.Lock()
	rep, err := s.Compact(cctx, clip(focus, 2000))
	t.sessMu.Unlock()
	switch {
	case errors.Is(err, context.Canceled):
		return rep, werr(http.StatusConflict, "nothing", "the compaction was cancelled")
	case err != nil:
		if strings.Contains(err.Error(), "nothing to compact") {
			return rep, werr(http.StatusConflict, "nothing", "nothing to compact yet: send a goal first")
		}
		return rep, werr(http.StatusConflict, "nothing", clip("compact: "+err.Error(), 400))
	case rep.Mode == "none":
		return rep, werr(http.StatusConflict, "nothing", "nothing to compact yet")
	}
	webAction(s, "compact", focus)
	t.sys("◇", fmt.Sprintf("compacted (%s): %d turns folded, %d → %d tokens; the next request writes the cached prefix again, once", rep.Mode, rep.FoldedTurns, rep.TokensBefore, rep.TokensAfter))
	return rep, nil
}

// StageLaunch stages settings for the next start of the session: --no-mcp, --trust-project, --git, the delegation policy, and
// --compact-at, --no-memory, --sandbox, --sandbox-network and --frontier* (a field the patch leaves out keeps what was staged).
func (t *webTab) StageLaunch(ctx context.Context, p wire.LaunchPatch) error {
	if p.CompactAt != nil && *p.CompactAt != 0 && (*p.CompactAt < 10 || *p.CompactAt > 90) {
		return werr(http.StatusBadRequest, "bad_flags", "compactAt is from 10 to 90, or 0 for the configuration's")
	}
	if p.Sandbox != nil {
		sp, err := sandbox.Parse(*p.Sandbox)
		if err != nil {
			return werr(http.StatusBadRequest, "bad_flags", clip(err.Error(), 400))
		}
		v := sp.String()
		p.Sandbox = &v
	}
	if p.FrontierAccess != nil && *p.FrontierAccess != "" && *p.FrontierAccess != tree.AccessQuestion && *p.FrontierAccess != tree.AccessRead {
		return werr(http.StatusBadRequest, "bad_flags", "frontierAccess is question or read")
	}
	if p.FrontierCalls != nil && *p.FrontierCalls < 0 {
		return werr(http.StatusBadRequest, "bad_flags", "frontierCalls must not be negative")
	}
	if p.Agents != nil {
		if err := treePolicyOf(*p.Agents).Validate(); err != nil {
			return werr(http.StatusBadRequest, "bad_agents", clip(err.Error(), 400))
		}
	}
	if p.Git != nil {
		g, err := perm.NormalGitMode(*p.Git)
		if err != nil {
			return werr(http.StatusBadRequest, "bad_flags", clip(err.Error(), 400))
		}
		p.Git = &g
	}
	t.mu.Lock()
	for _, pair := range []struct{ from, to **bool }{{&p.NoMcp, &t.staged.NoMcp}, {&p.TrustProject, &t.staged.TrustProject}} {
		if *pair.from != nil {
			v := **pair.from
			*pair.to = &v
		}
	}
	if p.Agents != nil {
		a := wirePolicyOf(treePolicyOf(*p.Agents))
		t.staged.Agents = &a
	}
	if p.Git != nil {
		g := *p.Git
		t.staged.Git = &g
	}
	for _, pair := range []struct{ from, to **bool }{{&p.NoMemory, &t.staged.NoMemory}, {&p.SandboxNetwork, &t.staged.SandboxNetwork}, {&p.Frontier, &t.staged.Frontier}} {
		if *pair.from != nil {
			v := **pair.from
			*pair.to = &v
		}
	}
	for _, pair := range []struct{ from, to **int }{{&p.CompactAt, &t.staged.CompactAt}, {&p.FrontierCalls, &t.staged.FrontierCalls}} {
		if *pair.from != nil {
			v := **pair.from
			*pair.to = &v
		}
	}
	for _, pair := range []struct{ from, to **string }{{&p.Sandbox, &t.staged.Sandbox}, {&p.FrontierAccess, &t.staged.FrontierAccess}} {
		if *pair.from != nil {
			v := **pair.from
			*pair.to = &v
		}
	}
	s := t.s
	t.mu.Unlock()
	onOff := func(b bool) string {
		if b {
			return "on"
		}
		return "off"
	}
	switch {
	case p.NoMcp != nil:
		t.sys("◇", "--no-mcp "+onOff(*p.NoMcp)+" (applies when the session starts again)")
	case p.TrustProject != nil:
		t.sys("◇", "--trust-project "+onOff(*p.TrustProject)+" (applies when the session starts again)")
	case p.Agents != nil:
		t.sys("◇", "delegation policy: "+clip(policyLine(treePolicyOf(*p.Agents)), 600)+" (applies when the session starts again)")
	case p.Git != nil:
		t.sys("◇", "--git "+*p.Git+" (applies when the session starts again)")
	default:
		if f := launchPatchFlags(p); len(f) > 0 {
			t.sys("◇", strings.Join(f, " ")+" (applies when the session starts again)")
		}
	}
	webAction(s, "launch", "staged")
	t.publishMeta()
	return nil
}

// stagedFlags are the staged launch settings that are chat flags (the staged delegation policy is not: it is the tab's policy from
// the next start on).
func (t *webTab) stagedFlags() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var f []string
	st := t.staged
	if st.NoMcp != nil {
		f = append(f, "--no-mcp="+strconv.FormatBool(*st.NoMcp))
	}
	if st.TrustProject != nil {
		f = append(f, "--trust-project="+strconv.FormatBool(*st.TrustProject))
	}
	if st.Git != nil {
		f = append(f, "--git="+*st.Git)
	}
	return append(f, launchPatchFlags(st)...)
}

// launchPatchFlags are the chat flags of the run settings of p that are not --no-mcp, --trust-project, --git or the delegation
// policy: --compact-at, --no-memory, --sandbox, --sandbox-network, --frontier, --frontier-access and --frontier-calls, in that order.
func launchPatchFlags(p wire.LaunchPatch) []string {
	var f []string
	if p.CompactAt != nil {
		f = append(f, "--compact-at="+strconv.Itoa(*p.CompactAt))
	}
	if p.NoMemory != nil {
		f = append(f, "--no-memory="+strconv.FormatBool(*p.NoMemory))
	}
	if p.Sandbox != nil {
		f = append(f, "--sandbox="+*p.Sandbox)
	}
	if p.SandboxNetwork != nil {
		f = append(f, "--sandbox-network="+strconv.FormatBool(*p.SandboxNetwork))
	}
	if p.Frontier != nil {
		f = append(f, "--frontier="+strconv.FormatBool(*p.Frontier))
	}
	if p.FrontierAccess != nil {
		f = append(f, "--frontier-access="+*p.FrontierAccess)
	}
	if p.FrontierCalls != nil {
		f = append(f, "--frontier-calls="+strconv.Itoa(*p.FrontierCalls))
	}
	return f
}

// ---- rules -----------------------------------------------------------------------------------------------------------------

// actionOf is the permission action of a rule effect.
func actionOf(effect string) (perm.Action, bool) {
	switch effect {
	case "", "allow":
		return perm.Allow, true
	case "deny":
		return perm.Deny, true
	case "ask":
		return perm.Ask, true
	}
	return perm.Allow, false
}

// AddRule adds a session rule (allow, deny, ask; "tests" expands to the tests preset). An allow rule the session does not have yet
// raises its privilege and needs the request's confirmation.
func (t *webTab) AddRule(ctx context.Context, req wire.RuleRequest) (wire.RuleResult, error) {
	return t.addRules(ctx, req.Effect, []string{req.Rule}, req.Origin)
}

// addRules adds session rules of one effect, all or none: the allow rules among them that the session does not have yet are
// authorized together (scope "rules:<tab>:<d16 of the effect and the rules>").
func (t *webTab) addRules(ctx context.Context, effect string, given []string, origin string) (wire.RuleResult, error) {
	act, ok := actionOf(effect)
	if !ok {
		return wire.RuleResult{}, werr(http.StatusBadRequest, "bad_rule", "the effect is allow, deny or ask")
	}
	s := t.session()
	if s == nil {
		return wire.RuleResult{}, werr(http.StatusConflict, "busy", "the session is starting: try again in a moment")
	}
	origin = strings.TrimSpace(origin)
	if origin == "" || len(origin) > 60 {
		origin = "this session"
	}
	type rule struct {
		pr     perm.Rule
		origin string
	}
	var parsed []rule
	for _, r := range given {
		r = strings.TrimSpace(r)
		switch {
		case r == "":
			return wire.RuleResult{}, werr(http.StatusBadRequest, "bad_rule", "a rule needs text, e.g. tests or Bash(go test:*)")
		case len(r) > maxRuleLen:
			return wire.RuleResult{}, werr(http.StatusBadRequest, "bad_rule", "a rule is at most 500 characters")
		case r == config.TestsPreset && act != perm.Allow:
			return wire.RuleResult{}, werr(http.StatusBadRequest, "bad_rule", "tests is a set of allow rules")
		}
		rules, o := []string{r}, origin
		if r == config.TestsPreset {
			rules, o = config.ExpandAllow([]string{config.TestsPreset}), "the tests preset"
		}
		for _, x := range rules {
			pr, err := perm.ParseRule(act, x)
			if err != nil {
				return wire.RuleResult{}, werr(http.StatusBadRequest, "bad_rule", clip(err.Error(), 300))
			}
			parsed = append(parsed, rule{pr, o})
		}
	}
	if act == perm.Allow {
		have := baselineOfSession(s).allow
		var raises []string
		for _, r := range parsed {
			if !have[r.pr.String()] && !slices.Contains(raises, r.pr.String()) {
				raises = append(raises, r.pr.String())
			}
		}
		slices.Sort(raises)
		if len(raises) > 0 {
			scope := "rules:" + t.id + ":" + d16(map[string]any{"effect": string(act), "rules": raises})
			if err := authorize(ctx, scope, []string{"allow " + strings.Join(raises, ", ")}); err != nil {
				return wire.RuleResult{}, err
			}
		}
	}
	t.mu.Lock()
	for _, r := range parsed {
		key := string(act) + " " + r.pr.String()
		if _, seen := t.origins[key]; !seen {
			t.origins[key] = r.origin
		}
	}
	t.mu.Unlock()
	for _, r := range parsed {
		s.Perm.AddRule(perm.ScopeSession, r.pr)
	}
	s.SavePermissions()
	webAction(s, "rule", string(act)+" "+strings.Join(given, " "))
	for _, g := range given {
		g = strings.TrimSpace(g)
		if g == config.TestsPreset {
			t.sys("◇", fmt.Sprintf("%s this session: tests (%d rules) · from the tests preset", act, len(config.ExpandAllow([]string{g}))))
		} else {
			t.sys("◇", fmt.Sprintf("%s this session: %s · from %s", act, clip(g, maxRuleLen), origin))
		}
	}
	t.publishMeta()
	return wire.RuleResult{Added: len(parsed)}, nil
}

// RemoveRule removes a session rule.
func (t *webTab) RemoveRule(ctx context.Context, req wire.RuleRequest) (wire.RuleResult, error) {
	rule := strings.TrimSpace(req.Rule)
	if rule == "" || len(rule) > maxRuleLen {
		return wire.RuleResult{}, werr(http.StatusBadRequest, "bad_rule", "name the rule to remove")
	}
	s := t.session()
	if s == nil {
		return wire.RuleResult{}, werr(http.StatusConflict, "busy", "the session is starting: try again in a moment")
	}
	var found *wire.Rule
	rules := t.rulesOf(s)
	for i := range rules {
		if rules[i].Rule == rule && (req.Effect == "" || req.Effect == rules[i].Effect) {
			found = &rules[i]
			break
		}
	}
	switch {
	case found == nil:
		return wire.RuleResult{}, werr(http.StatusNotFound, "no_rule", "there is no such rule in force")
	case found.Fixed:
		return wire.RuleResult{}, werr(http.StatusConflict, "fixed", "built in or from a file: change it there")
	}
	// The engine takes the rule's text back from every action it was added to, so the
	// confirmation names each deny or ask rule of that text, not only the one selected:
	// taking back a deny or ask rule lets through what it held, which raises privilege.
	var lifted []string
	for _, r := range rules {
		if r.Rule == found.Rule && !r.Fixed && r.Effect != string(perm.Allow) && !slices.Contains(lifted, r.Effect) {
			lifted = append(lifted, r.Effect)
		}
	}
	if len(lifted) > 0 {
		slices.Sort(lifted)
		scope := "rules.remove:" + t.id + ":" + d16(map[string]any{"effects": lifted, "rule": found.Rule})
		lines := make([]string, len(lifted))
		for i, e := range lifted {
			lines[i] = "no longer " + e + " " + found.Rule
		}
		if err := authorize(ctx, scope, lines); err != nil {
			return wire.RuleResult{}, err
		}
	}
	if !s.Perm.RemoveRule(rule) {
		return wire.RuleResult{}, werr(http.StatusNotFound, "no_rule", "there is no such session rule")
	}
	t.mu.Lock()
	delete(t.origins, found.Effect+" "+rule)
	t.mu.Unlock()
	s.SavePermissions()
	webAction(s, "rule removed", rule)
	t.sys("◇", "rule removed: "+clip(rule, maxRuleLen))
	t.publishMeta()
	return wire.RuleResult{Removed: 1}, nil
}

// Rules lists the rules in force for the tab with their origins.
func (t *webTab) Rules(ctx context.Context) ([]wire.Rule, error) {
	s := t.session()
	if s == nil {
		return []wire.Rule{}, nil
	}
	return t.rulesOf(s), nil
}

// rulesOf is every rule of the session's engine with where it came from (perm.RuleInfos, refined by the session and by what this
// tab recorded: /allow, a custom origin of the page); a rule that was not added while the session ran cannot be removed here.
func (t *webTab) rulesOf(s *session.Session) []wire.Rule {
	t.mu.Lock()
	origins := make(map[string]string, len(t.origins))
	for k, v := range t.origins {
		origins[k] = v
	}
	t.mu.Unlock()
	out := []wire.Rule{}
	for _, ri := range s.Perm.RuleInfos() {
		wr := wire.Rule{Effect: string(ri.Action), Rule: clip(ri.Rule, maxRuleLen), Origin: ri.Origin, Fixed: !ri.Runtime}
		if o, ok := origins[string(ri.Action)+" "+ri.Rule]; ok && ri.Runtime {
			wr.Origin = o
		} else if o := s.RuleOrigin(ri.Rule); o != "" {
			wr.Origin = o
		}
		out = append(out, wr)
	}
	return out
}

// ---- slash -----------------------------------------------------------------------------------------------------------------

// Slash lists the slash commands of the tab: the built-ins (grouped as /help groups them), then its custom commands, skills and
// tool server prompts.
func (t *webTab) Slash(ctx context.Context) ([]wire.SlashEntry, error) {
	out := builtinSlash()
	s := t.session()
	if s == nil {
		return out, nil
	}
	have := map[string]bool{}
	for _, e := range out {
		have[e.Cmd] = true
	}
	add := func(cmd, args, desc string) {
		if have[cmd] {
			return
		}
		have[cmd] = true
		out = append(out, wire.SlashEntry{Cmd: cmd, Args: clip(args, 80), Desc: clip(desc, 200), Group: "your commands", Custom: true})
	}
	if reg := s.Commands(); reg != nil {
		for _, c := range reg.List() {
			add("/"+c.Name, c.ArgumentHint, c.Description)
		}
	}
	if s.Skills != nil {
		for _, k := range s.Skills.Skills() {
			add("/"+k.Name, "", k.Summary())
		}
	}
	prompts := s.MCPPrompts()
	slices.SortFunc(prompts, func(a, b mcp.PromptEntry) int { return strings.Compare(a.Command, b.Command) })
	for _, p := range prompts {
		add(p.Command, "", p.Description)
	}
	return out, nil
}

// builtinSlash is the chat's own slash commands as /help lists them (chatHelp: the group headings and the two columns), with the
// palette's arguments and descriptions (chatCommands).
func builtinSlash() []wire.SlashEntry {
	pal := map[string]chatCommand{}
	for _, c := range chatCommands {
		pal[c.name] = c
	}
	var out []wire.SlashEntry
	group := ""
	for _, l := range strings.Split(chatHelp, "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if !strings.HasPrefix(l, "/") {
			group = strings.TrimSpace(l)
			continue
		}
		left, desc := l, ""
		if len(l) > 19 {
			left, desc = l[:19], strings.TrimSpace(l[19:])
		}
		words := strings.Fields(left)
		e := wire.SlashEntry{Cmd: words[0], Args: strings.Join(words[1:], " "), Desc: desc, Group: group}
		if c, ok := pal[strings.TrimPrefix(words[0], "/")]; ok {
			e.PaletteArgs, e.PaletteDesc = c.args, c.desc
		}
		out = append(out, e)
	}
	return out
}

// ---- meta and roster -------------------------------------------------------------------------------------------------------

// ptr returns a pointer to a copy of v.
func ptr[T any](v T) *T { return &v }

// sessView is what the tab shows of the settings its session changes without a lock of its own (the model, the effort, the budget):
// the tab keeps it, the calls that change them refresh it while they hold sessMu, and meta, a restart and the tab's rows read it
// instead of the live session.
type sessView struct {
	ref    string  // the model as --model takes it ("" when the provider was handed in as a value)
	model  string  // ref, else the model's id
	effort string  // the effort asked for ("default" when none)
	budget float64 // the dollar budget (0: none)
}

// refreshView reads the view of s. The caller holds sessMu, or s takes no requests yet; the view of a session that is no longer the
// tab's is dropped.
func (t *webTab) refreshView(s *session.Session) {
	v := sessView{ref: s.ModelRef(), budget: s.Budget()}
	if v.model = v.ref; v.model == "" {
		v.model = s.Model.ID
	}
	if v.effort, _ = s.Effort(); v.effort == "" {
		v.effort = "default"
	}
	t.mu.Lock()
	if t.s == s || t.s == nil {
		t.view = v
	}
	t.mu.Unlock()
}

// meta is the tab's whole meta (the page's S.meta). It reads the session's settings from the tab's view, never from the live session,
// and takes no lock that a call into the session holds: the clock and the snapshots that call it never wait for a model.
func (t *webTab) meta() wire.MetaPatch {
	t.mu.Lock()
	s, args, startedAt, running := t.s, append([]string(nil), t.args...), t.startedAt, t.active
	staged, agents, view := t.staged, t.agents, t.view
	queue := make([]wire.QueuedLine, 0, len(t.queue))
	for _, q := range t.queue {
		queue = append(queue, wire.QueuedLine{ID: q.id, Text: clip(q.text, 300), Kind: q.kind()})
	}
	resumed := t.resumed
	t.mu.Unlock()

	m := wire.MetaPatch{Queued: &queue, Running: ptr(running), Headless: ptr(t.base.AskTimeout > 0)}
	if !startedAt.IsZero() {
		m.StartedAt = ptr(startedAt.UnixMilli())
	}
	if at := firstDuration(t.base.AskTimeout, t.h.askTimeout); at > 0 {
		m.AskTimeout = ptr(at.String())
	}
	f, _ := parseChatFlags(args)
	o := f.options()
	if s != nil {
		o = s.Options()
		m.Model = ptr(view.model)
		m.Mode = ptr(string(s.Perm.Mode()))
		m.Effort = ptr(view.effort)
		m.Budget = ptr(view.budget)
		m.Rules = ptr(t.rulesOf(s))
		m.Jobs = ptr(webJobs(s))
		fix, merge := s.DeliverySettings()
		m.AutoFix, m.AutoMerge = ptr(fix), ptr(merge)
	} else {
		m.Model, m.Mode = ptr(o.Model), ptr(string(o.Mode))
		m.Budget = ptr(o.BudgetUSD)
		m.Rules = ptr([]wire.Rule{})
	}
	m.Cwd = ptr(o.Cwd)
	if s != nil {
		m.SessionDir = ptr(s.Dir) // /status's session directory
	}
	var pol tree.Policy
	switch {
	case s != nil && s.Tree != nil:
		pol = s.Tree.Policy()
	case agents != nil:
		pol = o.AgentLimits.Apply(*agents)
	default:
		pol = o.AgentLimits.Apply(tree.Policy{})
	}
	ap := wirePolicyOf(pol)
	m.Agents = &ap
	m.TrustProject = ptr(o.TrustProject)
	m.NoMcp = ptr(o.NoMCP)
	m.NoMemory = ptr(o.NoMemory)
	m.CompactAt = ptr(o.CompactAtPercent)
	m.Sandbox, m.SandboxNetwork = ptr(o.Sandbox.String()), ptr(o.Sandbox.Network)
	m.Frontier = &wire.AgentFrontier{Enabled: pol.Frontier.On, Agents: slices.Clone(pol.Frontier.Agents), Access: pol.Frontier.Access,
		MaxCalls: pol.Frontier.MaxCalls, Guidance: pol.Frontier.Guidance}
	gm := o.Git // the git mode the session runs with (a staged one applies at its next start)
	if s != nil {
		gm = s.Perm.GitMode()
	}
	if g, err := perm.NormalGitMode(gm); err == nil {
		m.Git, m.NextGit = ptr(g), ptr(g)
	}
	if staged.Git != nil {
		m.NextGit = ptr(*staged.Git)
	}
	rm := map[string]string{}
	for k, v := range o.RoleModels {
		rm[k] = v
	}
	m.RoleModels = &rm
	if staged.Agents != nil {
		a := *staged.Agents
		m.Agents = &a
	}
	if staged.NoMcp != nil {
		m.NoMcp = ptr(*staged.NoMcp)
	}
	if staged.TrustProject != nil {
		m.TrustProject = ptr(*staged.TrustProject)
	}
	goalText := ""
	if g := t.goals.State(); g != nil {
		goalText = clip(g.Objective, maxGoalLen)
	}
	m.GoalText = &goalText
	launch := "sleipnir chat"
	if la := launchArgs(args, t.stagedFlags()); len(la) > 0 {
		launch += " " + commandLine(la)
	}
	m.Launch = &launch
	if resumed != nil {
		r := *resumed
		m.ResumedFrom = &r
	}
	return m
}

// launchArgs are the chat arguments of a generation with the staged flags and without the resume of its own session: the command
// line that starts the same session again.
func launchArgs(args, staged []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--resume" || args[i] == "--continue" {
			if args[i] == "--resume" {
				i++
			}
			continue
		}
		out = append(out, args[i])
	}
	return append(out, staged...)
}

// metaDiff is the patch of the fields that differ between two metas (nil pointers count as unset).
func metaDiff(old, cur wire.MetaPatch) (wire.MetaPatch, bool) {
	var patch wire.MetaPatch
	changed := false
	ov, cv, pv := reflect.ValueOf(old), reflect.ValueOf(cur), reflect.ValueOf(&patch).Elem()
	for i := 0; i < cv.NumField(); i++ {
		c, o := cv.Field(i), ov.Field(i)
		if c.IsNil() {
			continue
		}
		if !o.IsNil() && reflect.DeepEqual(o.Elem().Interface(), c.Elem().Interface()) {
			continue
		}
		pv.Field(i).Set(c)
		changed = true
	}
	return patch, changed
}

// metaFrame is the data of a meta frame: wire.MetaFrame and its version v, which counts the tab's meta frames (1, 2, ...); a snapshot
// says which version its meta is at (tabSnapshot.MetaV), and a patch of that version or an earlier one is already in it.
type metaFrame struct {
	wire.MetaFrame
	V uint64 `json:"v"`
}

// rosterFrame is the data of a roster frame with its version, as metaFrame (tabSnapshot.RosterV).
type rosterFrame struct {
	wire.RosterFrame
	V uint64 `json:"v"`
}

// sendVersioned hands a meta or roster frame to the pages with the next version of its kind (any other frame as it is): the frames
// reach the hub in the order of their versions.
func (t *webTab) sendVersioned(f wire.Frame) {
	t.seqMu.Lock()
	defer t.seqMu.Unlock()
	switch d := f.Data.(type) {
	case wire.MetaFrame:
		t.metaV++
		f.Data = metaFrame{d, t.metaV}
	case wire.RosterFrame:
		t.rosterV++
		f.Data = rosterFrame{d, t.rosterV}
	}
	t.h.Publish(f)
}

// versions are the versions of the last meta and roster frames sent.
func (t *webTab) versions() (metaV, rosterV uint64) {
	t.seqMu.Lock()
	defer t.seqMu.Unlock()
	return t.metaV, t.rosterV
}

// publishMeta sends what changed in the tab's meta to the pages: computed, compared with what was sent last and sent as one step
// (pubMu), so that a page applying the patches in order ends with the meta of the last one.
func (t *webTab) publishMeta() {
	t.pubMu.Lock()
	defer t.pubMu.Unlock()
	cur := t.meta()
	t.mu.Lock()
	patch, changed := metaDiff(t.lastMeta, cur)
	t.lastMeta = cur
	closed := t.closed
	t.mu.Unlock()
	if changed && !closed {
		t.sendVersioned(wire.Frame{Type: "meta", Tab: t.id, Data: wire.MetaFrame{Tab: t.id, Patch: patch}, Critical: true})
	}
}

// publishRoster sends the roster when it changed, as one step with its computing (pubMu).
func (t *webTab) publishRoster() {
	t.pubMu.Lock()
	defer t.pubMu.Unlock()
	tr := t.translator()
	if tr == nil {
		return
	}
	r := tr.Roster()
	if r == nil {
		r = []wire.RosterEntry{}
	}
	t.mu.Lock()
	same := reflect.DeepEqual(r, t.lastRoster)
	t.lastRoster = r
	closed := t.closed
	t.mu.Unlock()
	if !same && !closed {
		t.sendVersioned(wire.Frame{Type: "roster", Tab: t.id, Data: wire.RosterFrame{Tab: t.id, Roster: r}, Critical: true})
	}
}

// publishGen is the Publish of the tab's translators: their roster frames take a version like the tab's own.
func (t *webTab) publishGen(f wire.Frame) {
	if f.Type == "roster" || f.Type == "meta" {
		t.sendVersioned(f)
		return
	}
	t.h.Publish(f)
}

// busy says whether a turn runs or a child agent is working.
func (t *webTab) busy() bool {
	t.mu.Lock()
	active, s := t.active, t.s
	t.mu.Unlock()
	if active {
		return true
	}
	return s != nil && s.Tree != nil && s.Tree.Running("") > 0
}

// ---- the session access of the route packages ------------------------------------------------------------------------------

// tabAccess is seam.SessionAccess over a tab.
type tabAccess struct{ t *webTab }

// TabID names the tab.
func (a tabAccess) TabID() string { return a.t.id }

// Session returns the current harness session (nil while the tab restarts).
func (a tabAccess) Session() *session.Session { return a.t.session() }

// Busy says whether a turn runs or any child agent is working.
func (a tabAccess) Busy() bool { return a.t.busy() }

// Exclusive runs fn while no turn starts and no command of the tab runs; it fails with busy when a turn is running.
func (a tabAccess) Exclusive(ctx context.Context, fn func(s *session.Session) error) error {
	return a.t.exclusive(ctx, fn)
}

// Emit adds host-originated UI events to the tab's journal.
func (a tabAccess) Emit(evs ...wire.Event) { a.t.emit(evs...) }

// Notify sends a note to the agents that touched files, as /rewind does after a restore: the agent the person talks to reads it
// with its next step.
func (a tabAccess) Notify(text string) {
	if s := a.t.session(); s != nil && strings.TrimSpace(text) != "" {
		a.t.sessMu.Lock()
		s.Send(text)
		a.t.sessMu.Unlock()
	}
}

// Meta patches the tab's meta and publishes it, with the next version of the tab's meta frames.
func (a tabAccess) Meta(p wire.MetaPatch) {
	a.t.pubMu.Lock()
	defer a.t.pubMu.Unlock()
	a.t.sendVersioned(wire.Frame{Type: "meta", Tab: a.t.id, Data: wire.MetaFrame{Tab: a.t.id, Patch: p}, Critical: true})
}

// ---- helpers ---------------------------------------------------------------------------------------------------------------

// firstDuration is the first duration that is not zero.
func firstDuration(ds ...time.Duration) time.Duration {
	for _, d := range ds {
		if d != 0 {
			return d
		}
	}
	return 0
}

// eventsPath is the events file of a session directory.
func eventsPath(dir string) string { return filepath.Join(dir, "events.jsonl") }

// recordEffort writes the reasoning effort a session runs with into its sidecar (web.json), so that a resume of it runs the
// session back as it last ran. An effort of none clears it. A failure is not worth a row: the recording is a convenience for a
// later resume, and the session itself already has the setting.
func recordEffort(s *session.Session) {
	if s == nil || s.Dir == "" {
		return
	}
	want, _ := s.Effort()
	_ = session.UpdateMeta(s.Dir, func(m *session.Meta) { m.Effort = want })
}
