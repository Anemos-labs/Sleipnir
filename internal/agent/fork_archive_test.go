package agent_test

import (
	"context"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
)

// A forked child's conversation begins with its parent's turns, which only the parent appended to the log. Re-indexed for a resume,
// the child's archive holds them too, so that a recall of the turns it inherited (its spine names them) still finds them.
func TestARebuiltArchiveOfAForkedChildHoldsTheTurnsItInherited(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "s")
	if err != nil {
		t.Fatal(err)
	}
	blobs := events.NewMemBlobs()
	shared := kv.NewArchive(blobs)
	onLog := func(id string) func(*agent.Config) {
		return func(c *agent.Config) { c.ID, c.Events, c.Blobs, c.Archive = id, log, blobs, shared }
	}
	parent := newLimRig(t, onLog("main"), nil, func(*mock.Call) mock.Reply { return mock.Reply{Text: "done"} })
	if _, err := parent.agent.Run(context.Background(), "the parent's first message"); err != nil {
		t.Fatal(err)
	}
	child := newLimRig(t, onLog("c1"), nil, func(*mock.Call) mock.Reply { return mock.Reply{Text: "done"} })
	if err := child.agent.Fork(parent.agent.Snapshot(), "that child is you"); err != nil {
		t.Fatal(err)
	}
	if _, err := child.agent.Run(context.Background(), "your part"); err != nil {
		t.Fatal(err)
	}
	// The parent goes on after the fork: its later turns are not the child's.
	if _, err := parent.agent.Run(context.Background(), "the parent's second message"); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	ar := kv.NewArchive(events.NewMemBlobs())
	if _, err := agent.RebuildArchive(dir, "c1", ar); err != nil {
		t.Fatal(err)
	}
	got, err := ar.Range("c1", 1, 1)
	if err != nil || len(got) != 1 || got[0].PlainText() != "the parent's first message" {
		t.Fatalf("the child's t1 after a rebuild: %+v %v", got, err)
	}
	third, _ := ar.Range("c1", 3, 3)
	if len(third) != 1 || third[0].PlainText() != "your part" {
		t.Fatalf("the child's own t3 after a rebuild: %+v", third)
	}
}
