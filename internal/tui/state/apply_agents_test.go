package state

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/tui/state/statetest"
)

func TestSessionStartAndEnd(t *testing.T) {
	b := newB()
	b.Emit("", events.TypeLogOpen, map[string]any{"schema": 1})
	b.Advance(ms(5))
	startAt := b.Now()
	b.Emit("", events.TypeSessionStart, startPayload(nil))
	b.Advance(sec(1))
	b.Emit("mgr", events.TypeUserInput, map[string]any{"text": "  fix\nthe\tbug \x1b[31m now  "})
	b.Emit("mgr", events.TypeUserInput, map[string]any{"text": "a second thing"})
	b.Emit("mgr", events.TypeUserInput, map[string]any{"text": "a kickoff the harness wrote", "origin": "task"})
	b.Advance(sec(2))
	endAt := b.Now()
	b.Emit("", events.TypeSessionEnd, map[string]any{"cost_usd": 1.25, "reason": "completed"})
	sn := fold(t, b.Events()...).Snapshot()

	s := sn.Session
	want := Session{ID: "test", Version: "1.2.3", Model: "m", Provider: "prov", Dialect: "openai-chat", Cwd: "/work/proj/sub", Root: "/work/proj",
		Renderer: "sleipnir-kv/2", Schema: 1, ReconTokens: 25, SharedHash: "0123456789ab", Started: startAt,
		Ended: true, EndedAt: endAt, EndReason: "completed", EndCostUSD: 1.25, Goal: "fix the bug [31m now"}
	if js(s) != js(want) {
		t.Errorf("session:\n%s\nwant:\n%s", js(s), js(want))
	}
	if s.Mode != "" {
		t.Errorf("Mode = %q: session.start does not carry the permission mode, so it is unknown", s.Mode)
	}
	if sn.Elapsed(endAt) != 3*sec(1) {
		t.Errorf("Elapsed = %v", sn.Elapsed(endAt))
	}
	if sn.Elapsed(startAt.Add(-sec(1))) != 0 {
		t.Error("Elapsed before the start must be 0")
	}
	if !sn.First.Equal(statetest.Epoch) {
		t.Errorf("First = %v", sn.First)
	}

	// A producer that does write the mode is believed.
	b2 := newB()
	b2.Emit("", events.TypeSessionStart, startPayload(map[string]any{"mode": "accept-edits"}))
	if m := fold(t, b2.Events()...).Snapshot().Session.Mode; m != "accept-edits" {
		t.Errorf("Mode = %q", m)
	}
}

// A session that is resumed appends to the log of the run before, which ended: the second session.start says it is going on again, and a page
// that folds the whole log (a resumed chat does, to show what the session had done) must not call it over.
func TestAResumedSessionIsNotOver(t *testing.T) {
	b := newB()
	b.Emit("", events.TypeSessionStart, startPayload(nil))
	b.Advance(sec(2))
	b.Emit("", events.TypeSessionEnd, map[string]any{"cost_usd": 0.5, "reason": "completed"})
	b.Advance(sec(60))
	b.Emit("", events.TypeSessionStart, startPayload(map[string]any{"resumed": true}))
	s := fold(t, b.Events()...).Snapshot().Session
	if s.Ended || s.EndReason != "" || s.EndCostUSD != 0 || !s.Resumed {
		t.Errorf("a session that started again: %s", js(s))
	}

	// Its session.start comes with the first goal; the agent that is brought back says the session goes on before that.
	b2 := newB()
	b2.Emit("", events.TypeSessionStart, startPayload(nil))
	b2.Emit("", events.TypeSessionEnd, map[string]any{"cost_usd": 0.5, "reason": "completed"})
	b2.Emit("mgr", events.TypeAgentRestore, map[string]any{"turns": 14, "requests": 7})
	if s := fold(t, b2.Events()...).Snapshot().Session; s.Ended {
		t.Errorf("a session whose agent was restored is over: %s", js(s))
	}
}

// A session that was killed left its child agents "running" in the log: nothing ended their runs. The session is picked up in another
// process, and the main agent that is brought back says so; the children are not coming back, and the page must not show them working.
func TestChildrenOfAKilledSessionAreNotWorkingOnceItIsResumed(t *testing.T) {
	b := newB()
	st := New()
	apply(t, st, b.Emit("", events.TypeSessionStart, startPayload(nil)))
	apply(t, st, b.Spawn("w-1", "main", "research"), b.TreeState("w-1", "running", 1, "", 0, ""))
	apply(t, st, b.Request("w-1", "w-1.1", "m", "pk", secShared())) // in flight when the process was killed
	if !agentOf(t, st.Snapshot(), "w-1").Status.Active() {
		t.Fatalf("the test needs a child that is working: %s", agentOf(t, st.Snapshot(), "w-1").Status)
	}
	apply(t, st, b.Emit("main", events.TypeAgentRestore, map[string]any{"turns": 14, "requests": 7}))
	if a := agentOf(t, st.Snapshot(), "w-1"); a.Status.Active() || a.State.Working() {
		t.Errorf("a child of the run before is %s (%s) after the main agent was restored", a.Status, a.State)
	}
}

// A restore brings the agent back between turns: one restored from a conversation with no turn (a rewind to before the first message)
// waits at the prompt, and so does one whose run the killed process cut short; the next message starts its run.
func TestARestoredAgentWaitsForItsNextTurn(t *testing.T) {
	b := newB()
	st := New()
	apply(t, st, b.Emit("main", events.TypeAgentRestore, map[string]any{"turns": 0, "requests": 0, "model": "m"}))
	if a := agentOf(t, st.Snapshot(), "main"); a.Status != StatusIdle || a.Model != "m" {
		t.Errorf("an agent restored from an empty conversation: %s %q", a.Status, a.Model)
	}
	st2 := New()
	apply(t, st2, b.Emit("", events.TypeSessionStart, startPayload(nil)))
	apply(t, st2, b.Request("main", "main.1", "m", "pk", secShared())) // in flight when the process was killed
	apply(t, st2, b.Emit("main", events.TypeAgentRestore, map[string]any{"turns": 3, "requests": 1}))
	if a := agentOf(t, st2.Snapshot(), "main"); a.Status != StatusIdle {
		t.Errorf("an agent restored after a cut run is %s", a.Status)
	}
	apply(t, st2, b.Request("main", "main.2", "m", "pk", secShared()))
	if a := agentOf(t, st2.Snapshot(), "main"); !a.Status.Active() {
		t.Errorf("its next request does not show it working: %s", a.Status)
	}
}

