package recall

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// countingBlobs counts what a recall pulls out of the blob store.
type countingBlobs struct {
	events.Blobs
	reads, bytes int
}

func (c *countingBlobs) Get(h core.Hash) ([]byte, error) {
	b, err := c.Blobs.Get(h)
	c.reads++
	c.bytes += len(b)
	return b, err
}

func newTool(t *testing.T, turns int, body func(i int) []core.Block) (*Tool, *tools.Env, *countingBlobs) {
	t.Helper()
	cb := &countingBlobs{Blobs: events.NewMemBlobs()}
	a := kv.NewArchive(cb)
	for i := 1; i <= turns; i++ {
		role := core.RoleUser
		if i%2 == 0 {
			role = core.RoleAssistant
		}
		if err := a.Put("be-1", core.Turn{ID: core.TurnID(i), Role: role, Blocks: body(i)}); err != nil {
			t.Fatal(err)
		}
	}
	env := (&tools.Env{Agent: "be-1", Blobs: cb, Handles: tools.NewHandles(), Perm: perm.AllowAll{}}).Defaults()
	return New(a), env, cb
}

func call(t *testing.T, tool *Tool, env *tools.Env, in map[string]any) *tools.Result {
	t.Helper()
	raw, _ := json.Marshal(in)
	res, err := tool.Run(context.Background(), &tools.Call{ID: "r1", Name: "recall", Input: raw, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func text(i int) []core.Block { return []core.Block{core.Text(fmt.Sprintf("turn %d says hello", i))} }

func TestRecallNegativeLimit(t *testing.T) {
	tool, env, _ := newTool(t, 1, func(int) []core.Block { return []core.Block{core.Text("fixture")} })
	for key, value := range map[string]string{"turns": "t1", "query": "fixture", "handle": "out_missing"} {
		r := call(t, tool, env, map[string]any{key: value, "limit": -1})
		if !r.IsError || !strings.Contains(r.Text, "limit") {
			t.Errorf("%s: expected a limit error, got %q", key, r.Text)
		}
	}
	r := call(t, tool, env, map[string]any{"turns": "t1", "limit": 0})
	if r.IsError || !strings.Contains(r.Text, "fixture") {
		t.Fatalf("zero limit should use default budget: %q", r.Text)
	}
}

func TestRecallSearchCounts(t *testing.T) {
	tool, env, _ := newTool(t, 1, func(int) []core.Block { return []core.Block{core.Text("build build failed")} })
	for query, want := range map[string]string{"build": "1 term", "build failed": "2 terms"} {
		r := call(t, tool, env, map[string]any{"query": query})
		if r.IsError || !strings.Contains(r.Text, "("+want+")") {
			t.Errorf("expected distinct term count %s: %q", want, r.Text)
		}
	}
	for n, want := range []string{"no earlier sessions", "most recent earlier session of"} {
		tool.PastSearch = func(string, string, int) ([]kv.Hit, int, error) { return nil, n, nil }
		r := call(t, tool, env, map[string]any{"query": "missing", "session": "all"})
		if r.IsError || !strings.Contains(r.Text, want) {
			t.Errorf("%d sessions: %q", n, r.Text)
		}
	}
}

func TestRecallSearchFixedCap(t *testing.T) {
	tool, env, _ := newTool(t, 2, func(int) []core.Block { return []core.Block{core.Text("needle")} })
	for _, capBytes := range []int{12, 35} {
		env.Limits.MaxOutputChars = capBytes
		for _, limit := range []int{0, 10, 100} {
			r := call(t, tool, env, map[string]any{"query": "needle", "limit": limit})
			if capBytes == 35 && limit == 10 {
				if !strings.Contains(r.Text, "increase limit") {
					t.Errorf("a larger page could fit the first hit: %q", r.Text)
				}
				continue
			}
			if strings.Contains(r.Text, "increase limit") || !strings.Contains(r.Text, "output cap") || !strings.Contains(r.Text, "t2") {
				t.Errorf("cap=%d limit=%d: expected usable reference without impossible retry: %q", capBytes, limit, r.Text)
			}
		}
	}
}

func TestRecallSearchBudget(t *testing.T) {
	tool, env, _ := newTool(t, 2, func(int) []core.Block { return []core.Block{core.Text("needle")} })
	tool.PastSearch = func(string, string, int) ([]kv.Hit, int, error) {
		return []kv.Hit{{Scope: "prior", Turn: 2, Score: 1, Snippet: "needle"}, {Scope: "prior", Turn: 1, Score: 1, Snippet: "needle"}}, 1, nil
	}
	for _, session := range []string{"", "all"} {
		r := call(t, tool, env, map[string]any{"query": "needle", "session": session, "limit": 45})
		if r.IsError || !strings.Contains(r.Text, "t2 (") || strings.Contains(r.Text, "t1 (") || !strings.Contains(r.Text, "limit") || !strings.Contains(r.Text, "recall(turns=") {
			t.Errorf("session %q: expected one complete hit and guidance, got %q", session, r.Text)
		}
		tiny := call(t, tool, env, map[string]any{"query": "needle", "session": session, "limit": 1})
		if !tiny.IsError || !strings.Contains(tiny.Text, "bytes") {
			t.Errorf("session %q: expected minimum byte guidance, got %q", session, tiny.Text)
		}
	}
}

func TestRecallRejectsSearchOffsets(t *testing.T) {
	tool, env, _ := newTool(t, 1, func(int) []core.Block { return []core.Block{core.Text("needle")} })
	for _, session := range []string{"", "last", "all"} {
		for _, offset := range []int{-1, 12} {
			r := call(t, tool, env, map[string]any{"query": "needle", "session": session, "offset": offset})
			if !r.IsError || !strings.Contains(r.Text, "offset") {
				t.Errorf("session %q offset %d: expected a paging error, got %q", session, offset, r.Text)
			}
		}
	}
	if r := call(t, tool, env, map[string]any{"query": "needle", "offset": 0}); r.IsError || !strings.Contains(r.Text, "needle") {
		t.Fatalf("zero offset should return search hits: %q", r.Text)
	}
}

func TestRecallRejectsAmbiguousSelectors(t *testing.T) {
	tool, env, cb := newTool(t, 1, text)
	ref, err := env.Blobs.Put([]byte("saved output"))
	if err != nil {
		t.Fatal(err)
	}
	handle := env.Handles.Add(ref, len("saved output"))
	for _, args := range []map[string]any{
		{"turns": "t1", "query": "hello"},
		{"turns": "t1", "handle": handle},
		{"query": "hello", "handle": handle},
	} {
		if r := call(t, tool, env, args); !r.IsError || !strings.Contains(r.Text, "one of") {
			t.Errorf("%v: expected selector error, got %q", args, r.Text)
		}
	}
	if cb.reads != 0 {
		t.Errorf("ambiguous requests read %d blobs", cb.reads)
	}
	if r := call(t, tool, env, map[string]any{"handle": " ", "turns": " t1 "}); r.IsError || !strings.Contains(r.Text, "turn 1 says hello") {
		t.Errorf("blank handle shadowed the turn: %q", r.Text)
	}
}

func TestRecallTurnsRange(t *testing.T) {
	tool, env, _ := newTool(t, 10, text)
	res := call(t, tool, env, map[string]any{"turns": "t3-t5"})
	if res.IsError || !strings.Contains(res.Text, "turn 3 says hello") || !strings.Contains(res.Text, "turn 5 says hello") || strings.Contains(res.Text, "turn 6") {
		t.Fatalf("t3-t5: %v %q", res.IsError, res.Text)
	}
	for _, spec := range []string{"t7", "7", "t7-t7", "t7:t7"} {
		if res := call(t, tool, env, map[string]any{"turns": spec}); res.IsError || !strings.Contains(res.Text, "turn 7 says hello") {
			t.Errorf("%q: %v %q", spec, res.IsError, res.Text)
		}
	}
	for _, spec := range []string{"t9-t3", "soon", "t-1", "t1.x"} {
		if res := call(t, tool, env, map[string]any{"turns": spec}); !res.IsError {
			t.Errorf("%q should be refused: %q", spec, res.Text)
		}
	}
	if res := call(t, tool, env, map[string]any{"turns": "t50-t60"}); !res.IsError || !strings.Contains(res.Text, "no archived turns") {
		t.Errorf("an empty range: %v %q", res.IsError, res.Text)
	}
}

// A request for an enormous range is answered with the first page and a way to continue,
// and reads a page's worth of the archive, not all of it (S47).
func TestRecallHugeRangeIsPagedNotLoaded(t *testing.T) {
	body := strings.Repeat("output line of a test run\n", 400) // ~10 KB
	tool, env, cb := newTool(t, 1500, func(i int) []core.Block {
		return []core.Block{core.ToolResult("x", false, core.Text(fmt.Sprintf("t%d ", i)+body))}
	})
	res := call(t, tool, env, map[string]any{"turns": "t1-t99999999"})
	if res.IsError {
		t.Fatalf("error: %s", res.Text)
	}
	if cb.bytes > 4*env.Limits.MaxOutputChars+16_000 || cb.reads > maxRangeTurns {
		t.Fatalf("one recall read %d bytes in %d blobs of a %d MB archive", cb.bytes, cb.reads, 1500*len(body)>>20)
	}
	if len(res.Text) > env.Limits.MaxOutputChars+200 {
		t.Fatalf("the answer is %d chars against a limit of %d", len(res.Text), env.Limits.MaxOutputChars)
	}
	if !strings.Contains(res.Text, "── t1 user ──") {
		t.Fatalf("the first turn is missing: %.100s", res.Text)
	}
	// The truncated page says so; paging on works.
	if !strings.Contains(res.Text, "truncated") && !strings.Contains(res.Text, "call again") {
		t.Fatalf("a cut page must say how to continue: ...%s", res.Text[len(res.Text)-200:])
	}
	cb.reads, cb.bytes = 0, 0
	res = call(t, tool, env, map[string]any{"turns": "t1-t99999999", "limit": 500})
	if len(res.Text) > 500+200 || cb.bytes > 4*500+16_000 {
		t.Fatalf("a small limit must bound the read too: %d chars, %d bytes read", len(res.Text), cb.bytes)
	}

	// Many small turns: the turn cap applies and the reply names where to go on.
	small, env2, _ := newTool(t, 400, text)
	res = call(t, small, env2, map[string]any{"turns": "t1-t400"})
	if !strings.Contains(res.Text, fmt.Sprintf("turns=\"t%d-t400\"", maxRangeTurns+1)) {
		t.Fatalf("no continuation hint after %d turns:\n...%s", maxRangeTurns, res.Text[len(res.Text)-150:])
	}
	if strings.Count(res.Text, "says hello") != maxRangeTurns {
		t.Fatalf("%d turns returned, want %d", strings.Count(res.Text, "says hello"), maxRangeTurns)
	}
}

// "recall t13.7" is what mask and excerpt placeholders say: it returns that one result.
func TestRecallOneToolResult(t *testing.T) {
	tool, env, _ := newTool(t, 6, func(i int) []core.Block {
		return []core.Block{
			core.ToolResult("a", false, core.Text(fmt.Sprintf("turn %d first result", i))),
			core.ToolResult("b", false, core.Text(fmt.Sprintf("turn %d second result %s", i, strings.Repeat("z", 500)))),
		}
	})
	for _, spec := range []string{"t3.1", "3.1", "T3.1", "t3#1", " t3 . 1 "} {
		res := call(t, tool, env, map[string]any{"turns": spec})
		if res.IsError || !strings.Contains(res.Text, "turn 3 second result") || strings.Contains(res.Text, "first result") {
			t.Errorf("%q: %v %.120s", spec, res.IsError, res.Text)
		}
	}
	res := call(t, tool, env, map[string]any{"turns": "t3.0"})
	if res.IsError || !strings.Contains(res.Text, "turn 3 first result") {
		t.Errorf("t3.0: %v %q", res.IsError, res.Text)
	}
	// The output limit applies.
	res = call(t, tool, env, map[string]any{"turns": "t3.1", "limit": 60})
	if !strings.Contains(res.Text, "truncated") || len(res.Text) > 200 {
		t.Errorf("limit: %q", res.Text)
	}
	for _, spec := range []string{"t3.2", "t3.99", "t99.0", "t3.99999999999999999999"} {
		if res := call(t, tool, env, map[string]any{"turns": spec}); !res.IsError {
			t.Errorf("%q should be an error: %q", spec, res.Text)
		}
	}
	// A range with a dot is not a result reference.
	if res := call(t, tool, env, map[string]any{"turns": "t2-t4"}); res.IsError || !strings.Contains(res.Text, "── t4") {
		t.Errorf("t2-t4: %q", res.Text)
	}
}

func TestRecallSuggestsNearbyTurnsWithoutReadingThem(t *testing.T) {
	tool, env, blobs := newTool(t, 0, nil)
	for _, id := range []core.TurnID{3, 12} {
		if err := tool.Archive.Put(env.Agent, core.Turn{ID: id, Role: core.RoleUser, Blocks: []core.Block{core.Text("body")}}); err != nil {
			t.Fatal(err)
		}
	}
	for spec, want := range map[string]string{"t4-t10": "t3, t12", "t2": "t3", "t20.0": "t12"} {
		r := call(t, tool, env, map[string]any{"turns": spec})
		if !r.IsError || !strings.HasSuffix(r.Text, "nearby turns: "+want) {
			t.Errorf("%s: expected %s, got %q", spec, want, r.Text)
		}
	}
	if blobs.reads != 0 {
		t.Errorf("read %d unrelated turns", blobs.reads)
	}
}

func TestRecallRangeContinuesAfterDisplayedTurns(t *testing.T) {
	tool, env, _ := newTool(t, 8, func(i int) []core.Block {
		return []core.Block{core.Text(fmt.Sprintf("item %d %s", i, strings.Repeat("x", 300)))}
	})
	var pages strings.Builder
	for i := 1; i <= 8; i++ {
		r := call(t, tool, env, map[string]any{"turns": fmt.Sprintf("t%d-t8", i), "limit": 500})
		if r.IsError || (i < 8 && !strings.Contains(r.Text, fmt.Sprintf(`turns="t%d-t8"`, i+1))) {
			t.Fatalf("missing continuation after t%d: %q", i, r.Text)
		}
		pages.WriteString(r.Text)
	}
	for i := 1; i <= 8; i++ {
		if strings.Count(pages.String(), fmt.Sprintf("item %d ", i)) != 1 {
			t.Errorf("expected item %d exactly once", i)
		}
	}
}

func TestRecallMissingResultGuidance(t *testing.T) {
	tool, env, _ := newTool(t, 3, func(i int) []core.Block {
		blocks := []core.Block{core.Text("text")}
		for j := 0; j < i-1; j++ {
			blocks = append(blocks, core.ToolResult(fmt.Sprint(j), false, core.Text("output")))
		}
		return blocks
	})
	for spec, want := range map[string]string{"t1.9": "no tool results", "t2.9": "t2.0", "t3.9": "t3.0 through t3.1"} {
		r := call(t, tool, env, map[string]any{"turns": spec})
		if !r.IsError || !strings.Contains(r.Text, want) {
			t.Errorf("%s: want %q in error, got %q", spec, want, r.Text)
		}
	}
}

func TestRecallArchivePages(t *testing.T) {
	body := strings.Repeat("abc🌍", 30) + "last line"
	tool, env, _ := newTool(t, 1, func(int) []core.Block {
		return []core.Block{core.ToolResult("a", false, core.Text(body))}
	})
	for _, spec := range []string{"t1", "t1.0"} {
		full := call(t, tool, env, map[string]any{"turns": spec}).Text
		var got strings.Builder
		for got.Len() < len(full) {
			r := call(t, tool, env, map[string]any{"turns": spec, "limit": 31, "offset": got.Len()})
			page, note, more := strings.Cut(r.Text, "\n… [truncated;")
			if r.IsError || page == "" || len(page) > 31 || !strings.HasPrefix(full[got.Len():], page) {
				t.Fatalf("%s at %d: %q", spec, got.Len(), r.Text)
			}
			got.WriteString(page)
			if !more {
				break
			}
			if !strings.Contains(note, fmt.Sprintf(`turns="%s", offset=%d]`, spec, got.Len())) {
				t.Fatalf("missing continuation: %q", note)
			}
		}
		if got.String() != full || !strings.Contains(full, "last line") {
			t.Fatalf("%s incomplete: %q", spec, got.String())
		}
	}
}

func TestArchivePageInvalidOffsets(t *testing.T) {
	tool, env, _ := newTool(t, 1, func(int) []core.Block { return []core.Block{core.Text("🌍")} })
	for _, args := range []map[string]any{
		{"turns": "t1", "offset": -1},
		{"turns": "t1", "offset": 1}, // inside the first header character
		{"turns": "t1", "offset": 999},
		{"turns": "t1-t2", "offset": 3},
		{"turns": "t1", "limit": 1},
	} {
		if r := call(t, tool, env, args); !r.IsError {
			t.Errorf("%v: expected a paging error, got %q", args, r.Text)
		}
	}
}

func TestHandlePageWithoutRecordedLength(t *testing.T) {
	tool, env, _ := newTool(t, 0, nil)
	ref, err := env.Blobs.Put([]byte("abc🌍"))
	if err != nil {
		t.Fatal(err)
	}
	// A restored tool.result without full_chars registers a zero length.
	handle := env.Handles.Add(ref, 0)
	r := call(t, tool, env, map[string]any{"handle": handle, "limit": 3})
	if r.IsError || !strings.Contains(r.Text, "of 7; call again with offset=3") {
		t.Fatalf("expected the saved byte length: %q", r.Text)
	}
}

func TestHandleOffsetBounds(t *testing.T) {
	tool, env, _ := newTool(t, 0, nil)
	env.Limits.MaxOutputChars = 3
	saved := env.Finish("abc🌍", false)
	for _, offset := range []int{-1, 8} {
		r := call(t, tool, env, map[string]any{"handle": saved.Handle, "offset": offset})
		if !r.IsError || !strings.Contains(r.Text, fmt.Sprintf("offset %d", offset)) || !strings.Contains(r.Text, "0 to 7") {
			t.Errorf("offset %d: expected byte range error, got %q", offset, r.Text)
		}
	}
	if r := call(t, tool, env, map[string]any{"handle": saved.Handle, "offset": 7}); r.IsError || r.Text != "" {
		t.Errorf("expected empty page at EOF, got %q", r.Text)
	}
}

func TestHandlePagesKeepWholeCharacters(t *testing.T) {
	tool, env, _ := newTool(t, 0, nil)
	env.Limits.MaxOutputChars = 3
	saved := env.Finish("a🌍界", false)
	for _, tc := range []struct {
		offset, limit int
		want          string
		next          int
	}{
		{0, 3, "a", 1},
		{1, 1, "🌍", 5},
		{3, 2, "🌍", 5},
		{5, 3, "界", 0},
	} {
		r := call(t, tool, env, map[string]any{"handle": saved.Handle, "offset": tc.offset, "limit": tc.limit})
		page, note, _ := strings.Cut(r.Text, "\n")
		if r.IsError || page != tc.want || (tc.next == 0 && note != "") || (tc.next != 0 && !strings.Contains(note, fmt.Sprintf("offset=%d]", tc.next))) {
			t.Errorf("offset %d limit %d: %q", tc.offset, tc.limit, r.Text)
		}
	}
}

func TestRecallSearchAndHandleStillWork(t *testing.T) {
	tool, env, _ := newTool(t, 6, func(i int) []core.Block {
		return []core.Block{core.Text(fmt.Sprintf("turn %d mentions token%d", i, i))}
	})
	res := call(t, tool, env, map[string]any{"query": "token4"})
	if res.IsError || !strings.Contains(res.Text, "t4 ") {
		t.Fatalf("search: %q", res.Text)
	}
	if res := call(t, tool, env, map[string]any{"query": "nothing-like-this"}); !strings.Contains(res.Text, "no matches") {
		t.Fatalf("search miss: %q", res.Text)
	}
	h, err := env.Blobs.Put([]byte("0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	handle := env.Handles.Add(h, 16)
	res = call(t, tool, env, map[string]any{"handle": handle, "offset": 4, "limit": 6})
	if res.IsError || !strings.HasPrefix(res.Text, "456789") {
		t.Fatalf("handle page: %q", res.Text)
	}
	if res := call(t, tool, env, map[string]any{}); !res.IsError {
		t.Fatal("no argument should be an error")
	}
	if res := call(t, tool, env, map[string]any{"handle": "out_00000000"}); !res.IsError {
		t.Fatal("an unknown handle should be an error")
	}
}

// The tool reads the calling agent's archive only.
func TestRecallIsPerAgent(t *testing.T) {
	tool, env, _ := newTool(t, 4, text)
	env.Agent = "someone-else"
	if res := call(t, tool, env, map[string]any{"turns": "t1-t4"}); !res.IsError {
		t.Fatalf("another agent's turns were readable: %q", res.Text)
	}
	if res := call(t, tool, env, map[string]any{"turns": "t1.0"}); !res.IsError {
		t.Fatalf("another agent's result was readable: %q", res.Text)
	}
}

// A rule that denies recall holds before anything is read.
func TestRecallAsksThePolicy(t *testing.T) {
	e, err := perm.NewEngine(perm.Config{Mode: perm.ModeBypass, Root: t.TempDir(), Home: t.TempDir(), Deny: []string{"recall"}})
	if err != nil {
		t.Fatal(err)
	}
	env := (&tools.Env{Agent: "be-1", Handles: tools.NewHandles(), Perm: e}).Defaults()
	res, err := New(kv.NewArchive(nil)).Run(context.Background(), &tools.Call{Env: env, Input: json.RawMessage(`{"query":"secret"}`)})
	if err != nil || !res.IsError || !strings.Contains(res.Text, "permission denied") {
		t.Fatalf("%+v %v", res, err)
	}
}

// GetMax goes through Get, so the fake's behaviour applies to bounded reads too.
func (c *countingBlobs) GetMax(h core.Hash, max int64) ([]byte, error) {
	data, err := c.Get(h)
	if err == nil && int64(len(data)) > max {
		return nil, events.ErrBlobTooLarge
	}
	return data, err
}
