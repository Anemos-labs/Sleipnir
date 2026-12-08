package translate

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// doings are the doing lines of an agent's state events, in order, a line that the next event says again counted once.
func doings(evs []map[string]any, id string) []string {
	var out []string
	for _, e := range ofKind(evs, "state") {
		if d := e["doing"].(string); e["id"] == id && (len(out) == 0 || out[len(out)-1] != d) {
			out = append(out, d)
		}
	}
	return out
}

// compactionLog starts a session (in an older release's log shape) whose agent be-1 has a model request in flight, and returns the harness and its log.
func compactionLog(t *testing.T) (*harness, *logBuilder) {
	t.Helper()
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	b := newLog(t0)
	h.feed(b.add(time.Second, "", "session.start", map[string]any{"model": "m1", "swarm": true, "root": "/work"}))
	h.feed(b.add(time.Second, "main", "agent.spawn", map[string]any{"id": "main", "role": "manager", "model": "m1"}))
	h.feed(b.add(time.Second, "main", "agent.spawn", map[string]any{"id": "be-1", "role": "backend", "task": "T1", "model": "m1"}))
	h.feed(b.add(time.Second, "be-1", "model.request", request("r1")))
	h.advance(time.Second)
	return h, b
}

// From the planner's decision to the commit (and while the compactor's patch is made) the agent's state says it folds its thread, in
// the terminal's words; the state goes back when the compaction is committed or rejected, and a patch that was unusable but is folded
// mechanically instead is still a compaction at work.
func TestAnAgentThatCompactsSaysSo(t *testing.T) {
	h, b := compactionLog(t)
	step := func(typ string, data map[string]any) {
		h.feed(b.add(time.Second, "be-1", typ, data))
		h.advance(time.Second)
	}
	want := []string{"thinking"}
	check := func(what string) {
		t.Helper()
		if got := doings(h.decoded(), "be-1"); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("%s: the doing lines are %q, want %q", what, got, want)
		}
	}
	check("before the plan")
	step("compact.plan", map[string]any{"decision": "commit?", "yes": false, "warm": true})
	check("a plan that only asks whether to commit")
	step("compact.plan", map[string]any{"decision": "start", "mode": "fork", "warm": true, "reason": "thread over its limit"})
	want = append(want, "folds its thread")
	check("after the decision to start")
	step("compact.patch", map[string]any{"stage": "request", "reason": "thread over its limit", "thread_from": 1, "thread_to": 7})
	check("while the patch is made")
	step("compact.reject", map[string]any{"stage": "model_patch", "reason": "the patch was unusable", "fallback": "mechanical"})
	check("after a patch that was unusable and is folded mechanically")
	step("compact.commit", map[string]any{"reason": "thread over its limit", "snap_tokens": 9000, "spine_added": 300, "retained_tokens": 700})
	want = append(want, "thinking")
	check("after the commit")
	step("compact.plan", map[string]any{"decision": "start", "mode": "fork", "warm": false})
	want = append(want, "folds its thread")
	check("a second decision")
	step("compact.reject", map[string]any{"stage": "stale", "reason": "the thread moved"})
	want = append(want, "thinking")
	check("after a rejection")
	// an agent that runs a tool shows the tool, as the terminal does
	step("compact.plan", map[string]any{"decision": "start", "mode": "fork", "warm": false})
	want = append(want, "folds its thread")
	step("tool.call", map[string]any{"id": "c1", "name": "bash", "input": map[string]any{"command": "go test ./..."}})
	want = append(want, "Bash go test ./...")
	check("a tool call during the compaction")
}

