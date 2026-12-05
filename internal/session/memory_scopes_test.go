package session_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/memory"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// lastTool is the content of the last tool message of a call.
func lastTool(c *mock.Call) string {
	for i := len(c.Messages) - 1; i >= 0; i-- {
		if c.Messages[i].Role == "tool" {
			return c.Messages[i].Content
		}
	}
	return ""
}

// A project note needs no trust: an untrusted project's session saves it under the state directory and the next session of the
// project is shown it under its label. A session note is shown again when that session is resumed, and to no other session.
func TestMemoryScopesAcrossSessions(t *testing.T) {
	t.Setenv("SLEIPNIR_HOME", "")
	repo := newRepo(t)
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		if strings.Contains(c.LastUser(), "remember") && assistantTurns(c) == 0 {
			return mock.Reply{ToolCalls: []mock.ToolCall{
				call("m1", "memory", map[string]any{"action": "add", "scope": "project", "text": "make gen regenerates the client."}),
				call("m2", "memory", map[string]any{"action": "add", "scope": "session", "text": "Decided: keep the v1 endpoints."}),
			}}
		}
		return mock.Reply{Text: "ok"}
	})
	o := opts(t, repo, client, model)
	o.TrustProject = false
	first := o.Dir
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Run(context.Background(), "remember these"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	o.Dir = t.TempDir() // a new session of the same project
	s2, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	shared := s2.Shared.Text()
	s2.Close()
	if !strings.Contains(shared, memory.ProjectNotesLabel+"\n") || !strings.Contains(shared, "- make gen regenerates the client.") {
		t.Errorf("the next session of an untrusted project is not shown its project note:\n%s", shared)
	}
	if strings.Contains(shared, "v1 endpoints") {
		t.Error("another session is shown a session note")
	}

	o.Dir, o.Resume = first, first
	s3, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	shared = s3.Shared.Text()
	s3.Close()
	if !strings.Contains(shared, memory.SessionNotesLabel+"\n") || !strings.Contains(shared, "- Decided: keep the v1 endpoints.") {
		t.Errorf("the resumed session is not shown its session note:\n%s", shared)
	}
}

// memory.semantic decides whether the search ranks by meaning: with the embedder role named, roles uses it and the memory tool's
// search says it ranked by meaning; off uses keywords whatever the roles say.
func TestSemanticMemoryOption(t *testing.T) {
	t.Setenv("SLEIPNIR_HOME", "")
	repo := newRepo(t)
	var mu sync.Mutex
	embedded := 0
	emb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Input []string }
		if r.URL.Path != "/embeddings" || json.NewDecoder(r.Body).Decode(&req) != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		mu.Lock()
		embedded += len(req.Input)
		mu.Unlock()
		var out struct {
			Data []map[string]any `json:"data"`
		}
		for i, in := range req.Input {
			v := []float32{0.1, 0, 0}
			if strings.Contains(in, "ship") || strings.Contains(in, "Release") {
				v = []float32{0, 1, 0}
			}
			out.Data = append(out.Data, map[string]any{"index": i, "embedding": v})
		}
		json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(emb.Close)
	var found, code string
	srv := mock.New(mock.Config{Engine: mock.EngineConfig{BlockTokens: 16, MinCacheTokens: 64}}, func(c *mock.Call) mock.Reply {
		switch assistantTurns(c) {
		case 0:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("m1", "memory", map[string]any{"action": "add", "scope": "project", "text": "Release with make dist and a signed tag."})}}
		case 1:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("m2", "memory", map[string]any{"action": "search", "query": "how do we ship"})}}
		case 2:
			mu.Lock()
			found = lastTool(c)
			mu.Unlock()
			return mock.Reply{ToolCalls: []mock.ToolCall{call("m3", "memory", map[string]any{"action": "search", "scope": "code", "query": "starts the demo server"})}}
		}
		mu.Lock()
		code = lastTool(c)
		mu.Unlock()
		return mock.Reply{Text: "ok"}
	})
	ts := srv.Start()
	t.Cleanup(ts.Close)
	cfg := config.Defaults()
	cfg.Providers = map[string]config.Provider{"gw": {BaseURL: ts.URL}, "vec": {BaseURL: emb.URL}}
	cfg.Models.Roles = map[string]string{session.EmbedderRole: "vec/acme/embed"}
	// what the mock endpoints recorded, read under the lock they write it under (an HTTP reply orders it, which the race detector
	// cannot see)
	seen := func() (string, string, int) {
		mu.Lock()
		defer mu.Unlock()
		return found, code, embedded
	}
	var home string
	start := func(mode string) *session.Session {
		t.Helper()
		cfg.Memory.Semantic = mode
		home = t.TempDir()
		s, err := session.New(context.Background(), session.Options{
			Cwd: repo, Root: repo, Home: home, Dir: t.TempDir(), Config: cfg, Offline: true,
			Model: "gw/acme/main", Mode: perm.ModeBypass, NoWeb: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}

	s := start("")
	if mode, e, r := s.SemanticMemory(); mode != config.SemanticRoles || e != "vec/acme/embed" || r != "" {
		t.Errorf("roles: %q %q %q", mode, e, r)
	}
	if _, err := s.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	f1, c1, e1 := seen() // locals: the shared variables are written by the mock's handlers only, under mu
	if !strings.Contains(f1, "ranked by meaning") || !strings.Contains(f1, "[note, project] Release with make dist") || e1 == 0 {
		t.Errorf("a search with the embedder role (%d embedded):\n%s", e1, f1)
	}
	// The code is searched by meaning too, and its vectors are kept for the project under the state directory's cache.
	if !strings.Contains(c1, "server/server.go:") || !strings.Contains(c1, "ranked by meaning") || !strings.Contains(c1, "this search embedded") {
		t.Errorf("a search of the code with the embedder role:\n%s", c1)
	}
	if _, err := os.Stat(session.CodeIndexPath(home, repo, "vec/acme/embed")); err != nil {
		t.Errorf("the code index was not kept: %v", err)
	}

	s = start(config.SemanticOff)
	if mode, e, _ := s.SemanticMemory(); mode != config.SemanticOff || e != "" {
		t.Errorf("off: %q %q", mode, e)
	}
	before := e1
	if _, err := s.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	f2, c2, e2 := seen()
	if !strings.Contains(f2, "ranked by keyword") || e2 != before {
		t.Errorf("a search with semantic memory off (%d embedded):\n%s", e2-before, f2)
	}
	if !strings.Contains(c2, "server/server.go:") || !strings.Contains(c2, "ranked by keyword") {
		t.Errorf("a search of the code with semantic memory off:\n%s", c2)
	}
}
