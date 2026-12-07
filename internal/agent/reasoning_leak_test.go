package agent_test

import (
	"context"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
)

// A model whose reasoning holds the markup of a tool call (the gateway cut the call out of the stream, or the model wrote
// it as plain text) and made no call ends nothing: it is told the call did not come with it, and the work goes on. Before
// this the run ended on the empty answer, with no tool run and nothing said.
func TestToolCallMarkupInReasoningDoesNotEndTheRun(t *testing.T) {
	const markup = `to=functions.read {"path":"c.go"}`
	r := newRig(t, rigOpts{noCompact: true, steps: 20}, func(c *mock.Call) mock.Reply {
		if assistantTurns(c) == 0 {
			return mock.Reply{Reasoning: "Let me read the file: " + markup + " and then edit it."}
		}
		return mock.Reply{Reasoning: "still thinking about " + markup, Text: "done: nothing to change"}
	})
	res, err := r.agent.Run(context.Background(), "fix it")
	if err != nil {
		t.Fatal(err)
	}
	if res.Steps < 2 {
		t.Fatalf("steps %d: the reasoning markup ended the run instead of being sent back", res.Steps)
	}
	if res.Text != "done: nothing to change" {
		t.Fatalf("answer %q: the run did not carry on to the next answer", res.Text)
	}
	if n := leakEvents(r); n != 1 {
		t.Fatalf("%d leak notes, want 1 (the reasoning markup)", n)
	}
	noted := false
	for _, turn := range r.agent.Thread().Snapshot().Turns {
		for _, b := range turn.Blocks {
			if b.Kind == core.BlockText && strings.HasPrefix(b.Text, "[harness] Your last response held part of your chat format") && strings.Contains(b.Text, "to=functions.read") {
				noted = true
			}
		}
	}
	if !noted {
		t.Fatal("the note that names the leaked markup is not in the thread")
	}
}

// Reasoning with no markup is no leak: a model that thinks and answers is left alone.
func TestReasoningWithoutMarkupIsNoLeak(t *testing.T) {
	const text = "the plan is to read the file, edit it, and run the tests"
	r := newRig(t, rigOpts{noCompact: true, steps: 5}, func(*mock.Call) mock.Reply {
		return mock.Reply{Reasoning: "to read: the file (no markup here), then edit"}
	})
	res, err := r.agent.Run(context.Background(), "go")
	if err != nil {
		t.Fatal(err)
	}
	if res.Steps != 1 || leakEvents(r) != 0 || strings.Contains(res.Text, "to read") {
		t.Fatalf("steps %d, %d leak notes, text %q: plain reasoning must be left alone", res.Steps, leakEvents(r), res.Text)
	}
}

// A response that carries the markup in both reasoning and answer is nudged once as an answer leak (the answer path), not
// twice.
func TestMarkupInBothReasoningAndAnswerIsOneNudge(t *testing.T) {
	r := newRig(t, rigOpts{noCompact: true, steps: 20}, func(c *mock.Call) mock.Reply {
		if assistantTurns(c) == 0 {
			return mock.Reply{Reasoning: "let me call it: to=functions.read", Text: "to=functions.read {\"path\":\"c.go\"}"}
		}
		return mock.Reply{Text: "done"}
	})
	res, err := r.agent.Run(context.Background(), "fix it")
	if err != nil {
		t.Fatal(err)
	}
	if res.Steps != 2 || leakEvents(r) != 1 {
		t.Fatalf("steps %d, %d leak notes, want 2 steps and 1 note (the answer path first)", res.Steps, leakEvents(r))
	}
}
