package kv

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
)

// A deferred fill runs once, on the first read of its agent's index, and every reader sees what it put; a turn put before the fill
// ran is kept beside the ones it adds. A fill of an agent that is released, or of an archive that is closed, never runs.
func TestArchiveDeferFillsOnFirstRead(t *testing.T) {
	a := NewArchive(events.NewMemBlobs())
	var runs atomic.Int32
	a.Defer("be-1", func() {
		runs.Add(1)
		for id := core.TurnID(1); id <= 3; id++ {
			if err := a.Put("be-1", core.Turn{ID: id, Role: core.RoleUser, Blocks: []core.Block{core.Text("old turn")}}); err != nil {
				t.Error(err)
			}
		}
	})
	if err := a.Put("be-1", core.Turn{ID: 4, Role: core.RoleUser, Blocks: []core.Block{core.Text("new turn")}}); err != nil {
		t.Fatal(err)
	}
	if runs.Load() != 0 {
		t.Fatal("the fill ran before anything read the index")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if n := a.Len("be-1"); n != 4 {
				t.Errorf("a reader saw %d turns, want 4", n)
			}
		})
	}
	wg.Wait()
	if got, err := a.Range("be-1", 1, 4); err != nil || len(got) != 4 || got[0].ID != 1 || got[3].ID != 4 {
		t.Errorf("range: %v %+v", err, got)
	}
	if hits := a.Search("be-1", "old", 8); len(hits) != 3 {
		t.Errorf("search found %d", len(hits))
	}
	if runs.Load() != 1 {
		t.Errorf("the fill ran %d times", runs.Load())
	}

	a.Defer("be-2", func() { t.Error("the fill of a released agent ran") })
	a.Release("be-2")
	if a.Len("be-2") != 0 {
		t.Error("a released agent has turns")
	}
	a.Defer("be-3", func() { t.Error("the fill of a closed archive ran") })
	a.Close()
	if a.Len("be-3") != 0 {
		t.Error("a closed archive has turns")
	}
}
