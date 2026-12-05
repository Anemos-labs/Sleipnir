package agent_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
)

// A model that calls tools silently is reminded, once per streak, to say what it found; one that talks is left alone.
func TestSilentToolStreakIsRemindedToNarrate(t *testing.T) {
	for _, talk := range []bool{false, true} {
		var mu sync.Mutex
		var seen []int
		step, last := 0, 0
		r := newRig(t, rigOpts{noCompact: true, narrate: 3}, func(c *mock.Call) mock.Reply {
			mu.Lock()
			defer mu.Unlock()
			step++
			n := 0
			for _, m := range c.Messages {
				n += strings.Count(m.Content, "without a word")
			}
			if n > last {
				seen = append(seen, step)
				last = n
			}
			if step > 8 {
				return mock.Reply{Text: "done"}
			}
			text := ""
			if talk {
				text = fmt.Sprintf("step %d looked fine", step)
			}
			return mock.Reply{Text: text, ToolCalls: []mock.ToolCall{{ID: fmt.Sprintf("c%d", step), Name: "echo", Args: `{}`}}}
		})
		if _, err := r.agent.Run(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		got := append([]int(nil), seen...)
		mu.Unlock()
		if talk && len(got) != 0 {
			t.Fatalf("a talking model was reminded at %v", got)
		}
		if !talk && (len(got) != 2 || got[0] != 4 || got[1] != 7) {
			t.Fatalf("reminders at %v, want after the 3rd and 6th silent responses", got)
		}
		if n := len(r.log.OfType(agent.TypeNarrate)); !talk && n != 2 {
			t.Fatalf("%d narrate events", n)
		}
	}
}
