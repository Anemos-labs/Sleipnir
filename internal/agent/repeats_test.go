package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
)

// loopEvents counts the agent.stuck events of the looped-answer kind.
func loopEvents(r *rig) int {
	n := 0
	for _, e := range r.log.OfType(events.TypeAgentStuck) {
		var p struct{ Phase string }
		_ = json.Unmarshal(e.Data, &p)
		if p.Phase == "loop" {
			n++
		}
	}
	return n
}

// loopWork is a responder that says answer and calls echo while its turn count is under n, then answers without a call:
// the model that keeps saying the same thing while it "works" is going in circles.
func loopWork(answer string, n int) mock.Responder {
	return func(c *mock.Call) mock.Reply {
		if assistantTurns(c) < n {
			return mock.Reply{Text: answer, ToolCalls: []mock.ToolCall{{ID: fmt.Sprintf("c%d", assistantTurns(c)), Name: "echo", Args: `{"q":"1"}`}}}
		}
		return mock.Reply{Text: answer}
	}
}

// A model that says the same thing over and over (a stuck small model, or one facing a refusal it cannot get round) is told
// so and sent on, never stopped for it.
func TestRepeatedAnswersAreNudgedNotStopped(t *testing.T) {
	const answer = "I cannot find a way to do this. I cannot find a way to do this."
	r := newRig(t, rigOpts{noCompact: true, steps: 30}, loopWork(answer, 2))
	res, err := r.agent.Run(context.Background(), "fix it")
	if err != nil {
		t.Fatal(err)
	}
	if n := loopEvents(r); n == 0 {
		t.Fatal("the model said the same answer every turn and got no nudge")
	}
	if !strings.Contains(res.Text, "I cannot find a way") {
		t.Fatalf("the run ended without the model's answer: %q", res.Text)
	}
	noted := false
	for _, turn := range r.agent.Thread().Snapshot().Turns {
		for _, b := range turn.Blocks {
			if b.Kind == core.BlockText && strings.HasPrefix(b.Text, "[harness] You have said the same thing") {
				noted = true
			}
		}
	}
	if !noted {
		t.Fatal("the loop nudge is not in the thread")
	}
}

// Different answers are not a loop, however many there are.
func TestDifferentAnswersAreNeverNudged(t *testing.T) {
	r := newRig(t, rigOpts{noCompact: true, steps: 8}, func(c *mock.Call) mock.Reply {
		i := assistantTurns(c)
		rep := mock.Reply{Text: fmt.Sprintf("answer number %d", i)}
		if i < 5 {
			rep.ToolCalls = []mock.ToolCall{{ID: fmt.Sprintf("c%d", i), Name: "echo", Args: `{"q":"1"}`}}
		}
		return rep
	})
	res, err := r.agent.Run(context.Background(), "go")
	if err != nil {
		t.Fatal(err)
	}
	if n := loopEvents(r); n != 0 {
		t.Fatalf("%d loop nudges for different answers, want 0", n)
	}
	if !strings.Contains(res.Text, "answer number") {
		t.Fatalf("the run ended without the model's answer: %q", res.Text)
	}
}

// The nudge is bounded: a model that will not stop repeating is asked at most maxAnswerRepeatNudges times in a run, then
// its answer is taken as the run's answer, as it always was. The nudge never loops itself.
func TestTheLoopNudgeIsBounded(t *testing.T) {
	const answer = "same same same"
	// Every third response is a plain repeat (no call); the streak rebuilds after each nudge, so the bound is only reached
	// through repeats that stack up between them.
	r := newRig(t, rigOpts{noCompact: true, steps: 50}, func(c *mock.Call) mock.Reply {
		i := assistantTurns(c)
		if i%3 != 2 {
			return mock.Reply{Text: answer, ToolCalls: []mock.ToolCall{{ID: fmt.Sprintf("c%d", i), Name: "echo", Args: `{"q":"1"}`}}}
		}
		return mock.Reply{Text: answer}
	})
	res, err := r.agent.Run(context.Background(), "go")
	if err != nil {
		t.Fatal(err)
	}
	if n := loopEvents(r); n != 3 {
		t.Fatalf("%d loop nudges, want exactly 3 (bounded)", n)
	}
	if !strings.Contains(res.Text, "same same same") {
		t.Fatalf("the run ended without the model's answer: %q", res.Text)
	}
}

// Whitespace and case differences are the model re-saying the same thing.
func TestNormalizationIgnoresWhitespaceAndCase(t *testing.T) {
	var replies = []string{"  The Build\nIs Broken  ", "the build is broken", "THE BUILD IS BROKEN"}
	r := newRig(t, rigOpts{noCompact: true, steps: 30}, func(c *mock.Call) mock.Reply {
		i := assistantTurns(c)
		if i >= len(replies) {
			return mock.Reply{Text: "fixed it"}
		}
		rep := mock.Reply{Text: replies[i]}
		if i < 2 {
			rep.ToolCalls = []mock.ToolCall{{ID: fmt.Sprintf("c%d", i), Name: "echo", Args: `{"q":"1"}`}}
		}
		return rep
	})
	res, err := r.agent.Run(context.Background(), "go")
	if err != nil {
		t.Fatal(err)
	}
	if n := loopEvents(r); n != 1 {
		t.Fatalf("%d loop nudges for the same answer in different cases and spacing, want 1", n)
	}
	if !strings.Contains(res.Text, "fixed it") {
		t.Fatalf("the run ended without the new answer: %q", res.Text)
	}
}
