package translate

import (
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/tools"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// lastState is the last state event of an agent.
func lastState(evs []map[string]any, id string) map[string]any {
	var out map[string]any
	for _, e := range ofKind(evs, "state") {
		if e["id"] == id {
			out = e
		}
	}
	return out
}

// lastAgent is the last agent event of a child.
func lastAgent(evs []map[string]any, id string) map[string]any {
	var out map[string]any
	for _, e := range ofKind(evs, "agent") {
		if e["id"] == id {
			out = e
		}
	}
	return out
}

// spawn is the agent.spawn of a child of parent.
func spawn(id, parent, work string, depth int) map[string]any {
	return map[string]any{"id": id, "parent": parent, "name": id, "work": work, "model": "p/m2", "depth": depth, "isolation": "worktree",
		"brief": "you write the catalogue", "prompt": "Write shop/catalogue and run its tests."}
}

// Each status of the State maps to the page's state and doing line; the agent the person talks to is main.
func TestStateMapping(t *testing.T) {
	type step struct {
		agent, typ string
		data       map[string]any
	}
	running := step{"c1", "agent.state", map[string]any{"id": "c1", "state": "running", "turn": 1}}
	for _, tc := range []struct {
		name     string
		steps    []step
		id       string
		s, doing string
	}{
		{"queued", []step{{"c1", "agent.spawn", spawn("c1", "main", "code", 1)}, {"c1", "agent.state", map[string]any{"id": "c1", "state": "queued"}}},
			"c1", "think", "Write shop/catalogue and run its tests."},
		{"thinking", []step{{"c1", "agent.spawn", spawn("c1", "main", "code", 1)}, running, {"c1", "model.request", request("r1")}}, "c1", "think", "Write shop/catalogue and run its tests."},
		{"tool", []step{{"c1", "agent.spawn", spawn("c1", "main", "code", 1)}, running, {"c1", "tool.call", map[string]any{"id": "c", "name": "bash", "input": map[string]any{"command": "go test ./..."}}}}, "c1", "tool", "Bash go test ./..."},
		{"editing", []step{{"c1", "agent.spawn", spawn("c1", "main", "code", 1)}, running, {"c1", "tool.call", map[string]any{"id": "c", "name": "edit", "input": map[string]any{"path": "/work/api/x.go"}}}}, "c1", "edit", "Edit api/x.go"},
		{"asking", []step{{"c1", "agent.spawn", spawn("c1", "main", "code", 1)}, running, {"c1", "tool.call", map[string]any{"id": "c", "name": "bash", "input": map[string]any{"command": "npm i"}}},
			{"c1", "perm.ask", map[string]any{"tool": "bash", "command": "npm i", "reason": "network"}}}, "c1", "ask", "wants to run `npm i`"},
		{"finished with a report", []step{{"c1", "agent.spawn", spawn("c1", "main", "code", 1)}, running,
			{"c1", "agent.state", map[string]any{"id": "c1", "state": "idle", "turn": 1, "stop": "end_turn", "report": "catalogue done; go test passed"}}}, "c1", "idle", "catalogue done; go test passed"},
		{"stuck", []step{{"c1", "agent.spawn", spawn("c1", "main", "code", 1)}, running, {"c1", "model.request", request("r1")}, {"c1", "agent.stuck", map[string]any{"phase": "nudge", "note": "the same call failed 4 times"}}}, "c1", "stuck", "the same call failed 4 times"},
		{"failed", []step{{"c1", "agent.spawn", spawn("c1", "main", "code", 1)}, running, {"c1", "model.request", request("r1")},
			{"c1", "agent.state", map[string]any{"id": "c1", "state": "failed", "turn": 1, "error": "provider: 500 internal"}}}, "c1", "stuck", "failed: provider: 500 internal"},
		{"closed", []step{{"c1", "agent.spawn", spawn("c1", "main", "code", 1)}, running, {"c1", "agent.state", map[string]any{"id": "c1", "state": "idle", "turn": 1}},
			{"c1", "agent.state", map[string]any{"id": "c1", "state": "closed"}}}, "c1", "done", "closed"},
		{"the main agent is main", []step{{"main", "user.input", map[string]any{"text": "hi"}}, {"main", "model.request", request("r1")}, {"main", "model.response", response("r1", 0)}}, "main", "idle", "waits at the prompt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, Config{Root: "/work", StartedAt: t0})
			b := newLog(t0)
			for _, s := range tc.steps {
				h.feed(b.add(time.Second, s.agent, s.typ, s.data))
			}
			h.advance(2 * time.Second)
			got := lastState(h.decoded(), tc.id)
			if got == nil || got["s"] != tc.s || got["doing"] != tc.doing {
				t.Fatalf("state %v, want %s %q", got, tc.s, tc.doing)
			}
		})
	}
}

