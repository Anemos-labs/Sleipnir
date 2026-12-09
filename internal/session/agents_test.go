package session_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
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

var childTask = regexp.MustCompile(`TASK<([^>]*)>`)

// firstTask is the TASK<...> marker of a child's own prompt: the last user message that carries one (a forked child's conversation
// begins with its parent's, whose messages carry none of their own).
func firstTask(c *mock.Call) string {
	t, _ := taskTurns(c)
	return t
}

// taskTurns is a child's task and how many responses it has given since it was handed the task; for the main agent (no task),
// "" and all its responses.
func taskTurns(c *mock.Call) (string, int) {
	at, task := -1, ""
	for i, m := range c.Messages {
		if m.Role == "user" {
			if g := childTask.FindStringSubmatch(m.Content); g != nil {
				at, task = i, g[1]
			}
		}
	}
	n := 0
	for _, m := range c.Messages[at+1:] {
		if m.Role == "assistant" {
			n++
		}
	}
	return task, n
}

// The main agent delegates to three writers and a read-only researcher in accept-edits mode: the writers edit through the
// real file tools in their own worktrees without a single permission question, their work lands in the person's checkout,
// the researcher's write is refused, and the session's cost counts the children.
func TestMainAgentDelegatesThroughRealTools(t *testing.T) {
	repo := newRepo(t)
	var spawnedAll atomic.Bool
	// Each writer changes a different line of one file.
	edits := map[string][2]string{
		"alpha.txt": {"// Serve starts", "// Serve (alpha) starts"},
		"beta.txt":  {"type Config struct{ Addr string }", "type Config struct{ Addr, Name string }"},
		"gamma.txt": {"func NewConfig() Config { return Config{} }", "func NewConfig() Config { return Config{Addr: \":80\"} }"},
	}
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		task, k := taskTurns(c)
		switch {
		case strings.HasPrefix(task, "write:"):
			file := strings.TrimPrefix(task, "write:")
			switch k {
			case 0:
				return mock.Reply{Text: "Reading.", ToolCalls: []mock.ToolCall{call("w0", "read", map[string]any{"path": "server/server.go"})}}
			case 1:
				return mock.Reply{Text: "Writing " + file + ".", ToolCalls: []mock.ToolCall{
					call("w1", "write", map[string]any{"path": file, "content": "made by a child\n"}),
					call("w2", "edit", map[string]any{"path": "server/server.go", "old_string": edits[file][0], "new_string": edits[file][1]}),
				}}
			case 2:
				return mock.Reply{Text: "Checking.", ToolCalls: []mock.ToolCall{call("w3", "bash", map[string]any{"command": "cat " + file})}}
			}
			return mock.Reply{Text: "wrote " + file + " and checked it"}
		case task == "research":
			if k == 0 {
				return mock.Reply{Text: "Trying to write.", ToolCalls: []mock.ToolCall{call("r1", "write", map[string]any{"path": "nope.txt", "content": "x"})}}
			}
			return mock.Reply{Text: "read-only: the write was refused"}
		}
		// The main agent.
		switch k {
		case 0:
			spawnedAll.Store(true)
			return mock.Reply{Text: "Splitting the work.", ToolCalls: []mock.ToolCall{
				call("s1", "agent", map[string]any{"action": "spawn", "name": "alpha", "work": "code", "prompt": "TASK<write:alpha.txt>"}),
				call("s2", "agent", map[string]any{"action": "spawn", "name": "beta", "work": "code", "prompt": "TASK<write:beta.txt>"}),
				call("s3", "agent", map[string]any{"action": "spawn", "name": "gamma", "work": "test", "prompt": "TASK<write:gamma.txt>"}),
				call("s4", "agent", map[string]any{"action": "spawn", "name": "look", "work": "research", "prompt": "TASK<research>"}),
			}}
		case 1:
			return mock.Reply{Text: "Waiting.", ToolCalls: []mock.ToolCall{call("s5", "agent", map[string]any{"action": "wait", "timeout_sec": 120})}}
		}
		return mock.Reply{Text: "all four reported"}
	})
	o := opts(t, repo, client, model)
	o.Mode = perm.ModeAcceptEdits
	var asked atomic.Int64
	var question atomic.Value
	o.Prompter = func(_ context.Context, r perm.Request) perm.Decision {
		asked.Add(1)
		question.Store(r.Agent + " " + r.Tool + " " + string(r.Input))
		return perm.Decision{Allow: false, Reason: "test"}
	}
	o.Agents = &tree.Policy{MaxConcurrent: 2}
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Run(context.Background(), "do it with children")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "all four reported" || !spawnedAll.Load() {
		t.Fatalf("result %+v", res)
	}
	if n := asked.Load(); n != 0 {
		t.Fatalf("%d permission questions; first: %v", n, question.Load())
	}
	for _, f := range []string{"alpha.txt", "beta.txt", "gamma.txt"} {
		if b, err := os.ReadFile(filepath.Join(repo, f)); err != nil || string(b) != "made by a child\n" {
			t.Fatalf("%s: %q %v", f, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, "nope.txt")); err == nil {
		t.Fatal("the read-only child wrote a file")
	}
	// Three children edited different lines of one file in their own trees: all three edits are in the checkout.
	src, _ := os.ReadFile(filepath.Join(repo, "server", "server.go"))
	for _, e := range edits {
		if !strings.Contains(string(src), e[1]) {
			t.Fatalf("edit %q missing from the merged server.go:\n%s", e[1], src)
		}
	}
	snap := s.Tree.Snapshot()
	if len(snap) != 4 {
		t.Fatalf("%d children", len(snap))
	}
	for _, st := range snap {
		if st.State != tree.StateIdle {
			t.Fatalf("child %+v", st)
		}
		if st.Merge != nil && len(st.Merge.Conflicts) > 0 {
			t.Fatalf("conflict %+v", st.Merge)
		}
		if st.Work == "research" && st.Isolation != tree.IsoReadOnly {
			t.Fatalf("research child isolation %s", st.Isolation)
		}
		if st.Work != "research" && (st.Merge == nil || len(st.Merge.Applied) != 2) {
			t.Fatalf("writer %s merge %+v", st.ID, st.Merge)
		}
	}
	main := s.Main()
	_, mainCost := main.Usage()
	if !(res.CostUSD > mainCost) {
		t.Fatalf("session cost %v does not count the children (main alone %v)", res.CostUSD, mainCost)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	spawns := 0
	for _, e := range readEvents(t, res.Dir) {
		if e.Type == tree.EventSpawn {
			spawns++
		}
	}
	if spawns != 4 {
		t.Fatalf("%d spawn events", spawns)
	}
	// The worktrees are gone after Close, and so is the session's folder that held them.
	entries, _ := os.ReadDir(filepath.Join(session.WorktreesDir(o.Home), res.SessionID))
	if len(entries) != 0 {
		t.Fatalf("worktrees left behind: %d", len(entries))
	}
	if _, err := os.Stat(filepath.Join(session.WorktreesDir(o.Home), res.SessionID)); !os.IsNotExist(err) {
		t.Fatalf("the session's worktree folder is left behind: %v", err)
	}
	_ = events.TypeSessionEnd
}

// The delegation policy is in every agent's shared context, and a model the policy does not allow is refused with the
// allowed ones named.
func TestPolicyIsSharedAndEnforced(t *testing.T) {
	repo := newRepo(t)
	var shared atomic.Value
	var refusal atomic.Value
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		switch assistantTurns(c) {
		case 0:
			shared.Store(c.System + "\n" + firstUser(c))
			return mock.Reply{ToolCalls: []mock.ToolCall{call("s1", "agent", map[string]any{"action": "spawn", "work": "code", "model": "other/model", "prompt": "x"})}}
		case 1:
			for _, m := range c.Messages {
				if m.Role == "tool" {
					refusal.Store(m.Content)
				}
			}
		}
		return mock.Reply{Text: "ok"}
	})
	o := opts(t, repo, client, model)
	o.Agents = &tree.Policy{Models: []tree.ModelRule{{Ref: "mock-1", Work: []string{"code", "test"}}}, MaxDepth: 2}
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	ctx, _ := shared.Load().(string)
	if !strings.Contains(ctx, "- mock-1 (family mock; code, test): $4 in / $20 out per M tokens; 1M window") || !strings.Contains(ctx, "2 levels below") {
		i := max(strings.Index(ctx, "# Delegation"), 0)
		t.Fatalf("policy not in context:\n%.2500s", ctx[i:])
	}
	if r, _ := refusal.Load().(string); !strings.Contains(r, "other/model is not one of this session's models") {
		t.Fatalf("refusal %q", r)
	}
}