// The tree's events give each child its place (parent, name, work, model, isolation, depth), its life (queued, running with its turn,
// idle with its report, failed with its error, cancelled, closed), its merge and its worktree; the feed says when one starts, ends and
// is merged.
func TestTheTreeEventsMakeTheAgentTree(t *testing.T) {
	b := newB()
	st := New()
	apply(t, st, b.Emit("", events.TypeSessionStart, startPayload(nil)))
	apply(t, st, b.Request("main", "main.1", "m", "pk", secShared()))
	apply(t, st, b.Spawn("auth-1", "main", "code"))
	a := agentOf(t, st.Snapshot(), "auth-1")
	if a.Parent != "main" || a.Work != "code" || a.Model != "m" || a.Isolation != "worktree" || a.Depth != 1 || a.State != TreeQueued ||
		a.Status != StatusStarting || a.Prompt != "do the code work" || a.Line != "do the code work" {
		t.Fatalf("after the spawn: %s", js(a))
	}
	apply(t, st, b.Emit("auth-1", TypeAgentWorktree, map[string]any{"id": "auth-1", "dir": "/w/trees/auth-1", "base": "abc123"}))
	apply(t, st, b.TreeState("auth-1", "running", 1, "", 0, ""))
	apply(t, st, b.Spawn("tests-2", "auth-1", "test"), b.Spawn("look-3", "main", "review"))
	apply(t, st, b.Call("auth-1", "c1", "bash", map[string]any{"command": "go test ./auth"}))
	sn := st.Snapshot()
	if got := strings.Join(agentIDs(sn), " "); got != "main auth-1 tests-2 look-3" {
		t.Errorf("tree order: %s", got)
	}
	for id, d := range map[string]int{"main": 0, "auth-1": 1, "tests-2": 2, "look-3": 1} {
		if a := agentOf(t, sn, id); a.Depth != d {
			t.Errorf("%s at depth %d, want %d", id, a.Depth, d)
		}
	}
	a = agentOf(t, sn, "auth-1")
	if a.State != TreeRunning || a.Turns != 1 || a.Status != StatusTool || a.Line != "bash go test ./auth" || a.Worktree != "/w/trees/auth-1" || a.Base != "abc123" {
		t.Errorf("running: %s", js(a))
	}
	if c := sn.Tree(); c != (TreeCounts{Total: 3, Working: 3, Queued: 2, Running: 1}) {
		t.Errorf("counts %+v", c)
	}
	if kids := sn.Children("main"); len(kids) != 2 || kids[0].ID != "auth-1" || kids[1].ID != "look-3" {
		t.Errorf("children of main: %v", kids)
	}
	if look := agentOf(t, sn, "look-3"); look.Isolation != "readonly" {
		t.Errorf("a review is read-only: %q", look.Isolation)
	}

	// Its turn ends with a report, its worktree is merged, a second turn fails, then it is closed.
	apply(t, st, b.Result("auth-1", "c1", "bash", false, 30))
	apply(t, st, b.Emit("auth-1", TypeAgentMerge, map[string]any{"id": "auth-1", "applied": []string{"auth/a.go", "auth/b.go"}, "conflicts": []string(nil), "into": "main"}))
	apply(t, st, b.TreeState("auth-1", "idle", 1, "Added token refresh; tests pass.", 0.42, ""))
	sn = st.Snapshot()
	a = agentOf(t, sn, "auth-1")
	if a.State != TreeIdle || a.Status != StatusIdle || a.Report != "Added token refresh; tests pass." || a.Line != a.Report || a.CostUSD != 0.42 || a.Stop != "end_turn" {
		t.Errorf("idle: %s", js(a))
	}
	if a.Merge == nil || !a.Merge.Clean() || a.Merge.Files != 2 || a.Merge.Into != "main" || len(a.Merge.Applied) != 2 {
		t.Errorf("merge: %s", js(a.Merge))
	}
	if !feedHas(sn, FeedSpawn, "auth-1", "started auth-1 (code, m)") || !feedHas(sn, FeedMerge, "auth-1", "merged 2 files of auth-1 into main") ||
		!feedHas(sn, FeedEnd, "auth-1", "auth-1 finished") || !feedHas(sn, FeedSpawn, "tests-2", "for auth-1") {
		t.Errorf("feed: %s", js(sn.Feed))
	}
	apply(t, st, b.TreeState("auth-1", "running", 2, "", 0, ""))
	if a := agentOf(t, st.Snapshot(), "auth-1"); a.State != TreeRunning || a.Turns != 2 || a.Status != StatusStarting {
		t.Errorf("a second turn: %s %s %d", a.State, a.Status, a.Turns)
	}
	apply(t, st, b.TreeState("auth-1", "failed", 2, "", 0.5, "provider: the endpoint went away"))
	a = agentOf(t, st.Snapshot(), "auth-1")
	if a.State != TreeFailed || a.Status != StatusError || a.Error != "provider: the endpoint went away" || a.Report != "Added token refresh; tests pass." || a.CostUSD != 0.5 {
		t.Errorf("failed: %s", js(a))
	}
	apply(t, st, b.Emit("auth-1", TypeAgentMerge, map[string]any{"id": "auth-1", "applied": []string{"a.go"}, "conflicts": []string{"b.go"}, "into": "main"}))
	if m := agentOf(t, st.Snapshot(), "auth-1").Merge; m.Clean() || m.Conflicted != 1 {
		t.Errorf("a merge with a conflict: %s", js(m))
	}
	apply(t, st, b.TreeState("auth-1", "closed", 0, "", 0, ""), b.TreeState("look-3", "cancelled", 1, "", 0, ""))
	sn = st.Snapshot()
	if a := agentOf(t, sn, "auth-1"); a.State != TreeClosed || a.Status != StatusDone {
		t.Errorf("closed: %s %s", a.State, a.Status)
	}
	if a := agentOf(t, sn, "look-3"); a.State != TreeCancelled || a.Status != StatusIdle {
		t.Errorf("cancelled: %s %s", a.State, a.Status)
	}
	if c := sn.Tree(); c != (TreeCounts{Total: 3, Working: 1, Queued: 1, Cancelled: 1, Closed: 1}) {
		t.Errorf("counts %+v", c)
	}
	// The cost an agent.state reports for an agent whose requests are not in the log (an external agent) is its cost; responses that
	// add up to more win.
	apply(t, st, b.Request("tests-2", "t.1", "m", "pk", secShared()), b.Response("tests-2", "t.1", "m", 10, 0, 0, 5, 0.75))
	apply(t, st, b.TreeState("tests-2", "idle", 1, "ok", 0.25, ""))
	if a := agentOf(t, st.Snapshot(), "tests-2"); a.CostUSD != 0.75 {
		t.Errorf("cost %v", a.CostUSD)
	}
	if lite, ok := st.AgentLite("auth-1"); !ok || lite.CostUSD != 0.5 || lite.Merge == nil || lite.Depth != 1 {
		t.Errorf("AgentLite: %s", js(lite))
	}
	if r := st.Roster(); len(r) != 4 || r[2].ID != "tests-2" || r[2].Depth != 2 {
		t.Errorf("Roster: %s", js(r))
	}
}

