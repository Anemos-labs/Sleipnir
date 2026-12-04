package state

import (
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/tui/state/statetest"
)

// handBuiltSession is a small session with a tree of agents, written by hand, second by second, that touches every part of the
// State: the main agent and three children (one of which starts a child of its own) on shared prefixes, a tool of every status, a
// wait for the children, a cache anomaly and a compaction at a cold moment, an epoch, a stuck child, a rate limit, worktrees and
// merges (one clean, one with a conflict), permission questions (answered, refused by policy, cancelled with the run), a child
// that fails, a child that is closed, and the end of the session. Every time in it is written down, so a test can say what it
// expects at each of them.
func handBuiltSession() []events.Event {
	b := statetest.NewBuilder()
	S := statetest.Epoch
	at := func(d time.Duration) *statetest.Builder { return b.At(S.Add(d)) }
	e := func(agent, typ string, data any) { b.Emit(agent, typ, data) }
	msec := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	secs := func(n int) time.Duration { return time.Duration(n) * time.Second }

	e("", events.TypeLogOpen, map[string]any{"schema": 1})
	at(msec(5)).Emit("", events.TypeSessionStart, startPayload(nil))
	at(msec(20)).Emit("main", events.TypeUserInput, map[string]any{"text": "add pagination to every list endpoint"})

	// The main agent plans: one request on a cold prefix (written, not read), then it starts three children and waits for them.
	secM := []statetest.Sec{{Name: "shared", Tokens: 120}, {Name: "role", Tokens: 60, BP: true}, {Name: "notes", Tokens: 20}}
	at(msec(30)).Request("main", "main.1", "m", "prefix-main-0001", secM...)
	at(msec(1500)).Emit("main", events.TypeModelResponse, withTotal(statetest.ResponsePayload("main.1", "m", 400, 0, 4600, 80, 0.0123), 1400))
	for i, c := range []struct{ id, work, prompt string }{{"orders-1", "code", "orders endpoint"}, {"table-2", "code", "orders table"}, {"survey-3", "research", "survey the api"}} {
		at(msec(1600+10*i)).Call("main", "ms"+c.id, "agent", map[string]any{"action": "spawn", "work": c.work, "name": c.id, "prompt": c.prompt})
		at(msec(1605+10*i)).Spawn(c.id, "main", c.work)
		at(msec(1608+10*i)).Result("main", "ms"+c.id, "agent", false, 8)
	}
	at(secs(2)).Emit("orders-1", TypeAgentWorktree, map[string]any{"id": "orders-1", "dir": "/cache/w/orders-1", "base": "abc123"})
	at(secs(2)+msec(1)).Emit("table-2", TypeAgentWorktree, map[string]any{"id": "table-2", "dir": "/cache/w/table-2", "base": "abc123"})
	for i, id := range []string{"orders-1", "table-2", "survey-3"} {
		at(secs(2)+msec(10+i)).TreeState(id, "running", 1, "", 0, "")
	}
	at(secs(2)+msec(100)).Call("main", "mw", "agent", map[string]any{"action": "wait", "timeout_sec": 90})

	// The children ride the shared prefix: their first requests read what the main agent wrote.
	shared := statetest.Sec{Name: "shared", Tokens: 120}
	for i, w := range []struct{ id, prefix, role string }{{"orders-1", "prefix-or-0002", "code"}, {"table-2", "prefix-ta-0003", "code"}, {"survey-3", "prefix-su-0004", "research"}} {
		at(secs(3)+msec(50*i)).Request(w.id, w.id+".1", "m", w.prefix, shared, statetest.Sec{Name: "role", Tokens: 70 + 5*i, BP: true, Hash: "role-" + w.role})
		at(secs(4)+msec(400*i)).Emit(w.id, events.TypeModelResponse, withTotal(statetest.ResponsePayload(w.id+".1", "m", 300+10*i, 4400, 0, 40, 0.004), 900))
	}
	// orders-1 edits a file and starts a child of its own; table-2 runs a command; survey-3 gets stuck on a tool that does not exist.
	at(secs(5)).Call("orders-1", "b1", "edit", map[string]any{"path": "/work/proj/orders/list.go"})
	at(secs(5)+msec(300)).Result("orders-1", "b1", "edit", false, 295)
	at(secs(5)+msec(310)).Call("orders-1", "b2", "agent", map[string]any{"action": "spawn", "work": "test", "name": "orders-tests", "prompt": "cover paging"})
	at(secs(5)+msec(320)).Spawn("orders-tests-4", "orders-1", "test")
	at(secs(5)+msec(330)).Result("orders-1", "b2", "agent", false, 20)
	at(secs(5)+msec(340)).TreeState("orders-tests-4", "running", 1, "", 0, "")
	at(secs(5)).Call("table-2", "f1", "bash", map[string]any{"command": "npm test -- orders"})
	for i := 0; i < 4; i++ {
		id := "s" + string(rune('a'+i))
		at(secs(5)+msec(100*i)).Call("survey-3", id, "nosuch", map[string]any{})
		at(secs(5)+msec(100*i+20)).Result("survey-3", id, "nosuch", true, 20)
	}
	at(secs(5)+msec(450)).Emit("survey-3", events.TypeAgentStuck, map[string]any{"phase": "nudge", "note": "[harness] nosuch has now failed the same way 4 times"})
	at(secs(6)+msec(500)).Result("table-2", "f1", "bash", false, 1500)
	at(secs(7)).Request("orders-tests-4", "orders-tests-4.1", "m", "prefix-ot-0005", shared, statetest.Sec{Name: "role", Tokens: 66, BP: true, Hash: "role-test"})
	at(secs(8)).Emit("orders-tests-4", events.TypeModelResponse, withTotal(statetest.ResponsePayload("orders-tests-4.1", "m", 280, 4400, 0, 50, 0.003), 800))
	at(secs(9)).TreeState("orders-tests-4", "idle", 1, "Paging covered: 6 tests pass.", 0.003, "")
	at(secs(9)+msec(5)).Emit("orders-tests-4", TypeAgentMerge, map[string]any{"id": "orders-tests-4", "applied": []string{"orders/list_test.go"}, "conflicts": []string(nil), "into": "orders-1"})

	// orders-1's second request misses the cache: the harness says which layer diverged; a compaction follows at a cold moment.
	at(secs(10)).Request("orders-1", "orders-1.2", "m", "prefix-or-0002", shared, statetest.Sec{Name: "role", Tokens: 70, BP: true, Hash: "role-code"})
	at(secs(10)+msec(10)).Emit("orders-1", events.TypeCacheAnomaly, map[string]any{"kind": "low_hit", "req": "orders-1.2", "expected_read": 4400, "actual_read": 200, "missed": 4200, "diverged": "notes"})
	miss := withTotal(statetest.ResponsePayload("orders-1.2", "m", 4500, 200, 0, 60, 0.02), 1200)
	miss["expected_read"], miss["missed"], miss["anomaly"] = 4400, 4200, true
	at(secs(11)).Emit("orders-1", events.TypeModelResponse, miss)
	at(secs(12)).Emit("orders-1", events.TypeCompactPlan, map[string]any{"decision": "start", "mode": "fork", "reason": "thread is large", "warm": false, "thread_tokens": 31200})
	at(secs(13)).Emit("orders-1", events.TypeCompactPlan, map[string]any{"decision": "commit?", "yes": true, "net_ite": 9000, "reason": "cold", "warm": false, "thread_tokens": 31200})
	at(secs(13)+msec(10)).Emit("orders-1", events.TypeCompactCommit, map[string]any{"reason": "cold", "removed_turns": 12, "removed_tokens": 28800, "retained_tokens": 2000, "snap_tokens": 31200, "spine_added": 400, "held_ms": 900})
	at(secs(13)+msec(11)).Emit("orders-1", events.TypeLayerCommit, map[string]any{"scope": "agent", "spine": "s1", "notes": "n1"})

	// A rate limit: one request is retried; the governor slows the requests.
	at(secs(14)).Request("table-2", "table-2.2", "m", "prefix-ta-0003", shared, statetest.Sec{Name: "role", Tokens: 75, BP: true, Hash: "role-code"})
	at(secs(14)+msec(100)).Emit("table-2", events.TypeModelError, map[string]any{"req": "table-2.2", "kind": "rate_limit", "status": 429, "attempt": 1, "delay_ms": 800})
	at(secs(14)+msec(105)).Emit("", events.TypeGovernor, map[string]any{"action": "rate-limited", "rate_per_min": 384.0, "pause_ms": 1000, "retry_after_ms": 1000, "inflight": 4, "queued": 2})
	at(secs(15)+msec(500)).Emit("table-2", events.TypeModelResponse, withTotal(statetest.ResponsePayload("table-2.2", "m", 200, 4700, 0, 30, 0.003), 600))

	// A shared epoch: every agent will re-write the prefix; orders-1 syncs first.
	at(secs(16)).Emit("", events.TypeLayerCommit, map[string]any{"scope": "shared-epoch", "reason": "phase boundary", "hash": "abc123def456"})
	at(secs(16)+msec(50)).Emit("orders-1", events.TypeLayerCommit, map[string]any{"scope": "shared-sync", "reason": "epoch (registration)", "shared": "x", "role": "y"})

	// Work finishes: orders-1 asks to run the tests, its worktree is merged cleanly; table-2's merge conflicts.
	at(secs(17)).PermAsk("orders-1", "worker", "bash", "go test ./orders/...", "not on the read-only list")
	at(secs(17)+msec(800)).PermDecide("orders-1", "worker", "bash", "go test ./orders/...", "allowed by user for the session", true, "user", "session")
	at(secs(20)).Emit("orders-1", TypeAgentMerge, map[string]any{"id": "orders-1", "applied": []string{"orders/list.go", "orders/list_test.go"}, "conflicts": []string(nil), "into": "main"})
	at(secs(20)+msec(4)).TreeState("orders-1", "idle", 1, "Added pagination to GET /orders; tests pass.", 0.0271, "")
	at(secs(21)).Emit("table-2", TypeAgentMerge, map[string]any{"id": "table-2", "applied": []string{"web/orders/api.ts"}, "conflicts": []string{"web/orders/table.tsx"}, "into": "main"})
	at(secs(21)+msec(1)).TreeState("table-2", "idle", 1, "Table pages; one file conflicted.", 0.007, "")
	at(secs(22)+msec(600)).TreeState("survey-3", "failed", 1, "", 0.004, "agent stuck: nosuch failed the same way 8 times")
	// table-2, sent another turn to resolve its conflict, reads a key that no one may read (refused by policy, without a question)
	// and asks to install something; its run is cancelled while the question waits: the engine answers "canceled", and then the
	// run says so, and the tree marks it cancelled.
	at(secs(23)).TreeState("table-2", "running", 2, "", 0, "")
	at(secs(23)+msec(100)).PermDecide("table-2", "worker", "read", "", "a protected path: ~/.ssh", false, "policy", "", "/home/u/.ssh/id_rsa")
	at(secs(23)+msec(200)).PermAsk("table-2", "worker", "bash", "npm install", "reaches the network")
	at(secs(23)+msec(700)).PermDecide("table-2", "worker", "bash", "npm install", "approval canceled: context canceled", false, "canceled", "")
	at(secs(23)+msec(701)).Cancel("table-2", "tools", "canceled", 2)
	at(secs(23)+msec(702)).TreeState("table-2", "cancelled", 2, "", 0.008, "")
	at(secs(24)).Result("main", "mw", "agent", false, 21900)
	at(secs(24)+msec(10)).TreeState("survey-3", "closed", 0, "", 0, "")
	at(secs(24)+msec(500)).Emit("main", events.TypeModelResponse, withTotal(statetest.ResponsePayload("main.1", "m", 10, 4900, 0, 20, 0.002), 500))
	at(secs(26)).Emit("", events.TypeSessionEnd, map[string]any{"cost_usd": 0.0478, "reason": "completed"})
	return b.Events()
}

// withTotal adds the time the provider call took to a response payload.
func withTotal(m map[string]any, totalMs int) map[string]any {
	m["total_ms"] = totalMs
	return m
}
