//go:build unix

package shell

import (
	"strings"
	"testing"
)

// An agent with children at work that sends a command which only waits is answered with the agent tool's wait action, and the
// command does not run; with no children working, or for a command that does work, it runs.
func TestSleepPollAnsweredWhileChildrenWork(t *testing.T) {
	working := map[string]int{"parent": 2}
	h := newHarness(t, Options{Children: func(agent string) int { return working[agent] }})
	res := h.bash(h.env("parent"), `sleep 30; echo ran`)
	if !res.IsError || strings.Contains(res.Text, "ran") || !strings.Contains(res.Text, "wait action") || !strings.Contains(res.Text, "2 of your child agents") {
		t.Fatalf("poll from an agent with children: %+v", res)
	}
	if res := h.bash(h.env("parent"), `echo work`); res.IsError || !strings.Contains(res.Text, "work") {
		t.Fatalf("a command that works was not run: %+v", res)
	}
	working["parent"] = 0
	if res := h.bash(h.env("parent"), `for i in 1; do sleep 0.01; done; echo ran`); res.IsError || !strings.Contains(res.Text, "ran") {
		t.Fatalf("a poll with no children working was not run: %+v", res)
	}
}
