package translate

import (
	"fmt"

	"github.com/anemos-labs/sleipnir/internal/events"
	"testing"
	"time"
)

// The main agent's plan carries each step's estimate and milestone, which the page weighs the goal's progress by; a plan with
// neither sends neither field.
func TestAPlanCarriesItsEstimatesAndMilestones(t *testing.T) {
	start := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	h := newHarness(t, Config{StartedAt: start})
	h.feed(
		ev(1, start.Add(time.Second), "main", "tool.call", map[string]any{"id": "p1", "name": "plan", "input": map[string]any{"items": []map[string]any{
			{"step": "api", "status": "doing", "effort": 2, "milestone": "m1"}, {"step": "ui", "effort": "6h", "milestone": "M2"}, {"step": "release"}}}}),
		ev(2, start.Add(2*time.Second), "main", "tool.call", map[string]any{"id": "p2", "name": "plan", "input": map[string]any{"items": []map[string]any{
			{"step": "just this"}}}}),
	)
	plans := ofKind(h.decoded(), "plan")
	if len(plans) != 2 {
		t.Fatalf("plans: %v", plans)
	}
	if got := fmt.Sprint(plans[0]["eff"], plans[0]["mile"]); got != "[2 6 0] [M1 M2 ]" {
		t.Errorf("weighed plan: %v", plans[0])
	}
	if _, ok := plans[1]["eff"]; ok {
		t.Errorf("a plan without estimates: %v", plans[1])
	}
	if _, ok := plans[1]["mile"]; ok {
		t.Errorf("a plan without milestones: %v", plans[1])
	}
}

// A plan call the tool refused does not stay on the page: the plan before it is shown again.
func TestARefusedPlanIsTakenBack(t *testing.T) {
	start := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	h := newHarness(t, Config{StartedAt: start})
	h.feed(
		ev(1, start.Add(time.Second), "main", "tool.call", map[string]any{"id": "p1", "name": "plan", "input": map[string]any{"items": []map[string]any{{"step": "kept"}}}}),
		ev(2, start.Add(2*time.Second), "main", "tool.result", map[string]any{"id": "p1", "name": "plan", "error": false}),
		ev(3, start.Add(3*time.Second), "main", "tool.call", map[string]any{"id": "p2", "name": "plan", "input": map[string]any{"items": []map[string]any{{"step": "refused"}}}}),
		ev(4, start.Add(4*time.Second), "main", "tool.result", map[string]any{"id": "p2", "name": "plan", "error": true}),
	)
	plans := ofKind(h.decoded(), "plan")
	if len(plans) == 0 || fmt.Sprint(plans[len(plans)-1]["steps"]) != "[kept]" {
		t.Fatalf("plans: %v", plans)
	}
}

// The page's plan is the plan tool's: a call that leaves out finished steps shows them still, a plan the person cleared is empty
// and the next one is not merged with it, and a goal's start starts the plan over.
func TestThePagesPlanKeepsFinishedStepsUntilCleared(t *testing.T) {
	start := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	h := newHarness(t, Config{StartedAt: start})
	call := func(seq uint64, id string, items ...map[string]any) events.Event {
		return ev(seq, start.Add(time.Duration(seq)*time.Second), "main", "tool.call", map[string]any{"id": id, "name": "plan", "input": map[string]any{"items": items}})
	}
	h.feed(
		call(1, "p1", map[string]any{"step": "read", "status": "done"}, map[string]any{"step": "write", "status": "doing"}),
		call(2, "p2", map[string]any{"step": "test", "status": "doing"}),
		ev(3, start.Add(3*time.Second), "main", "plan.clear", map[string]any{}),
		call(4, "p3", map[string]any{"step": "anew", "status": "doing"}),
		ev(5, start.Add(5*time.Second), "", "goal.start", map[string]any{"objective": "x"}),
		call(6, "p4", map[string]any{"step": "goal step", "status": "doing"}),
	)
	var got []string
	for _, p := range ofKind(h.decoded(), "plan") {
		got = append(got, fmt.Sprint(p["steps"], p["st"]))
	}
	want := []string{"[read write] [done act]", "[read test] [done act]", "[] []", "[anew] [act]", "[goal step] [act]"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("plans:\n got %v\nwant %v", got, want)
	}
}
