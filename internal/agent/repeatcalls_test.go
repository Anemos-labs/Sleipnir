package agent

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/provider"
)

func TestRepeatWatchCountsLastCall(t *testing.T) {
	watch := repeatWatch{}
	for i := 0; i < repeatedCallLimit; i++ {
		if watch.observe(provider.Event{Kind: provider.EvToolStart, Index: i, ToolName: "bash"}) {
			t.Fatalf("call %d tripped the guard before its arguments were read", i)
		}
		if watch.observe(provider.Event{Kind: provider.EvToolDelta, Index: i, Text: `{"command":"same"}`}) {
			t.Fatalf("call %d tripped the guard early", i)
		}
	}
	if !watch.finish() {
		t.Fatal("the final repeated call was not counted")
	}
}

func TestRepeatWatchFinishCountsOnlyRepeatedCalls(t *testing.T) {
	watch := repeatWatch{}
	for i := 0; i < repeatedCallLimit-1; i++ {
		if watch.observe(provider.Event{Kind: provider.EvToolStart, Index: i, ToolName: "bash"}) ||
			watch.observe(provider.Event{Kind: provider.EvToolDelta, Index: i, Text: `{"command":"same"}`}) {
			t.Fatal("an early call tripped the guard")
		}
	}
	if watch.finish() {
		t.Fatal("fewer calls than the limit tripped the guard")
	}
}
