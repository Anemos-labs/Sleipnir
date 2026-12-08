package session

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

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

// gatedDeepTool is a held group's member whose first Spec call pins the publication on a gate the test holds: the
// frozen list is taken by calling Spec of every registered tool, so the load's critical work is held open and a second
// caller racing it must wait for that work to finish, not return on a mark set before it. A broken schema makes the
// frozen list fail, which is the registration failure the tests check.
type gatedDeepTool struct {
	pinned   chan struct{}
	release  chan struct{}
	failSpec bool
	pinOnce  sync.Once
}

func (g *gatedDeepTool) Spec() core.ToolSpec {
	g.pinOnce.Do(func() {
		if g.pinned != nil {
			g.pinned <- struct{}{}
			<-g.release // the first Spec pins the publication until the test opens the gate
		}
	})
	if g.failSpec {
		return core.ToolSpec{Name: "fake-deep", Description: "a stand-in for a held group's tool", InputSchema: json.RawMessage("{not json}")}
	}
	return core.ToolSpec{Name: "fake-deep", Description: "a stand-in for a held group's tool"}
}

func (g *gatedDeepTool) Run(context.Context, *tools.Call) (*tools.Result, error) {
	return &tools.Result{Text: "ok"}, nil
}

// newEnsureSession is a session holding one group ("deep") whose single member is the given tool. Each test gets its
// own session and its own file-backed event log, closed when the test ends.
func newEnsureSession(t *testing.T, member tools.Tool) *Session {
	t.Helper()
	s := &Session{Registry: tools.NewRegistry()}
	log, err := events.Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	s.Log = log
	s.groupMu.Lock()
	s.groupsHeld = map[string][]tools.Tool{"deep": {member}}
	s.groupsLoaded = map[string]bool{}
	s.groupLoading = map[string]chan struct{}{}
	s.groupMu.Unlock()
	return s
}

// Two starters racing for the same group are not a failure: whichever Load comes second waits for the load under way
// and finds the group loaded, so both runs start. Both callers are released from one barrier so they reach their checks
// at the same moment, and each checks the registry the moment its own ensureGroup returns: a caller must never return
// success while the other is still registering the tools.
func TestConcurrentEnsureGroupSucceedsForBothCallers(t *testing.T) {
	const rounds = 200
	for range rounds {
		t.Run("", func(t *testing.T) {
			s := newEnsureSession(t, fakeDeepTool{})
			start := make(chan struct{})
			var wg sync.WaitGroup
			errs := make([]error, 2)
			registered := make([]bool, 2)
			for i := range 2 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					errs[i] = s.ensureGroup("deep")
					// checked here, not after the barrier: this is what the caller's own run sees when it returns.
					_, registered[i] = s.Registry.Get("fake-deep")
				}()
			}
			close(start)
			wg.Wait()
			for i, err := range errs {
				if err != nil {
					t.Fatalf("starter %d aborted its run on a group another caller loaded: %v", i, err)
				}
				if !registered[i] {
					t.Fatalf("starter %d returned success but fake-deep was not registered yet: a caller returned before the load finished", i)
				}
			}
			if got := s.Loaded(); len(got) != 1 || got[0] != "deep" {
				t.Fatalf("Loaded() = %v, want [deep]", got)
			}
		})
	}
}

// A second caller never returns while the first load is pinned: it waits for the publication to finish. With the gate
// held, the second ensureGroup must not return at all; once the gate opens, both callers see the group loaded.
func TestEnsureGroupWaitsForThePinnedLoad(t *testing.T) {
	gate := &gatedDeepTool{pinned: make(chan struct{}, 1), release: make(chan struct{})}
	s := newEnsureSession(t, gate)
	first := make(chan error, 1)
	go func() { first <- s.ensureGroup("deep") }()
	<-gate.pinned // the first load has pinned the publication: its tools are not in yet
	second := make(chan error, 1)
	go func() { second <- s.ensureGroup("deep") }()
	select {
	case err := <-second:
		t.Fatalf("the second caller returned %v while the first load was still pinned", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(gate.release)
	if err := <-first; err != nil {
		t.Fatalf("the first caller failed: %v", err)
	}
	if err := <-second; err != nil {
		t.Fatalf("the second caller failed: %v", err)
	}
	if _, ok := s.Registry.Get("fake-deep"); !ok {
		t.Fatal("fake-deep is not registered after both callers returned")
	}
	if got := s.Loaded(); len(got) != 1 || got[0] != "deep" {
		t.Fatalf("Loaded() = %v, want [deep]", got)
	}
}

// A registration that fails is every caller's failure: no caller returns success for a group whose tools never went
// in, and the group stays unloaded so the next load runs and says why.
func TestEnsureGroupFailsWhenRegistrationFails(t *testing.T) {
	s := newEnsureSession(t, &gatedDeepTool{failSpec: true})
	if err := s.ensureGroup("deep"); err == nil {
		t.Fatal("ensureGroup returned success for a group whose registration failed")
	}
	if got := s.Loaded(); len(got) != 0 {
		t.Errorf("a failed load still marked the group loaded: %v", got)
	}
}

// A group the session does not hold still aborts the run: the error reaches the caller, so the feature does not start
// agents that would work without the tool ensureGroup exists to give them.
func TestEnsureGroupFailsWhenTheGroupCannotLoad(t *testing.T) {
	s := newEnsureSession(t, fakeDeepTool{})
	if err := s.ensureGroup("pentest"); err == nil {
		t.Fatal("ensureGroup accepted a group the session does not hold")
	}
	if got := s.Loaded(); len(got) != 0 {
		t.Errorf("a refused load still marked groups loaded: %v", got)
	}
}
