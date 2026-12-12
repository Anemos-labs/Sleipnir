package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// stepFoldRig runs an agent that calls the big tool before steps, marks its plan's step done with the mark tool, then calls it after
// more times; test says what the run's test command does just before the mark ("" none, "pass", "fail").
func stepFoldRig(t *testing.T, before, after int, test string) *rig {
	t.Helper()
	var done atomic.Bool
	pl := tokenPlanner()
	// the planner compacts at 24k: a finished step folds from 12k, and nothing else compacts before the step is done
	pl.SoftThreadTokens, pl.HardThreadTokens = 24_000, 2_000_000
	var step atomic.Int32
	r := newRig(t, rigOpts{planner: pl, verifyHint: "go test ./...",
		doneSteps: func(string) []string {
			if done.Load() {
				return []string{"write the parser"}
			}
			return nil
		},
		tools: []fakeTool{
			{name: "big", run: func(json.RawMessage) *tools.Result {
				return &tools.Result{Text: strings.Repeat("build output line with details\n", 120)}
			}},
			{name: "mark", run: func(json.RawMessage) *tools.Result { done.Store(true); return &tools.Result{Text: "plan saved"} }},
			{name: "write", run: func(json.RawMessage) *tools.Result { return &tools.Result{Text: "wrote parser.go"} }},
			{name: "bash", run: func(json.RawMessage) *tools.Result {
				if test == "fail" {
					return &tools.Result{Text: "FAIL", Meta: map[string]any{"exit_code": 1}}
				}
				return &tools.Result{Text: "ok"}
			}},
		}}, func(c *mock.Call) mock.Reply {
		if isCompactor(c) {
			return mock.Reply{Text: strings.Replace(compactorPatch(before+1)(c), `{"keep_from"`, `{"summary":"The parser is written and its tests pass.","keep_from"`, 1)}
		}
		s := int(step.Add(1))
		call := func(name, args string) mock.Reply {
			return mock.Reply{Text: fmt.Sprintf("step %d", s), ToolCalls: []mock.ToolCall{{ID: fmt.Sprintf("call_%d", s), Name: name, Args: args}}}
		}
		switch {
		case s == 1:
			return call("write", `{"path":"parser.go","content":"package p"}`)
		case s <= before:
			return call("big", fmt.Sprintf(`{"step":%d}`, s))
		case s == before+1 && test != "":
			return call("bash", `{"command":"go test ./..."}`)
		case s == before+2:
			return call("mark", `{}`)
		case s <= before+2+after:
			return call("big", fmt.Sprintf(`{"step":%d}`, s))
		}
		return mock.Reply{Text: "all done"}
	})
	if _, err := r.agent.Run(context.Background(), "write the parser, then the printer"); err != nil {
		t.Fatal(err)
	}
	return r
}

// stepCommits are the steps the run's compaction commits folded ("" for a commit that was no step fold).
func stepCommits(r *rig) []string {
	var out []string
	for _, e := range r.log.OfType(events.TypeCompactCommit) {
		var d struct {
			Step string `json:"step"`
		}
		_ = json.Unmarshal(e.Data, &d)
		out = append(out, d.Step)
	}
	return out
}

// A plan step that is done once its tests passed after the last code edit is folded at the next boundary, and the commit names it.
func TestADoneAndCheckedStepIsFolded(t *testing.T) {
	r := stepFoldRig(t, 16, 16, "pass")
	if got := stepCommits(r); len(got) == 0 || got[0] != "write the parser" {
		t.Fatalf("commits %q, want a step fold of the parser step", got)
	}
}

// A step marked done without a passing test run after the code edit, or while the thread is far from its compaction point, is not
// folded.
func TestAStepIsFoldedOnlyWhenCheckedAndLarge(t *testing.T) {
	for _, c := range []struct {
		name          string
		before, after int
		test          string
	}{{"untested", 16, 16, ""}, {"failing", 16, 16, "fail"}, {"small", 2, 16, "pass"}} {
		t.Run(c.name, func(t *testing.T) {
			r := stepFoldRig(t, c.before, c.after, c.test)
			for _, got := range stepCommits(r) {
				if got != "" {
					t.Errorf("a step fold committed (%q); the planner's own compactions may", got)
				}
			}
			if len(r.log.OfType(events.TypeCompactPlan)) == 0 {
				t.Error("no compact.plan event says why the step was not folded")
			}
		})
	}
}
