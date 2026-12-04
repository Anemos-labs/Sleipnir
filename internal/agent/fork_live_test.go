package agent_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
)

// newestLive is the last <live> block of a request's messages.
func newestLive(c *mock.Call) string {
	var all strings.Builder
	for _, m := range c.Messages {
		all.WriteString(m.Content)
		all.WriteString("\n")
	}
	s := all.String()
	i := strings.LastIndex(s, "<live")
	if i < 0 {
		return ""
	}
	if j := strings.Index(s[i:], "</live>"); j >= 0 {
		return s[i : i+j+len("</live>")]
	}
	return s[i:]
}

// A child forked from a parent whose live view (its plan, its children) is persisted in the conversation must not read that view as its
// own: the newest <live> block of the child's first request says what is the child's, even when the child has no plan and no children.
func TestAForkedChildDoesNotReadItsParentsLiveViewAsItsOwn(t *testing.T) {
	const parentView = "<live plan>\nYour plan (the plan tool changes it):\n- [ ] the parent's own step\n</live>"
	persist := func(id string, view func() []core.Block) func(*agent.Config) {
		return func(c *agent.Config) {
			c.ID, c.HotMode = id, kv.HotPersist
			c.Hot = func(string) []core.Block { return view() }
		}
	}
	parent := newLimRig(t, persist("main", func() []core.Block { return []core.Block{core.Text(parentView)} }), nil,
		func(*mock.Call) mock.Reply { return mock.Reply{Text: "done"} })
	if _, err := parent.agent.Run(context.Background(), "plan the work"); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var first string
	child := newLimRig(t, persist("c1", func() []core.Block { return nil }), nil, func(c *mock.Call) mock.Reply {
		mu.Lock()
		defer mu.Unlock()
		if first == "" {
			first = newestLive(c) + " "
		}
		return mock.Reply{Text: "done"}
	})
	if err := child.agent.Fork(parent.agent.Snapshot(), "that child is you"); err != nil {
		t.Fatal(err)
	}
	if _, err := child.agent.Run(context.Background(), "your part"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Contains(first, "the parent's own step") || !strings.Contains(first, "Nothing open") {
		t.Fatalf("the child's first request shows its parent's live view as the newest one:\n%s", first)
	}
}
