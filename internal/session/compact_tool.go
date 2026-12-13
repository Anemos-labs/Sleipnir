package session

import (
	"context"
	"encoding/json"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// compactTool uses the caller's environment so agents sharing the registry fold only their own context.
type compactTool struct{}

// Spec advertises an optional context fold, not a change to project files.
func (compactTool) Spec() core.ToolSpec {
	return core.ToolSpec{
		Name:         "compact",
		Description:  "Request a summary of older context after this tool batch. Use the meter to weigh space and payback against lost detail and cache reuse. Skip it near the end of a task.",
		InputSchema:  json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		NoTreeWrites: true,
	}
}

// Run requests compaction at the next boundary; the fold itself can still fail.
func (compactTool) Run(_ context.Context, c *tools.Call) (*tools.Result, error) {
	if len(c.Input) != 0 {
		var args map[string]json.RawMessage
		if json.Unmarshal(c.Input, &args) != nil || args == nil || len(args) != 0 {
			return tools.Errorf("compact takes no arguments; call it with {}"), nil
		}
	}
	if c.Env == nil || c.Env.RequestCompact == nil {
		return tools.Errorf("context compaction is unavailable for this agent"), nil
	}
	if err := c.Env.RequestCompact(); err != nil {
		return tools.Errorf("compact: %v", err), nil
	}
	return &tools.Result{Text: "Context compaction queued for after this tool batch."}, nil
}
