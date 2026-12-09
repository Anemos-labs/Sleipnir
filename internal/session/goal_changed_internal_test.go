package session

import (
	"context"
	"sync"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/plan"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// stubProvider answers nothing: it only satisfies agent.Config's non-nil provider check.
type stubProvider struct{ provider.Provider }

func (stubProvider) Do(context.Context, *provider.Request, func(provider.Event)) (*provider.Response, error) {
	return nil, &provider.Error{Kind: provider.ErrNetwork, Message: "stub"}
}

// goalChanged marks only the main agent's plan, and only a goal whose last verdict predates it: the flag is what tells the page
// the verdict on screen is not current. A child's plan and a goal with no verdict say nothing.
func TestGoalChangedMarksOnlyTheMainPlansVerdict(t *testing.T) {
	s := &Session{}
	if s.goalChanged("main", []plan.Item{{Step: "a", Status: "pending"}}); s.goal != nil {
		t.Fatal("no goal: nothing to mark")
	}

	g := goal.New("ship it")
	g.Reason = "nothing was run"
	g.Verdicts = append(g.Verdicts, "continue: nothing was run")
	s.goal = g
	a, err := agent.New(agent.Config{ID: "main", Provider: stubProvider{}, Tools: tools.NewRegistry(),
		Const: kv.NewLayer("c", kv.KindConst, 1, []kv.Segment{{Text: "test"}}), Events: events.NewMemLog(), Params: core.Params{MaxTokens: 64}})
	if err != nil {
		t.Fatal(err)
	}
	s.Agent = a // Main() returns the agent the session holds

	s.goalChanged("child-1", []plan.Item{{Step: "a", Status: "pending"}})
	if g.Unjudged {
		t.Fatal("a child agent's plan change must not mark the goal unjudged")
	}
	s.goalChanged("main", []plan.Item{{Step: "a", Status: "pending"}})
	if !g.Unjudged {
		t.Fatal("the main agent's plan change must mark the goal unjudged")
	}

	// A met goal keeps its verdict: the work is done, whatever the plan says.
	g2 := goal.New("ship it")
	g2.Reason, g2.Done = "the tests passed", true
	s.goal = g2
	s.goalChanged("main", []plan.Item{{Step: "a", Status: "pending"}})
	if g2.Unjudged {
		t.Fatal("a met goal must not be marked unjudged")
	}
}

// The plan tool marks the goal on the running turn's goroutine while a host may save the same goal beside the turn (the web
// interface's /goal pause acts at once): the mark and the record are taken under one lock, so the race detector finds nothing.
func TestGoalChangedAndSaveGoalDoNotRace(t *testing.T) {
	log, err := events.Open(t.TempDir(), "goal-race")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	s := &Session{Log: log}
	a, err := agent.New(agent.Config{ID: "main", Provider: stubProvider{}, Tools: tools.NewRegistry(),
		Const: kv.NewLayer("c", kv.KindConst, 1, []kv.Segment{{Text: "test"}}), Events: events.NewMemLog(), Params: core.Params{MaxTokens: 64}})
	if err != nil {
		t.Fatal(err)
	}
	s.Agent = a
	g := goal.New("ship it")
	g.Reason = "nothing was run"
	g.Verdicts = append(g.Verdicts, "continue: nothing was run")
	s.SaveGoal(g)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 200 {
			s.goalChanged("main", nil)
			s.mu.Lock()
			g.Unjudged = false // a judged turn clears it, so the next change marks it again
			s.mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		for range 200 {
			s.SaveGoal(g)
		}
	}()
	wg.Wait()
}
