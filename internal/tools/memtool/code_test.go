package memtool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/tools"
)

// Scope code searches the agent's working tree through Searcher.Code, asked of the permission engine as a grep of that tree; it
// works in a session without the global memory, and it is for search only.
func TestScopeCodeSearchesTheWorkingTree(t *testing.T) {
	var gotRoot, gotQuery string
	after := 0
	s := &Searcher{
		Code: func(_ context.Context, root, q string) (string, error) {
			gotRoot, gotQuery = root, q
			return "1 found", nil
		},
		After: func() { after++ },
	}
	call := func(tool *Tool, p *recording, in map[string]any) *tools.Result {
		b, _ := json.Marshal(in)
		res, err := tool.Run(context.Background(), &tools.Call{Name: "memory", Input: b, Env: &tools.Env{Perm: p, Root: "/work/tree", Cwd: "/work/tree/sub"}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	allow := &recording{allow: true}
	for _, tool := range []*Tool{NewFiles(scopedFiles(t.TempDir())).WithSearch(s), Off().WithSearch(s)} {
		r := call(tool, allow, map[string]any{"action": "search", "scope": "code", "query": "where retries back off"})
		if r.IsError || r.Text != "1 found" || gotRoot != "/work/tree" || gotQuery != "where retries back off" {
			t.Fatalf("search code: %+v root %q query %q", r, gotRoot, gotQuery)
		}
	}
	if after != 2 {
		t.Errorf("After called %d times", after)
	}
	q := allow.seen[len(allow.seen)-1]
	if q.Tool != "grep" || len(q.Paths) != 1 || q.Paths[0] != "/work/tree" || !strings.Contains(q.Summary, "retries") {
		t.Errorf("the permission request: %+v", q)
	}
	deny := &recording{}
	if r := call(NewFiles(scopedFiles(t.TempDir())).WithSearch(s), deny, map[string]any{"action": "search", "scope": "code", "query": "x y"}); !r.IsError || !strings.Contains(r.Text, "permission denied") {
		t.Errorf("a denied search: %+v", r)
	}
	if r := call(NewFiles(scopedFiles(t.TempDir())).WithSearch(s), allow, map[string]any{"action": "add", "scope": "code", "text": "x"}); !r.IsError || !strings.Contains(r.Text, "for action search") {
		t.Errorf("add with scope code: %+v", r)
	}
	if r := call(NewFiles(scopedFiles(t.TempDir())), allow, map[string]any{"action": "search", "scope": "code", "query": "x"}); !r.IsError || !strings.Contains(r.Text, "use grep") {
		t.Errorf("a session without code search: %+v", r)
	}
}
