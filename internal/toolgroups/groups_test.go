package toolgroups

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/tools"
	"github.com/anemos-labs/sleipnir/internal/tools/fs"
)

// stubLoader records the loads the catalog tool asks of the session.
type stubLoader struct {
	loaded map[string]bool
}

func newStubLoader() *stubLoader { return &stubLoader{loaded: map[string]bool{}} }

func (l *stubLoader) Load(name string) ([]string, error) {
	if !slices.ContainsFunc(groups, func(g Group) bool { return g.Name == name }) {
		return nil, &unknownGroup{name: name}
	}
	l.loaded[name] = true
	return nil, nil
}

func (l *stubLoader) Loaded() []string {
	var out []string
	for g, on := range l.loaded {
		if on {
			out = append(out, g)
		}
	}
	slices.Sort(out)
	return out
}

type unknownGroup struct{ name string }

func (e *unknownGroup) Error() string { return "no tool group named " + e.name }

// TestHoldMovesGroupedToolsOut checks that Hold takes the grouped tools out of
// the registry and returns them by group, leaving the default tools in place.
func TestHoldMovesGroupedToolsOut(t *testing.T) {
	reg := tools.NewRegistry()
	fs.Register(reg) // read, write, edit, apply_patch, glob, grep, ls
	for _, name := range []string{"research", "scan", "pentest", "sleipnir", "web_fetch"} {
		reg.Register(&namedTool{name: name})
	}
	held := Hold(reg)
	// Every grouped tool that was registered is held, by its group.
	for _, g := range Groups() {
		for _, name := range g.Tools {
			if _, still := reg.Get(name); still {
				t.Errorf("%s is still in the registry after Hold", name)
			}
		}
	}
	if len(held["deep"]) != 3 {
		t.Errorf("deep holds %d tools, want 3", len(held["deep"]))
	}
	// web_fetch is a member of the web group and was registered, so it is held with it.
	if len(held["web"]) != 1 {
		t.Errorf("web holds %d tools, want 1", len(held["web"]))
	}
	// The default tools stay.
	for _, name := range []string{"read", "write", "edit", "glob", "grep", "ls", "apply_patch"} {
		if _, ok := reg.Get(name); !ok {
			t.Errorf("%s was held although it is a default tool", name)
		}
	}
}

// TestCatalogTool tests the tools tool: its description lists the held groups,
// list shows them and their state, and load asks the loader.
func TestCatalogTool(t *testing.T) {
	held := map[string][]tools.Tool{
		"deep":    {&namedTool{name: "research"}, &namedTool{name: "scan"}, &namedTool{name: "pentest"}},
		"harness": {&namedTool{name: "sleipnir"}},
	}
	loader := newStubLoader()
	tl := NewTool(held, loader)
	sp := tl.Spec()
	if sp.Name != ToolName {
		t.Fatalf("name = %q, want %q", sp.Name, ToolName)
	}
	// The description lists the held groups and how to load one.
	for _, want := range []string{"deep", "harness", "research", "sleipnir", "load"} {
		if !strings.Contains(sp.Description, want) {
			t.Errorf("description lacks %q: %s", want, sp.Description)
		}
	}
	// list shows the groups with their state.
	res, err := tl.Run(context.Background(), &tools.Call{Input: json.RawMessage(`{"action":"list"}`)})
	if err != nil || res.IsError {
		t.Fatalf("list: %v %+v", err, res)
	}
	if !strings.Contains(res.Text, "deep (pentest, research, scan)") || !strings.Contains(res.Text, "harness (sleipnir)") {
		t.Errorf("list lacks the groups: %s", res.Text)
	}
	if strings.Contains(res.Text, "(loaded)") {
		t.Errorf("list says a group is loaded before any load: %s", res.Text)
	}
	// load asks the loader, and the state follows.
	res, err = tl.Run(context.Background(), &tools.Call{Input: json.RawMessage(`{"action":"load","group":"deep"}`)})
	if err != nil || res.IsError {
		t.Fatalf("load: %v %+v", err, res)
	}
	if !strings.Contains(res.Text, "loaded group deep") {
		t.Errorf("load result: %s", res.Text)
	}
	if !slices.Contains(loader.Loaded(), "deep") {
		t.Error("the loader did not record the load")
	}
	res, _ = tl.Run(context.Background(), &tools.Call{Input: json.RawMessage(`{}`)})
	if !strings.Contains(res.Text, "deep (pentest, research, scan): deep research, deep scans and penetration tests of the project (loaded)") {
		t.Errorf("list after a load: %s", res.Text)
	}
	// An unknown group is refused with a reason.
	res, err = tl.Run(context.Background(), &tools.Call{Input: json.RawMessage(`{"action":"load","group":"nope"}`)})
	if err != nil || !res.IsError || !strings.Contains(res.Text, "nope") {
		t.Errorf("unknown group: %v %+v", err, res)
	}
	// A missing group name is refused.
	res, err = tl.Run(context.Background(), &tools.Call{Input: json.RawMessage(`{"action":"load"}`)})
	if err != nil || !res.IsError {
		t.Errorf("load without a group: %v %+v", err, res)
	}
}

