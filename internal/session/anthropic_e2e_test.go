package session_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tree"
)

// startAnthropic serves the explicit-cache Anthropic-dialect mock and returns a
// session option set that talks to it through the real adapter, built the way
// the CLI builds it (config, dialect, BuildProvider).
func startAnthropic(t *testing.T, r mock.Responder) (*mock.AnthropicServer, session.Options) {
	t.Helper()
	agent.RetryBase = time.Millisecond
	srv := mock.NewAnthropic(mock.AnthropicConfig{}, r)
	ts := srv.Start()
	t.Cleanup(ts.Close)
	t.Setenv("SLEIPNIR_TEST_CLAUDE_KEY", "test-key-not-a-secret")
	cfg := &config.Config{Providers: map[string]config.Provider{
		"claude": {Dialect: config.DialectAnthropic, BaseURL: ts.URL, APIKeyEnv: "SLEIPNIR_TEST_CLAUDE_KEY"},
	}}
	p, m, err := session.BuildProvider(cfg, session.ModelRef{Provider: "claude", Model: "claude-opus-5-5"}, session.ProviderOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return srv, session.Options{
		Home: t.TempDir(), Dir: t.TempDir(), Provider: p, ModelInfo: &m, Model: m.ID,
		Mode: perm.ModeBypass, NoWeb: true, TrustProject: true, Offline: true,
		Agents: &tree.Policy{Review: tree.ReviewOff}, // its scripted model starts no reviewer
	}
}

func TestSingleAgentOverTheMessagesAPI(t *testing.T) {
	repo := newRepo(t)
	srv, o := startAnthropic(t, func(c *mock.Call) mock.Reply {
		switch assistantTurns(c) {
		case 0:
			return mock.Reply{Text: "reading", ToolCalls: []mock.ToolCall{call("c1", "read", map[string]any{"path": "main.go"})}}
		case 1:
			return mock.Reply{Text: "writing", ToolCalls: []mock.ToolCall{call("c2", "write", map[string]any{"path": "hello.txt", "content": "hi\n"})}}
		case 2:
			return mock.Reply{Text: "checking", ToolCalls: []mock.ToolCall{call("c3", "bash", map[string]any{"command": "cat hello.txt"})}}
		case 3:
			return mock.Reply{Text: "listing", ToolCalls: []mock.ToolCall{call("c4", "bash", map[string]any{"command": "ls"})}}
		}
		return mock.Reply{Text: "done: created hello.txt"}
	})
	o.Cwd, o.Root = repo, repo
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Run(context.Background(), "create hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "created hello.txt") {
		t.Fatalf("result %q", res.Text)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(repo, "hello.txt")); err != nil || string(b) != "hi\n" {
		t.Fatalf("the write tool must have worked: %v %q", err, b)
	}

	stats := srv.AnthropicStats()
	if len(stats) != 5 {
		t.Fatalf("requests: %d", len(stats))
	}
	for i, st := range stats {
		if st.Err != "" {
			t.Fatalf("request %d failed: %s", i+1, st.Err)
		}
		if st.Markers == 0 {
			t.Errorf("request %d carried no cache_control marker: the explicit-cache route needs breakpoints", i+1)
		}
	}
	// The first request writes the prefix; every later one reads it (tools and system at least)
	// and, from the third on, the thread too.
	if stats[0].Write5m+stats[0].Write1h == 0 {
		t.Errorf("the first request should write the prefix: %+v", stats[0])
	}
	for i := 1; i < len(stats); i++ {
		st := stats[i]
		if st.ReadTiers.Tools+st.ReadTiers.System == 0 {
			t.Errorf("request %d did not read the tools/system prefix: %+v", i+1, st)
		}
		if i >= 2 && st.ReadTiers.Messages == 0 {
			t.Errorf("request %d did not read the earlier thread: %+v", i+1, st.ReadTiers)
		}
		if ratio := float64(st.Read) / float64(st.Read+st.Write5m+st.Write1h+st.Uncached); i >= 2 && ratio < 0.8 {
			t.Errorf("request %d hit ratio %.2f", i+1, ratio)
		}
	}
	anomalies := 0
	for _, e := range readEvents(t, res.Dir) {
		if e.Type == events.TypeCacheAnomaly {
			anomalies++
		}
	}
	if anomalies != 0 {
		t.Errorf("%d cache anomalies on a plain single-agent run", anomalies)
	}
}
