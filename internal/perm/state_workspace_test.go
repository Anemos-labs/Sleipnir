package perm

import (
	"os"
	"path/filepath"
	"testing"
)

// The default workspace lies inside the state directory: an agent writes its files as in any project, while the rest of the state
// directory and the workspace's own configuration stay guarded. Without StateWorkspace the same write is the state directory's.
func TestTheDefaultWorkspaceIsAProjectInsideTheStateDirectory(t *testing.T) {
	f := newFixture(t)
	state := filepath.Join(f.home, ".sleipnir")
	ws := filepath.Join(state, "workspace")
	if err := os.MkdirAll(filepath.Join(ws, ".sleipnir"), 0o755); err != nil {
		t.Fatal(err)
	}
	engine := func(mode Mode, workspace string) *Engine {
		e, err := NewEngine(Config{Mode: mode, Root: ws, Home: f.home, StateDir: state, StateWorkspace: workspace, Ask: guardedAsk})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	for _, mode := range []Mode{ModeAcceptEdits, ModeBypass, ModeYolo} {
		e := engine(mode, ws)
		for _, c := range []struct{ path, want string }{
			{filepath.Join(ws, "hello.go"), "allow"},
			{filepath.Join(ws, "src", "a.py"), "allow"},
			{filepath.Join(ws, ".sleipnir", "config.json"), "ask"},
			{filepath.Join(state, "config.json"), "ask"},
			{filepath.Join(state, "workspace2", "x"), "ask"},
		} {
			want := c.want
			if mode == ModeYolo && want == "ask" {
				want = "deny" // yolo refuses what steers a later session
			}
			if got := outcome(e.Check(bg, f.request(write(c.path)))); got != want {
				t.Errorf("%s: write %s: %s, want %s", mode, c.path, got, want)
			}
		}
	}
	if got := outcome(engine(ModeAcceptEdits, "").Check(bg, f.request(write(filepath.Join(ws, "hello.go"))))); got != "ask" {
		t.Errorf("without StateWorkspace a write in the state directory: %s, want ask", got)
	}
}
