package state

import (
	"encoding/json"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
)

// goal.state (keys without JSON tags) and goal.judge make the Goal: active, paused, met, cleared, with the judge's latest verdict
// kept while the objective stays the same.
func TestGoalStateAndJudge(t *testing.T) {
	b := newB()
	st := fold(t, b.Emit("", TypeGoalState, map[string]any{"goal": map[string]any{"Objective": "Build the shop", "Max": 20}}))
	if g := st.Goal(); g == nil || g.State() != "active" || g.Max != 20 {
		t.Fatalf("goal: %s", js(g))
	}
	apply(t, st, b.Emit("", TypeGoalJudge, map[string]any{"verdict": "continue", "reason": "T4 unfinished", "left": []string{"T4 merged", "go test passes"}}))
	apply(t, st, b.Emit("", TypeGoalState, map[string]any{"goal": map[string]any{"Objective": "Build the shop", "Max": 20, "Turns": 1, "Paused": "you interrupted it"}}))
	g := st.Goal()
	if g.State() != "paused" || g.Turns != 1 || g.Verdict != "continue" || !reflect.DeepEqual(g.Left, []string{"T4 merged", "go test passes"}) {
		t.Fatalf("goal after a judge and a pause: %s", js(g))
	}
	apply(t, st, b.Emit("", TypeGoalState, map[string]any{"goal": map[string]any{"Objective": "Build the shop", "Done": true}}))
	if st.Goal().State() != "met" {
		t.Fatalf("goal: %s", js(st.Goal()))
	}
	apply(t, st, b.Emit("", TypeGoalState, map[string]any{"goal": nil}))
	if g := st.Goal(); g.State() != "cleared" || g.Objective != "Build the shop" {
		t.Fatalf("goal after null: %s", js(g))
	}
	left := make([]string, 12)
	for i := range left {
		left[i] = "x"
	}
	apply(t, st, b.Emit("", TypeGoalJudge, map[string]any{"verdict": "blocked", "reason": "needs a key", "left": left}))
	if g := st.Goal(); len(g.Left) != 8 || g.Verdict != "blocked" {
		t.Fatalf("left is not bounded: %s", js(g))
	}
	if s := st.Stats(); s.Unknown != 0 {
		t.Fatalf("unknown: %v", s.UnknownTypes)
	}
}

// A checkpoint event creates the checkpoint and updates it in place as its files change; a restore is counted on it.
func TestCheckpointEvents(t *testing.T) {
	b := newB()
	st := fold(t,
		b.Emit("", TypeCheckpoint, map[string]any{"id": "cp_0007", "label": "turn 3", "files": []string{}, "agents": []string{}}),
		b.Emit("", TypeCheckpoint, map[string]any{"id": "cp_0007", "label": "turn 3", "files": []string{"a.go", "b.go"}, "agents": []string{"be-1"}}),
		b.Emit("", TypeCheckpoint, map[string]any{"id": "cp_0008", "label": "turn 4", "files": []string{"c.go"}, "safety": true}),
		b.Emit("", TypeCheckpointRestore, map[string]any{"id": "cp_0007", "files": []string{"a.go"}}),
		b.Emit("", TypeCheckpoint, map[string]any{"label": "no id"}),
	)
	cs := st.Snapshot().Checkpoints
	if len(cs) != 2 || cs[0].Files != 2 || cs[0].Restored != 1 || !reflect.DeepEqual(cs[0].Agents, []string{"be-1"}) || !cs[1].Safety {
		t.Fatalf("checkpoints: %s", js(cs))
	}
	if s := st.Stats(); s.Bad != 1 || s.Unknown != 0 {
		t.Fatalf("stats: %+v", s)
	}
}

// OnStatus is told once per change of an agent's status, in order, after the lock is released (a callback may read the State);
// OnChange names what each event touched.
func TestOnStatusOncePerChange(t *testing.T) {
	b := newB()
	st := New()
	type change struct {
		agent    string
		from, to Status
	}
	var got []change
	var touched [][]string
	st.OnStatus(func(agent string, from, to Status, at time.Time) {
		_ = st.Stats() // the lock is not held
		got = append(got, change{agent, from, to})
	})
	st.OnChange(func(agents []string) {
		touched = append(touched, append([]string(nil), agents...))
	})
	apply(t, st,
		b.Spawn("be-1", "main", "code"),
		b.Request("be-1", "r1", "m", "pk"),
		b.Call("be-1", "c1", "bash", map[string]any{"command": "go test ./..."}),
		b.Call("be-1", "c2", "bash", map[string]any{"command": "go vet ./..."}),
		b.Result("be-1", "c2", "bash", false, 5),
		b.Result("be-1", "c1", "bash", false, 5),
		b.Emit("", "notice", map[string]any{"msg": "nothing about an agent"}),
	)
	want := []change{{"be-1", "", StatusStarting}, {"be-1", StatusStarting, StatusThinking}, {"be-1", StatusThinking, StatusTool}, {"be-1", StatusTool, StatusThinking}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("status changes:\n got %v\nwant %v", got, want)
	}
	if len(touched) != 6 || touched[0][0] != "be-1" {
		t.Fatalf("touched: %v", touched)
	}
	st.ApplyAll([]events.Event{b.TreeState("be-1", "idle", 1, "", 0, "")})
	if last := got[len(got)-1]; last.to != StatusIdle {
		t.Fatalf("ApplyAll did not report: %v", got)
	}
}

