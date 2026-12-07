package session

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// A child attaching while a tool group loads must not be left on the older list: the install a load publishes and the one the
// attach makes are monotonic on the session's tool-list generation, so whichever lands last the child holds the newest.
func TestChildAttachedDoesNotInstallAnOlderToolList(t *testing.T) {
	s := &Session{}
	specsOld := []core.ToolSpec{{Name: "read"}, {Name: "grep"}}
	specsNew := []core.ToolSpec{{Name: "read"}, {Name: "grep"}, {Name: "scan"}}
	ag := newToolsAgent(t)

	// The child is built with the old list (the session had not loaded the group yet): it holds generation 0.
	ag.SyncTools(specsOld, "built")
	s.setInstalledToolsGen(ag, 0)

	// A load publishes the new list and its generation as one snapshot, then syncs it to the child.
	s.mu.Lock()
	s.Specs = specsNew
	s.toolsGen++
	gen := s.toolsGen
	s.mu.Unlock()
	s.syncToolsTo(ag, specsNew, gen, "loaded tool group deep")
	if g := s.installedToolsGen(ag); g != gen {
		t.Fatalf("after the load the child holds generation %d, want %d", g, gen)
	}

	// Now the child attaches (late): it reads the session's list and installs it. Without the generation check this would
	// overwrite the newer list with the older one it froze at build; with it, the install is refused and the child keeps
	// the newest list.
	s.syncToolsTo(ag, specsOld, 0, "the session's tool list")
	if g := s.installedToolsGen(ag); g != gen {
		t.Errorf("the attach rolled the child back to generation %d, want it to keep %d", g, gen)
	}
	if stk := ag.Stack(); len(stk.Tools) != len(specsNew) {
		t.Errorf("the child holds %d tools, want the %d of the newest list", len(stk.Tools), len(specsNew))
	}
}

// gateEmitter is a test events.Emitter with one gate per syncTools reason: an emit whose reason names a gate blocks until
// that gate is opened, and every other emit passes at once. It signals when it is waiting, so a test can pin an install
// exactly between "the agent's stack is set" (SyncTools set it before it emitted) and "the generation is recorded", the
// moment a racing install must not slip into.
type gateEmitter struct {
	mu      sync.Mutex
	gates   map[string]chan struct{}
	waiting map[string]chan struct{}
}

// newGateEmitter returns an emitter with a closed-open gate and a waiting signal per name.
func newGateEmitter(names ...string) *gateEmitter {
	e := &gateEmitter{gates: map[string]chan struct{}{}, waiting: map[string]chan struct{}{}}
	for _, n := range names {
		e.gates[n] = make(chan struct{})
		e.waiting[n] = make(chan struct{})
	}
	return e
}

// Emit implements events.Emitter: a layer.commit emit whose reason names a gate signals that it waits, then waits for the
// gate; everything else passes at once.
func (e *gateEmitter) Emit(_ string, typ string, data any, _ ...events.Opt) (uint64, error) {
	if typ != events.TypeLayerCommit {
		return 0, nil
	}
	m, _ := data.(map[string]any)
	if m == nil {
		return 0, nil
	}
	reason, _ := m["reason"].(string)
	e.mu.Lock()
	gate, ok := e.gates[reason]
	waiting := e.waiting[reason]
	e.mu.Unlock()
	if ok {
		close(waiting)
		<-gate
	}
	return 0, nil
}

// open releases the gate named reason.
func (e *gateEmitter) open(reason string) {
	e.mu.Lock()
	if g, ok := e.gates[reason]; ok {
		close(g)
	}
	e.mu.Unlock()
}

// waitWaiting blocks until the emit named reason is waiting on its gate.
func (e *gateEmitter) waitWaiting(reason string) {
	e.mu.Lock()
	w := e.waiting[reason]
	e.mu.Unlock()
	<-w
}

