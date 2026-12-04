package session

import (
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/events"
)

// What the log holds past the newest snapshot of an agent is counted: tool calls and the person's messages, not a task the harness
// handed out, and nothing of another agent or from before the snapshot.
func TestAfterSnapshotCountsWhatTheConversationLacks(t *testing.T) {
	dir := t.TempDir()
	l, err := events.Open(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	emit := func(agent, typ string, data map[string]any) {
		if _, err := l.Emit(agent, typ, data); err != nil {
			t.Fatal(err)
		}
	}
	emit("main", events.TypeToolCall, map[string]any{"name": "bash"})
	emit("main", events.TypeUserInput, map[string]any{"text": "before"})
	emit("main", events.TypeAgentSnapshot, map[string]any{"blob": "x"})
	emit("main", events.TypeToolCall, map[string]any{"name": "bash"})
	emit("main", events.TypeToolCall, map[string]any{"name": "write"})
	emit("c1", events.TypeToolCall, map[string]any{"name": "bash"})
	emit("main", events.TypeUserInput, map[string]any{"text": "also add tests", "origin": "user"})
	emit("main", events.TypeUserInput, map[string]any{"text": "a task card", "origin": "task"})
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	msgs, calls := afterSnapshot(dir, "main")
	if calls != 2 || len(msgs) != 1 || msgs[0] != "also add tests" {
		t.Fatalf("after the snapshot: %d calls, messages %q", calls, msgs)
	}
	note := resumedNote(msgs, calls)
	if !strings.Contains(note, "2 tool call(s)") || !strings.Contains(note, "> also add tests") || !strings.HasSuffix(note, "]\n\n") {
		t.Errorf("note %q", note)
	}
	if resumedNote(nil, 0) != "" {
		t.Error("a log that ends at a snapshot gets a note")
	}
}