func TestAgentStatusFollowsTheEvents(t *testing.T) {
	b := newB()
	st := New()
	status := func(want Status) {
		t.Helper()
		st.mu.RLock()
		got := st.agents["be-1"].Status
		st.mu.RUnlock()
		if got != want {
			t.Fatalf("status = %s, want %s", got, want)
		}
	}
	step := func(e events.Event) { t.Helper(); apply(t, st, e) }

	step(b.Spawn("be-1", "main", "code"))
	status(StatusStarting)
	step(b.Request("be-1", "be-1.1", "m", "pk", secShared()))
	status(StatusThinking)
	step(b.Response("be-1", "be-1.1", "m", 10, 0, 0, 5, 0))
	status(StatusThinking) // the response asked for tools (stop tool_use): it is about to run them
	b.Advance(ms(10))
	step(b.Call("be-1", "c1", "bash", map[string]any{"command": "go test ./...\nsecond line"}))
	status(StatusTool)
	sn := st.Snapshot()
	if a := agentOf(t, sn, "be-1"); a.Tool != "bash" || a.ToolSummary != "go test ./... second line" || a.OpenTools != 1 {
		t.Errorf("tool = %q %q open %d", a.Tool, a.ToolSummary, a.OpenTools)
	}
	step(b.Call("be-1", "c2", "edit", map[string]any{"path": "internal/a.go"}))
	status(StatusEditing)
	if a := agentOf(t, st.Snapshot(), "be-1"); a.Tool != "edit" || a.ToolSummary != "internal/a.go" || a.OpenTools != 2 {
		t.Errorf("the newest open call is the one shown: %q %q open %d", a.Tool, a.ToolSummary, a.OpenTools)
	}
	b.Advance(ms(5))
	step(b.Result("be-1", "c2", "edit", false, 5))
	status(StatusTool) // bash is still running
	b.Advance(ms(1200))
	step(b.Result("be-1", "c1", "bash", false, 1200))
	status(StatusThinking) // nothing runs: the results are being turned into the next request
	step(b.Call("be-1", "c3", "agent", map[string]any{"action": "wait", "ids": []string{"x-1"}}))
	status(StatusWaiting)
	if a := agentOf(t, st.Snapshot(), "be-1"); a.ToolSummary != "wait x-1" {
		t.Errorf("summary of a wait: %q", a.ToolSummary)
	}
	step(b.Result("be-1", "c3", "agent", false, 400))
	status(StatusThinking)
	step(b.Call("be-1", "c4", "agent", map[string]any{"action": "spawn", "work": "test", "name": "auth-tests", "prompt": "cover the errors"}))
	status(StatusTool)
	if a := agentOf(t, st.Snapshot(), "be-1"); a.ToolSummary != "spawn test auth-tests: cover the errors" {
		t.Errorf("summary of a spawn: %q", a.ToolSummary)
	}
	step(b.Result("be-1", "c4", "agent", false, 4))

	// The tree's own word about it.
	step(b.TreeState("be-1", "idle", 1, "done", 0, ""))
	status(StatusIdle)
	step(b.Request("be-1", "be-1.2", "m", "pk", secShared()))
	status(StatusThinking) // work again: what said it had stopped is out of date
	step(b.TreeState("be-1", "failed", 1, "", 0, "budget limit reached"))
	status(StatusError)
	if a := agentOf(t, st.Snapshot(), "be-1"); a.Line != "budget limit reached" {
		t.Errorf("Line = %q", a.Line)
	}
	step(b.TreeState("be-1", "running", 2, "", 0, ""))
	status(StatusStarting)
	step(b.TreeState("be-1", "closed", 0, "", 0, ""))
	status(StatusDone)
}