// Two loads of different groups racing for one agent must not leave it on the older list: the check, the install and the
// record of the generation are one critical section, so the older load can no longer pass the check just before the newer
// one records its generation and then install its older list over the newer one. The newer install is pinned mid-flight
// (after its stack is set, before its generation is recorded) while the older load races in; with the serialization the
// older load waits, then finds the newer generation and is refused. Without it the older load installs its older list over
// the newer one and the agent ends on the older list under the newer generation.
func TestSyncToolsToSerializesCheckInstallAndRecord(t *testing.T) {
	specsOld := []core.ToolSpec{{Name: "read"}, {Name: "grep"}}
	specsNew := []core.ToolSpec{{Name: "read"}, {Name: "grep"}, {Name: "scan"}}
	gates := newGateEmitter("newer load")
	ag := newToolsAgentWith(t, gates)
	s := &Session{}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.syncToolsTo(ag, specsNew, 2, "newer load") // the emit blocks here: stack set, generation not yet recorded
	}()
	gates.waitWaiting("newer load") // the newer install is pinned mid-flight

	wg.Add(1)
	go func() {
		defer wg.Done()
		s.syncToolsTo(ag, specsOld, 1, "older load") // with the serialization it waits, then is refused (generation 2)
	}()
	// Give the older load its chance (waiting on the lock, or refused the moment the newer one records); then let the newer
	// install finish.
	time.Sleep(100 * time.Millisecond)
	gates.open("newer load")
	wg.Wait()

	if g := s.installedToolsGen(ag); g != 2 {
		t.Errorf("the agent holds generation %d, want 2: the older load recorded over the newer one", g)
	}
	if stk := ag.Stack(); len(stk.Tools) != len(specsNew) {
		t.Errorf("the agent holds %d tools, want the %d of the newer list: the older load left it on the older list", len(stk.Tools), len(specsNew))
	}
}

// The list and its generation are published as one snapshot: a load bumps the generation inside the same s.mu section that
// sets the list, and a reader of the pair (currentSpecs, which childAttached takes) reads both under s.mu. Concurrent
// loads and readers must never see an older list labelled with a newer generation: every Load's published pair is read
// whole. With a split publication (the list under s.mu, the generation bumped after) a reader can take the old list and
// the new generation, and the pair it holds does not belong together.
func TestLoadPublishesThePairAsOneSnapshot(t *testing.T) {
	s := &Session{Registry: tools.NewRegistry()}
	log, err := events.Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	s.Log = log
	// Many groups, one tool each: every Load succeeds once and bumps the generation, so the list grows with it.
	held := map[string][]tools.Tool{}
	for i := range 64 {
		held[fmt.Sprintf("g%d", i)] = []tools.Tool{fakeNamedTool{name: fmt.Sprintf("t%d", i)}}
	}
	s.groupMu.Lock()
	s.groupsHeld = held
	s.groupsLoaded = map[string]bool{}
	s.groupMu.Unlock()

	stop := make(chan struct{})
	var readers sync.WaitGroup
	var bad atomic.Int64
	for range 4 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				specs, gen := s.currentSpecs()
				// the list the session published at generation gen has gen tools (one per loaded group); a pair whose two
				// halves came from different publications does not.
				if int(gen) != len(specs) {
					bad.Add(1)
				}
			}
		}()
	}
	for i := range 64 {
		if _, err := s.Load(fmt.Sprintf("g%d", i)); err != nil {
			t.Fatalf("Load g%d: %v", i, err)
		}
	}
	close(stop)
	readers.Wait()
	if n := bad.Load(); n != 0 {
		t.Errorf("%d reads saw a tool list and a generation that do not belong together", n)
	}
}

// fakeNamedTool is a tool with a name of the test's choosing.
type fakeNamedTool struct{ name string }

// Spec implements tools.Tool.
func (f fakeNamedTool) Spec() core.ToolSpec {
	return core.ToolSpec{Name: f.name, Description: "a named stand-in"}
}

// Run implements tools.Tool.
func (f fakeNamedTool) Run(context.Context, *tools.Call) (*tools.Result, error) {
	return &tools.Result{Text: "ok"}, nil
}

// newToolsAgent builds a minimal agent for the tool-list generation tests.
func newToolsAgent(t *testing.T) *agent.Agent {
	t.Helper()
	return newToolsAgentWith(t, events.NewMemLog())
}

// newToolsAgentWith builds a minimal agent for the tool-list generation tests over a log of the test's own.
func newToolsAgentWith(t *testing.T, log events.Emitter) *agent.Agent {
	t.Helper()
	ag, err := agent.New(agent.Config{
		ID: "be-1", Provider: stubProvider{}, Tools: tools.NewRegistry(),
		Const: kv.NewLayer("c", kv.KindConst, 1, []kv.Segment{{Text: "test"}}), Events: log,
		Params: core.Params{MaxTokens: 64},
	})
	if err != nil {
		t.Fatal(err)
	}
	return ag
}
