package session_test

import (
	"context"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// A plan changed after the judge's verdict is a new requirement list: the verdict predates it and must not show as the current
// one. The goal is not paused by it: the turn the plan lands in is judged on the new plan when that turn ends.
func TestAPlanChangeAfterAVerdictMarksTheGoalUnjudged(t *testing.T) {
	repo := newRepo(t)
	calls := 0
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		if strings.Contains(c.System, "You judge whether a coding agent") {
			return mock.Reply{Text: `{"verdict":"continue","reason":"nothing was run","left":["run go build"]}`}
		}
		calls++
		switch calls {
		case 1: // the first turn: a claim, no work, no plan
			return mock.Reply{Text: "I think it is done"}
		case 2: // the continuation: the agent sets its plan
			return mock.Reply{Text: "setting the plan", ToolCalls: []mock.ToolCall{call("p1", "plan", map[string]any{"items": []map[string]any{
				{"step": "write a test", "status": "pending"},
				{"step": "run go build", "status": "pending"},
			}})}}
		}
		return mock.Reply{Text: "the plan is set"}
	})
	s, err := session.New(context.Background(), opts(t, repo, client, model))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	g := goal.New("make sure the project builds")
	s.SaveGoal(g)

	// A verdict has been given: the goal is judged and current.
	if _, err := s.Run(context.Background(), goal.Start(g)); err != nil {
		t.Fatal(err)
	}
	note, next := s.GoalTurn(context.Background(), g, nil)
	if g.Unjudged || !strings.Contains(note, "goal not met yet") {
		t.Fatalf("after the verdict: unjudged=%v note=%q", g.Unjudged, note)
	}
	if g.Reason == "" || len(g.Verdicts) == 0 {
		t.Fatalf("no verdict reason kept: %+v", g)
	}

	// The agent changes its plan with the plan tool.
	if _, err := s.Run(context.Background(), next); err != nil {
		t.Fatal(err)
	}
	if len(s.GoalPlan()) != 2 {
		t.Fatalf("the plan tool did not set the plan: %+v", s.GoalPlan())
	}
	if !g.Unjudged {
		t.Fatal("a plan changed after a verdict: the goal must be unjudged (the verdict predates the new plan)")
	}

	// The turn that carries the new plan is judged again: the verdict becomes current, and the goal still works.
	note, _, j := s.GoalJudged(context.Background(), g, nil)
	if !j.Judged || g.Unjudged || !strings.Contains(note, "goal not met yet") {
		t.Fatalf("after the next judgment: judged=%v unjudged=%v note=%q", j.Judged, g.Unjudged, note)
	}

	// A goal that never had a verdict is not marked: the flag says its last verdict predates something, and it has none.
	g2 := goal.New("x")
	s.SaveGoal(g2)
	if _, err := s.Run(context.Background(), "change the plan again"); err != nil {
		t.Fatal(err)
	}
	if g2.Unjudged {
		t.Fatal("a plan change with no verdict must not mark the goal unjudged")
	}
}