// firstUser is the first user message of a call.
func firstUser(c *mock.Call) string {
	for _, m := range c.Messages {
		if m.Role == "user" {
			return m.Content
		}
	}
	return ""
}

// A definition file of the project is listed in every agent's context and can be started by name: the child carries the
// definition's instructions, and a read-only definition's child writes nothing, in the session's accept-edits mode too.
func TestChildFromAnAgentDefinition(t *testing.T) {
	repo := newRepo(t)
	readOnlyRole(t, repo, "auditor")
	var listed, instructed atomic.Bool
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		k := assistantTurns(c)
		if strings.Contains(c.System+firstUser(c), "You review the code and report findings") {
			instructed.Store(true)
			if k == 0 {
				return mock.Reply{Text: "Trying a write.", ToolCalls: []mock.ToolCall{call("w1", "write", map[string]any{"path": "audit.txt", "content": "x"})}}
			}
			return mock.Reply{Text: "audited; my write was refused"}
		}
		switch k {
		case 0:
			if strings.Contains(c.System+firstUser(c), "- auditor: reviews the code without changing it (read-only)") {
				listed.Store(true)
			}
			return mock.Reply{ToolCalls: []mock.ToolCall{call("s1", "agent", map[string]any{"action": "spawn", "definition": "auditor", "work": "review", "prompt": "audit the server package"})}}
		case 1:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("s2", "agent", map[string]any{"action": "wait"})}}
		}
		return mock.Reply{Text: "done"}
	})
	o := opts(t, repo, client, model)
	o.Mode = perm.ModeAcceptEdits
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Run(context.Background(), "audit"); err != nil {
		t.Fatal(err)
	}
	if !listed.Load() || !instructed.Load() {
		t.Fatalf("definition listed %v, child instructed %v", listed.Load(), instructed.Load())
	}
	st := s.Tree.Snapshot()
	if len(st) != 1 || st[0].Isolation != tree.IsoReadOnly || st[0].Report != "audited; my write was refused" {
		t.Fatalf("children %+v", st)
	}
	if _, err := os.Stat(filepath.Join(repo, "audit.txt")); err == nil {
		t.Fatal("the read-only definition's child wrote a file")
	}
}