// TestLoadResolvesAToolNameToItsGroup is the regression for the session that asked the catalog for a group named "research":
// research is a tool of the deep group, so the load of the tool's name loads the group instead of dead-ending.
func TestLoadResolvesAToolNameToItsGroup(t *testing.T) {
	held := map[string][]tools.Tool{
		"deep":    {&namedTool{name: "research"}, &namedTool{name: "scan"}},
		"harness": {&namedTool{name: "sleipnir"}},
	}
	loader := newStubLoader()
	tl := NewTool(held, loader)

	// A tool of a held group: loading its name loads the group and says so.
	res, err := tl.Run(context.Background(), &tools.Call{Input: json.RawMessage(`{"action":"load","group":"research"}`)})
	if err != nil || res.IsError {
		t.Fatalf("load of a tool's name: %v %+v", err, res)
	}
	if !slices.Contains(loader.Loaded(), "deep") {
		t.Errorf("the group of the named tool did not load: %v", loader.Loaded())
	}
	if !strings.Contains(res.Text, "deep") || !strings.Contains(res.Text, "research") {
		t.Errorf("the result must name the group and the tool: %s", res.Text)
	}

	// Asking again says the group is loaded and the tool is there to call by name.
	res, _ = tl.Run(context.Background(), &tools.Call{Input: json.RawMessage(`{"action":"load","group":"research"}`)})
	if res.IsError {
		t.Fatalf("repeat load: %+v", res)
	}
	if !strings.Contains(res.Text, "loaded") {
		t.Errorf("repeat load must say the group is loaded: %s", res.Text)
	}

	// A name that is no group and no tool of any held group lists the groups that load here.
	res, _ = tl.Run(context.Background(), &tools.Call{Input: json.RawMessage(`{"action":"load","group":"nope"}`)})
	if !res.IsError {
		t.Fatalf("unknown name must fail: %+v", res)
	}
	for _, g := range []string{"deep", "harness"} {
		if !strings.Contains(res.Text, g) {
			t.Errorf("the refusal must name the groups that load: %s", res.Text)
		}
	}
}

// TestLoadOfALoadedGroupIsASuccess is the regression for the session that ran "tools load deep" on a session whose deep group
// was already loaded and got back an error: it read the load as failed and kept guessing at tool names instead of calling the
// tool the group holds. Loading an already-loaded group must be a success naming the group's tools.
func TestLoadOfALoadedGroupIsASuccess(t *testing.T) {
	held := map[string][]tools.Tool{"deep": {&namedTool{name: "research"}, &namedTool{name: "scan"}}}
	loader := newStubLoader()
	tl := NewTool(held, loader)

	if _, err := loader.Load("deep"); err != nil {
		t.Fatalf("first load: %v", err)
	}
	res, err := tl.Run(context.Background(), &tools.Call{Input: json.RawMessage(`{"action":"load","group":"deep"}`)})
	if err != nil || res.IsError {
		t.Fatalf("loading an already-loaded group must succeed: %v %+v", err, res)
	}
	for _, want := range []string{"deep", "already loaded", "research", "scan"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("the result must name the group, say it is loaded, and list its tools (%q): %s", want, res.Text)
		}
	}
}

// TestCatalogIsStableBytes checks that the tools tool's spec is stable: the same
// held set gives the same bytes every time (it is part of the cached prefix).
func TestCatalogIsStableBytes(t *testing.T) {
	held := map[string][]tools.Tool{"deep": {&namedTool{name: "research"}, &namedTool{name: "scan"}, &namedTool{name: "pentest"}}}
	a := NewTool(held, newStubLoader()).Spec()
	b := NewTool(held, newStubLoader()).Spec()
	ab, _ := core.MarshalStable(a)
	bb, _ := core.MarshalStable(b)
	if string(ab) != string(bb) {
		t.Errorf("the catalog tool's spec is not stable:\n%s\n%s", ab, bb)
	}
}

// TestTwoLoadsRacingForAGroupAreBothASuccess is the regression for two agents loading the same group at the same time: the
// second caller passes the not-loaded check before the first finishes, so its Load comes back with the "already loaded" error
// Session.Load reports when the load under way won. The group is loaded and its tools are in, so the result is a success, not
// an error (the same recheck Session.ensureGroup makes). The gated loader forces that interleaving deterministically.
func TestTwoLoadsRacingForAGroupAreBothASuccess(t *testing.T) {
	held := map[string][]tools.Tool{"deep": {&namedTool{name: "research"}, &namedTool{name: "scan"}}}
	loader := newGatedLoader()
	tl := NewTool(held, loader)

	done := make(chan *tools.Result, 1)
	go func() {
		res, _ := tl.Run(context.Background(), &tools.Call{Input: json.RawMessage(`{"action":"load","group":"deep"}`)})
		done <- res
	}()
	<-loader.entered   // the not-loaded check passed and the load is under way
	close(loader.gate) // the other caller's load completes: the group is now loaded

	res := <-done
	if res == nil || res.IsError {
		t.Fatalf("a racing load of a loaded group must be a success: %+v", res)
	}
	if !strings.Contains(res.Text, "deep") {
		t.Errorf("the result must name the group: %s", res.Text)
	}
}

// gatedLoader models the race deterministically: Loaded() says the group is not loaded until the gate opens, and a Load that
// was already under way when the gate opens comes back with the "already loaded" error Session.Load reports.
type gatedLoader struct {
	entered chan struct{}
	gate    chan struct{}
	loaded  bool
}

func newGatedLoader() *gatedLoader {
	return &gatedLoader{entered: make(chan struct{}), gate: make(chan struct{})}
}

func (l *gatedLoader) Load(name string) ([]string, error) {
	close(l.entered)
	<-l.gate // wait until the other caller's load has completed
	return nil, errors.New("group is already loaded")
}

func (l *gatedLoader) Loaded() []string {
	select {
	case <-l.gate:
		return []string{"deep"}
	default:
		return nil
	}
}

// namedTool is a tool with only a name, for holding and catalog tests.
type namedTool struct{ name string }

func (t *namedTool) Spec() core.ToolSpec {
	return core.ToolSpec{Name: t.name, Description: t.name + " tool", InputSchema: json.RawMessage(`{"type":"object"}`)}
}
func (t *namedTool) Run(context.Context, *tools.Call) (*tools.Result, error) {
	return &tools.Result{Text: t.name}, nil
}
