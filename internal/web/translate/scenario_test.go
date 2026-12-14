package translate

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tools"
	"github.com/anemos-labs/sleipnir/internal/tui/state/statetest"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// request and response are a main model request of an agent and its answer.
func request(req string) map[string]any {
	return map[string]any{"req": req, "kind": "main", "model": "m1", "prefix_key": "pk-shared-1", "sections": []map[string]any{
		{"name": "shared", "tokens": 1000, "hash": "h1"}, {"name": "role", "tokens": 200}, {"name": "notes", "tokens": 50}, {"name": "spine", "tokens": 30}},
		"breakpoints": []map[string]any{{"label": "shared", "ttl": int64(300 * time.Second)}}}
}

func response(req string, read int) map[string]any {
	return map[string]any{"req": req, "usage": map[string]any{"input_tokens": 500, "cache_read_tokens": read, "output_tokens": 100},
		"cost_usd": 0.01, "total_ms": 400, "stop": "end_turn"}
}

// fullScenario runs a hand-built session with child agents through a translator with every source: the log (the agent tree: children
// started, queued, running, finished, failed, merged and closed; an anomaly, a compaction, a checkpoint, the goal and its judge, a
// retry), the sink (streamed text of the main agent and of a child, a write shown as code, a refusal for want of anyone to answer, a
// notice) and the host (the person's message, a turn, a question and its answer, a steer, an interrupt).
func fullScenario(tb testing.TB) *harness {
	tb.Helper()
	h := newHarness(tb, Config{Root: "/work/shop", StartedAt: t0})
	tr := h.tr
	snk := tr.Sink()
	b := newLog(t0)
	step := func(dt time.Duration, agent, typ string, data any) {
		b.at = h.now() // the log's clock is the harness's
		h.feed(b.add(dt, agent, typ, data))
	}
	host := func(dt time.Duration, evs ...wire.Event) {
		h.set(h.now().Add(dt))
		tr.Emit(evs...)
	}
	sinkDo := func(dt time.Duration, fn func()) {
		h.set(h.now().Add(dt))
		fn()
		h.drain()
	}
	child := func(id, parent, work, model string, depth int, iso string) map[string]any {
		return map[string]any{"id": id, "parent": parent, "name": id, "work": work, "model": model, "depth": depth, "isolation": iso,
			"brief": "you build the " + id, "prompt": "Build the " + id + " and run its tests."}
	}

	host(100*time.Millisecond, &wire.Say{Who: "you", Text: "/goal Build the shop"}, &wire.Turn{S: "start"})
	step(10*time.Millisecond, "", "session.start", map[string]any{"model": "m1", "root": "/work/shop",
		"models": map[string]any{"m1": map[string]any{"source": "session", "input_per_m": 1.0, "output_per_m": 4.0, "cache_read_per_m": 0.1, "ttl_s": 300}}})
	step(10*time.Millisecond, "main", "user.input", map[string]any{"text": "Build the shop"})
	step(10*time.Millisecond, "", "goal.state", map[string]any{"goal": map[string]any{"Objective": "Build the shop", "Max": 20}})
	step(10*time.Millisecond, "main", "model.request", request("r1"))
	sinkDo(50*time.Millisecond, func() {
		snk.Text("main", "I'll have a child survey ")
		snk.Text("main", "the API")
	})
	h.advance(150 * time.Millisecond)
	sinkDo(10*time.Millisecond, func() { snk.Text("main", " and then split the build.") })
	sinkDo(10*time.Millisecond, func() { snk.Response("main", nil, 0) })
	step(10*time.Millisecond, "main", "model.response", response("r1", 0))
	step(10*time.Millisecond, "main", "tool.call", map[string]any{"id": "p1", "name": "plan", "input": map[string]any{"items": []map[string]any{
		{"step": "Survey the API", "status": "done"}, {"step": "Build the catalogue", "status": "doing"}, {"step": "Review"}}}})
	step(5*time.Millisecond, "main", "tool.result", map[string]any{"id": "p1", "name": "plan", "error": false})
	spawnCall := core.Block{Kind: core.BlockToolUse, ToolID: "a1", ToolName: "agent", Input: json.RawMessage(`{"action":"spawn","name":"catalogue","work":"code","prompt":"Build the catalogue."}`)}
	sinkDo(10*time.Millisecond, func() { snk.ToolStart("main", spawnCall) })
	step(5*time.Millisecond, "catalogue", "agent.spawn", child("catalogue", "main", "code", "m1", 1, "worktree"))
	step(5*time.Millisecond, "catalogue", "agent.state", map[string]any{"id": "catalogue", "state": "queued"})
	sinkDo(5*time.Millisecond, func() {
		snk.ToolEnd("main", spawnCall, &tools.Result{Text: "Started catalogue (code work on m1, in a worktree of its own).", Meta: map[string]any{"id": "catalogue"}}, 5*time.Millisecond)
	})
	step(10*time.Millisecond, "review", "agent.spawn", child("review", "main", "review", "m1", 1, "readonly"))
	step(10*time.Millisecond, "catalogue", "agent.worktree", map[string]any{"id": "catalogue", "dir": "/state/worktrees/s1/catalogue", "base": "eb50679c"})
	step(10*time.Millisecond, "catalogue", "agent.state", map[string]any{"id": "catalogue", "state": "running", "turn": 1})
	step(10*time.Millisecond, "review", "agent.state", map[string]any{"id": "review", "state": "running", "turn": 1})
	step(10*time.Millisecond, "catalogue", "model.request", request("r2"))
	sinkDo(20*time.Millisecond, func() { snk.Text("catalogue", "Total() keeps cents as int64. ") })
	step(10*time.Millisecond, "catalogue", "model.response", map[string]any{"req": "r2", "usage": map[string]any{"input_tokens": 300, "cache_read_tokens": 1500,
		"output_tokens": 80}, "cost_usd": 0.002, "total_ms": 300, "stop": "tool_use"})
	write := core.Block{Kind: core.BlockToolUse, ToolID: "w1", ToolName: "write", Input: json.RawMessage(`{"path":"/work/shop/api/catalog/items.go","content":"package catalog\n\nconst Size = 12\n"}`)}
	sinkDo(10*time.Millisecond, func() { snk.ToolStart("catalogue", write) })
	step(5*time.Millisecond, "catalogue", "tool.call", map[string]any{"id": "w1", "name": "write", "input": map[string]any{"path": "api/catalog/items.go"}})
	sinkDo(30*time.Millisecond, func() {
		snk.ToolEnd("catalogue", write, &tools.Result{Text: "Created api/catalog/items.go (3 lines, 34 bytes)", Meta: map[string]any{"path": "api/catalog/items.go", "created": true, "bytes": 34}}, 30*time.Millisecond)
	})
	step(5*time.Millisecond, "catalogue", "tool.result", map[string]any{"id": "w1", "name": "write", "error": false})
	step(10*time.Millisecond, "catalogue", "cache.anomaly", map[string]any{"kind": "low_hit", "expected_read": 4500, "actual_read": 0, "req": "r2"})
	step(10*time.Millisecond, "catalogue", "compact.plan", map[string]any{"decision": "start", "mode": "fork", "reason": "prompt near context window", "warm": false, "hit_worth": false})
	step(10*time.Millisecond, "catalogue", "compact.commit", map[string]any{"snap_tokens": 1400, "spine_added": 125, "retained_tokens": 500, "step": "write the list endpoint", "summary": "Read the catalogue handlers and wrote the list endpoint; its test passes. Next: paging."})
	step(10*time.Millisecond, "", "checkpoint", map[string]any{"id": "cp_0007", "label": "turn 1: build the shop", "files": []string{}, "agents": []string{}, "time": h.now().Format(time.RFC3339Nano)})
	step(2*time.Second, "", "checkpoint", map[string]any{"id": "cp_0007", "label": "turn 1: build the shop", "files": []string{"api/catalog/items.go"}, "agents": []string{"catalogue"}, "time": h.now().Format(time.RFC3339Nano), "added": 3, "removed": 1})
	step(10*time.Millisecond, "review", "model.request", map[string]any{"req": "r3", "kind": "main", "model": "x-unpriced"})
	step(10*time.Millisecond, "review", "model.response", map[string]any{"req": "r3", "model": "x-unpriced", "usage": map[string]any{"input_tokens": 100, "cache_read_tokens": 900, "output_tokens": 10}, "total_ms": 100, "stop": "end_turn"})
	step(10*time.Millisecond, "", "governor", map[string]any{"action": "rate-limited", "rate_per_min": 30, "pause_ms": 1000, "inflight": 3, "queued": 2})
	// the question of review, its answer, and a refusal for want of anyone to answer
	h.set(h.now().Add(10 * time.Millisecond))
	tr.Question(wire.Question{ID: "q_aaaaaaaaaaaaaaaaaaaaaaaaaa", Agent: "review", Cmd: "npm install --save-dev vitest", Cwd: "web/", Why: "installs a package", What: "this command", Kind: "command", Tool: "bash"})
	h.set(h.now().Add(500 * time.Millisecond))
	tr.Answered(wire.Answer{QID: "q_aaaaaaaaaaaaaaaaaaaaaaaaaa", Choice: 3, Note: "use what is there", By: "you"})
	host(10*time.Millisecond, &wire.Steer{To: "review", Text: "use what is there", Quiet: true})
	bash := core.Block{Kind: core.BlockToolUse, ToolID: "b1", ToolName: "bash", Input: json.RawMessage(`{"command":"npm run lint"}`)}
	sinkDo(10*time.Millisecond, func() {
		snk.ToolStart("review", bash)
		snk.ToolEnd("review", bash, &tools.Result{Text: "approval required: npm run lint" + perm.NoOneToAsk, IsError: true, Meta: map[string]any{"error_kind": "permission"}}, 5*time.Millisecond)
		snk.Notice("review", "warn", "the response reached the output limit")
	})
	// the children end: one finishes and is merged, one fails; a grandchild is started and cancelled; then they are closed
	step(10*time.Millisecond, "catalogue", "agent.state", map[string]any{"id": "catalogue", "state": "idle", "turn": 1, "stop": "end_turn",
		"report": "catalogue built; go test ./api/catalog passed", "cost_usd": 0.002})
	step(10*time.Millisecond, "catalogue", "agent.merge", map[string]any{"id": "catalogue", "applied": []string{"api/catalog/items.go"}, "conflicts": []string{}, "into": "main"})
	step(10*time.Millisecond, "tests", "agent.spawn", child("tests", "review", "test", "m1", 2, "shared"))
	step(10*time.Millisecond, "tests", "agent.state", map[string]any{"id": "tests", "state": "cancelled", "turn": 0, "stop": "cancelled"})
	step(10*time.Millisecond, "review", "agent.state", map[string]any{"id": "review", "state": "failed", "turn": 1, "error": "the review could not read the cart"})
	step(10*time.Millisecond, "catalogue", "agent.state", map[string]any{"id": "catalogue", "state": "closed"})
	step(10*time.Millisecond, "main", "model.error", map[string]any{"req": "r9", "kind": "rate_limit", "status": 429, "attempt": 1, "delay_ms": 2000})
	// the judge, the end of the turn, an interrupt
	step(10*time.Millisecond, "", "goal.judge", map[string]any{"verdict": "continue", "reason": "the cart is unfinished", "left": []string{"the cart"}})
	host(10*time.Millisecond, &wire.Final{}, &wire.Turn{S: "end"})
	host(10*time.Millisecond, &wire.Interrupt{ID: "turn"})
	h.advance(6 * time.Second)
	return h
}

