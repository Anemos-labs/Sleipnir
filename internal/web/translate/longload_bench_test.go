package translate

import (
	"path/filepath"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/events/eventstest"
)

// BenchmarkReadLongHistory translates the history of a resumed session of 200,000 events (33,000 steps of the main agent, about
// 170 MB) as the page does when it opens the session (readExisting, under Attach).
func BenchmarkReadLongHistory(b *testing.B) {
	dir := b.TempDir()
	l, err := events.Open(dir, "s")
	if err != nil {
		b.Fatal(err)
	}
	if _, err := l.Emit("", events.TypeSessionStart, map[string]any{"root": dir}); err != nil {
		b.Fatal(err)
	}
	if err := l.Close(); err != nil {
		b.Fatal(err)
	}
	if err := eventstest.LongLog(dir, "s", "main", 33_000); err != nil {
		b.Fatal(err)
	}
	path := filepath.Join(dir, "events.jsonl")
	b.ResetTimer()
	for b.Loop() {
		tr := newTranslator(Config{})
		tr.mu.Lock()
		tr.readExisting(path)
		tr.mu.Unlock()
	}
}
