package translate

import (
	"testing"
	"time"
)

// indexOf is the position of the first event that matches, or -1.
func indexOf(evs []map[string]any, match func(map[string]any) bool) int {
	for i, e := range evs {
		if match(e) {
			return i
		}
	}
	return -1
}

// A child's text still queued when its terminal state arrives reaches the page before the rows that end the child's turn: a last
// word with no white space after it too ("Done"), which a flush that waits for a word's end would hold back.
func TestAChildsQueuedTextPrecedesTheRowsThatEndItsTurn(t *testing.T) {
	for _, last := range []string{"the child's last words ", "Done"} {
		t.Run(last, func(t *testing.T) {
			h := newHarness(t, Config{Root: "/work", StartedAt: t0})
			b := newLog(t0)
			b.add(time.Second, "", "session.start", map[string]any{"model": "m1", "root": "/work"})
			b.add(time.Second, "c1", "agent.spawn", spawn("c1", "main", "code", 1))
			b.add(time.Second, "c1", "agent.state", map[string]any{"id": "c1", "state": "running", "turn": 1})
			h.feed(b.evs...)
			h.drain()
			before := len(h.decoded())
			h.tr.NewSink("c1").Text("c1", last) // queued: no drain before the state
			b.add(time.Second, "c1", "agent.state", map[string]any{"id": "c1", "state": "idle", "turn": 1, "report": "catalogue written"})
			h.feed(b.evs[3:]...)
			h.drain()
			h.advance(time.Second)
			evs := h.decoded()[before:]
			text := indexOf(evs, func(e map[string]any) bool { return e["k"] == "stream" && e["id"] == "c1" })
			if text < 0 {
				t.Fatalf("the child's text was not sent: %v", evs)
			}
			for i, e := range evs[:text] {
				if e["k"] == "sys" {
					t.Errorf("row %d (%v) precedes the child's queued text", i, e)
				}
			}
		})
	}
}

// A run's reasoning still queued when its agent.end arrives is applied first and ends with the run.
func TestQueuedReasoningEndsWithItsAgentEnd(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	b := newLog(t0)
	b.add(time.Second, "", "session.start", map[string]any{"model": "m1", "root": "/work"})
	b.add(time.Second, "c1", "agent.spawn", spawn("c1", "main", "code", 1))
	h.feed(b.evs...)
	h.drain()
	h.tr.NewSink("c1").Thinking("c1", "the child weighs it") // queued: no drain before the end
	b.add(time.Second, "c1", "agent.end", map[string]any{"id": "c1"})
	h.feed(b.evs[2:]...)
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
		t.Error("the queued reasoning stayed open after the run ended")
	}
}

// Leftover punctuation joins only its own agent's held thought: another agent's short reasoning delta opens a stream of its own.
func TestAHeldThoughtTakesOnlyItsOwnAgentsFragment(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	s := h.tr.Sink()
	s.Thinking("main", "the main agent weighs it")
	h.drain()
	h.set(h.now().Add(10 * time.Millisecond))
	s.Text("main", "The answer ")
	h.drain()
	h.set(h.now().Add(10 * time.Millisecond))
	h.tr.NewSink("c1").Thinking("c1", "...")
	h.drain()
	h.advance(time.Second)
	streams := ofKind(h.decoded(), "stream")
	found := false
	for _, st := range streams {
		if st["id"] == "c1" && st["think"] == true {
			found = true
		}
	}
	if !found {
		t.Errorf("the child's reasoning joined the main agent's held thought: %v", streams)
	}
}
