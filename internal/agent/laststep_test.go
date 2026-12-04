package agent_test

import (
	"context"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/provider/mock"
)

// An answer given on the run's last step ends the run with that answer: a note that sends it back would have no step left to be
// answered in, and turned a finished run into a step-limit error.
func TestAnAnswerOnTheLastStepIsNotSentBack(t *testing.T) {
	r := newRig(t, rigOpts{noCompact: true, steps: 2, planOpen: func(string) int { return 1 }}, func(c *mock.Call) mock.Reply {
		if assistantTurns(c) == 0 {
			return mock.Reply{ToolCalls: []mock.ToolCall{{ID: "c1", Name: "echo", Args: `{}`}}}
		}
		return mock.Reply{Text: "all done"}
	})
	res, err := r.agent.Run(context.Background(), "do the thing")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Text != "all done" || res.Steps != 2 {
		t.Fatalf("result = %+v", res)
	}
}
