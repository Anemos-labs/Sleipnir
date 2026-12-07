package session

import (
	"context"
	"sync"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// fakeDeepTool stands in for a held group's member: it registers like any tool and never runs in these tests.
type fakeDeepTool struct{}

func (fakeDeepTool) Spec() core.ToolSpec {
	return core.ToolSpec{Name: "fake-deep", Description: "a stand-in for a held group's tool"}
}

func (fakeDeepTool) Run(context.Context, *tools.Call) (*tools.Result, error) {
	return &tools.Result{Text: "ok"}, nil
}

// newEnsureSession is a session holding one group ("deep") whose single member registers under the name fake-deep. Each
// round of the race test gets its own session and its own file-backed event log, closed when the round ends.
func newEnsureSession(t *testing.T) *Session {
	t.Helper()
	s := &Session{Registry: tools.NewRegistry()}
	log, err := events.Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	s.Log = log
	s.groupMu.Lock()
	s.groupsHeld = map[string][]tools.Tool{"deep": {fakeDeepTool{}}}
	s.groupsLoaded = map[string]bool{}
	s.groupLoading = map[string]chan struct{}{}
	s.groupMu.Unlock()
	return s
}

// Two starters racing for the same group are not a failure: whichever Load comes second finds the group already loaded,
// which means the other one loaded it, so both runs start. Both callers are released from one barrier so they reach their
// checks at the same moment. When each ensureGroup call returns, the group's tool must be registered: a second caller must
// wait for the in-progress load's outcome (the group loaded, or the load failed), never return success while the other
// caller is still registering the tools — the blocking-publication scenario the review raised.
func TestConcurrentEnsureGroupSucceedsForBothCallers(t *testing.T) {
	const rounds = 200
	for range rounds {
		t.Run("", func(t *testing.T) {
			s := newEnsureSession(t)
			start := make(chan struct{})
			var wg sync.WaitGroup
			errs := make([]error, 2)
			for i := range 2 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					errs[i] = s.ensureGroup("deep")
				}()
			}
			close(start)
			wg.Wait()
			for i, err := range errs {
				if err != nil {
					t.Fatalf("starter %d aborted its run on a group another caller loaded: %v", i, err)
				}
			}
			if got := s.Loaded(); len(got) != 1 || got[0] != "deep" {
				t.Fatalf("Loaded() = %v, want [deep]", got)
			}
			// Every caller that returned succeeded: the group's tool must be registered now, so neither caller started a
			// run without the tool ensureGroup exists to give them.
			if _, ok := s.Registry.Get("fake-deep"); !ok {
				t.Fatal("ensureGroup returned success but fake-deep is not registered: a caller returned before the load finished")
			}
		})
	}
}

// A group the session does not hold still aborts the run: the error reaches the caller, so the feature does not start
// agents that would work without the tool ensureGroup exists to give them.
func TestEnsureGroupFailsWhenTheGroupCannotLoad(t *testing.T) {
	s := newEnsureSession(t)
	if err := s.ensureGroup("pentest"); err == nil {
		t.Fatal("ensureGroup accepted a group the session does not hold")
	}
	if got := s.Loaded(); len(got) != 0 {
		t.Errorf("a refused load still marked groups loaded: %v", got)
	}
}
