package agent_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/provider"
)

type repeatCallProvider struct{ n int }

func (p *repeatCallProvider) Profile() provider.Profile {
	return provider.Profile{Name: "repeat", Dialect: "openai-chat", Cache: cost.OpenAICacheModel()}
}

func (p *repeatCallProvider) Do(ctx context.Context, req *provider.Request, on func(provider.Event)) (*provider.Response, error) {
	if on != nil {
		on(provider.Event{Kind: provider.EvStart})
		for i := 0; i < 4; i++ {
			on(provider.Event{Kind: provider.EvToolStart, Index: i, ToolName: "big"})
			on(provider.Event{Kind: provider.EvToolDelta, Index: i, Text: `{"i":0}`})
		}
	}
	p.n++
	return &provider.Response{ID: fmt.Sprintf("repeat-%d", p.n), Model: "arv-1", Turn: core.Turn{Role: core.RoleAssistant},
		Usage: core.Usage{InputTokens: 100, OutputTokens: 20}, Stop: core.StopToolUse}, nil
}

func TestRepeatedFinalCallRecordsUsageBeforeStopping(t *testing.T) {
	p := &repeatCallProvider{}
	a, log := newARV(t, p, arvRigOpts{maxSteps: 10})
	_, err := a.Run(context.Background(), "go")
	if !errors.Is(err, agent.ErrRepeatedCalls) {
		t.Fatalf("err = %v, want ErrRepeatedCalls", err)
	}
	u, usd := a.Usage()
	if u.InputTokens == 0 || u.OutputTokens == 0 || usd <= 0 {
		t.Fatalf("a stopped response was not accounted for: %+v $%v", u, usd)
	}
	seen := false
	for _, e := range log.OfType(events.TypeModelResponse) {
		if strings.Contains(string(e.Data), `"cost_usd"`) {
			seen = true
		}
	}
	if !seen {
		t.Error("no model response event was recorded for the stopped response")
	}
}