// A child's life in the tree is an agent event sent whole at each change: queued at its start with what its parent told it, its
// worktree, running with the turn's number, idle with its report, the merge of its worktree into its parent's directory, closed.
// Nothing is sent when nothing changed, and the main agent has none.
func TestAgentEvents(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	b := newLog(t0)
	h.feed(
		b.add(time.Second, "main", "user.input", map[string]any{"text": "build it"}),
		b.add(time.Second, "c1", "agent.spawn", spawn("c1", "main", "code", 1)),
		b.add(time.Second, "c1", "agent.worktree", map[string]any{"id": "c1", "dir": "/home/me/.sleipnir/worktrees/s1/c1", "base": "abc123"}),
		b.add(time.Second, "c1", "agent.state", map[string]any{"id": "c1", "state": "running", "turn": 1}),
		b.add(time.Second, "c1", "model.request", request("r1")),
		b.add(time.Second, "c1", "agent.state", map[string]any{"id": "c1", "state": "idle", "turn": 1, "stop": "end_turn",
			"report": "catalogue done; go test passed", "cost_usd": 0.25}),
		b.add(time.Second, "c1", "agent.merge", map[string]any{"id": "c1", "applied": []string{"shop/catalogue/items.go"}, "conflicts": []string{}, "into": "main"}),
		b.add(time.Second, "c1", "agent.state", map[string]any{"id": "c1", "state": "closed"}),
	)
	evs := h.decoded()
	var states []string
	for _, e := range ofKind(evs, "agent") {
		if e["id"] != "c1" {
			t.Fatalf("an agent event of another agent: %v", e)
		}
		states = append(states, e["s"].(string))
	}
	if got := strings.Join(states, " "); got != "queued queued running idle idle closed" {
		t.Fatalf("agent states: %s", got)
	}
	first := ofKind(evs, "agent")[0]
	if first["brief"] != "you write the catalogue" || first["prompt"] != "Write shop/catalogue and run its tests." {
		t.Fatalf("the first agent event: %v", first)
	}
	last := lastAgent(evs, "c1")
	m, _ := last["merge"].(map[string]any)
	if last["turns"] != 1.0 || last["report"] != "catalogue done; go test passed" || last["worktree"] != "/home/me/.sleipnir/worktrees/s1/c1" ||
		last["commit"] != "abc123" || m == nil || m["into"] != "main" || m["files"] != 1.0 || m["applied"].([]any)[0] != "shop/catalogue/items.go" || m["at"] != 7.0 {
		t.Fatalf("the last agent event: %v", last)
	}
	for _, e := range ofKind(evs, "use") {
		if e["id"] == "c1" && e["cost"] != 0.25 {
			t.Fatalf("the child's cost: %v", e)
		}
	}
	var rows []string
	for _, r := range ofKind(evs, "sys") {
		rows = append(rows, r["text"].(string))
	}
	want := []string{"started c1 (code, p/m2)", "c1 finished · catalogue done; go test passed", "merged 1 file of c1 into main", "c1 was closed"}
	for _, w := range want {
		found := false
		for _, r := range rows {
			if strings.HasPrefix(r, w) {
				found = true
			}
		}
		if !found {
			t.Errorf("no row %q in %q", w, rows)
		}
	}
}

