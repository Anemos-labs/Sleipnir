package agent_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/provider/mock"
)

// The last tool result of every batch ends with the meter: the step (of the run's last one, at a fixed step limit) and how long
// the run has taken. The turn still ends with the tool's answer, and the first request, before any tool ran, has no meter.
func TestToolResultsEndWithTheMeter(t *testing.T) {
	var mu sync.Mutex
	var last []string
	step := 0
	r := newRig(t, rigOpts{noCompact: true}, func(c *mock.Call) mock.Reply {
		mu.Lock()
		defer mu.Unlock()
		step++
		m := c.Messages[len(c.Messages)-1]
		last = append(last, m.Role+": "+m.Content)
		if step > 2 {
			return mock.Reply{Text: "done"}
		}
		return mock.Reply{ToolCalls: []mock.ToolCall{{ID: fmt.Sprintf("c%d", step), Name: "echo", Args: `{}`}}}
	})
	if _, err := r.agent.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(last) != 3 || strings.Contains(last[0], "[meter]") {
		t.Fatalf("last messages %q: want three requests, the first without a meter", last)
	}
	for i, want := range []string{"[meter] step 1 of 200 · ", "[meter] step 2 of 200 · "} {
		m := last[i+1]
		if !strings.HasPrefix(m, "tool: ") || !strings.Contains(m, want) || !strings.HasSuffix(m, " elapsed") {
			t.Errorf("request %d ends with %q: want the tool's answer with %q at its end", i+2, m, want)
		}
	}
}