// A grandchild's work reaches the person's checkout through two merges; only the merge into the checkout is a checkpoint, so the
// session's record of changed files names the checkout's files, never a path inside a child's worktree.
func TestNestedMergesCheckpointOnlyTheCheckout(t *testing.T) {
	repo := newRepo(t)
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		task, k := taskTurns(c)
		switch task {
		case "leaf":
			if k == 0 {
				return mock.Reply{ToolCalls: []mock.ToolCall{call("w", "write", map[string]any{"path": "deep.txt", "content": "from the leaf\n"})}}
			}
			return mock.Reply{Text: "wrote deep.txt"}
		case "lead":
			switch k {
			case 0:
				return mock.Reply{ToolCalls: []mock.ToolCall{call("s", "agent", map[string]any{"action": "spawn", "name": "leaf", "prompt": "TASK<leaf>"})}}
			case 1:
				return mock.Reply{ToolCalls: []mock.ToolCall{call("w", "agent", map[string]any{"action": "wait"})}}
			}
			return mock.Reply{Text: "the leaf wrote deep.txt"}
		}
		switch k {
		case 0:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("s", "agent", map[string]any{"action": "spawn", "name": "lead", "prompt": "TASK<lead>"})}}
		case 1:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("w", "agent", map[string]any{"action": "wait"})}}
		}
		return mock.Reply{Text: "done"}
	})
	s, err := session.New(context.Background(), opts(t, repo, client, model))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Run(context.Background(), "nest"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(repo, "deep.txt")); err != nil || string(b) != "from the leaf\n" {
		t.Fatalf("deep.txt %q %v", b, err)
	}
	var files []string
	for _, cp := range s.Ckpt.List() {
		files = append(files, cp.Files...)
	}
	if len(files) == 0 {
		t.Fatal("the merge into the checkout made no checkpoint")
	}
	for _, f := range files {
		if filepath.IsAbs(f) || strings.Contains(f, "worktrees") {
			t.Fatalf("a checkpoint names a path outside the checkout: %v", files)
		}
	}
}