// An external agent (ACP) makes no model requests of the session's: its cost arrives with its state, and its card shows it then, as the
// terminal's agent list does, not only when the page loads the session again.
func TestAnExternalChildsCostReachesThePageWithItsState(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	b := newLog(t0)
	h.feed(
		b.add(time.Second, "x1", "agent.spawn", spawn("x1", "main", "code", 1)),
		b.add(time.Second, "x1", "agent.state", map[string]any{"id": "x1", "state": "running", "turn": 1}),
		b.add(time.Second, "x1", "agent.state", map[string]any{"id": "x1", "state": "idle", "turn": 1, "stop": "end_turn",
			"report": "done", "cost_usd": 0.0125}),
	)
	var cost any
	for _, e := range ofKind(h.decoded(), "use") {
		if e["id"] == "x1" {
			cost = e["cost"]
		}
	}
	if cost != 0.0125 {
		t.Fatalf("the external child's cost on the page: %v, want 0.0125", cost)
	}
}

// A child's prose is a stream that names it and its tool calls are rows of its own: its card's transcript; the main agent's prose is
// the conversation's say.
func TestChildActivityIsAddressedToTheChild(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	b := newLog(t0)
	h.feed(b.add(time.Second, "c1", "agent.spawn", spawn("c1", "main", "code", 1)))
	s := h.tr.Sink()
	s.Text("main", "I will split this. ")
	s.Text("c1", "Reading the catalogue. ")
	s.ToolStart("c1", call("t1", "read", map[string]any{"path": "/work/shop/catalogue/items.go"}))
	s.ToolEnd("c1", call("t1", "read", map[string]any{"path": "/work/shop/catalogue/items.go"}), nil, time.Millisecond)
	h.drain()
	h.advance(time.Second)
	evs := h.decoded()
	says, streams, tools := ofKind(evs, "say"), ofKind(evs, "stream"), ofKindEnded(evs, "tool")
	if len(says) != 1 || says[0]["who"] != "main" || says[0]["text"] != "I will split this. " {
		t.Fatalf("says: %v", says)
	}
	if len(streams) != 1 || streams[0]["id"] != "c1" || streams[0]["text"] != "Reading the catalogue. " {
		t.Fatalf("streams: %v", streams)
	}
	if len(tools) != 1 || tools[0]["id"] != "c1" || tools[0]["name"] != "Read" || tools[0]["arg"] != "shop/catalogue/items.go" {
		t.Fatalf("tools: %v", tools)
	}
	// the call's start shows its row at once, running, with the same call id
	if run := ofKind(evs, "tool"); len(run) != 2 || run[0]["running"] != true || run[0]["tid"] != "t1" || run[0]["name"] != "Read" {
		t.Errorf("running row: %v", run)
	}
}

// An open question of the bridge shows its agent asking with the command, and its answer gives the agent back to the log's view.
func TestQuestionShowsTheAgentAsking(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	b := newLog(t0)
	h.feed(b.add(time.Second, "c1", "agent.spawn", spawn("c1", "main", "code", 1)),
		b.add(time.Second, "c1", "agent.state", map[string]any{"id": "c1", "state": "running", "turn": 1}))
	h.set(t0.Add(3 * time.Second))
	h.tr.Question(wire.Question{ID: "q_x", Agent: "c1", Cmd: "npm install --save-dev vitest", Kind: "command"})
	if s := lastState(h.decoded(), "c1"); s["s"] != "ask" || s["doing"] != "wants to run `npm install --save-dev vitest`" {
		t.Fatalf("while the question is open: %v", s)
	}
	h.set(t0.Add(4 * time.Second))
	h.tr.Answered(wire.Answer{QID: "q_x", Choice: 1})
	if s := lastState(h.decoded(), "c1"); s["s"] != "think" {
		t.Fatalf("after the answer: %v", s)
	}
	if a := ofKind(h.decoded(), "answer"); len(a) != 1 || a[0]["by"] != "you" {
		t.Fatalf("answer: %v", a)
	}
}

