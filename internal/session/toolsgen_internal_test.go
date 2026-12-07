package session

import (
	"testing"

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

	// A load publishes the new list and syncs it to the child.
	s.Specs = specsNew
	gen := s.bumpToolsGen()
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

// newToolsAgent builds a minimal agent for the tool-list generation tests.
func newToolsAgent(t *testing.T) *agent.Agent {
	t.Helper()
	ag, err := agent.New(agent.Config{
		ID: "be-1", Provider: stubProvider{}, Tools: tools.NewRegistry(),
		Const: kv.NewLayer("c", kv.KindConst, 1, []kv.Segment{{Text: "test"}}), Events: events.NewMemLog(),
		Params: core.Params{MaxTokens: 64},
	})
	if err != nil {
		t.Fatal(err)
	}
	return ag
}
