// Package eventstest builds synthetic session logs for tests and benchmarks: a long session's events.jsonl written by the real
// events.Log, with the shares and sizes of the events an agent writes on each step, so that the cost of loading a long session can be
// measured without anyone's real log.
package eventstest

import (
	"fmt"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
)

// EventsPerStep is how many events LongLog writes per step: a model request and its response, the assistant's turn, a tool call, its
// result and the turn that carries the result back.
const EventsPerStep = 6

// LongLog appends steps agent steps of synthetic traffic for agent to the session log in dir, then closes it. A step is a
// model.request (about 1 KB of recipe), a model.response, the assistant's turn.append, a tool.call, a tool.result and the user turn
// that carries the tool's output (1 to 4 KB), which is the mix a long coding session is made of. Every 50th step uses the plan tool,
// and every 500th records a permission state, so that the readers that look for those find some. Timestamps start
// at a fixed time: the bytes are the same on every run.
func LongLog(dir, session, agent string, steps int) error {
	l, err := events.Open(dir, session)
	if err != nil {
		return err
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var n int
	l.SetClock(func() time.Time { n++; return t0.Add(time.Duration(n) * time.Millisecond) })
	filler := strings.Repeat("lorem ipsum dolor sit amet, consectetur adipiscing elit; ", 80) // ~4.5 KB
	emit := func(typ string, data any) {
		if err == nil {
			_, err = l.Emit(agent, typ, data)
		}
	}
	turnID := 0
	for i := 0; i < steps && err == nil; i++ {
		req := fmt.Sprintf("%s.%d", agent, i+1)
		emit(events.TypeModelRequest, map[string]any{
			"req": req, "agent": agent, "role": "lead", "kind": "main", "model": "mock-1", "provider": "mock", "dialect": "openai",
			"sections":    []map[string]any{{"name": "system", "hash": fmt.Sprintf("%064x", 1)}, {"name": "tools", "hash": fmt.Sprintf("%064x", 2)}, {"name": "memory", "hash": fmt.Sprintf("%064x", 3)}},
			"thread_from": 0, "thread_to": turnID, "hot": fmt.Sprintf("%064x", i), "cache_key": "k", "prefix_key": "p",
			"tools": 40, "renderer": 3, "manifest": map[string]any{"base": i, "add": []int{turnID - 1, turnID}}, "wire_hash": fmt.Sprintf("%064x", i+7),
		})
		emit(events.TypeModelResponse, map[string]any{
			"req": req, "model": "mock-1", "stop": "tool_use", "usage": map[string]any{"input": 40000 + i, "output": 300, "cache_read": 39000},
			"cost_usd": 0.002, "hit_ratio": 0.97, "total_ms": 4200, "ttfb_ms": 900, "turn": fmt.Sprintf("%064x", i+11),
		})
		turnID++
		callID := fmt.Sprintf("call_%d", i)
		name, input := "bash", map[string]any{"command": fmt.Sprintf("go test ./internal/pkg%d/... -run TestThing%d", i%37, i)}
		if i%50 == 0 {
			name, input = "plan", map[string]any{"items": []map[string]any{{"step": fmt.Sprintf("step %d", i), "status": "doing"}, {"step": "next"}}}
		}
		emit(events.TypeTurnAppend, map[string]any{"id": turnID, "role": "assistant", "model": "mock-1", "blocks": []map[string]any{
			{"kind": "text", "text": filler[:200+i%600]},
			{"kind": "tool_use", "tool_id": callID, "tool_name": name, "input": input},
		}})
		emit(events.TypeToolCall, map[string]any{"id": callID, "name": name, "input": input})
		out := filler[:1000+(i*397)%3500]
		emit(events.TypeToolResult, map[string]any{"id": callID, "name": name, "error": false, "chars": len(out), "ms": 1200, "meta": map[string]any{"exit": 0}})
		turnID++
		emit(events.TypeTurnAppend, map[string]any{"id": turnID, "role": "user", "blocks": []map[string]any{
			{"kind": "tool_result", "tool_id": callID, "content": []map[string]any{{"kind": "text", "text": out}}},
		}})
		if i%500 == 499 {
			emit(events.TypePermState, map[string]any{"mode": "bypass"})
		}
	}
	if cerr := l.Close(); err == nil {
		err = cerr
	}
	return err
}