// What a merge brings into the checkout is the work of the agents that wrote it: the child, or the grandchild whose work was merged
// into the child's tree, never the main agent because the merge was its. A file the main agent changed too names all of them, and
// each line of a file only one child wrote is that child's. The merge stays in the turn's checkpoint, so a rewind undoes it.
func TestMergedFilesNameTheAgentsThatWroteThem(t *testing.T) {
	repo := newRepo(t)
	const file = "server/server.go"
	edit := func(id, from, to string) mock.ToolCall {
		return call(id, "edit", map[string]any{"path": file, "old_string": from, "new_string": to})
	}
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		task, k := taskTurns(c)
		switch task {
		case "leaf":
			switch k {
			case 0:
				return mock.Reply{ToolCalls: []mock.ToolCall{call("r", "read", map[string]any{"path": file})}}
			case 1:
				return mock.Reply{ToolCalls: []mock.ToolCall{
					call("w", "write", map[string]any{"path": "deep.txt", "content": "from the leaf\n"}),
					edit("e", "func NewConfig() Config { return Config{} }", "func NewConfig() Config { return Config{Addr: \":80\"} }"),
				}}
			}
			return mock.Reply{Text: "wrote deep.txt"}
		case "lead":
			switch k {
			case 0:
				return mock.Reply{ToolCalls: []mock.ToolCall{call("r", "read", map[string]any{"path": file})}}
			case 1:
				return mock.Reply{ToolCalls: []mock.ToolCall{
					call("w", "write", map[string]any{"path": "lead.txt", "content": "from the lead\n"}),
					edit("e", "type Config struct{ Addr string }", "type Config struct{ Addr, Name string }"),
				}}
			case 2:
				return mock.Reply{ToolCalls: []mock.ToolCall{call("s", "agent", map[string]any{"action": "spawn", "name": "leaf", "prompt": "TASK<leaf>"})}}
			case 3:
				return mock.Reply{ToolCalls: []mock.ToolCall{call("a", "agent", map[string]any{"action": "wait"})}}
			}
			return mock.Reply{Text: "the leaf wrote deep.txt"}
		}
		switch k {
		case 0:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("r", "read", map[string]any{"path": file})}}
		case 1:
			return mock.Reply{ToolCalls: []mock.ToolCall{edit("e", "// Serve starts", "// Serve (main) starts")}}
		case 2:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("s", "agent", map[string]any{"action": "spawn", "name": "lead", "prompt": "TASK<lead>"})}}
		case 3:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("a", "agent", map[string]any{"action": "wait"})}}
		}
		return mock.Reply{Text: "done"}
	})
	s, err := session.New(context.Background(), opts(t, repo, client, model))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.EnableWriteJournal()
	if _, err := s.Run(context.Background(), "nest"); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, st := range s.Tree.Snapshot() {
		ids[st.Name] = st.ID
	}
	lead, leaf := ids["lead"], ids["leaf"]
	if lead == "" || leaf == "" {
		t.Fatalf("children %v", ids)
	}
	cps := s.Ckpt.List()
	got := map[string][]string{}
	var in []string
	for _, cp := range cps {
		changes, err := s.Ckpt.Changes(cp.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range changes {
			got[c.Path] = c.Agents
			in = append(in, cp.ID)
		}
	}
	want := map[string][]string{"deep.txt": {leaf}, "lead.txt": {lead}, file: sortedIDs(session.RootAgent, lead, leaf)}
	for p, w := range want {
		if fmt.Sprint(got[p]) != fmt.Sprint(w) {
			t.Fatalf("%s is the work of %v, want %v (all: %v)", p, got[p], w, got)
		}
	}
	if len(in) != 3 || in[0] != in[2] {
		t.Fatalf("the merged files and the main agent's edit are in checkpoints %v, want one", in)
	}
	for p, who := range map[string]string{"deep.txt": leaf, "lead.txt": lead} {
		a, err := s.Ckpt.AuthorshipAt("", p)
		if err != nil {
			t.Fatal(err)
		}
		if len(a.Lines) != 1 || a.Lines[0].Agent != who {
			t.Fatalf("the line of %s is by %+v, want %s", p, a.Lines, who)
		}
	}
}

// sortedIDs is ids in order, as the checkpoint store lists the agents of a file.
func sortedIDs(ids ...string) []string {
	slices.Sort(ids)
	return ids
}