// A notice the session gives both to the sink and to the log is one row; past 20 rows in 10 seconds the rest are counted into one.
func TestNoticesAreShownOnceAndLimited(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	b := newLog(t0)
	s := h.tr.Sink()
	s.Notice("", "warn", "instruction files: AGENTS.md is too long")
	h.drain()
	h.feed(b.add(time.Second, "", "notice", map[string]any{"level": "warn", "msg": "instruction files: AGENTS.md is too long"}))
	h.feed(b.add(time.Second, "", "notice", map[string]any{"level": "info", "msg": "mcp: started"}))
	rows := ofKind(h.decoded(), "sys")
	if len(rows) != 2 || rows[0]["glyph"] != "⚠" || rows[1]["glyph"] != "◇" || rows[0]["ch"] != "main" {
		t.Fatalf("rows: %v", rows)
	}
	for i := 0; i < 30; i++ {
		h.feed(b.add(10*time.Millisecond, "be-1", "notice", map[string]any{"level": "info", "msg": "n" + jsNum(float64(i))}))
	}
	h.advance(11 * time.Second)
	rows = ofKind(h.decoded(), "sys")
	if len(rows) != 21 || rows[20]["text"] != "12 more notices" {
		t.Fatalf("%d rows, the last %v", len(rows), rows[len(rows)-1])
	}
	more, _ := rows[20]["more"].([]any)
	if len(more) != 12 {
		t.Fatalf("the counting row lists %d notices: %v", len(more), rows[20])
	}
	if l := more[11].(map[string]any); l["text"] != "n29" || l["ag"] != "be-1" || l["glyph"] != "◇" {
		t.Errorf("the last held notice is %v", l)
	}
}

// The goal and the verdict are sent once whichever of the host and the log says them first.
func TestGoalFromHostAndLogIsSentOnce(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	b := newLog(t0)
	h.set(t0.Add(time.Second))
	h.tr.Emit(&wire.Goal{S: "active", Objective: "Build the shop", Max: 20}, &wire.Verdict{Text: "checking: the judge reads the evidence of this turn", Kind: "checking"})
	h.feed(b.add(2*time.Second, "", "goal.state", map[string]any{"goal": map[string]any{"Objective": "Build the shop", "Max": 20}}))
	h.feed(b.add(time.Second, "", "goal.judge", map[string]any{"verdict": "done", "reason": "all merged", "left": []string{}}))
	h.tr.Emit(&wire.Verdict{Text: "met: all merged", Kind: "done"})
	h.feed(b.add(time.Second, "", "goal.state", map[string]any{"goal": map[string]any{"Objective": "Build the shop", "Max": 20, "Done": true}}))
	h.feed(b.add(time.Second, "", "goal.state", map[string]any{"goal": nil}))
	goals, verdicts := ofKind(h.decoded(), "goal"), ofKind(h.decoded(), "verdict")
	var states []string
	for _, g := range goals {
		states = append(states, g["s"].(string))
	}
	if strings.Join(states, " ") != "active met cleared" {
		t.Fatalf("goals: %v", goals)
	}
	if len(verdicts) != 2 || verdicts[1]["text"] != "met: all merged" {
		t.Fatalf("verdicts: %v", verdicts)
	}
}

// The roster is the agent tree in order: the main agent first with the session's model, then each agent's children in the order they
// started, each followed by its own; an agent the sink names before its agent.spawn is folded is at the end until then. A roster
// frame precedes the first event of a new agent.
func TestRoster(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	b := newLog(t0)
	h.feed(
		b.add(time.Second, "", "session.start", map[string]any{"model": "p/m1"}),
		b.add(time.Second, "a", "agent.spawn", spawn("a", "main", "research", 1)),
		b.add(time.Second, "b", "agent.spawn", spawn("b", "main", "code", 1)),
		b.add(time.Second, "a1", "agent.spawn", spawn("a1", "a", "review", 2)),
	)
	h.tr.Sink().Text("early", "hello")
	h.drain()
	r := h.tr.Roster()
	var ids []string
	for _, e := range r {
		ids = append(ids, e.ID+"<"+e.Parent)
	}
	if got := strings.Join(ids, " "); got != "main< a<main a1<a b<main early<main" {
		t.Fatalf("roster order: %s", got)
	}
	if m := r[0]; m.Depth != 0 || m.Model != "p/m1" || m.Parent != "" {
		t.Fatalf("main: %+v", m)
	}
	if a1 := r[2]; a1.Depth != 2 || a1.Work != "review" || a1.Model != "p/m2" || a1.Isolation != "worktree" || a1.Name != "a1" || a1.Spawn != 4 {
		t.Fatalf("a1: %+v", a1)
	}
	h.feed(b.add(time.Second, "early", "agent.spawn", spawn("early", "b", "test", 2)))
	r = h.tr.Roster()
	ids = ids[:0]
	for _, e := range r {
		ids = append(ids, e.ID)
	}
	if got := strings.Join(ids, " "); got != "main a a1 b early" || r[4].Parent != "b" {
		t.Fatalf("roster once early is known: %s %+v", got, r[4])
	}
	// the roster frame that names b comes before b's first event
	sawRoster := false
	for _, f := range h.frames {
		if f.Type == "roster" {
			if !f.Critical {
				t.Fatal("a roster frame is not critical")
			}
			for _, e := range f.Data.(wire.RosterFrame).Roster {
				if e.ID == "b" {
					sawRoster = true
				}
			}
		}
		if f.Type == "ev" && strings.Contains(string(f.Data.(wire.EvFrame).Ev), `"id":"b"`) && !sawRoster {
			t.Fatal("an event of b was published before a roster that names it")
		}
	}
}