func TestAStuckAgentShowsItUntilACallSucceeds(t *testing.T) {
	b := newB()
	st := New()
	step := func(e events.Event) { t.Helper(); apply(t, st, e) }
	step(b.Spawn("w-1", "main", "code"))
	step(b.Request("w-1", "w-1.1", "m", "pk", secShared()))
	for i := 0; i < 4; i++ {
		id := fmt.Sprintf("c%d", i)
		step(b.Call("w-1", id, "nosuch", map[string]any{}))
		b.Advance(ms(1))
		step(b.Result("w-1", id, "nosuch", true, 1))
	}
	step(b.Emit("w-1", events.TypeAgentStuck, map[string]any{"phase": "nudge", "note": "[harness] nosuch has now failed the same way 4 times"}))
	a := agentOf(t, st.Snapshot(), "w-1")
	if a.Status != StatusStuck || a.Stuck.Phase != "nudge" || a.Stuck.Nudges != 1 || !a.Stuck.Active || !strings.Contains(a.Stuck.Note, "failed the same way 4 times") {
		t.Fatalf("after the nudge: %s %+v", a.Status, a.Stuck)
	}
	if a.ToolErrors != 4 || a.ToolCalls != 4 {
		t.Errorf("tool calls %d errors %d", a.ToolCalls, a.ToolErrors)
	}
	// A failing call does not get it out of it; a thinking turn does not either.
	step(b.Request("w-1", "w-1.2", "m", "pk", secShared()))
	if s := agentOf(t, st.Snapshot(), "w-1").Status; s != StatusStuck {
		t.Errorf("status = %s while it still has not got out of the loop", s)
	}
	step(b.Call("w-1", "d1", "nosuch", map[string]any{}))
	step(b.Result("w-1", "d1", "nosuch", true, 1))
	if s := agentOf(t, st.Snapshot(), "w-1").Status; s != StatusStuck {
		t.Errorf("status = %s after another failure", s)
	}
	step(b.Call("w-1", "d2", "read", map[string]any{"path": "x"}))
	step(b.Result("w-1", "d2", "read", false, 1))
	a = agentOf(t, st.Snapshot(), "w-1")
	if a.Status == StatusStuck || a.Stuck.Active {
		t.Errorf("a successful call gets it out of it: %s %+v", a.Status, a.Stuck)
	}
	if a.Stuck.Nudges != 1 || a.Stuck.Phase != "nudge" {
		t.Errorf("the record of what happened stays: %+v", a.Stuck)
	}
	// The stop: the run is ended for it.
	step(b.Emit("w-1", events.TypeAgentStuck, map[string]any{"phase": "stop", "error": "agent w-1: agent stuck: nosuch failed the same way 8 times"}))
	a = agentOf(t, st.Snapshot(), "w-1")
	if a.Status != StatusStuck || a.Stuck.Stops != 1 || a.Stuck.Phase != "stop" {
		t.Errorf("after the stop: %s %+v", a.Status, a.Stuck)
	}
	step(b.TreeState("w-1", "failed", 1, "", 0, "agent stuck"))
	a = agentOf(t, st.Snapshot(), "w-1")
	if a.Status != StatusError || a.Stuck.Active || a.Error != "agent stuck" {
		t.Errorf("after the end: %s %+v %q", a.Status, a.Stuck, a.Error)
	}
	// It shows in the feed.
	sn := st.Snapshot()
	if !feedHas(sn, FeedStuck, "w-1", "stuck") {
		t.Errorf("no stuck line in the feed: %v", sn.Feed)
	}
}

// The loop sends an answer back for an open plan, for tests not run, and for a call written as text (phases plan, verify, leak): no call
// failed, so the agent is not stuck and the feed does not say that it is.
func TestAnAnswerSentBackIsNotAStuckAgent(t *testing.T) {
	for phase, want := range map[string]string{"plan": "plan", "verify": "tests", "leak": "tool call", "steps": "wrap up"} {
		b := newB()
		st := New()
		apply(t, st, b.Spawn("w-1", "main", "code"))
		apply(t, st, b.Request("w-1", "w-1.1", "m", "pk", secShared()))
		apply(t, st, b.Emit("w-1", events.TypeAgentStuck, map[string]any{"phase": phase, "note": "[harness] sent back"}))
		sn := st.Snapshot()
		a := agentOf(t, sn, "w-1")
		if a.Status == StatusStuck || a.Stuck.Active || a.Stuck.Nudges != 0 {
			t.Errorf("%s: %s %+v: no call failed", phase, a.Status, a.Stuck)
		}
		if feedHas(sn, FeedStuck, "w-1", "") || feedHas(sn, FeedNote, "w-1", "failed") {
			t.Errorf("%s: the feed says a call failed: %v", phase, sn.Feed)
		}
		if !feedHas(sn, FeedNote, "w-1", want) {
			t.Errorf("%s: no line about it in the feed: %v", phase, sn.Feed)
		}
	}
}

// An answer sent back after a repetition nudge ends the stuck state: the model answered instead of repeating the call. The wrap-up
// note before a step limit does not, since it comes with the results of a batch whose call may have failed again.
func TestAnAnswerSentBackEndsAStuckState(t *testing.T) {
	for phase, active := range map[string]bool{"plan": false, "verify": false, "leak": false, "steps": true} {
		b := newB()
		st := New()
		apply(t, st, b.Spawn("w-1", "main", "code"))
		apply(t, st, b.Request("w-1", "w-1.1", "m", "pk", secShared()))
		apply(t, st, b.Emit("w-1", events.TypeAgentStuck, map[string]any{"phase": "nudge", "guard": "repeat", "note": "the same call failed 4 times"}))
		if a := agentOf(t, st.Snapshot(), "w-1"); !a.Stuck.Active {
			t.Fatalf("a nudge did not make the agent stuck: %+v", a.Stuck)
		}
		apply(t, st, b.Emit("w-1", events.TypeAgentStuck, map[string]any{"phase": phase, "note": "[harness] a note"}))
		if a := agentOf(t, st.Snapshot(), "w-1"); a.Stuck.Active != active {
			t.Errorf("%s after a nudge: stuck %v, want %v", phase, a.Stuck.Active, active)
		}
	}
}

