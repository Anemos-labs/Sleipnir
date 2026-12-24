package agent_test

import (
	"context"
	"errors"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
)

// Preserve the last answer without another request, but do not report an unfinished plan as successful.
func TestAnAnswerOnTheLastStepIsNotSentBack(t *testing.T) {
	r := newRig(t, rigOpts{noCompact: true, steps: 2, planOpen: func(string) int { return 1 }}, func(c *mock.Call) mock.Reply {
		if assistantTurns(c) == 0 {
			return mock.Reply{ToolCalls: []mock.ToolCall{{ID: "c1", Name: "echo", Args: `{}`}}}
		}
		return mock.Reply{Text: "all done"}
	})
	res, err := r.agent.Run(context.Background(), "do the thing")
	if !errors.Is(err, agent.ErrStuck) {
		t.Fatalf("run: %v", err)
	}
	if res.Text != "all done" || res.Steps != 2 {
		t.Fatalf("result = %+v", res)
	}
}