// The frames carry a class: critical, coalescable with its key, or ordinary.
func TestFrameClasses(t *testing.T) {
	h := fullScenario(t)
	byKind := map[string]wire.Frame{}
	for _, f := range h.frames {
		if f.Type != "ev" {
			continue
		}
		var k struct{ K string }
		_ = jsonUnmarshal(f.Data.(wire.EvFrame).Ev, &k)
		if _, seen := byKind[k.K]; !seen {
			byKind[k.K] = f
		}
	}
	for k, f := range byKind {
		switch k {
		case "use", "layers":
			if !f.Coalescable || !strings.HasPrefix(f.Key, k+"/t1/") {
				t.Errorf("%s: %+v", k, f)
			}
		case "gov", "warm", "plan", "verdict":
			if !f.Coalescable || f.Key != k+"/t1" {
				t.Errorf("%s: %+v", k, f)
			}
		case "diff":
			if !f.Coalescable || !strings.HasPrefix(f.Key, "diff/t1/") {
				t.Errorf("%s: %+v", k, f)
			}
		case "more":
			if f.Critical || f.Coalescable {
				t.Errorf("more is ordinary: %+v", f)
			}
		case "ckpt":
			if !f.Critical {
				t.Errorf("the first ckpt of an id is critical: %+v", f)
			}
		default:
			if !f.Critical {
				t.Errorf("%s is critical: %+v", k, f)
			}
		}
	}
	var ckpts []wire.Frame
	for _, f := range h.frames {
		if f.Type == "ev" && strings.Contains(string(f.Data.(wire.EvFrame).Ev), `"k":"ckpt"`) {
			ckpts = append(ckpts, f)
		}
	}
	if len(ckpts) != 2 || !ckpts[0].Critical || !ckpts[1].Coalescable || ckpts[1].Key != "ckpt/t1/c07" {
		t.Fatalf("ckpt frames: %+v", ckpts)
	}
}

// A model's reasoning is a stream that names its agent with think set (the main agent's too), ended when its answer or its next tool
// call begins; the answer is the conversation's say as before.
func TestReasoningIsAThinkStreamEndedByTheAnswer(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	s := h.tr.Sink()
	s.Thinking("main", "The user wants a list. ")
	s.Thinking("main", "I will read the file first.")
	s.Text("main", "Here it is.")
	s.Response("main", nil, 0) // the response ends: the held thought ends with it
	h.drain()
	h.advance(time.Second)
	evs := h.decoded()
	streams, says, mores := ofKind(evs, "stream"), ofKind(evs, "say"), ofKind(evs, "more")
	if len(streams) != 1 || streams[0]["id"] != "main" || streams[0]["think"] != true {
		t.Fatalf("streams: %v", streams)
	}
	ended, whole := false, streams[0]["text"].(string)
	for _, m := range mores {
		if m["mid"] == streams[0]["mid"] {
			whole += m["text"].(string)
			ended = ended || m["end"] == true
		}
	}
	if whole != "The user wants a list. I will read the file first." {
		t.Errorf("the reasoning: %q", whole)
	}
	if !ended || len(says) != 1 {
		t.Fatalf("the reasoning did not end: mores %v, says %v", mores, says)
	}
	answer := says[0]["text"].(string)
	for _, m := range mores {
		if m["mid"] == says[0]["mid"] {
			answer += m["text"].(string)
		}
	}
	if answer != "Here it is." || says[0]["seq"].(float64) < streams[0]["seq"].(float64) {
		t.Errorf("the answer: %q (seq %v after the reasoning's %v)", answer, says[0]["seq"], streams[0]["seq"])
	}
}

