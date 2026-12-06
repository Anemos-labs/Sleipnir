package session_test

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// The git hold reaches the commands the agents run with the bash tool: a script that pushes is held as a command that names the
// push is, because the environment that rewrites push addresses and runs the session's pre-push hook is the command's own.
func TestTheBashToolRunsWithTheGitHold(t *testing.T) {
	// A session inherits the git config of the environment it runs in, so a test counts the hold's own lines over an
	// environment of its own: a GIT_CONFIG the harness or a parent shell set would be inherited and counted too.
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("GIT_CONFIG_KEY_0", "")
	t.Setenv("GIT_CONFIG_VALUE_0", "")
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

// A session that stopped unexpectedly is resumed from its newest snapshot, which may be older than its work: the first message after
// the resume tells the model so, with the person's message the restored conversation lacks.
func TestAResumeAfterACrashSaysWhatTheConversationLacks(t *testing.T) {
	repo := newRepo(t)
	var last atomic.Value
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		last.Store(c.LastUser())
		return mock.Reply{Text: "ok"}
	})
	o := opts(t, repo, client, model)
	o.Dir = filepath.Join(t.TempDir(), "sessions", "20260101-000000-c0ffee")
	s1, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s1.Run(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}
	// what a process killed in its next turn leaves: the person's message and a tool call, and no snapshot after them
	l, err := events.Open(o.Dir, s1.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = l.Emit(session.RootAgent, events.TypeUserInput, map[string]any{"text": "rename the package", "origin": "user"})
	_, _ = l.Emit(session.RootAgent, events.TypeToolCall, map[string]any{"name": "bash"})
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	o2 := opts(t, repo, client, model)
	o2.Resume = o.Dir
	s2, err := session.New(context.Background(), o2)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if _, err := s2.Run(context.Background(), "go on"); err != nil {
		t.Fatal(err)
	}
	got, _ := last.Load().(string)
	if !strings.Contains(got, "stopped unexpectedly") || !strings.Contains(got, "1 tool call(s)") || !strings.Contains(got, "> rename the package") || !strings.HasSuffix(got, "go on") {
		t.Fatalf("the first message after the resume:\n%s", got)
	}
}

// A resumed session keeps what it had spent: spend that no restored agent carries (a goal's judge, the memory's calls, a child
// that was closed) still counts against the budget and in every figure.
func TestAResumedSessionKeepsItsSpend(t *testing.T) {
	repo := newRepo(t)
	client, model := startMock(t, func(c *mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	o := opts(t, repo, client, model)
	o.Dir = filepath.Join(t.TempDir(), "sessions", "20260101-000000-c0ffee")
	s1, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s1.Run(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	s1.AddServiceSpendForTest(0.25)
	spent := s1.Cost()
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}
	o2 := opts(t, repo, client, model)
	o2.Resume = o.Dir
	s2, err := session.New(context.Background(), o2)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := s2.Cost(); got < spent-1e-9 || got > spent+1e-9 {
		t.Fatalf("spent %.6f before the resume, %.6f after it", spent, got)
	}
}