// The page's row of a compaction says whether the cache was warm or cold when the planner decided on it, as the terminal's does, and how
// the thread was folded (fork, mask or emergency); a compaction with no plan before it (an emergency compaction, or one a person asked
// for) has no moment, since nobody chose one and the log does not tell its price, and says only how it was made.
func TestACompactionSaysWhetherTheCacheWasWarm(t *testing.T) {
	h, b := compactionLog(t)
	step := func(typ string, data map[string]any) {
		h.feed(b.add(time.Second, "be-1", typ, data))
	}
	commit := func(reason string) {
		step("compact.commit", map[string]any{"reason": reason, "snap_tokens": 9000, "spine_added": 300, "retained_tokens": 700})
	}
	step("compact.plan", map[string]any{"decision": "start", "mode": "fork", "warm": false})
	commit("thread over its limit")
	step("compact.plan", map[string]any{"decision": "start", "mode": "fork", "warm": true})
	commit("thread over its limit")
	commit("emergency: the prompt would not fit")
	step("compact.plan", map[string]any{"decision": "start", "mode": "mask", "warm": false})
	commit("mask: bulky results")
	commit("mask: bulky results, asked for by a person")
	commit("a person asked for it")
	step("compact.plan", map[string]any{"decision": "commit?", "yes": true}) // a plan that does not say whether the cache was warm
	commit("thread over its limit")
	var moments, modes []any
	for _, e := range ofKind(h.decoded(), "compact") {
		if e["from"] != 9000.0 || e["to"] != 1000.0 || e["pct"] != -89.0 {
			t.Errorf("the compaction: %v", e)
		}
		moments, modes = append(moments, e["moment"]), append(modes, e["mode"])
	}
	if len(moments) != 7 || moments[0] != "cold" || moments[1] != "warm" || moments[2] != nil || moments[3] != "cold" || moments[4] != nil || moments[5] != nil || moments[6] != nil {
		t.Fatalf("the moments of the seven compactions: %v", moments)
	}
	if want := []any{"fork", "fork", "emergency", "mask", "mask", "fork", "fork"}; !reflect.DeepEqual(modes, want) {
		t.Fatalf("the modes of the seven compactions: %v, want %v", modes, want)
	}
}

// The page's row of a compaction says when the previous request's cache hit was too small for the free rewrite to be worth a note:
// the field is false on that compaction only, and absent elsewhere (a plan predating the evidence, or a warm moment).
func TestACompactionSaysWhenTheRewriteWasTooSmallToMatter(t *testing.T) {
	h, b := compactionLog(t)
	step := func(typ string, data map[string]any) {
		h.feed(b.add(time.Second, "be-1", typ, data))
	}
	commit := func() {
		step("compact.commit", map[string]any{"reason": "thread over its limit", "snap_tokens": 9000, "spine_added": 300, "retained_tokens": 700})
	}
	step("compact.plan", map[string]any{"decision": "start", "mode": "fork", "warm": false, "hit_worth": false})
	commit()
	step("compact.plan", map[string]any{"decision": "start", "mode": "fork", "warm": false}) // a plan predating the evidence
	commit()
	step("compact.plan", map[string]any{"decision": "start", "mode": "fork", "warm": true})
	commit()
	var worth []any
	for _, e := range ofKind(h.decoded(), "compact") {
		worth = append(worth, e["hit_worth"])
	}
	if want := []any{false, nil, nil}; !reflect.DeepEqual(worth, want) {
		t.Fatalf("hit_worth of the three compactions: %v, want %v", worth, want)
	}
}

// The page's row of a compaction says when the compactor's patch could not be used and the harness folded the thread itself, as the
// terminal's chat does.
func TestACompactionSaysWhenTheHarnessFoldedIt(t *testing.T) {
	h, b := compactionLog(t)
	commit := func(fallback bool) {
		h.feed(b.add(time.Second, "be-1", "compact.commit", map[string]any{"reason": "thread over its limit", "snap_tokens": 9000, "spine_added": 300, "retained_tokens": 700, "fallback": fallback}))
	}
	h.feed(b.add(time.Second, "be-1", "compact.plan", map[string]any{"decision": "start", "mode": "fork", "warm": false}))
	commit(true)
	commit(false)
	h.feed(b.add(time.Second, "be-1", "compact.commit", map[string]any{"reason": "emergency: the prompt would not fit", "snap_tokens": 9000, "spine_added": 300, "retained_tokens": 700, "fallback": true}))
	var got []any
	for _, e := range ofKind(h.decoded(), "compact") {
		got = append(got, e["fallback"])
	}
	// the safety net folds without a compactor: no patch of its could fail
	if want := []any{true, nil, nil}; !reflect.DeepEqual(got, want) {
		t.Fatalf("fallback of the two compactions: %v, want %v", got, want)
	}
}