// Reasoning left open when a turn ends (cancelled, or failed before any answer or tool call) ends with the turn: the next turn's
// reasoning is a stream of its own, not more of the old one.
func TestReasoningEndsWithACancelledTurn(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	s := h.tr.Sink()
	s.Thinking("main", "reasoning of the cancelled turn")
	h.drain()
	h.advance(time.Second)
	h.tr.Emit(&wire.Turn{S: "end"})
	h.drain()
	h.tr.Emit(&wire.Turn{S: "start"})
	s.Thinking("main", "reasoning of the next turn")
	h.drain()
	h.advance(time.Second)
	evs := h.decoded()
	streams, mores := ofKind(evs, "stream"), ofKind(evs, "more")
	if len(streams) != 2 || streams[0]["think"] != true || streams[1]["think"] != true {
		t.Fatalf("think streams: %v", streams)
	}
	ended := false
	for _, m := range mores {
		if m["mid"] == streams[0]["mid"] {
			ended = ended || m["end"] == true
			if func() bool { s, _ := m["text"].(string); return strings.Contains(s, "next turn") }() {
				t.Errorf("the next turn's reasoning joined the cancelled one: %v", m)
			}
		}
	}
	if !ended {
		t.Errorf("the cancelled turn's reasoning did not end: %v", mores)
	}
}

// A turn that ends while its reasoning is still in the sink queue: the end is applied after the queued reasoning, which it closes, and
// the next turn's reasoning opens a stream of its own.
func TestATurnEndIsOrderedAfterItsQueuedReasoning(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	s := h.tr.Sink()
	s.Thinking("main", "reasoning still queued")
	h.tr.Emit(&wire.Turn{S: "end"}) // before any drain
	h.tr.Emit(&wire.Turn{S: "start"})
	s.Thinking("main", "reasoning of the next turn")
	h.drain()
	h.advance(time.Second)
	evs := h.decoded()
	streams, mores := ofKind(evs, "stream"), ofKind(evs, "more")
	if len(streams) != 2 || streams[0]["think"] != true || streams[1]["think"] != true {
		t.Fatalf("think streams: %v", streams)
	}
	ended := false
	for _, m := range mores {
		if m["mid"] == streams[0]["mid"] {
			ended = ended || m["end"] == true
			if s, _ := m["text"].(string); strings.Contains(s, "next turn") {
				t.Errorf("the next turn's reasoning joined the ended one: %v", m)
			}
		}
	}
	if !ended {
		t.Errorf("the ended turn's reasoning stayed open: %v", mores)
	}
}

// A child's reasoning ends with a terminal state of its turn (an external agent cancelled before it answered); a running child's stays open.
func TestAChildsReasoningEndsWithItsTerminalState(t *testing.T) {
	for _, tc := range []struct {
		state string
		ends  bool
	}{{"cancelled", true}, {"failed", true}, {"idle", true}, {"running", false}} {
		h := newHarness(t, Config{Root: "/work", StartedAt: t0})
		b := newLog(t0)
		b.add(time.Second, "", "session.start", map[string]any{"model": "m1", "root": "/work"})
		h.feed(b.evs...)
		h.tr.NewSink("c1").Thinking("c1", "the child weighs it")
		h.drain()
		b.add(time.Second, "c1", "agent.state", map[string]any{"id": "c1", "state": tc.state, "turn": 1})
		h.feed(b.evs[1:]...)
		h.advance(time.Second)
		evs := h.decoded()
		streams := ofKind(evs, "stream")
		if len(streams) != 1 || streams[0]["think"] != true {
			t.Fatalf("%s: think streams: %v", tc.state, streams)
		}
		ended := false
		for _, m := range ofKind(evs, "more") {
			if m["mid"] == streams[0]["mid"] && m["end"] == true {
				ended = true
			}
		}
		if ended != tc.ends {
			t.Errorf("%s: the reasoning ended %v, want %v", tc.state, ended, tc.ends)
		}
	}
}

