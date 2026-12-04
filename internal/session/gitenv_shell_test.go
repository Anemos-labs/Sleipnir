package session_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// The git hold reaches the commands the agents run with the bash tool: a script that pushes is held as a command that names the
// push is, because the environment that rewrites push addresses and runs the session's pre-push hook is the command's own.
func TestTheBashToolRunsWithTheGitHold(t *testing.T) {
	repo := newRepo(t)
	var out atomic.Value
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		if assistantTurns(c) == 0 {
			return mock.Reply{Text: "looking", ToolCalls: []mock.ToolCall{call("c1", "bash", map[string]any{
				"command": `echo "mode=$SLEIPNIR_GIT_MODE"; git config --get-regexp 'url\..*\.pushinsteadof|core\.hookspath' | wc -l | tr -d ' '`})}}
		}
		for _, m := range c.Messages {
			if m.Role == "tool" {
				out.Store(m.Content)
			}
		}
		return mock.Reply{Text: "done"}
	})
	o := opts(t, repo, client, model)
	o.Git = perm.GitLocal
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Run(context.Background(), "show the git environment"); err != nil {
		t.Fatal(err)
	}
	got, _ := out.Load().(string)
	if !strings.Contains(got, "mode=local") || !strings.Contains(got, "\n6\n") {
		t.Fatalf("the command ran without the session's git hold:\n%s", got)
	}
}