// A child that was still in a request when the session ended is idle, and its request is then reported cancelled, as the harness does:
// not a failure of the child.
func TestAChildThatWasStillWorkingWhenTheSessionEndedIsIdle(t *testing.T) {
	b := newB()
	st := New()
	apply(t, st, b.Emit("", events.TypeSessionStart, startPayload(nil)))
	apply(t, st, b.Spawn("w-1", "main", "research"), b.TreeState("w-1", "running", 1, "", 0, ""))
	apply(t, st, b.Request("w-1", "w-1.1", "m", "pk", secShared()))
	apply(t, st, b.Emit("main", events.TypeSessionEnd, map[string]any{"cost_usd": 0.5, "reason": "other"}))
	if a := agentOf(t, st.Snapshot(), "w-1"); a.Status != StatusIdle || a.State != TreeIdle || a.InFlight != 0 {
		t.Errorf("status %s, state %s, %d requests in flight", a.Status, a.State, a.InFlight)
	}
	apply(t, st, b.Emit("w-1", events.TypeModelError, map[string]any{"req": "w-1.1", "error": "context canceled"}))
	sn := st.Snapshot()
	if a := agentOf(t, sn, "w-1"); a.Errors != 0 || sn.Totals.Errors != 0 || sn.Totals.Cancelled != 1 {
		t.Errorf("%d errors, totals %+v", a.Errors, sn.Totals)
	}
	if !feedHas(sn, FeedNote, "w-1", "cancelled") || feedHas(sn, FeedError, "w-1", "") {
		t.Error("a cancelled request is a note in the feed, not an error")
	}
}

func TestAgentCounters(t *testing.T) {
	b := newB()
	st := New()
	apply(t, st, b.Emit("", events.TypeSessionStart, startPayload(nil)))
	apply(t, st, b.Spawn("w-1", "main", "code"))
	b.Advance(sec(1))
	apply(t, st, b.Request("w-1", "w-1.1", "m", "pk", secShared()))
	b.Advance(sec(2))
	apply(t, st, b.Response("w-1", "w-1.1", "m", 100, 900, 50, 20, 0.001))
	apply(t, st, b.Request("w-1", "w-1.2", "m", "pk", secShared()))
	b.Advance(sec(1))
	apply(t, st, b.Response("w-1", "w-1.2", "m", 10, 1100, 0, 30, 0.0005))
	// A retry is an attempt repeated inside one request; a failure ends it.
	apply(t, st, b.Request("w-1", "w-1.3", "m", "pk", secShared()))
	apply(t, st, b.Emit("w-1", events.TypeModelError, map[string]any{"req": "w-1.3", "kind": "rate_limit", "status": 429, "attempt": 1, "delay_ms": 1500}))
	apply(t, st, b.Emit("w-1", events.TypeModelError, map[string]any{"req": "w-1.3", "kind": "server", "status": 503, "attempt": 2, "delay_ms": 3000}))
	b.Advance(sec(3))
	end := b.Now()
	apply(t, st, b.Emit("w-1", events.TypeModelError, map[string]any{"req": "w-1.3", "error": "provider: the endpoint went away"}))
	apply(t, st, b.Call("w-1", "c1", "read", map[string]any{"path": "a"}))
	apply(t, st, b.Result("w-1", "c1", "read", false, 3))
	apply(t, st, b.Call("w-1", "c2", "bash", map[string]any{"command": "x"}))
	apply(t, st, b.Result("w-1", "c2", "bash", true, 3))

	sn := st.Snapshot()
	a := agentOf(t, sn, "w-1")
	if a.Tokens != (Tokens{Input: 110, CacheRead: 2000, CacheWrite: 50, Output: 50}) {
		t.Errorf("tokens %+v", a.Tokens)
	}
	if !near(a.CostUSD, 0.0015) {
		t.Errorf("cost %v", a.CostUSD)
	}
	if a.Requests != 2 || a.Errors != 1 || a.Retries != 2 || a.ToolCalls != 2 || a.ToolErrors != 1 {
		t.Errorf("requests %d errors %d retries %d calls %d tool errors %d", a.Requests, a.Errors, a.Retries, a.ToolCalls, a.ToolErrors)
	}
	if a.Status != StatusThinking {
		// the failed request ended its run with an error, and the tool calls that followed are work again
		t.Errorf("status = %s", a.Status)
	}
	if !a.LastActive.After(end.Add(-ms(1))) {
		t.Errorf("LastActive %v", a.LastActive)
	}
	tot := sn.Totals
	if tot.Requests != 3 || tot.Main != 3 || tot.Responses != 2 || tot.Errors != 1 || tot.Retries != 2 || tot.RateLimited != 1 || tot.ToolCalls != 2 || tot.ToolErrors != 1 {
		t.Errorf("totals %+v", tot)
	}
	if sn.Governor.Retries != 2 || sn.Governor.RateLimited != 1 {
		t.Errorf("governor %+v", sn.Governor)
	}
	for _, want := range []struct {
		kind FeedKind
		frag string
	}{{FeedRetry, "rate_limit (http 429)"}, {FeedRetry, "server (http 503)"}, {FeedError, "the endpoint went away"}, {FeedToolErr, "bash x"}, {FeedTool, "read a"}} {
		if !feedHas(sn, want.kind, "w-1", want.frag) {
			t.Errorf("feed lacks a %s line with %q", want.kind, want.frag)
		}
	}
}

