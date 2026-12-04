package session_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// readPayloads reads the JSON objects a hook command appended, one per line, to a file.
func readPayloads(t *testing.T, path string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("hook payload is not JSON: %q", line)
		}
		out = append(out, m)
	}
	return out
}

// A compaction the agent decides on itself fires PreCompact and PostCompact with the
// trigger "auto" (a person's /compact says "manual"); a hook cannot stop it.
func TestAutomaticCompactionFiresPreAndPostCompactHooks(t *testing.T) {
	repo := newRepo(t)
	big := strings.Repeat("// a long comment that only takes up room in the prompt\n", 700) // ~40 KB
	if err := os.WriteFile(filepath.Join(repo, "big.go"), []byte("package main\n\n"+big), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pre, post := filepath.Join(dir, "pre"), filepath.Join(dir, "post")
	var mu sync.Mutex
	requests := 0
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		mu.Lock() // a count of requests: compaction folds the thread, so its length is no clock
		requests++
		n := requests
		mu.Unlock()
		if n < 9 {
			return mock.Reply{Text: "reading", ToolCalls: []mock.ToolCall{call("r"+itoa(n), "read", map[string]any{"path": "big.go", "offset": 1 + n, "limit": 1500})}}
		}
		return mock.Reply{Text: "done"}
	})
	o := opts(t, repo, client, model)
	o.ContextWindow = 24000 // small: the reads push the prompt over 85% of it, which compacts without a model
	o.Config = hookConfig(t, map[string]string{
		"PreCompact":  "cat >> " + pre + "; echo >> " + pre + "; echo 'refuse' >&2; exit 2",
		"PostCompact": "cat >> " + post + "; echo >> " + post,
	})
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Run(context.Background(), "read big.go"); err != nil {
		t.Fatal(err)
	}
	pres, posts := readPayloads(t, pre), readPayloads(t, post)
	if len(pres) == 0 {
		t.Fatalf("no automatic compaction ran (or its PreCompact hook was never asked): %d PostCompact", len(posts))
	}
	for _, p := range append(append([]map[string]any{}, pres...), posts...) {
		if p["trigger"] != "auto" || p["agent_id"] != "main" || p["reason"] == "" {
			t.Errorf("compaction hook payload: %v", p)
		}
	}
	if len(posts) != len(pres) {
		t.Errorf("%d PreCompact but %d PostCompact: the hook that exited 2 must not have stopped the compaction", len(pres), len(posts))
	}
}