// A resumed session brings its children back: idle, with their reports and their conversations, so the main agent can send one a
// follow-up that continues where it stopped, and the child is told the session was resumed.
func TestResumeRestoresChildren(t *testing.T) {
	repo := newRepo(t)
	dir := filepath.Join(t.TempDir(), "sessions", "20260101-000000-c0ffee")
	var followUp atomic.Value
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		if firstTask(c) == "remember" {
			var all strings.Builder
			for _, m := range c.Messages {
				all.WriteString(m.Content + "\n")
			}
			if strings.Contains(all.String(), "what was it?") {
				followUp.Store(all.String())
				return mock.Reply{Text: "it was MANGO"}
			}
			return mock.Reply{Text: "noted the codeword MANGO"}
		}
		switch assistantTurns(c) {
		case 0:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("s", "agent", map[string]any{"action": "spawn", "name": "keeper", "work": "research",
				"brief": "You keep codewords.", "prompt": "TASK<remember> the codeword is MANGO"})}}
		case 1:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("w", "agent", map[string]any{"action": "wait"})}}
		}
		return mock.Reply{Text: "done"}
	})
	o := opts(t, repo, client, model)
	o.Dir = dir
	s1, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s1.Run(context.Background(), "keep a codeword"); err != nil {
		t.Fatal(err)
	}
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}

	o2 := opts(t, repo, client, model)
	o2.Resume = dir
	s2, err := session.New(context.Background(), o2)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	st := s2.Tree.Snapshot()
	if len(st) != 1 || st[0].ID != "keeper-1" || st[0].State != tree.StateIdle || st[0].Report != "noted the codeword MANGO" {
		t.Fatalf("restored children %+v", st)
	}
	if !strings.Contains(s2.Tree.Live(session.RootAgent), "keeper-1 (research") {
		t.Fatalf("live %q", s2.Tree.Live(session.RootAgent))
	}
	if _, err := s2.Tree.Send(context.Background(), session.RootAgent, "keeper-1", "what was it?", false); err != nil {
		t.Fatal(err)
	}
	got, err := s2.Tree.Wait(context.Background(), session.RootAgent, []string{"keeper-1"}, false)
	if err != nil || len(got) != 1 || got[0].Report != "it was MANGO" {
		t.Fatalf("follow-up %+v %v", got, err)
	}
	conv, _ := followUp.Load().(string)
	if !strings.Contains(conv, "noted the codeword MANGO") || !strings.Contains(conv, "This session was resumed") || !strings.Contains(conv, "You keep codewords.") {
		t.Fatalf("the restored child does not continue its conversation, role and note:\n%s", conv)
	}
	// A new child never takes the restored one's id.
	n, err := s2.Tree.Spawn(session.RootAgent, tree.SpawnRequest{Name: "keeper", Work: "research", Prompt: "TASK<remember>"})
	if err != nil || n.ID == "keeper-1" {
		t.Fatalf("new child %v %v", n, err)
	}
}