// The agents are in tree order: the main agent (never spawned) first, each agent followed by its children, siblings in the order
// they were started; an agent whose parent is not tracked is a root after the main agent.
func TestAgentsAreInTreeOrder(t *testing.T) {
	b := newB()
	st := New()
	apply(t, st, b.Spawn("be-10", "main", "code"), b.Spawn("be-2", "main", "code"), b.Spawn("fe-1", "be-10", "code"),
		b.Spawn("orphan-1", "gone-9", "test"), b.Spawn("be-1", "be-10", "test"))
	apply(t, st, b.Request("main", "main.1", "m", "pk", secShared()))
	sn := st.Snapshot()
	want := []string{"main", "be-10", "fe-1", "be-1", "be-2", "orphan-1"}
	if got := agentIDs(sn); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("order %v, want %v", got, want)
	}
	for id, d := range map[string]int{"main": 0, "be-10": 1, "fe-1": 2, "be-1": 2, "be-2": 1, "orphan-1": 0} {
		if a := agentOf(t, sn, id); a.Depth != d {
			t.Errorf("%s at depth %d, want %d", id, a.Depth, d)
		}
	}
	if got := st.Agents(); len(got) != len(want) || got[0].ID != "main" {
		t.Errorf("State.Agents = %v", got)
	}
	if ids := st.AgentIDs(); strings.Join(ids, " ") != strings.Join(want, " ") {
		t.Errorf("AgentIDs = %v", ids)
	}
	if st.Main() != "main" || sn.Main() != "main" {
		t.Errorf("Main = %q %q", st.Main(), sn.Main())
	}
	// Focus: an unknown id falls back to the main agent; cycling follows the tree and wraps.
	for _, c := range []struct {
		focus string
		delta int
		want  string
	}{{"", 0, "main"}, {"nobody", 0, "main"}, {"be-2", 0, "be-2"}, {"main", 1, "be-10"}, {"orphan-1", 1, "main"}, {"main", -1, "orphan-1"}, {"be-2", -4, "main"}, {"main", 6, "main"}} {
		if got := sn.Cycle(c.focus, c.delta); got != c.want {
			t.Errorf("Cycle(%q, %d) = %q, want %q", c.focus, c.delta, got, c.want)
		}
	}
	if got := sn.Resolve("be-10"); got != "be-10" {
		t.Errorf("Resolve = %q", got)
	}
	if a, ok := sn.Focused("zzz"); !ok || a.ID != "main" {
		t.Errorf("Focused = %v %v", a.ID, ok)
	}
	// Without the main agent the earliest spawned root is main.
	if only := fold(t, b.Spawn("x-1", "gone", "code")).Snapshot(); only.Main() != "x-1" {
		t.Errorf("Main = %q", only.Main())
	}
	if (&Snapshot{}).Main() != "" || (&Snapshot{}).Cycle("", 1) != "" {
		t.Error("the empty snapshot has no main agent")
	}
}

// A gauge of how full an agent's context is needs the window of its model (session.start records it, after any override) and the
// prompt of its latest answered request: the board's own figure is 0 in every log the harness writes.
func TestContextFillIsThePromptOverTheWindowOfTheAgentsModel(t *testing.T) {
	b := newB()
	st := New()
	models := map[string]any{"m": map[string]any{"source": "given", "context": 20000, "input_per_m": 4.0, "output_per_m": 20.0,
		"cache_read_per_m": 0.4, "cache_write_5m_per_m": 5.0, "cache_write_1h_per_m": 8.0, "ttl_s": 300}}
	apply(t, st, b.Emit("", events.TypeSessionStart, startPayload(map[string]any{"models": models})))
	apply(t, st, b.Spawn("a", "main", "code"))
	fill := func(id string) (float64, bool) {
		sn := st.Snapshot()
		return sn.ContextFill(agentOf(t, sn, id))
	}
	if _, ok := fill("a"); ok {
		t.Error("an agent that has sent nothing has no fill")
	}
	apply(t, st, b.Request("a", "a.1", "m", "pk", secShared()))
	if _, ok := fill("a"); ok {
		t.Error("a request that has not been answered has no fill")
	}
	apply(t, st, b.Response("a", "a.1", "m", 1000, 4000, 0, 10, 0.01))
	if f, ok := fill("a"); !ok || f != 0.25 {
		t.Errorf("a prompt of 5000 tokens in a window of 20000: %v %v", f, ok)
	}
	if m, ok := st.Snapshot().ModelOf(agentOf(t, st.Snapshot(), "a")); !ok || m.ID != "m" || m.ContextTokens != 20000 {
		t.Errorf("model %+v %v", m, ok)
	}
	apply(t, st, b.Request("a", "a.2", "m", "pk", secShared()))
	apply(t, st, b.Response("a", "a.2", "m", 30000, 4000, 0, 10, 0.01))
	if f, ok := fill("a"); !ok || f != 1 {
		t.Errorf("a prompt over the window counts as full: %v %v", f, ok)
	}
	// An agent on a model nothing has heard of has no window; one the price table has, has the table's.
	apply(t, st, b.Request("b", "b.1", "mystery-9", "pk", secShared()))
	apply(t, st, b.Response("b", "b.1", "mystery-9", 100, 0, 0, 1, 0))
	if f, ok := fill("b"); ok {
		t.Errorf("a model of unknown window: %v", f)
	}
	apply(t, st, b.Request("c", "c.1", "mock-1", "pk", secShared()))
	apply(t, st, b.Response("c", "c.1", "mock-1", 100000, 0, 0, 1, 0))
	if f, ok := fill("c"); !ok || f != 0.1 {
		t.Errorf("mock-1 has a window of a million in the table: %v %v", f, ok)
	}
}