// everyKindCorpus is the events of the full scenario, of the recorded demo sessions and of an agent whose requests carry marks,
// decoded.
func everyKindCorpus(tb testing.TB) []map[string]any {
	tb.Helper()
	out := fullScenario(tb).decoded()
	loop := newHarness(tb, Config{Root: "/work", StartedAt: t0})
	loop.feed(newLog(t0).add(time.Second, "", "goal.state", map[string]any{"goal": map[string]any{"Objective": "Improve search", "Loop": true}}))
	out = append(out, loop.decoded()...)
	out = append(out, translateLog(tb, shopEvents(tb), "/work/shop", false).decoded()...)
	out = append(out, translateLog(tb, shopEvents(tb), "/work/shop", true).decoded()...)
	out = append(out, translateLog(tb, statetest.DemoEvents(), "/work/handbook", true).decoded()...)
	marked, _ := marksLog()
	out = append(out, translateLog(tb, marked, "/work", true).decoded()...)
	long, _, _ := longJournal()
	out = append(out, decodeAll(tb, long.keyframe())...) // a keyframe's own kinds: the tally
	return out
}

// The full scenario keeps the journal's invariants and produces each source's events.
func TestFullScenario(t *testing.T) {
	h := fullScenario(t)
	raws := h.raws()
	checkStream(t, raws)
	golden(t, "scenario.ui.jsonl", lines(raws))
}