// A forked child knows what its parent learned without being told (here a word the parent read from a file), and its first
// request repeats the parent's prompt, so the provider serves that part from its cache. A fresh child knows only its brief.
func TestForkedChildKnowsWhatItsParentKnew(t *testing.T) {
	repo := newRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "secret.txt"), []byte("the codeword is PAPAYA\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var forkSaw, freshSaw, forkRecalled, forkTold atomic.Bool
	var forkCached, forkPrompt atomic.Int64
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		task, k := taskTurns(c)
		all := ""
		for _, m := range c.Messages {
			all += m.Content + "\n"
		}
		switch task {
		case "forked":
			switch k {
			case 0:
				forkSaw.Store(strings.Contains(all, "PAPAYA"))
				// the line between its parent's turns and its own, and a card that says whose those turns are
				forkTold.Store(strings.Contains(all, "Everything above this line is the conversation of your parent, main") &&
					strings.Contains(all, "Those turns are main's, not yours") && strings.Contains(all, "You are not main") &&
					// the conversation is the parent's as it stood at the spawn call, not later: the parent's own result of that call
					// ("Started forked-1 ... collect its report") would tell the child it started itself and should wait for itself
					!strings.Contains(all, "Started forked-1"))
				forkCached.Store(int64(c.Cached))
				forkPrompt.Store(int64(c.Prompt))
				// the parent's turns are archived under the child's id too: its own recall finds what its parent read
				return mock.Reply{Text: "Checking my archive.", ToolCalls: []mock.ToolCall{call("rc", "recall", map[string]any{"query": "PAPAYA"})}}
			case 1:
				last := c.Messages[len(c.Messages)-1].Content
				forkRecalled.Store(strings.Contains(strings.ToLower(last), "codeword is papaya"))
			}
			return mock.Reply{Text: "the codeword I know is PAPAYA"}
		case "fresh":
			freshSaw.Store(strings.Contains(all, "PAPAYA"))
			return mock.Reply{Text: "I was not told a codeword"}
		}
		switch k {
		case 0:
			return mock.Reply{Text: "Reading the secret.", ToolCalls: []mock.ToolCall{call("r", "read", map[string]any{"path": "secret.txt"})}}
		case 1:
			return mock.Reply{Text: "Asking two children.", ToolCalls: []mock.ToolCall{
				call("s1", "agent", map[string]any{"action": "spawn", "name": "forked", "work": "research", "context": "fork", "prompt": "TASK<forked> what is the codeword?"}),
				call("s2", "agent", map[string]any{"action": "spawn", "name": "fresh", "work": "research", "context": "fresh", "prompt": "TASK<fresh> what is the codeword?"}),
			}}
		case 2:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("w", "agent", map[string]any{"action": "wait"})}}
		}
		return mock.Reply{Text: "done"}
	})
	s, err := session.New(context.Background(), opts(t, repo, client, model))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Run(context.Background(), "find out the codeword"); err != nil {
		t.Fatal(err)
	}
	if !forkSaw.Load() {
		t.Fatal("the forked child does not know what its parent read")
	}
	if freshSaw.Load() {
		t.Fatal("the fresh child knew the codeword it was never told")
	}
	if !forkTold.Load() {
		t.Error("the forked child is not told that the turns it inherited are its parent's and that it is not its parent, or it sees its parent's result of the call that started it")
	}
	if !forkRecalled.Load() {
		t.Error("the forked child's recall does not find the turns it inherited from its parent")
	}
	t.Logf("forked child's first request: %d of %d prompt tokens read from the cache", forkCached.Load(), forkPrompt.Load())
	if c, p := forkCached.Load(), forkPrompt.Load(); p == 0 || float64(c)/float64(p) < 0.6 {
		t.Fatalf("the forked child's first request read %d of %d prompt tokens from the cache; the parent's context should be most of it", c, p)
	}
}

// A parent whose context is more than half of the child's model's window starts the child with its assignment alone, and the
// child's card does not claim it was forked.
func TestAChildWhoseWindowCannotHoldTheParentStartsFresh(t *testing.T) {
	repo := newRepo(t)
	var forkedText, sawSecret atomic.Bool
	var childCalls atomic.Int32
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		task, k := taskTurns(c)
		if task == "small" {
			childCalls.Add(1)
			all := ""
			for _, m := range c.Messages {
				all += m.Content + "\n"
			}
			sawSecret.Store(strings.Contains(all, "ROOTONLY"))
			forkedText.Store(strings.Contains(all, "You were forked from your parent"))
			return mock.Reply{Text: "done here"}
		}
		switch k {
		case 0:
			return mock.Reply{Text: "ROOTONLY context. Asking a child.", ToolCalls: []mock.ToolCall{
				call("s", "agent", map[string]any{"action": "spawn", "name": "small", "work": "research", "context": "fork", "prompt": "TASK<small> report"})}}
		case 1:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("w", "agent", map[string]any{"action": "wait"})}}
		}
		return mock.Reply{Text: "done"}
	})
	model.ContextTokens = 20_000 // the root's first prompt is over 10k tokens: more than half of this window
	s, err := session.New(context.Background(), opts(t, repo, client, model))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if childCalls.Load() == 0 {
		t.Fatal("the child never ran")
	}
	if sawSecret.Load() || forkedText.Load() {
		t.Errorf("the child was forked into a window that cannot hold its parent: saw parent text %v, card says forked %v", sawSecret.Load(), forkedText.Load())
	}
}

