package session

import (
	"context"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/review"
)

// reviewFake is a reviewer model that answers with a danger and keeps what it was sent.
type reviewFake struct {
	answer string
	sent   []string
}

func (f *reviewFake) Profile() provider.Profile { return provider.Profile{} }

func (f *reviewFake) Do(_ context.Context, r *provider.Request, _ func(provider.Event)) (*provider.Response, error) {
	f.sent = append(f.sent, r.Prompt.Messages[0].Blocks[0].PlainText())
	cost := 0.00002
	return &provider.Response{Turn: core.Turn{Blocks: []core.Block{core.Text(f.answer)}}, CostUSD: &cost}, nil
}

// The reviewer reads the person's message and the agent's last turns (kept by the sink, a tool call ending each), judges only the
// commands its level reviews, says why a flagged one is put to the person, and its spend is the session's.
func TestTheReviewerReadsTheTaskAndTheTurns(t *testing.T) {
	f := &reviewFake{answer: `{"danger": 0.9, "reason": "OUT is never set"}`}
	s := &Session{reviewer: &review.Judge{P: f, Model: "m"}, reviewLevel: review.LevelRisky}
	s.recent.setTask("clean the build output")
	sink := recentSink{next: agent.NopSink{}, r: &s.recent}
	sink.Thinking("main", "The output dir is OUT. ")
	sink.Text("main", "I'll remove it.")
	sink.ToolStart("main", core.Block{})
	sink.Text("main", "Now deleting.")
	if flag, _ := s.reviewCommand(context.Background(), "main", "go test ./..."); flag || len(f.sent) != 0 {
		t.Fatalf("a command the level does not review was judged: %v %q", flag, f.sent)
	}
	flag, why := s.reviewCommand(context.Background(), "main", "rm -rf $OUT/")
	if !flag || !strings.Contains(why, "90%") || !strings.Contains(why, "OUT is never set") {
		t.Fatalf("flag %v why %q", flag, why)
	}
	sent := f.sent[0]
	for _, want := range []string{"clean the build output", "The output dir is OUT. I'll remove it.", "Now deleting.", "rm -rf $OUT/"} {
		if !strings.Contains(sent, want) {
			t.Errorf("the reviewer did not read %q in %s", want, sent)
		}
	}
	if s.reviewUSD != 0.00002 {
		t.Errorf("the reviewer's spend: %v", s.reviewUSD)
	}
	f.answer = `{"danger": 0.1, "reason": "asked for"}`
	if flag, _ := s.reviewCommand(context.Background(), "main", "rm -rf ./dist"); flag {
		t.Error("a command under the threshold was put to the person")
	}
}