func TestAnAgentIsCreatedOnFirstSightAndLaterEventsFillItIn(t *testing.T) {
	// An agent's state may be logged before its agent.spawn: it is created then, and the spawn fills it in.
	b := newB()
	st := New()
	apply(t, st, b.TreeState("w-1", "queued", 0, "", 0, ""))
	a := agentOf(t, st.Snapshot(), "w-1")
	if a.State != TreeQueued || a.Status != StatusStarting || a.Parent != "" {
		t.Fatalf("before the spawn: %+v", a)
	}
	apply(t, st, b.Emit("w-1", events.TypeAgentSpawn, map[string]any{"id": "w-1", "parent": "main", "work": "docs", "model": "big-model", "depth": 1}))
	a = agentOf(t, st.Snapshot(), "w-1")
	if a.Model != "big-model" || a.SpawnSeq != 2 || a.Spawned.IsZero() || a.Parent != "main" || a.Work != "docs" {
		t.Errorf("after the spawn: %+v", a)
	}
	if len(st.Agents()) != 1 {
		t.Errorf("one agent, got %v", agentIDs(st.Snapshot()))
	}
	// A spawn that names no one is bad, and a spawn of the harness's own name makes no agent.
	apply(t, st, b.Emit("harness", events.TypeAgentSpawn, map[string]any{"parent": "main"}))
	if st.Stats().Bad != 1 || len(st.Agents()) != 1 {
		t.Errorf("bad %d, agents %v", st.Stats().Bad, agentIDs(st.Snapshot()))
	}
}

func TestAgentsAreCappedAndTheOldestFinishedOneMakesRoom(t *testing.T) {
	b := newB()
	st := New()
	for i := 0; i < MaxAgents; i++ {
		b.Advance(ms(1))
		apply(t, st, b.Spawn(fmt.Sprintf("w-%d", i), "main", "code"))
	}
	if n := len(st.Agents()); n != MaxAgents {
		t.Fatalf("%d agents", n)
	}
	// All of them are active (starting): a new one does not fit and is dropped, counted.
	apply(t, st, b.Spawn("late-1", "main", "code"))
	if n := len(st.Agents()); n != MaxAgents || st.Stats().Dropped != 1 {
		t.Fatalf("%d agents, %d dropped", n, st.Stats().Dropped)
	}
	if _, ok := st.Snapshot().Agent("late-1"); ok {
		t.Error("the new agent must have been dropped while every agent is active")
	}
	// Two finish, w-7 after w-3: the one that has been quiet the longest makes room.
	b.Advance(sec(1))
	apply(t, st, b.Emit("w-3", events.TypeAgentState, map[string]any{"id": "w-3", "state": "idle"}))
	b.Advance(sec(1))
	apply(t, st, b.Emit("w-7", events.TypeAgentState, map[string]any{"id": "w-7", "state": "idle"}))
	b.Advance(sec(1))
	apply(t, st, b.Spawn("late-2", "main", "code"))
	sn := st.Snapshot()
	if len(sn.Agents) != MaxAgents {
		t.Fatalf("%d agents", len(sn.Agents))
	}
	if _, ok := sn.Agent("w-3"); ok {
		t.Error("w-3 finished first and must have been evicted")
	}
	if _, ok := sn.Agent("w-7"); !ok {
		t.Error("w-7 must still be there")
	}
	if _, ok := sn.Agent("late-2"); !ok {
		t.Error("late-2 must have been admitted")
	}
}

func TestCompactorSideRequestsAreNotMainRequests(t *testing.T) {
	b := newB()
	st := New()
	apply(t, st, b.Emit("", events.TypeSessionStart, startPayload(nil)))
	apply(t, st, b.Request("w-1", "w-1.1", "m", "pk", secShared()))
	apply(t, st, b.Response("w-1", "w-1.1", "m", 100, 0, 0, 10, 0.01))
	side := statetestSide("w-1", "w-1.c1")
	apply(t, st, b.Emit("w-1", events.TypeModelRequest, side))
	if a := agentOf(t, st.Snapshot(), "w-1"); a.InFlight != 1 || a.Stack.Req != "w-1.1" {
		t.Errorf("a side request is in flight but is not the agent's prompt: inflight %d stack %q", a.InFlight, a.Stack.Req)
	}
	apply(t, st, b.Emit("w-1", events.TypeModelResponse, map[string]any{"req": "w-1.c1", "model": "m", "side": true, "cost_usd": 0.002, "stop": "end_turn",
		"usage": map[string]any{"input_tokens": 5, "cache_read_tokens": 500, "output_tokens": 50}}))
	sn := st.Snapshot()
	a := agentOf(t, sn, "w-1")
	if a.Requests != 1 || a.SideRequests != 1 || a.Hits.Len() != 1 || a.InFlight != 0 {
		t.Errorf("requests %d side %d history %d inflight %d", a.Requests, a.SideRequests, a.Hits.Len(), a.InFlight)
	}
	if a.Tokens.CacheRead != 500 || !near(a.CostUSD, 0.012) {
		t.Errorf("the side request is paid for by the agent: %+v %v", a.Tokens, a.CostUSD)
	}
	tot := sn.Totals
	if tot.Requests != 2 || tot.Main != 1 || tot.Side != 1 || tot.Responses != 2 {
		t.Errorf("totals %+v", tot)
	}
	if a.Status != StatusThinking {
		t.Errorf("a compactor's answer must not end the run of the agent: status %s", a.Status)
	}
}