// The session's budget covers the children too: once they and the main agent have spent it together, the ones at work stop, though none
// of them has spent it alone.
func TestTheBudgetStopsRunningChildren(t *testing.T) {
	repo := newRepo(t)
	var asked atomic.Int32
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		task, k := taskTurns(c)
		if task == "busy" {
			asked.Add(1)
			// it would go on for ever
			return mock.Reply{Text: fmt.Sprintf("step %d", k), ToolCalls: []mock.ToolCall{call(fmt.Sprintf("b%d-%d", asked.Load(), k), "bash", map[string]any{"command": fmt.Sprintf("echo %d", asked.Load())})}}
		}
		switch k {
		case 0:
			return mock.Reply{Text: "Two children.", ToolCalls: []mock.ToolCall{
				call("s1", "agent", map[string]any{"action": "spawn", "name": "a", "work": "research", "context": "fresh", "prompt": "TASK<busy> a"}),
				call("s2", "agent", map[string]any{"action": "spawn", "name": "b", "work": "research", "context": "fresh", "prompt": "TASK<busy> b"})}}
		case 1:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("w", "agent", map[string]any{"action": "wait"})}}
		}
		return mock.Reply{Text: "done"}
	})
	o := opts(t, repo, client, model)
	o.BudgetUSD = 0.6 // a few requests of each agent: none reaches it alone
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, err = s.Run(ctx, "go")
	if ctx.Err() != nil {
		t.Fatalf("the children ran on after the budget was spent: %d requests, $%.2f", asked.Load(), s.Cost())
	}
	if !errors.Is(err, agent.ErrBudget) {
		t.Errorf("the run ended with %v", err)
	}
	for _, st := range s.Tree.Snapshot() {
		if st.CostUSD >= o.BudgetUSD || st.State == tree.StateRunning {
			t.Errorf("%s: %s at $%.2f: the budget was not shared", st.ID, st.State, st.CostUSD)
		}
	}
	if s.Cost() > 2*o.BudgetUSD {
		t.Errorf("$%.2f spent of $%.2f", s.Cost(), o.BudgetUSD)
	}
}

// A child that fails while its parent's request is in flight, and whose report the parent's next step reads with a wait, is not
// announced to the parent again afterwards: the note would send it after a report it already read.
func TestANoteOfAChildsEndIsDroppedOnceItsReportIsRead(t *testing.T) {
	repo := newRepo(t)
	failed := make(chan struct{})
	var once atomic.Bool
	var stale atomic.Value
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		task, k := taskTurns(c)
		if task == "crash" {
			if once.CompareAndSwap(false, true) {
				defer close(failed)
			}
			return mock.Reply{Fault: &mock.Fault{Status: 400, Message: "refused"}}
		}
		switch k {
		case 0:
			return mock.Reply{Text: "One child.", ToolCalls: []mock.ToolCall{
				call("s1", "agent", map[string]any{"action": "spawn", "name": "c", "work": "research", "context": "fresh", "prompt": "TASK<crash>"})}}
		case 1:
			<-failed
			time.Sleep(300 * time.Millisecond) // the tree records the failure while this request is in flight
			return mock.Reply{Text: "Waiting.", ToolCalls: []mock.ToolCall{call("w", "agent", map[string]any{"action": "wait"})}}
		}
		for _, m := range c.Messages {
			if m.Role == "user" && strings.Contains(m.Content, "Your child agent c-1 failed") {
				stale.Store(m.Content)
			}
		}
		return mock.Reply{Text: "done"}
	})
	s, err := session.New(context.Background(), opts(t, repo, client, model))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if v := stale.Load(); v != nil {
		t.Fatalf("the parent read the failure in its wait and was told of it again:\n%s", v)
	}
}