// The callbacks are safe with concurrent appliers and readers.
func TestCallbacksUnderConcurrency(t *testing.T) {
	st := New()
	var mu sync.Mutex
	n := 0
	st.OnChange(func(agents []string) {
		mu.Lock()
		n++
		mu.Unlock()
	})
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			b := newB()
			for i := 0; i < 200; i++ {
				e := b.Spawn("be-"+string(rune('1'+g)), "main", "code")
				e.Seq = 0
				st.Apply(e)
				_ = st.Snapshot()
			}
		}(g)
	}
	wg.Wait()
	if n != 800 {
		t.Fatalf("%d notes for 800 events", n)
	}
}

// LayerSplit splits a prompt as the stack bar does: G0 is the estimate bounded by what the request did not size, G5 the rest of it
// plus any section of another name, so that the six add up to the prompt.
func TestLayerSplit(t *testing.T) {
	sec := func(name string, tok int) Section { return Section{Name: name, Tokens: tok} }
	for _, tc := range []struct {
		name string
		stk  Stack
		g0   int
		want [6]int
	}{
		{"nothing sent", Stack{}, 4000, [6]int{}},
		{"every layer", Stack{Sections: []Section{sec("spine", 30), sec("shared", 1000), sec("notes", 50), sec("role", 200)}, Unsectioned: 5000}, 4112, [6]int{4112, 1000, 200, 50, 30, 888}},
		{"estimate over the rest", Stack{Sections: []Section{sec("shared", 10)}, Unsectioned: 300}, 4112, [6]int{300, 10, 0, 0, 0, 0}},
		{"no estimate", Stack{Sections: []Section{sec("role", 10)}, Unsectioned: 300}, 0, [6]int{0, 0, 10, 0, 0, 300}},
		{"negative estimate", Stack{Unsectioned: 300}, -5, [6]int{0, 0, 0, 0, 0, 300}},
		{"another section", Stack{Sections: []Section{sec("extra", 7)}, Unsectioned: 10}, 4, [6]int{4, 0, 0, 0, 0, 13}},
	} {
		if got := LayerSplit(Agent{Stack: tc.stk}, tc.g0); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// ToolSummary is the summary the State keeps for a call, so that a follower that shows a tool's start before the log has it shows
// the same line.
func TestToolSummaryMatchesTheFold(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input map[string]any
	}{
		{"bash", map[string]any{"command": "go test ./..."}},
		{"read", map[string]any{"path": "api/x.go"}},
		{"grep", map[string]any{"pattern": "TODO", "path": "api"}},
		{"agent", map[string]any{"action": "send", "id": "fe-1", "prompt": "hello\nthere"}},
		{"agent", map[string]any{"action": "wait", "ids": []string{"fe-1", "be-2"}}},
		{"custom_tool", map[string]any{"query": "q"}},
	} {
		b := newB()
		st := fold(t, b.Spawn("be-1", "main", "code"), b.Call("be-1", "c1", tc.name, tc.input))
		raw, _ := json.Marshal(tc.input)
		a, _ := st.AgentLite("be-1")
		if got := ToolSummary(tc.name, raw); got != a.ToolSummary || got == "" {
			t.Errorf("%s: ToolSummary %q, the fold %q", tc.name, got, a.ToolSummary)
		}
	}
	if ToolStatus("write") != StatusEditing || ToolStatus("agent") != StatusTool || ToolStatus("bash") != StatusTool {
		t.Fatal("ToolStatus")
	}
	if ToolStatusOf("agent", json.RawMessage(`{"action":"wait"}`)) != StatusWaiting || ToolStatusOf("agent", json.RawMessage(`{"action":"spawn"}`)) != StatusTool ||
		ToolStatusOf("edit", nil) != StatusEditing {
		t.Fatal("ToolStatusOf")
	}
}

// A response at a price nobody knows is counted per agent as unpriced cache reads.
func TestUnpricedReadsPerAgent(t *testing.T) {
	b := newB()
	st := fold(t, b.Spawn("be-1", "main", "code"), b.Request("be-1", "r1", "no-such-model-xyz", "pk"),
		b.Response("be-1", "r1", "no-such-model-xyz", 10, 900, 0, 5, 0))
	a, _ := st.AgentLite("be-1")
	if a.UnpricedReadTokens != 900 || a.SavedUSD != 0 {
		t.Fatalf("unpriced %d saved %v", a.UnpricedReadTokens, a.SavedUSD)
	}
}

// A recovered panic of an agent's output sink is a line of the feed that says so, names the agent and shows the panic.
func TestSinkPanicLineSaysWhatHappened(t *testing.T) {
	b := newB()
	st := fold(t, b.Emit("harness", "sink.panic", map[string]any{"agent": "be-1", "panic": "index out of range [3] with length 2"}))
	feed := st.Snapshot().Feed
	if len(feed) != 1 || feed[0].Kind != FeedError || feed[0].Agent != "be-1" ||
		feed[0].Text != "a panic in be-1's output sink was recovered" || feed[0].Detail != "index out of range [3] with length 2" {
		t.Fatalf("feed: %s", js(feed))
	}
}

// FeedSince gives the lines an event wrote and the total to ask from next; the lines the ring overwrote are not given, and a total
// above the feed's (the State was reset) counts from the start.
func TestFeedSinceGivesWhatEachEventWrote(t *testing.T) {
	b := newB()
	st := New()
	lines, total := st.FeedSince(0)
	if len(lines) != 0 || total != 0 {
		t.Fatalf("an empty feed gave %d lines, total %d", len(lines), total)
	}
	apply(t, st, b.Emit("main", "notice", map[string]any{"level": "warn", "msg": "be-1 finished"}))
	lines, total = st.FeedSince(total)
	if len(lines) != 1 || total != 1 || lines[0].Text != "be-1 finished" {
		t.Fatalf("after a notice: %s, total %d", js(lines), total)
	}
	apply(t, st, b.Spawn("be-1", "main", "code"), b.TreeState("be-1", "closed", 0, "", 0, ""))
	lines, total = st.FeedSince(total)
	if len(lines) != 2 || total != 3 || lines[0].Text != "started be-1 (code, m)" || lines[1].Text != "be-1 was closed" {
		t.Fatalf("after two more: %s, total %d", js(lines), total)
	}
	if lines, _ = st.FeedSince(total); len(lines) != 0 {
		t.Fatalf("nothing happened and %d lines came", len(lines))
	}
	for i := 0; i < FeedCap+10; i++ {
		apply(t, st, b.Emit("main", "notice", map[string]any{"level": "warn", "msg": "n"}))
	}
	lines, total2 := st.FeedSince(total)
	if len(lines) != FeedCap || total2 != total+FeedCap+10 {
		t.Fatalf("after %d lines the ring holds %d of them; total %d", FeedCap+10, len(lines), total2)
	}
	st.Reset()
	apply(t, st, b.Emit("main", "notice", map[string]any{"level": "warn", "msg": "n"}))
	if lines, total = st.FeedSince(total2); len(lines) != 1 || total != 1 {
		t.Fatalf("after a reset: %d lines, total %d", len(lines), total)
	}
}

// LastCompaction is the agent's newest commit, with the moment the planner decided at.
func TestLastCompactionKeepsTheMoment(t *testing.T) {
	b := newB()
	st := New()
	if _, ok := st.LastCompaction("be-1"); ok {
		t.Fatal("a compaction of an agent nobody has heard of")
	}
	apply(t, st, b.Spawn("be-1", "main", "code"))
	if _, ok := st.LastCompaction("be-1"); ok {
		t.Fatal("a compaction before any commit")
	}
	apply(t, st,
		b.Emit("be-1", events.TypeCompactPlan, map[string]any{"decision": "start", "mode": "fork", "warm": false}),
		b.Emit("be-1", events.TypeCompactCommit, map[string]any{"reason": "thread over its limit", "snap_tokens": 9000, "spine_added": 300, "retained_tokens": 700}),
		b.Emit("be-1", events.TypeCompactPlan, map[string]any{"decision": "start", "mode": "fork", "warm": true}),
		b.Emit("be-1", events.TypeCompactCommit, map[string]any{"reason": "thread over its limit", "snap_tokens": 8000, "spine_added": 200, "retained_tokens": 600}),
	)
	c, ok := st.LastCompaction("be-1")
	if !ok || c.Moment != "warm" || c.Before != 8000 || c.After != 800 {
		t.Fatalf("the newest compaction: %s", js(c))
	}
}
