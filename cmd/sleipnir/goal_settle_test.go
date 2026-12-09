package main

import (
	"context"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// A turn the person stopped with every milestone met: judgeTurn asks the judge on a context the stop did not cancel, the goal is
// met and dropped, and the pause note does not stay to contradict it. A session reopened with such a goal: loadGoal asks the judge,
// drops the met goal and saves that, so the next load finds none.
func TestAStoppedOrReopenedGoalWithItsWorkFinishedIsSettled(t *testing.T) {
	judge := 0
	s := chatSessionWith(t, true, nil, nil, func(c *mock.Call) mock.Reply {
		if strings.Contains(c.System, "You judge whether a coding agent") {
			judge++
			return mock.Reply{Text: `{"verdict":"done","reason":"the migration applied","left":[],"milestones":[{"id":"M1","met":true,"evidence":"record 3"}]}`}
		}
		return mock.Reply{Text: "Completed the objective"}
	})
	newGoal := func() *goal.State {
		g := goal.New("apply the migration")
		s.SaveGoal(g)
		if _, err := s.Run(context.Background(), goal.Start(g)); err != nil {
			t.Fatal(err)
		}
		g.Milestones = []goal.Milestone{{ID: "M1", Text: "the migration applies", Met: true, Evidence: "record 3"}}
		return g
	}

	g := newGoal()
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	note, next, j := judgeTurn(stopped, s, &g, context.Canceled)
	if g != nil || judge == 0 || !j.Judged || next != "" || note != "" {
		t.Fatalf("a stopped turn: goal %v, judge calls %d, judged %v, next %q, note %q", g, judge, j.Judged, next, note)
	}

	// a session that stopped with the goal unfinished, reopened in the same directory: LoadGoal says the chat was restarted
	g = newGoal()
	s.SaveGoal(g)
	dir := s.Dir
	s.Close()
	before := judge
	r := chatSessionWith(t, true, nil, func(o *session.Options) { o.Dir, o.Resume = dir, dir }, func(c *mock.Call) mock.Reply {
		if strings.Contains(c.System, "You judge whether a coding agent") {
			judge++
			return mock.Reply{Text: `{"verdict":"done","reason":"the migration applied","left":[],"milestones":[{"id":"M1","met":true,"evidence":"record 3"}]}`}
		}
		return mock.Reply{Text: "ok"}
	})
	got, note := loadGoal(context.Background(), r)
	if got != nil || judge == before || !strings.HasPrefix(note, "goal met") {
		t.Fatalf("a reopened goal: %+v, judge calls %d, note %q", got, judge-before, note)
	}
	if again := r.LoadGoal(); again != nil {
		t.Fatalf("the met goal was not saved as ended: the next load finds %+v", again)
	}
}
