package inspect

import (
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/tree"
)

// The inspector reads the tree's events by their names; they are the tree's own.
func TestTreeEventTypesAreTheTreesOwn(t *testing.T) {
	for got, want := range map[string]string{typeAgentWorktree: tree.EventWorktree, typeAgentMerge: tree.EventMerge,
		events.TypeAgentSpawn: tree.EventSpawn, events.TypeAgentState: tree.EventState} {
		if got != want {
			t.Errorf("inspector reads %q, the tree writes %q", got, want)
		}
	}
}

// Child agents are agents of their own: each has its parent, work and state, its worktree and merges are counted, and a
// merge that conflicted is told apart from one that applied files.
func TestChildAgentsAreShownWithTheirTree(t *testing.T) {
	b := newEvb(t)
	b.at(0).emit("", "session.start", m{"model": "m1"})
	b.at(time.Second).emit("main", "tool.call", m{"id": "c1", "name": "agent", "input": m{"action": "spawn", "name": "be", "work": "code", "prompt": "x"}})
	b.emit("be-1", "agent.spawn", m{"id": "be-1", "parent": "main", "name": "be", "work": "code", "model": "m2", "isolation": "worktree"})
	b.emit("be-1", "agent.worktree", m{"id": "be-1", "dir": "/t/be-1", "base": "abc"})
	b.emit("be-1", "agent.state", m{"id": "be-1", "state": "running", "turn": 1})
	b.emit("rv-1", "agent.spawn", m{"id": "rv-1", "parent": "be-1", "work": "review", "isolation": "readonly"})
	b.at(2*time.Second).emit("main", "tool.call", m{"id": "c2", "name": "agent", "input": m{"action": "wait"}})
	b.at(3*time.Second).emit("be-1", "agent.merge", m{"id": "be-1", "into": "main", "applied": []string{"a.go", "b.go"}})
	b.emit("be-1", "agent.state", m{"id": "be-1", "state": "idle", "turn": 1})
	b.emit("be-1", "agent.merge", m{"id": "be-1", "into": "main", "conflicts": []string{"a.go"}})
	s, err := LoadWith(b.dir, Options{Now: func() time.Time { return t0.Add(4 * time.Second) }})
	if err != nil {
		t.Fatal(err)
	}
	sum := s.Summary()
	if sum.Session.Children != 2 || sum.Agents.Spawns != 2 || sum.Agents.Worktrees != 1 || sum.Agents.Merges != 1 || sum.Agents.Conflicts != 1 {
		t.Errorf("session %+v totals %+v", sum.Session, sum.Agents)
	}
	tr := s.Tree()
	by := map[string]AgentView{}
	for _, a := range tr.Agents {
		by[a.ID] = a
	}
	if a := by["be-1"]; a.Parent != "main" || a.Work != "code" || a.Name != "be" || a.Model != "m2" || a.State != "idle" {
		t.Errorf("be-1 = %+v", a)
	}
	if a := by["rv-1"]; a.Parent != "be-1" || a.Work != "review" {
		t.Errorf("rv-1 = %+v: a grandchild names its parent", a)
	}
	if a := by["main"]; a.State != "waiting" || a.Line != "waiting for its children" {
		t.Errorf("main = %+v: an open agent wait means the agent waits for its children", a)
	}
	if len(tr.Spawns) != 2 || tr.Spawns[0].ID != "rv-1" || tr.Spawns[1].Isolation != "worktree" {
		t.Errorf("spawns = %+v, want newest first", tr.Spawns)
	}
	if len(tr.Merges) != 2 || len(tr.Merges[0].Conflicts) != 1 || len(tr.Merges[1].Applied) != 2 || tr.Merges[1].Into != "main" {
		t.Errorf("merges = %+v, want newest first", tr.Merges)
	}
	if len(tr.Minutes) == 0 || tr.Minutes[0].Spawns != 2 || tr.Minutes[0].Merges != 1 {
		t.Errorf("minutes = %+v", tr.Minutes)
	}
}
