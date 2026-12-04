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
)

// builder calls the big tool n times, then answers.
func builder(n int32, compactor func(*mock.Call) string) mock.Responder {
	var step atomic.Int32
	return func(c *mock.Call) mock.Reply {
		if isCompactor(c) {
			return mock.Reply{Text: compactor(c)}
		}
		if s := step.Add(1); s <= n {
			return mock.Reply{Text: fmt.Sprintf("step %d", s), ToolCalls: []mock.ToolCall{{ID: fmt.Sprintf("call_%d", s), Name: "big", Args: fmt.Sprintf(`{"step":%d}`, s)}}}
		}
		return mock.Reply{Text: "all done"}
	}
}

// An agent forked on its parent's model starts with the parent's prompt, which is in the cache: nothing rewrites it first.
func TestAForkDoesNotRewriteItsParentsPrompt(t *testing.T) {
	parent := newRig(t, rigOpts{noCompact: true}, builder(20, compactorPatch(3)))
	if _, err := parent.agent.Run(context.Background(), "build it"); err != nil {
		t.Fatal(err)
	}
	child := newRig(t, rigOpts{planner: tokenPlanner()}, builder(0, compactorPatch(3)))
	if err := child.agent.Fork(parent.agent.Snapshot(), "that child is you"); err != nil {
		t.Fatal(err)
	}
	if _, err := child.agent.Run(context.Background(), "your part"); err != nil {
		t.Fatal(err)
	}
	if c := child.log.OfType(events.TypeCompactCommit); len(c) > 0 {
		t.Errorf("the fork's first request follows a compaction: %s", c[0].Data)
	}
}

// A patch that keeps almost the whole thread would be followed by another at once: its notes are used, and more is folded.
func TestAPatchThatKeepsTooMuchIsCutFurther(t *testing.T) {
	pl := tokenPlanner()
	pl.SoftThreadTokens, pl.MinThreadTokens = 6500, 2000
	r := newRig(t, rigOpts{planner: pl, mock: mock.Config{Engine: mock.EngineConfig{BlockTokens: 16, MinCacheTokens: 64}}}, builder(30, compactorPatch(3)))
	if _, err := r.agent.Run(context.Background(), "build it"); err != nil {
		t.Fatal(err)
	}
	ready := 0
	for _, e := range r.log.OfType(events.TypeCompactPatch) {
		var d struct {
			Stage    string   `json:"stage"`
			Fallback bool     `json:"fallback"`
			Retained int      `json:"retained_tokens"`
			Warnings []string `json:"warnings"`
		}
		_ = json.Unmarshal(e.Data, &d)
		if d.Stage != "ready" {
			continue
		}
		if ready++; ready > 1 {
			break // the mock names the same turn again, which is folded by now
		}
		if d.Fallback || d.Retained > 6500/2*3/2 || !strings.Contains(strings.Join(d.Warnings, "|"), "more was folded") {
			t.Errorf("patch: %s", e.Data)
		}
	}
	if ready == 0 {
		t.Fatal("no compaction ran")
	}
}
