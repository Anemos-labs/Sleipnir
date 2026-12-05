package agent_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
)

// A child that one of several calls of a response started knows that call as its own start, and no other.
func TestAForkedChildKnowsWhichCallStartedIt(t *testing.T) {
	var mu sync.Mutex
	var seen string
	r := newRig(t, rigOpts{noCompact: true}, func(c *mock.Call) mock.Reply {
		var b strings.Builder
		for _, m := range c.Messages {
			b.WriteString(m.Content + "\n")
		}
		mu.Lock()
		seen = b.String()
		mu.Unlock()
		return mock.Reply{Text: "done"}
	})
	s := agent.Snapshot{NextTurn: 3, Turns: []core.Turn{
		{ID: 1, Role: core.RoleUser, Origin: core.OriginUser, Blocks: []core.Block{core.Text("split the work")}},
		{ID: 2, Role: core.RoleAssistant, Blocks: []core.Block{
			core.ToolUse("c1", "echo", []byte(`{"child":1}`)), core.ToolUse("c2", "echo", []byte(`{"child":2}`)),
			core.ToolUse("c3", "echo", []byte(`{"cmd":"ls"}`))}},
	}}
	if err := r.agent.ForkAt(s, "c2", "STARTED-YOU"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.agent.Run(context.Background(), "your part"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if n := strings.Count(seen, "STARTED-YOU"); n != 1 {
		t.Errorf("%d calls say they started the child:\n%s", n, seen)
	}
	if n := strings.Count(seen, "in the same response that started you"); n != 2 {
		t.Errorf("%d other calls say what they are", n)
	}
}
