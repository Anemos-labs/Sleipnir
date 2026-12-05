package inspect

import (
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
)

// An image description is a side call but no compaction: its cost is not the compactor's. A side call whose failure carried another
// label (a failed compaction retried under a new one) is closed when the session ends, not left pending with its agent "running".
func TestSideCallsAreAccountedAndClosed(t *testing.T) {
	b := newEvb(t)
	b.at(0).emit("", events.TypeSessionStart, m{"model": "claude-sonnet-5-5"})
	b.at(time.Second).req("root", "root.1", nil, nil)
	b.at(2*time.Second).resp("root", "root.1", 100, 0, 0, 10, nil)
	b.at(3*time.Second).req("root", "root.c1", nil, m{"kind": "compactor"})
	b.at(4*time.Second).req("root", "root.i1", nil, m{"kind": "image"})
	b.at(5*time.Second).resp("root", "root.i1", 1000, 0, 0, 100, m{"side": true, "cost_usd": 0.5})
	b.at(6*time.Second).emit("", events.TypeSessionEnd, m{"cost_usd": 1.0, "reason": "done"})
	s, err := LoadWith(b.dir, Options{Now: func() time.Time { return t0.Add(time.Hour) }})
	if err != nil {
		t.Fatal(err)
	}
	sum := s.Summary()
	if sum.Cost.CompactorUSD != 0 || sum.Compaction.CompactorUSD != 0 {
		t.Errorf("an image description counted as compactor cost: %v, %v", sum.Cost.CompactorUSD, sum.Compaction.CompactorUSD)
	}
	if sum.Totals.Pending != 0 || sum.Agents.Running != 0 || s.Tree().Concurrency.InFlight != 0 {
		t.Errorf("after the session ended: pending %d, running %d, in flight %d", sum.Totals.Pending, sum.Agents.Running, s.Tree().Concurrency.InFlight)
	}
	for _, a := range s.Agents() {
		if a.State == "running" {
			t.Errorf("agent %s reads running after the session ended", a.ID)
		}
	}
}

// A session resumed in the same log (a session.start after a session.end) has not ended: its state is live again and the earlier
// run's end is not reported as its own.
func TestAResumedSessionIsNotReportedAsEnded(t *testing.T) {
	b := newEvb(t)
	b.at(0).emit("", events.TypeSessionStart, m{"model": "claude-sonnet-5-5"})
	b.at(time.Second).req("root", "root.1", nil, nil)
	b.at(2*time.Second).resp("root", "root.1", 100, 0, 0, 10, nil)
	b.at(3*time.Second).emit("", events.TypeSessionEnd, m{"cost_usd": 1.0, "reason": "done"})
	b.at(10*time.Second).emit("", events.TypeSessionStart, m{"model": "claude-sonnet-5-5"})
	b.at(11*time.Second).req("root", "root.2", nil, nil)
	s, err := LoadWith(b.dir, Options{Now: func() time.Time { return t0.Add(12 * time.Second) }})
	if err != nil {
		t.Fatal(err)
	}
	if sum := s.Summary(); sum.State == "ended" {
		t.Errorf("a resumed session with a request in flight reads %q", sum.State)
	}
}