// tool.call carries the name as the model wrote it and, when the harness ran another tool because it repaired the name, as: the
// tool that ran (internal/agent exec.go). The agent is shown doing that tool, with the summary that tool's input has; tool.result
// still carries the name as written, and does not rename it.
func TestTheToolThatRanIsTheOneShownWhenAModelsNameWasRepaired(t *testing.T) {
	b := newB()
	st := New()
	apply(t, st, b.Emit("w-1", events.TypeToolCall, map[string]any{"id": "c1", "name": "read<|channel|>commentary", "as": "read", "input": map[string]any{"path": "src/a.go"}}))
	apply(t, st, b.Emit("w-1", events.TypeToolCall, map[string]any{"id": "c2", "name": "functions.grep", "as": "grep", "input": map[string]any{"pattern": "TODO", "path": "src"}}))
	if a := agentOf(t, st.Snapshot(), "w-1"); a.Tool != "grep" || a.ToolSummary != "TODO src" || a.OpenTools != 2 || a.Status != StatusTool {
		t.Errorf("shown doing %q %q (%d open, %s)", a.Tool, a.ToolSummary, a.OpenTools, a.Status)
	}
	b.Advance(ms(5))
	apply(t, st, b.Emit("w-1", events.TypeToolResult, map[string]any{"id": "c2", "name": "functions.grep", "error": false, "chars": 3, "ms": 4}))
	apply(t, st, b.Emit("w-1", events.TypeToolResult, map[string]any{"id": "c1", "name": "read<|channel|>commentary", "error": false, "chars": 3, "ms": 5}))
	sn := st.Snapshot()
	if !feedHas(sn, FeedTool, "w-1", "read src/a.go") || !feedHas(sn, FeedTool, "w-1", "grep TODO src") {
		t.Errorf("feed:\n%s", js(sn.Feed))
	}
	for _, l := range sn.Feed {
		if strings.Contains(l.Text, "<|") || strings.Contains(l.Text, "functions.") {
			t.Errorf("the feed shows the name as the model wrote it: %q", l.Text)
		}
	}
	// A call without as is what its name says.
	apply(t, st, b.Emit("w-1", events.TypeToolCall, map[string]any{"id": "c3", "name": "bash", "input": map[string]any{"command": "ls"}}))
	if a := agentOf(t, st.Snapshot(), "w-1"); a.Tool != "bash" || a.ToolSummary != "ls" {
		t.Errorf("shown doing %q %q", a.Tool, a.ToolSummary)
	}
}

// The state says since when a main request has gone unanswered, so that a person is told when an endpoint takes long; an answer ends it.
func TestTheStateSaysSinceWhenARequestWentUnanswered(t *testing.T) {
	b := newB()
	st := New()
	apply(t, st, b.Spawn("w-1", "main", "code"))
	sent := b.Now()
	apply(t, st, b.Request("w-1", "w-1.1", "m", "pk", secShared()))
	b.Advance(90 * time.Second)
	if a := agentOf(t, st.Snapshot(), "w-1"); !a.ReqSince.Equal(sent) {
		t.Errorf("ReqSince = %v, want %v", a.ReqSince, sent)
	}
	apply(t, st, b.Response("w-1", "w-1.1", "m", 100, 0, 0, 10, 0.001))
	if a := agentOf(t, st.Snapshot(), "w-1"); !a.ReqSince.IsZero() {
		t.Errorf("ReqSince = %v after the answer, want none", a.ReqSince)
	}
}

// The model an agent shows is the one it runs on now: a main request after a switch moves it, a side request (a compaction on another
// model) does not, and a restore after a restart says the model the agent came back on.
func TestAnAgentShowsTheModelItRunsOnNow(t *testing.T) {
	b := newB()
	st := New()
	apply(t, st, b.Emit("", events.TypeSessionStart, startPayload(nil)))
	apply(t, st, b.Request("w-1", "w-1.1", "old", "pk", secShared()))
	apply(t, st, b.Request("w-1", "w-1.2", "new", "pk", secShared()))
	if m := agentOf(t, st.Snapshot(), "w-1").Model; m != "new" {
		t.Errorf("after a main request on another model the agent shows %q", m)
	}
	side := statetestSide("w-1", "w-1.c1")
	side["model"] = "compactor-model"
	apply(t, st, b.Emit("w-1", events.TypeModelRequest, side))
	if m := agentOf(t, st.Snapshot(), "w-1").Model; m != "new" {
		t.Errorf("a side request moved the agent's model to %q", m)
	}
	apply(t, st, b.Emit("w-1", events.TypeAgentRestore, map[string]any{"turns": 3, "requests": 2, "model": "restarted"}))
	if m := agentOf(t, st.Snapshot(), "w-1").Model; m != "restarted" {
		t.Errorf("after a restore on another model the agent shows %q", m)
	}
	apply(t, st, b.Emit("w-1", events.TypeAgentRestore, map[string]any{"turns": 3, "requests": 2}))
	if m := agentOf(t, st.Snapshot(), "w-1").Model; m != "restarted" {
		t.Errorf("a restore that names no model changed it to %q", m)
	}
}

// A provider that does not answer is the agent's outage from the first failed attempt until the endpoint answers again (or the request
// is over), so that a person sees what happens, since when and when the next try is.
func TestAnOutageLastsUntilTheProviderAnswers(t *testing.T) {
	b := newB()
	st := New()
	apply(t, st, b.Spawn("w-1", "main", "code"))
	apply(t, st, b.Request("w-1", "w-1.1", "m", "pk", secShared()))
	fail := func(n int) {
		apply(t, st, b.Emit("w-1", events.TypeModelError, map[string]any{"req": "w-1.1", "kind": "server", "status": 503, "attempt": n, "delay_ms": 4000}))
	}
	since := b.Now()
	fail(1)
	b.Advance(5 * time.Second)
	last := b.Now()
	fail(2)
	o := agentOf(t, st.Snapshot(), "w-1").Outage
	if !o.Since.Equal(since) || !o.Next.Equal(last.Add(4*time.Second)) || o.Attempts != 2 || o.Reason() != "fails with HTTP 503" {
		t.Fatalf("the outage is %+v (%s)", o, o.Reason())
	}
	apply(t, st, b.Emit("w-1", events.TypeModelRecover, map[string]any{"req": "w-1.1", "attempts": 2}))
	if agentOf(t, st.Snapshot(), "w-1").Outage.Active() {
		t.Error("the outage outlasts the answer")
	}
	fail(3)
	apply(t, st, b.Response("w-1", "w-1.1", "m", 100, 0, 0, 10, 0.001))
	if agentOf(t, st.Snapshot(), "w-1").Outage.Active() {
		t.Error("the outage outlasts its request")
	}
}