// A child's reasoning still queued when its terminal state arrives is applied first, and ends with the turn: it does not open a stream
// that stays open after the child stopped.
func TestAChildsQueuedReasoningEndsWithItsTerminalState(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	b := newLog(t0)
	b.add(time.Second, "", "session.start", map[string]any{"model": "m1", "root": "/work"})
	h.feed(b.evs...)
	h.tr.NewSink("c1").Thinking("c1", "the child weighs it") // queued: no drain before the state
	b.add(time.Second, "c1", "agent.state", map[string]any{"id": "c1", "state": "cancelled", "turn": 1})
	h.feed(b.evs[1:]...)
	h.drain()
	h.advance(time.Second)
	evs := h.decoded()
	streams := ofKind(evs, "stream")
	if len(streams) != 1 || streams[0]["think"] != true {
		t.Fatalf("think streams: %v", streams)
	}
	ended := false
	for _, m := range ofKind(evs, "more") {
		if m["mid"] == streams[0]["mid"] && m["end"] == true {
			ended = true
		}
	}
	if !ended {
		t.Error("the queued reasoning stayed open after the child's turn ended")
	}
}

// A call's start shows its row at once (running, with the call's id), and the call's end updates that row in place: a long call
// does not look like nothing is happening. A call without an id (or a followed log) has only its end row.
func TestToolCallShowsItsRowAtOnce(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	s := h.tr.Sink()
	cl := call("t1", "bash", map[string]any{"command": "go test ./..."})
	s.ToolStart("main", cl)
	h.drain()
	h.advance(50 * time.Millisecond)
	evs := h.decoded()
	rows := ofKind(evs, "tool")
	if len(rows) != 1 || rows[0]["running"] != true || rows[0]["tid"] != "t1" || rows[0]["name"] != "Bash" || rows[0]["arg"] != "go test ./..." {
		t.Fatalf("the start row: %v", rows)
	}
	if out := ofKind(evs, "refuse"); len(out) != 0 {
		t.Errorf("a start is not a refuse: %v", out)
	}
	s.ToolEnd("main", cl, &tools.Result{Text: "ok"}, time.Millisecond)
	h.drain()
	h.advance(time.Second)
	evs = h.decoded()
	rows = ofKindEnded(evs, "tool")
	if len(rows) != 1 || rows[0]["tid"] != "t1" || rows[0]["name"] != "Bash" || rows[0]["out"] != "ok" {
		t.Fatalf("the end row: %v", rows)
	}
}

// A provider that emits the last chunk of a thought as its own delta right after the thought closed does not start a second
// thought for the leftover punctuation: it joins the thought it ended on.
func TestTrailingPunctuationJoinsTheThoughtItLeft(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	s := h.tr.Sink()
	s.Thinking("main", "The user wants a list. ")
	s.Text("main", "Here it is.") // the boundary: the thought is held, not closed yet
	s.Thinking("main", ".")       // the leftover punctuation arrives right after
	h.drain()
	h.advance(time.Second)
	evs := h.decoded()
	streams := ofKind(evs, "stream")
	var think, mid any
	whole := ""
	for _, st := range streams {
		if st["think"] == true {
			if mid == nil {
				mid, think = st["mid"], st["text"].(string)
			} else if st["mid"] != mid {
				t.Fatalf("a second thought opened for the leftover punctuation: %v", streams)
			}
		}
	}
	for _, m := range ofKind(evs, "more") {
		if m["mid"] == mid {
			if txt, ok := m["text"].(string); ok {
				whole += txt
			}
		}
	}
	if mid == nil {
		t.Fatalf("no thought stream: %v", streams)
	}
	if got := think.(string) + whole; got != "The user wants a list. ." {
		t.Errorf("the thought: %q", got)
	}
}