// With no models in the delegation policy children run on the session's model, and after /model that is the model chosen: a child
// started after the switch runs on the new model, as its parent does.
func TestAChildStartedAfterModelSwitchRunsOnTheNewModel(t *testing.T) {
	var onA atomic.Int32
	clientA, modelA := startMock(t, func(c *mock.Call) mock.Reply {
		if firstTask(c) != "" {
			onA.Add(1)
		}
		return mock.Reply{Text: "answer from A"}
	})
	var childModel atomic.Value
	srvB := mock.New(mock.Config{}, func(c *mock.Call) mock.Reply {
		task, k := taskTurns(c)
		if task != "" {
			childModel.Store(c.Model)
			return mock.Reply{Text: "child done"}
		}
		k-- // the answer from A
		switch k {
		case 0:
			return mock.Reply{Text: "One child.", ToolCalls: []mock.ToolCall{
				call("s1", "agent", map[string]any{"action": "spawn", "name": "c", "work": "research", "context": "fresh", "prompt": "TASK<look>"})}}
		case 1:
			return mock.Reply{Text: "Waiting.", ToolCalls: []mock.ToolCall{call("w", "agent", map[string]any{"action": "wait"})}}
		}
		return mock.Reply{Text: "done"}
	})
	tsB := srvB.Start()
	t.Cleanup(tsB.Close)
	o := opts(t, newRepo(t), clientA, modelA)
	cfg := config.Defaults()
	cfg.Providers = map[string]config.Provider{"other": {Dialect: config.DialectOpenAIChat, BaseURL: tsB.URL + "/v1"}}
	o.Config, o.Offline = cfg, true
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Run(context.Background(), "first goal"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SwitchModel(context.Background(), "other/m2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Run(context.Background(), "delegate"); err != nil {
		t.Fatal(err)
	}
	if got, _ := childModel.Load().(string); got != "m2" || onA.Load() != 0 {
		t.Fatalf("the child ran on %q (%d requests on the old model)", got, onA.Load())
	}
}

// What a child's commands leave running is ended with it: a server it started with "&" inside an ordinary command when its turn
// ends, and its background jobs when it is closed. Nothing else would end them before the session does, and a port they hold
// would stay taken for every later command.
func TestAChildsProcessesEndWithItsTurnAndItsJobsWhenItIsClosed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	repo := newRepo(t)
	var s *session.Session
	var strayAfterTurn, jobBeforeClose atomic.Value
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		task, k := taskTurns(c)
		if task == "serve" {
			switch k {
			case 0:
				return mock.Reply{Text: "Starting the servers.", ToolCalls: []mock.ToolCall{
					call("b1", "bash", map[string]any{"command": "sleep 600", "run_in_background": true}),
					call("b2", "bash", map[string]any{"command": "nohup sleep 600 >/dev/null 2>&1 </dev/null &"}),
				}}
			}
			return mock.Reply{Text: "both servers are running"}
		}
		switch k {
		case 0:
			return mock.Reply{Text: "One child.", ToolCalls: []mock.ToolCall{
				call("s1", "agent", map[string]any{"action": "spawn", "name": "srv", "work": "code", "context": "fresh", "prompt": "TASK<serve>"})}}
		case 1:
			return mock.Reply{Text: "Waiting.", ToolCalls: []mock.ToolCall{call("w", "agent", map[string]any{"action": "wait", "timeout_sec": 120})}}
		case 2:
			strayAfterTurn.Store(len(childStrays(s, "srv-1")))
			jobBeforeClose.Store(childJobStatus(s, "srv-1"))
			return mock.Reply{Text: "Closing it.", ToolCalls: []mock.ToolCall{
				call("c", "agent", map[string]any{"action": "close", "id": "srv-1", "discard": true})}}
		}
		return mock.Reply{Text: "done"}
	})
	o := opts(t, repo, client, model)
	o.Mode = perm.ModeYolo
	var err error
	s, err = session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if n, _ := strayAfterTurn.Load().(int); n != 0 {
		t.Errorf("%d process groups the child's foreground command left were still running after its turn ended", n)
	}
	if st, _ := jobBeforeClose.Load().(string); st != "running" {
		t.Errorf("the child's background job was %q before the child was closed, want running: an idle child may still use it", st)
	}
	if st := childJobStatus(s, "srv-1"); st != "killed" {
		t.Errorf("the closed child's background job is %q, want killed", st)
	}
	if n := len(childStrays(s, "srv-1")); n != 0 {
		t.Errorf("%d process groups of the closed child are still running", n)
	}
}

// childStrays are the process groups agent's finished commands left running.
func childStrays(s *session.Session, agent string) []string {
	var out []string
	for _, st := range s.Strays() {
		if st.Agent == agent {
			out = append(out, st.ID)
		}
	}
	return out
}

// childJobStatus is the status of agent's background job, "" when it has none.
func childJobStatus(s *session.Session, agent string) string {
	for _, j := range s.Jobs() {
		if j.Agent == agent {
			return j.Status
		}
	}
	return ""
}
