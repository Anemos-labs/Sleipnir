package tree

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/acp"
	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/gitx"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/provider/openaichat"
	"github.com/anemos-labs/sleipnir/internal/tools"
	"github.com/anemos-labs/sleipnir/internal/workspace"
)

// putTool writes a file under the agent's working directory and counts agents inside it at once. A test that sets company makes
// each call wait, up to 30 s, until that many agents have been inside at once: whether children overlap then does not depend on
// how long a busy machine takes to start each one.
type putTool struct {
	inside, peak, company *atomic.Int64
	hold                  time.Duration
}

func (putTool) Spec() core.ToolSpec {
	return core.ToolSpec{Name: "put", Description: "write a file", InputSchema: json.RawMessage(`{"type":"object"}`)}
}

func (p putTool) Run(_ context.Context, c *tools.Call) (*tools.Result, error) {
	var a struct{ Path, Content string }
	_ = json.Unmarshal(c.Input, &a)
	n := p.inside.Add(1)
	for {
		old := p.peak.Load()
		if n <= old || p.peak.CompareAndSwap(old, n) {
			break
		}
	}
	for until := time.Now().Add(30 * time.Second); p.peak.Load() < p.company.Load(); {
		if time.Now().After(until) {
			p.company.Store(0) // the company never came: the rest do not wait for it, and the test reports the peak there was
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(p.hold)
	p.inside.Add(-1)
	full := filepath.Join(c.Env.Cwd, a.Path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return &tools.Result{Text: err.Error(), IsError: true}, nil
	}
	if err := os.WriteFile(full, []byte(a.Content), 0o644); err != nil {
		return &tools.Result{Text: err.Error(), IsError: true}, nil
	}
	return &tools.Result{Text: "wrote " + a.Path}, nil
}

// blockTool counts its start in blockStarted, blocks until its call is cancelled, then holds on for blockLinger (a command
// finishing its cleanup) and counts its end in blockEnded.
type blockTool struct{}

var (
	blockLinger  atomic.Int64 // nanoseconds
	blockStarted atomic.Int64
	blockEnded   atomic.Int64
)

func (blockTool) Spec() core.ToolSpec {
	return core.ToolSpec{Name: "block", Description: "wait", InputSchema: json.RawMessage(`{"type":"object"}`)}
}

func (blockTool) Run(ctx context.Context, _ *tools.Call) (*tools.Result, error) {
	blockStarted.Add(1)
	<-ctx.Done()
	time.Sleep(time.Duration(blockLinger.Load()))
	blockEnded.Add(1)
	return &tools.Result{Text: "stopped", IsError: true}, nil
}

var taskRE = regexp.MustCompile(`TASK<([^>]*)>`)

// task returns the TASK<...> marker of the first user message.
func task(c *mock.Call) string {
	for _, m := range c.Messages {
		if m.Role == "user" {
			if g := taskRE.FindStringSubmatch(m.Content); g != nil {
				return g[1]
			}
		}
	}
	return ""
}

// turns counts the assistant messages so far.
func turns(c *mock.Call) int {
	n := 0
	for _, m := range c.Messages {
		if m.Role == "assistant" {
			n++
		}
	}
	return n
}

func call(name string, args any) mock.ToolCall {
	raw, _ := json.Marshal(args)
	return mock.ToolCall{ID: fmt.Sprintf("c_%s_%d", name, callSeq.Add(1)), Name: name, Args: string(raw)}
}

var callSeq atomic.Int64

// script is the scripted model:
//
//	fanout:N        spawn N writers, wait, answer
//	write:F:C       put file F with content C, answer
//	nest:F          spawn one writer of F, wait, answer
//	edit:F:C        put F with content C, answer (used for conflicts)
//	slow            put a file slowly forever (for cancel)
//	echo            answer with the last user message it was sent
func script(c *mock.Call) mock.Reply {
	if strings.Contains(c.LastUser(), "<compactor-task>") {
		return mock.Reply{Text: "{}"}
	}
	t := task(c)
	k := turns(c)
	parts := strings.Split(t, ":")
	switch parts[0] {
	case "fanout":
		// Spawns in batches of 50 a response (an agent runs at most 128 calls of one response), then waits.
		var n int
		fmt.Sscan(parts[1], &n)
		batches := (n + 49) / 50
		switch {
		case k < batches:
			var calls []mock.ToolCall
			for i := k * 50; i < min(n, (k+1)*50); i++ {
				calls = append(calls, call("agent", map[string]any{"action": "spawn", "name": fmt.Sprintf("w%d", i), "work": "code",
					"prompt": fmt.Sprintf("TASK<write:f%d.txt:hello %d>", i, i)}))
			}
			return mock.Reply{Text: "Splitting into writers.", ToolCalls: calls}
		case k == batches:
			return mock.Reply{Text: "Waiting for them.", ToolCalls: []mock.ToolCall{call("agent", map[string]any{"action": "wait", "timeout_sec": 600})}}
		}
		return mock.Reply{Text: "fanout done"}
	case "write", "edit":
		if k == 0 {
			return mock.Reply{Text: "Writing.", ToolCalls: []mock.ToolCall{call("put", map[string]any{"path": parts[1], "content": parts[2]})}}
		}
		return mock.Reply{Text: "wrote " + parts[1]}
	case "nest":
		switch k {
		case 0:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("agent", map[string]any{"action": "spawn", "name": "inner", "work": "code",
				"prompt": "TASK<write:" + parts[1] + ":from grandchild>"})}}
		case 1:
			return mock.Reply{ToolCalls: []mock.ToolCall{call("agent", map[string]any{"action": "wait"})}}
		}
		return mock.Reply{Text: "nest done"}
	case "review":
		return mock.Reply{Text: "reviewed: one finding, the error is not wrapped"}
	case "slow":
		return mock.Reply{Text: "still going", ToolCalls: []mock.ToolCall{call("block", map[string]any{})}}
	case "echo":
		return mock.Reply{Text: "heard: " + c.LastUser()}
	}
	return mock.Reply{Text: "no task"}
}

type rig struct {
	t    *testing.T
	dir  string
	tree *Tree
	root *agent.Agent
	log  *events.MemLog
	peak *atomic.Int64
	// company is how many agents the put tool waits to have had inside at once (putTool), 0 for none.
	company *atomic.Int64
	mkRoot  func() *agent.Agent
}

// newRig builds a git repository, a tree with the given policy and a root agent.
func newRig(t *testing.T, pol Policy, hold time.Duration, extra func(*Deps)) *rig {
	t.Helper()
	agent.RetryBase = time.Millisecond
	dir := t.TempDir()
	gitInit(t, dir)
	srv := mock.New(mock.Config{}, script)
	ts := srv.Start()
	t.Cleanup(ts.Close)
	prof := openaichat.DefaultProfile("mock", ts.URL)
	client := openaichat.New(openaichat.Config{Name: "mock", BaseURL: ts.URL, Profile: &prof})
	model := cost.Defaults().All()[0]
	model.ID = "mock-1"
	log := events.NewMemLog()
	inside, peak, company := &atomic.Int64{}, &atomic.Int64{}, &atomic.Int64{}
	repo, err := gitx.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	trees := &Trees{Mgr: &workspace.Manager{Repo: repo, Dir: filepath.Join(t.TempDir(), "trees"), Prefix: "sleipnir/test"}}
	var tr *Tree
	reg := tools.NewRegistry()
	tool := &Tool{}
	reg.Register(tool)
	reg.Register(putTool{inside: inside, peak: peak, company: company, hold: hold})
	reg.Register(blockTool{})
	specs, err := reg.Specs()
	if err != nil {
		t.Fatal(err)
	}
	cfg := func(id, wd string, sink agent.Sink) agent.Config {
		return agent.Config{ID: id, Role: "worker", Model: model, Provider: client, Tools: reg, ToolSpecs: specs,
			Const:  kv.NewLayer("const", kv.KindConst, 1, []kv.Segment{{Text: "You are a test agent."}}),
			Params: core.Params{MaxTokens: 256}, Events: log, NoCompaction: true, SessionID: "s", MaxSteps: 50, Now: time.Now,
			Workdir: wd, Root: wd, Perm: perm.AllowAll{}, Sink: sink}
	}
	d := Deps{Policy: pol, Root: "main", RootDir: dir, RootModel: "mock-1", Trees: trees, Events: log,
		Build: func(_ context.Context, spec ChildSpec, sink agent.Sink) (*agent.Agent, error) {
			return agent.New(cfg(spec.ID, spec.Dir, sink))
		}}
	if extra != nil {
		extra(&d)
	}
	tr, err = New(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	tool.Tree = tr
	t.Cleanup(func() { tr.Shutdown(context.Background()) })
	mkRoot := func() *agent.Agent {
		a, err := agent.New(cfg("main", dir, agent.NopSink{}))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = a.Close() })
		return a
	}
	return &rig{t: t, dir: dir, tree: tr, root: mkRoot(), log: log, peak: peak, company: company, mkRoot: mkRoot}
}

func gitInit(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.email", "t@t"}, {"config", "user.name", "t"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("one\ntwo\nthree\nfour\nfive\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-qm", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

func TestFanOutUnderCapsMergesEveryChild(t *testing.T) {
	r := newRig(t, Policy{MaxConcurrent: 4}, 50*time.Millisecond, nil)
	r.company.Store(2)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := r.root.Run(ctx, "TASK<fanout:20>")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "fanout done" {
		t.Fatalf("root answered %q", res.Text)
	}
	for i := range 20 {
		b, err := os.ReadFile(filepath.Join(r.dir, fmt.Sprintf("f%d.txt", i)))
		if err != nil || string(b) != fmt.Sprintf("hello %d", i) {
			t.Fatalf("f%d.txt = %q, %v", i, b, err)
		}
	}
	if p := r.peak.Load(); p > 4 {
		t.Fatalf("%d children ran at once, cap 4", p)
	}
	if p := r.peak.Load(); p < 2 {
		t.Fatalf("children did not run in parallel (peak %d)", p)
	}
	snap := r.tree.Snapshot()
	if len(snap) != 20 {
		t.Fatalf("%d nodes", len(snap))
	}
	for _, s := range snap {
		if s.State != StateIdle || s.Isolation != IsoWorktree || s.Merge == nil || len(s.Merge.Applied) != 1 || !strings.HasPrefix(s.Report, "wrote f") {
			t.Fatalf("node %+v", s)
		}
	}
	// The person's checkout only gained the files; nothing was committed to their branch.
	out, _ := exec.Command("git", "-C", r.dir, "log", "--oneline").CombinedOutput()
	if strings.Count(strings.TrimSpace(string(out)), "\n") != 0 {
		t.Fatalf("history changed:\n%s", out)
	}
}

func TestNestedChildrenMergeUpToRoot(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "outer", Work: "code", Prompt: "TASK<nest:deep/g.txt>"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := r.tree.Wait(ctx, "main", []string{n.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if st[0].State != StateIdle || st[0].Report != "nest done" || st[0].Children != 1 {
		t.Fatalf("outer %+v", st[0])
	}
	b, err := os.ReadFile(filepath.Join(r.dir, "deep", "g.txt"))
	if err != nil || string(b) != "from grandchild" {
		t.Fatalf("grandchild's file did not reach the root: %q %v", b, err)
	}
	all := r.tree.Snapshot()
	if len(all) != 2 || all[1].Model != "mock-1" {
		t.Fatalf("snapshot %+v", all)
	}
	var inner *Node
	for _, id := range r.tree.order {
		if r.tree.nodes[id].Parent == n.ID {
			inner = r.tree.nodes[id]
		}
	}
	if inner == nil || inner.Depth != 2 {
		t.Fatalf("inner %+v", inner)
	}
}

func TestDepthCapRefusesGrandchild(t *testing.T) {
	r := newRig(t, Policy{MaxDepth: 1}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "outer", Prompt: "TASK<nest:x.txt>"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{n.ID}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "x.txt")); err == nil {
		t.Fatal("a grandchild ran past the depth cap")
	}
	if got := len(r.tree.Snapshot()); got != 1 {
		t.Fatalf("%d agents, want 1", got)
	}
	if _, err := r.tree.Spawn(n.ID, SpawnRequest{Prompt: "TASK<write:y:y>"}); err == nil || !strings.Contains(err.Error(), "allows agents to depth 1") {
		t.Fatalf("depth refusal: %v", err)
	}
}

func TestConflictIsReportedAndNothingWritten(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "editor", Prompt: "TASK<edit:shared.txt:ONE\ntwo\nthree\nfour\nfive\n>", ManualMerge: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{n.ID}, false); err != nil {
		t.Fatal(err)
	}
	// Meanwhile the parent changed the same line differently, and another line elsewhere.
	parentText := "uno\ntwo\nthree\nfour\nfive\nsix\n"
	if err := os.WriteFile(filepath.Join(r.dir, "shared.txt"), []byte(parentText), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := r.tree.Merge(ctx, "main", n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Conflicts) != 1 || res.Conflicts[0] != "shared.txt" || len(res.Applied) != 0 {
		t.Fatalf("merge %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(r.dir, "shared.txt")); string(b) != parentText {
		t.Fatalf("parent's file changed by a conflicting merge: %q", b)
	}
	// Closing preserves the conflict; discarding it is refused until it is resolved.
	if err := r.tree.Close(ctx, "main", n.ID, false); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := r.tree.Close(ctx, "main", n.ID, true); err == nil || !strings.Contains(err.Error(), "never merged") {
		t.Fatalf("discard with conflicts: %v", err)
	}
}

func TestDisjointEditsMergeThreeWays(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "editor", Prompt: "TASK<edit:shared.txt:one\ntwo\nthree\nfour\nFIVE\n>", ManualMerge: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{n.ID}, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.dir, "shared.txt"), []byte("ONE\ntwo\nthree\nfour\nfive\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := r.tree.Merge(ctx, "main", n.ID)
	if err != nil || len(res.Conflicts) > 0 {
		t.Fatalf("merge %+v %v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(r.dir, "shared.txt")); string(b) != "ONE\ntwo\nthree\nfour\nFIVE\n" {
		t.Fatalf("merged %q", b)
	}
}

func TestCancelStopsChildAndQueuedTurnsAndGrandchildren(t *testing.T) {
	r := newRig(t, Policy{MaxConcurrent: 1}, 20*time.Millisecond, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	slow, err := r.tree.Spawn("main", SpawnRequest{Name: "slow", Prompt: "TASK<slow>"})
	if err != nil {
		t.Fatal(err)
	}
	queued, err := r.tree.Spawn("main", SpawnRequest{Name: "later", Prompt: "TASK<write:q.txt:q>"})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; {
		if st := r.tree.Status("main", []string{slow.ID}, false); strings.HasPrefix(st[0].Last, "block") || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st := r.tree.Status("main", []string{queued.ID}, false); st[0].State != StateQueued {
		t.Fatalf("second child should wait for the slot, is %s", st[0].State)
	}
	if err := r.tree.Cancel("main", slow.ID); err != nil {
		t.Fatal(err)
	}
	st, err := r.tree.Wait(ctx, "main", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, s := range st {
		got[s.ID] = s.State
	}
	if got[slow.ID] != StateCancelled || got[queued.ID] != StateIdle {
		t.Fatalf("states %v", got)
	}
}

func TestPolicyPicksAndRefuses(t *testing.T) {
	p := Policy{Models: []ModelRule{{Ref: "big", Work: []string{"plan", "review"}}, {Ref: "small", Work: []string{"code", "test"}}}}
	if r, err := p.Pick("code", "", "x"); err != nil || r.Ref != "small" {
		t.Fatalf("%v %v", r, err)
	}
	if _, err := p.Pick("code", "big", "x"); err == nil || !strings.Contains(err.Error(), "not allowed to do code") {
		t.Fatal(err)
	}
	if _, err := p.Pick("docs", "", "x"); err == nil || !strings.Contains(err.Error(), "no model is allowed to do docs") {
		t.Fatal(err)
	}
	if _, err := p.Pick("plan", "nope", "x"); err == nil || !strings.Contains(err.Error(), "not one of") {
		t.Fatal(err)
	}
	if err := (Policy{Models: []ModelRule{{Ref: "m", Work: []string{"cook"}}}}).Validate(); err == nil {
		t.Fatal("unknown work accepted")
	}
	if err := (Policy{Models: []ModelRule{{Ref: "acp:x"}}}).Validate(); err != nil {
		t.Fatalf("an external agent the ACP registry resolves needs no command: %v", err)
	}
	if r, err := (Policy{}).Pick("docs", "", "sess"); err != nil || r.Ref != "sess" {
		t.Fatalf("%v %v", r, err)
	}
}

func TestTotalAndChildrenCaps(t *testing.T) {
	r := newRig(t, Policy{MaxTotal: 2, MaxChildren: 1}, 0, nil)
	if _, err := r.tree.Spawn("main", SpawnRequest{Prompt: "TASK<write:a:a>"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Spawn("main", SpawnRequest{Prompt: "TASK<write:b:b>"}); err == nil || !strings.Contains(err.Error(), "open children") {
		t.Fatalf("children cap: %v", err)
	}
	if _, err := r.tree.Spawn("nobody", SpawnRequest{Prompt: "x"}); err == nil {
		t.Fatal("an unknown caller spawned")
	}
}

func TestBeforeAnswerNudgesUntilReportsRead(t *testing.T) {
	r := newRig(t, Policy{Review: ReviewOff}, 0, nil) // the review requirement has its own test
	n, err := r.tree.Spawn("main", SpawnRequest{Prompt: "TASK<write:a.txt:a>"})
	if err != nil {
		t.Fatal(err)
	}
	if note := r.tree.BeforeAnswer("main"); !strings.Contains(note, n.ID) {
		t.Fatalf("note %q", note)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for r.tree.Running("") > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	// one child is written of in the singular
	if note := r.tree.BeforeAnswer("main"); !strings.Contains(note, "1 finished child agent has a report you have not read ("+n.ID+"): read it with") {
		t.Fatalf("note %q", note)
	}
	if _, err := r.tree.Wait(ctx, "main", nil, false); err != nil {
		t.Fatal(err)
	}
	if note := r.tree.BeforeAnswer("main"); note != "" {
		t.Fatalf("note after reading %q", note)
	}
}

func TestNotifyWhenNobodyWaits(t *testing.T) {
	var mu sync.Mutex
	var got []string
	r := newRig(t, Policy{}, 0, func(d *Deps) {
		d.Notify = func(parent, _, text string) { mu.Lock(); got = append(got, parent+": "+text); mu.Unlock() }
	})
	if _, err := r.tree.Spawn("main", SpawnRequest{Prompt: "TASK<write:a.txt:a>"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || !strings.HasPrefix(got[0], "main: [harness] Your child agent") {
		t.Fatalf("notify %v", got)
	}
}

// A wait that ends before the child does (its timeout, or the parent's turn interrupted) leaves nobody waiting: when the child
// finishes afterwards, its parent is told, as one that never waited is.
func TestNotifyAfterAWaitThatStoppedEarly(t *testing.T) {
	var mu sync.Mutex
	var got []string
	r := newRig(t, Policy{}, 500*time.Millisecond, func(d *Deps) {
		d.Notify = func(parent, _, text string) { mu.Lock(); got = append(got, parent+": "+text); mu.Unlock() }
	})
	if _, err := r.tree.Spawn("main", SpawnRequest{Prompt: "TASK<write:a.txt:a>"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if st, _ := r.tree.Wait(ctx, "main", nil, false); len(st) != 1 || st[0].State != StateRunning {
		t.Fatalf("the wait ended with %+v", st)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || !strings.HasPrefix(got[0], "main: [harness] Your child agent") {
		t.Fatalf("notify %v", got)
	}
}

// TestMain lets the test binary act as an external ACP agent that writes a file through the client and asks one
// permission.
func TestMain(m *testing.M) {
	if os.Getenv("TREE_FAKE_ACP") == "mute" { // reads and never answers
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	if os.Getenv("TREE_FAKE_ACP") == "ask" { // a frontier agent that reports what it could do and see
		conn := acp.NewAgentConn(os.Stdin, os.Stdout, acp.Implementation{Name: "ask"}, &askAgent{})
		_ = conn.Serve(context.Background())
		os.Exit(0)
	}
	if mode := os.Getenv("TREE_FAKE_ACP"); mode == "1" || mode == "lazy" {
		h := &extAgent{lazy: mode == "lazy"}
		if h.lazy {
			time.Sleep(time.Second) // slow to start, as a package runner's agent can be
		}
		conn := acp.NewAgentConn(os.Stdin, os.Stdout, acp.Implementation{Name: "ext"}, h)
		_ = conn.Serve(context.Background())
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type extAgent struct {
	cwd  string
	lazy bool // marks a prompt it was sent with a file of its own (TREE_FAKE_ACP=lazy)
}

func (e *extAgent) NewSession(_ context.Context, r acp.NewSessionRequest) (string, error) {
	e.cwd = r.Cwd
	return "ext-1", nil
}

func (e *extAgent) Prompt(ctx context.Context, sid, text string, out *acp.AgentConn) (acp.PromptResponse, error) {
	if e.lazy {
		_ = os.WriteFile(filepath.Join(e.cwd, ".prompted"), []byte(text), 0o644)
		return acp.PromptResponse{StopReason: acp.StopEndTurn}, nil
	}
	choice, err := out.RequestPermission(ctx, acp.RequestPermissionRequest{SessionID: sid,
		ToolCall: acp.ToolCallRef{ToolCallID: "t", Kind: "execute", Title: "make", RawInput: json.RawMessage(`{"command":"make"}`)},
		Options:  acp.DefaultPermissionOptions()})
	if err != nil || choice != "allow" {
		_ = out.Update(sid, acp.SessionUpdate{Kind: acp.UpdateMessageChunk, Content: &acp.ContentBlock{Type: "text", Text: "denied"}})
		return acp.PromptResponse{StopReason: acp.StopEndTurn}, nil
	}
	_ = out.Update(sid, acp.SessionUpdate{Kind: acp.UpdateToolCall, ToolCallID: "w", Title: "write ext.txt", ToolKind: "edit"})
	// A file write through the client: inside the directory, then one outside it that must be refused.
	err = out.Conn().Call(ctx, acp.MethodWriteTextFile, acp.WriteTextFileRequest{SessionID: sid, Path: filepath.Join(e.cwd, "ext.txt"), Content: "external " + text}, nil)
	bad := out.Conn().Call(ctx, acp.MethodWriteTextFile, acp.WriteTextFileRequest{SessionID: sid, Path: "/tmp/escape-" + sid, Content: "x"}, nil)
	_ = out.Update(sid, acp.SessionUpdate{Kind: acp.UpdateToolCallUpdate, ToolCallID: "w", Status: acp.ToolCompleted})
	msg := fmt.Sprintf("ext wrote (err=%v, escape refused=%v)", err, bad != nil)
	_ = out.Update(sid, acp.SessionUpdate{Kind: acp.UpdateMessageChunk, Content: &acp.ContentBlock{Type: "text", Text: msg}})
	return acp.PromptResponse{StopReason: acp.StopEndTurn}, nil
}

func (e *extAgent) Cancel(string) {}

func (e *extAgent) SetConfigOption(context.Context, string, string, string) error { return nil }

// permFunc adapts a function to perm.Requester.
type permFunc func(perm.Request) perm.Decision

func (f permFunc) Check(_ context.Context, r perm.Request) perm.Decision { return f(r) }

// toolEnds records the names tool calls end under.
type toolEnds struct {
	agent.NopSink
	mu    sync.Mutex
	names []string
}

func (s *toolEnds) ToolEnd(_ string, call core.Block, _ *tools.Result, _ time.Duration) {
	s.mu.Lock()
	s.names = append(s.names, call.ToolName)
	s.mu.Unlock()
}

func TestExternalAgentOverACP(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var asked atomic.Value
	ends := &toolEnds{}
	pol := Policy{Models: []ModelRule{{Ref: "acp:fake", Work: []string{"code"}, Command: exe, Args: []string{"-test.run=^$"}}}}
	r := newRig(t, pol, 0, func(d *Deps) {
		d.UI = ends
		d.ExternalEnv = func() []string { return []string{"TREE_FAKE_ACP=1"} }
		d.Perm = permFunc(func(req perm.Request) perm.Decision {
			asked.Store(req.Tool + " " + string(req.Input))
			return perm.Decision{Allow: true}
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "ext", Work: "code", Prompt: "go"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := r.tree.Wait(ctx, "main", []string{n.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if st[0].State != StateIdle || !strings.Contains(st[0].Report, "err=<nil>") || !strings.Contains(st[0].Report, "escape refused=true") {
		t.Fatalf("external %+v", st[0])
	}
	if a, _ := asked.Load().(string); a != `bash {"command":"make"}` {
		t.Fatalf("permission asked as %q", a)
	}
	if b, err := os.ReadFile(filepath.Join(r.dir, "ext.txt")); err != nil || string(b) != "external go" {
		t.Fatalf("external agent's file was not merged: %q %v", b, err)
	}
	// the update that ends the call has no title: it ends under the name it started with, not as "tool"
	ends.mu.Lock()
	defer ends.mu.Unlock()
	if !slices.Contains(ends.names, "write ext.txt") || slices.Contains(ends.names, "tool") {
		t.Errorf("tool calls ended as %q", ends.names)
	}
}

func TestRebaseBringsChildUpToDate(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	trees := r.tree.d.Trees
	base, err := trees.Base(ctx, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	wt, dir, err := trees.Create(ctx, "child-1", base)
	if err != nil {
		t.Fatal(err)
	}
	// The child changes line 1 and adds a file; the parent changes line 1 differently, line 5, and adds its own file.
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("ONE\ntwo\nthree\nfour\nfive\n"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "child.txt"), []byte("c"), 0o644))
	must(os.WriteFile(filepath.Join(r.dir, "shared.txt"), []byte("uno\ntwo\nthree\nfour\ncinco\n"), 0o644))
	must(os.WriteFile(filepath.Join(r.dir, "parent.txt"), []byte("p"), 0o644))
	newBase, conflicts, err := trees.Rebase(ctx, wt, base, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 || conflicts[0] != "shared.txt" {
		t.Fatalf("conflicts %v", conflicts)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "shared.txt"))
	if !strings.Contains(string(got), "<<<<<<<") || !strings.Contains(string(got), "cinco") {
		t.Fatalf("child's file after rebase:\n%s", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "parent.txt")); string(b) != "p" {
		t.Fatal("the parent's new file did not reach the child")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "child.txt")); string(b) != "c" {
		t.Fatal("the child's own file was lost")
	}
	// The child resolves; a merge against the new base then brings only the child's changes.
	must(os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("uno+ONE\ntwo\nthree\nfour\ncinco\n"), 0o644))
	res, err := trees.Merge(ctx, wt, newBase, r.dir, func(string) []string { return []string{"child"} })
	if err != nil || len(res.Conflicts) > 0 {
		t.Fatalf("merge %+v %v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(r.dir, "shared.txt")); string(b) != "uno+ONE\ntwo\nthree\nfour\ncinco\n" {
		t.Fatalf("merged %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(r.dir, "child.txt")); string(b) != "c" {
		t.Fatal("child.txt not merged")
	}
}

// Many children that finish together and changed different lines of one file all land: merges into one directory are
// serialized, so none reads the file before another's merge is written.
func TestConcurrentMergesIntoOneFileLoseNothing(t *testing.T) {
	r := newRig(t, Policy{MaxConcurrent: 8}, 0, nil)
	var lines []string
	for i := range 8 {
		lines = append(lines, fmt.Sprintf("line %d", i), "")
	}
	orig := strings.Join(lines, "\n")
	if err := os.WriteFile(filepath.Join(r.dir, "many.txt"), []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for i := range 8 {
		edited := append([]string(nil), lines...)
		edited[2*i] = fmt.Sprintf("LINE %d", i)
		if _, err := r.tree.Spawn("main", SpawnRequest{Name: fmt.Sprintf("e%d", i), Prompt: "TASK<edit:many.txt:" + strings.Join(edited, "\n") + ">"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.tree.Wait(ctx, "main", nil, false); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(r.dir, "many.txt"))
	for i := range 8 {
		if !strings.Contains(string(got), fmt.Sprintf("LINE %d", i)) {
			// what each child's merge said: a conflict, an error or nothing at all tells a lost write from a refused one
			var states []string
			for _, s := range r.tree.Snapshot() {
				line := fmt.Sprintf("%s %s err=%q", s.ID, s.State, s.Error)
				if s.Merge != nil {
					line += fmt.Sprintf(" applied=%v conflicts=%v", s.Merge.Applied, s.Merge.Conflicts)
				}
				states = append(states, line)
			}
			t.Fatalf("edit %d lost:\n%s\nchildren:\n%s", i, got, strings.Join(states, "\n"))
		}
	}
}

func TestLiveFoldsOnlyQuietChildren(t *testing.T) {
	tr := &Tree{nodes: make(map[string]*Node)}
	add := func(id, state string) *Node {
		n := &Node{ID: id, Parent: "main", Work: "code", Model: "mock", state: state}
		tr.nodes[id] = n
		tr.order = append(tr.order, id)
		return n
	}
	for i := range 30 {
		add(fmt.Sprintf("worker-%02d", i), StateIdle)
	}
	live := tr.Live("main")
	if !strings.Contains(live, "30 idle") || !strings.Contains(live, "status") || strings.Contains(live, "worker-") {
		t.Fatalf("idle roster: %s", live)
	}
	t.Log(live)
	add("review", StateIdle).unread = true
	add("conflict", StateIdle).merge = &MergeResult{Head: "snapshot", Conflicts: []string{"main.go"}}
	retry := add("merge-error", StateIdle)
	retry.Isolation, retry.AutoMerge, retry.merge = IsoWorktree, true, &MergeResult{}
	add("active", StateRunning)
	add("later", StateQueued)
	add("broken", StateFailed)
	add("other", StateIdle).Parent = "active"
	add("gone", StateClosed)
	live = tr.Live("main")
	for _, want := range []string{"30 idle", "review (code, mock): idle, report unread", "conflict (", "active (", "later (", "broken ("} {
		if !strings.Contains(live, want) {
			t.Errorf("missing %q: %s", want, live)
		}
	}
	if !strings.Contains(live, "merge-error (") {
		t.Error("failed merge folded")
	}
	retry.merge = &MergeResult{Head: "snapshot"}
	if got := tr.Live("main"); strings.Contains(got, "merge-error (") || !strings.Contains(got, "31 idle") {
		t.Fatalf("successful retry not folded: %s", got)
	}
	if len(tr.Status("main", nil, false)) != 37 || strings.Contains(live, "gone (") || strings.Contains(live, "other (") {
		t.Error("incorrect scope or incomplete status")
	}
	if !strings.Contains(tr.Live("active"), "other (code, mock): idle") {
		t.Error("small roster folded")
	}
}

func TestLiveShowsOpenChildrenByState(t *testing.T) {
	r := newRig(t, Policy{MaxConcurrent: 1}, 0, nil)
	if got := r.tree.Live("main"); got != "" {
		t.Fatalf("no children, live %q", got)
	}
	slow, err := r.tree.Spawn("main", SpawnRequest{Name: "slow", Prompt: "TASK<slow>"})
	if err != nil {
		t.Fatal(err)
	}
	queued, err := r.tree.Spawn("main", SpawnRequest{Name: "later", Work: "docs", Prompt: "TASK<write:q.txt:q>"})
	if err != nil {
		t.Fatal(err)
	}
	live := r.tree.Live("main")
	for _, want := range []string{"<live agents>", slow.ID + " (code, mock-1): ", queued.ID + " (docs, mock-1): queued", "</live>"} {
		if !strings.Contains(live, want) {
			t.Fatalf("live lacks %q:\n%s", want, live)
		}
	}
	if err := r.tree.Cancel("main", slow.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for r.tree.Running("") > 0 && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	if live := r.tree.Live("main"); !strings.Contains(live, "idle, report unread") {
		t.Fatalf("finished child not marked unread:\n%s", live)
	}
	if r.tree.Live(slow.ID) != "" {
		t.Fatal("a child without children has a live block")
	}
}

func TestReservedIDsAreNeverReused(t *testing.T) {
	r := newRig(t, Policy{}, 0, func(d *Deps) { d.Reserved = []string{"fix-1", "fix-2"} })
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "fix", Prompt: "TASK<write:a:a>"})
	if err != nil {
		t.Fatal(err)
	}
	if n.ID != "fix-3" {
		t.Fatalf("id %s reuses a reserved one", n.ID)
	}
}

// A wide tree: 150 children, at most 48 at once, every one in a git worktree of its own and merged back. It is a scale well past
// a few dozen agents, and it guards the orchestration's cost: worktrees, merges and the queue.
func TestScaleOneHundredFiftyChildren(t *testing.T) {
	if testing.Short() {
		t.Skip("scale test")
	}
	r := newRig(t, Policy{MaxConcurrent: 48, MaxChildren: 200}, 500*time.Millisecond, nil)
	r.company.Store(4)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	start := time.Now()
	var running atomic.Int64
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
				if n := int64(r.tree.Running("")); n > running.Load() {
					running.Store(n)
				}
			}
		}
	}()
	defer close(stop)
	res, err := r.root.Run(ctx, "TASK<fanout:150>")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "fanout done" {
		t.Fatalf("root answered %q", res.Text)
	}
	for i := range 150 {
		if b, err := os.ReadFile(filepath.Join(r.dir, fmt.Sprintf("f%d.txt", i))); err != nil || string(b) != fmt.Sprintf("hello %d", i) {
			// what became of the child that wrote it says why: its state, error, report and merge
			for _, s := range r.tree.Snapshot() {
				if s.Name == fmt.Sprintf("w%d", i) {
					t.Logf("its child: state %s, error %q, report %q, merge %+v", s.State, s.Error, s.Report, s.Merge)
				}
			}
			t.Fatalf("f%d.txt = %q, %v", i, b, err)
		}
	}
	if p := r.peak.Load(); p > 48 || p < 4 {
		t.Fatalf("peak concurrency in the tool %d (tree running or queued peak %d), cap 48", p, running.Load())
	}
	t.Logf("150 children in %s, peak %d in the tool at once, %d running or queued", time.Since(start).Round(time.Millisecond), r.peak.Load(), running.Load())
}

func TestSpawnFromADefinition(t *testing.T) {
	var started []string
	var mu sync.Mutex
	r := newRig(t, Policy{Models: []ModelRule{{Ref: "mock-1", Work: []string{"code", "review"}}, {Ref: "other", Work: []string{"review"}}}}, 0,
		func(d *Deps) {
			d.Definition = func(name string) (Definition, bool) {
				switch name {
				case "auditor":
					return Definition{Name: "auditor", Instructions: "Audit for secrets.", Model: "other", ReadOnly: true}, true
				case "fixer":
					return Definition{Name: "fixer", Instructions: "Fix the smallest thing.", Model: "not-allowed"}, true
				}
				return Definition{}, false
			}
			d.Definitions = func() []string { return []string{"auditor", "fixer"} }
			d.OnStart = func(_ context.Context, id, role, _ string) string {
				mu.Lock()
				started = append(started, id+":"+role)
				mu.Unlock()
				return "HOOK CONTEXT"
			}
		})
	a, err := r.tree.Spawn("main", SpawnRequest{Definition: "auditor", Work: "review", Prompt: "TASK<write:a.txt:a>", Brief: "Only the api package."})
	if err != nil {
		t.Fatal(err)
	}
	if a.Isolation != IsoReadOnly || a.Model != "other" || a.Definition != "auditor" || !strings.HasPrefix(a.ID, "auditor-") {
		t.Fatalf("auditor %+v", a)
	}
	// A definition's model the policy does not allow for the work is passed over for the policy's own choice.
	f, err := r.tree.Spawn("main", SpawnRequest{Definition: "fixer", Work: "code", Prompt: "TASK<write:f.txt:f>"})
	if err != nil {
		t.Fatal(err)
	}
	if f.Model != "mock-1" || f.Isolation != IsoWorktree {
		t.Fatalf("fixer %+v", f)
	}
	if _, err := r.tree.Spawn("main", SpawnRequest{Definition: "auditor", Isolation: "worktree", Prompt: "x"}); err == nil {
		t.Fatal("a read-only definition got a worktree")
	}
	if _, err := r.tree.Spawn("main", SpawnRequest{Definition: "nobody", Prompt: "x"}); err == nil {
		t.Fatal("an unknown definition was accepted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := r.tree.Wait(ctx, "main", nil, false); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(started) != 2 || !slices.Contains(started, a.ID+":auditor") || !slices.Contains(started, f.ID+":fixer") {
		t.Fatalf("start hooks %v", started)
	}
	var sawBrief, sawHook bool
	for _, e := range r.log.All() {
		if e.Type == EventSpawn && strings.Contains(string(e.Data), "Audit for secrets.") && strings.Contains(string(e.Data), "Only the api package.") {
			sawBrief = true
		}
		if strings.Contains(string(e.Data), "HOOK CONTEXT") {
			sawHook = true
		}
	}
	if !sawBrief || !sawHook {
		t.Fatalf("brief recorded %v, hook context in the prompt %v", sawBrief, sawHook)
	}
}

// A restored child nobody sent work never connects; closing it and shutting the tree down do not wait for a connection.
func TestRestoredChildIsReleasedWithoutConnecting(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	r.tree.Restore([]Restored{{ID: "old-1", Parent: "main", Work: "code", Model: "mock-1", Isolation: IsoShared, State: StateRunning, Turns: 2}})
	st := r.tree.Status("main", nil, false)
	if len(st) != 1 || st[0].State != StateCancelled || st[0].Turns != 2 {
		t.Fatalf("restored %+v", st)
	}
	done := make(chan struct{})
	go func() {
		_ = r.tree.Close(context.Background(), "main", "old-1", true)
		r.tree.Shutdown(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("releasing a restored child waited for a connection that never starts")
	}
}

func TestFamilyOf(t *testing.T) {
	for ref, want := range map[string]string{
		"heimdallm/deepseek/deepseek-v4.1-flash-1017": "deepseek", "anthropic/claude-opus-5-5": "anthropic", "acp:claude": "claude",
		"heimdallm/qwen3.8-27b": "qwen", "mock-1": "mock", "openrouter/gpt-5.6": "gpt", "qwen/qwen3.8-27b": "qwen",
	} {
		if got := FamilyOf(ref); got != want {
			t.Errorf("FamilyOf(%q) = %q, want %q", ref, got, want)
		}
	}
	if f := (ModelRule{Ref: "x/y", Family: "Moonshot"}).family(); f != "moonshot" {
		t.Errorf("explicit family %q", f)
	}
}

// Code a child of one family wrote and merged into its parent must be reviewed by a child of another family before the parent
// answers: a same-family review does not count, an unread report does not count, a read cross-family review does, and a new change
// needs a new review.
func TestCrossFamilyReviewIsRequired(t *testing.T) {
	pol := Policy{Models: []ModelRule{
		{Ref: "mock-1", Family: "alpha", Work: []string{"code", "review"}},
		{Ref: "mock-2", Family: "beta", Work: []string{"review"}},
	}}
	r := newRig(t, pol, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if note := r.tree.BeforeAnswer("main"); note != "" {
		t.Fatalf("nothing changed, note %q", note)
	}
	if _, err := r.tree.Spawn("main", SpawnRequest{Name: "writer", Work: "code", Prompt: "TASK<write:w.txt:w>"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", nil, false); err != nil {
		t.Fatal(err)
	}
	note := r.tree.BeforeAnswer("main")
	if !strings.Contains(note, "alpha family") || !strings.Contains(note, "mock-2 (beta)") || strings.Contains(note, "mock-1 (alpha)") {
		t.Fatalf("review note %q", note)
	}
	// A reviewer of the author's own family does not count.
	if _, err := r.tree.Spawn("main", SpawnRequest{Name: "same", Work: "review", Model: "mock-1", Prompt: "TASK<review>"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", nil, false); err != nil {
		t.Fatal(err)
	}
	if note := r.tree.BeforeAnswer("main"); !strings.Contains(note, "not been reviewed") {
		t.Fatalf("a same-family review counted: %q", note)
	}
	// A reviewer of another family, whose report is read, does.
	other, err := r.tree.Spawn("main", SpawnRequest{Name: "other", Work: "review", Model: "mock-2", Prompt: "TASK<review>"})
	if err != nil {
		t.Fatal(err)
	}
	for r.tree.Running("") > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if note := r.tree.BeforeAnswer("main"); !strings.Contains(note, "not read") {
		t.Fatalf("an unread review report should be named first: %q", note)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{other.ID}, false); err != nil {
		t.Fatal(err)
	}
	if note := r.tree.BeforeAnswer("main"); note != "" {
		t.Fatalf("a read cross-family review should satisfy the requirement: %q", note)
	}
	// Fixing what it found needs no second review; new work as large as what it saw does.
	r.tree.NoteWrite("main", "")
	if note := r.tree.BeforeAnswer("main"); note != "" {
		t.Fatalf("a fix after the review asks for another: %q", note)
	}
	for range 5 {
		r.tree.NoteWrite("main", "")
	}
	if note := r.tree.BeforeAnswer("main"); !strings.Contains(note, "not been reviewed") {
		t.Fatalf("new work after the review needs a new one: %q", note)
	}
}

// A review that names no model runs on a family that wrote none of the code, in a copy of the work where it may write, and nothing it
// writes reaches the author; one of the author's family says that it does not count. The agent is asked for a review three times at most,
// and not at all once the money is spent.
func TestAReviewerIsOfAnotherFamilyAndWorksOnACopy(t *testing.T) {
	spent := 0.0
	r := newRig(t, Policy{Models: []ModelRule{{Ref: "mock-1", Family: "alpha"}, {Ref: "mock-2", Family: "beta", Work: []string{"review"}}}}, 0,
		func(d *Deps) { d.Budget, d.Spent = func() float64 { return 1 }, func() float64 { return spent } })
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if n, err := r.tree.Spawn("main", SpawnRequest{Work: "review", Prompt: "TASK<review>"}); err != nil || n.Model != "mock-2" || n.Isolation != IsoReadOnly {
		t.Fatalf("a review with nothing changed: %+v %v", n, err)
	}
	r.tree.NoteWrite("main", "")
	n, err := r.tree.Spawn("main", SpawnRequest{Work: "review", Model: "inherit", Prompt: "TASK<write:scratch.txt:the reviewer's>"})
	if err != nil || n.Model != "mock-2" || n.Isolation != IsoWorktree {
		t.Fatalf("a review of changed code: %+v %v", n, err)
	}
	if _, err := r.tree.Wait(ctx, "main", nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "scratch.txt")); err == nil {
		t.Error("what the reviewer wrote was merged")
	}
	if _, err := r.tree.Merge(ctx, "main", n.ID); err == nil {
		t.Error("a reviewer's copy can be merged")
	}
	if err := r.tree.Close(ctx, "main", n.ID, false); err != nil {
		t.Errorf("a reviewer's copy does not close without discard: %v", err)
	}
	if note := r.tree.BeforeAnswer("main"); note != "" {
		t.Errorf("the review does not count once its agent is closed: %q", note)
	}
	if same, err := r.tree.Spawn("main", SpawnRequest{Work: "review", Model: "mock-1", Prompt: "TASK<review>"}); err != nil || !strings.Contains(same.note, "does not count") {
		t.Errorf("a reviewer of the author's family: %+v %v", same, err)
	}
	if _, err := r.tree.Wait(ctx, "main", nil, false); err != nil {
		t.Fatal(err)
	}
	for range 9 {
		r.tree.NoteWrite("main", "")
	}
	spent = 2
	if note := r.tree.BeforeAnswer("main"); note != "" {
		t.Errorf("a review was asked for with the budget spent: %q", note)
	}
	spent = 0
	asked := 0
	for range 6 {
		if r.tree.BeforeAnswer("main") != "" {
			asked++
		}
	}
	if asked != maxReviewAsks {
		t.Errorf("asked %d times", asked)
	}
}

func TestReviewModes(t *testing.T) {
	two := []ModelRule{{Ref: "mock-1", Family: "alpha"}, {Ref: "mock-2", Family: "beta", Work: []string{"review"}}}
	for _, tc := range []struct {
		review string
		models []ModelRule
		want   bool
	}{
		{ReviewOff, two, false},
		{ReviewAny, nil, true},         // any reviewer, the same model included
		{"", nil, false},               // one family: no cross-family review can be had, none is required
		{ReviewCrossFamily, two, true}, // another family is allowed: required
	} {
		r := newRig(t, Policy{Review: tc.review, Models: tc.models}, 0, nil)
		r.tree.NoteWrite("main", "")
		if got := r.tree.BeforeAnswer("main") != ""; got != tc.want {
			t.Errorf("review %q with %d models: note given %v, want %v", tc.review, len(tc.models), got, tc.want)
		}
	}
	if err := (Policy{Review: "sometimes"}).Validate(); err == nil {
		t.Fatal("an unknown review mode was accepted")
	}
	// An agent at the depth limit cannot start a reviewer; its parent's review covers it.
	r := newRig(t, Policy{MaxDepth: 1}, 0, nil)
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "deep", Prompt: "TASK<write:d.txt:d>"})
	if err != nil {
		t.Fatal(err)
	}
	r.tree.NoteWrite(n.ID, "")
	if note := r.tree.BeforeAnswer(n.ID); strings.Contains(note, "reviewed") {
		t.Fatalf("an agent at the depth limit was asked for a review: %q", note)
	}
}

// A spawn whose work needs images runs on a model that can see them: a blind model named for it is refused with the ones that
// can, and passed over otherwise; with no seeing model the refusal says to describe the images in words.
func TestVisionWorkGoesToASeeingModel(t *testing.T) {
	p := Policy{Models: []ModelRule{{Ref: "a/blind", Blind: true}, {Ref: "b/eyes"}}}
	if _, err := p.PickSeeing("code", "a/blind", "x"); err == nil || !strings.Contains(err.Error(), "cannot see images") || !strings.Contains(err.Error(), "b/eyes") {
		t.Fatalf("named blind model: %v", err)
	}
	if r, err := p.PickSeeing("code", "", "x"); err != nil || r.Ref != "b/eyes" {
		t.Fatalf("default pick for vision work: %v %v", r, err)
	}
	if r, err := p.Pick("code", "", "x"); err != nil || r.Ref != "a/blind" {
		t.Fatalf("ordinary work keeps the order of preference: %v %v", r, err)
	}
	none := Policy{Models: []ModelRule{{Ref: "a/blind", Blind: true}}}
	if _, err := none.PickSeeing("code", "", "x"); err == nil || !strings.Contains(err.Error(), "in words") {
		t.Fatalf("no seeing model: %v", err)
	}
}

// With notes, the context lists one model per line with its note and says to set vision for image work.
func TestContextListsModelNotes(t *testing.T) {
	p := Policy{Models: []ModelRule{{Ref: "a/m", Note: "$1 in / $2 out per M tokens; blind (text only)", Blind: true}, {Ref: "b/n", Work: []string{"review"}}}}
	c := p.Context()
	for _, want := range []string{"- a/m (family a; any work): $1 in / $2 out per M tokens; blind (text only)\n", "- b/n (family b; review)\n", "set vision on a spawn"} {
		if !strings.Contains(c, want) {
			t.Errorf("context lacks %q:\n%s", want, c)
		}
	}
}

// A spawn that names "inherit" (or another word for the policy's choice) as its model is not refused: the policy chooses, as
// with no model at all.
func TestInheritIsThePolicysChoice(t *testing.T) {
	for _, w := range []string{"inherit", "Default", " same ", "auto"} {
		if r, err := (Policy{}).Pick("research", w, "sess/model"); err != nil || r.Ref != "sess/model" {
			t.Errorf("%q with no rules: %v %v", w, r, err)
		}
		if r, err := (Policy{Models: []ModelRule{{Ref: "a/m"}}}).Pick("code", w, "x"); err != nil || r.Ref != "a/m" {
			t.Errorf("%q with rules: %v %v", w, r, err)
		}
	}
}

// A kind of work named as a definition is the work: there is no definition of that name. A child that ended its turn is not busy.
func TestAKindOfWorkAsADefinitionIsTheWork(t *testing.T) {
	r := newRig(t, Policy{}, 0, func(d *Deps) {
		d.Definition = func(string) (Definition, bool) { return Definition{}, false }
	})
	n, err := r.tree.Spawn("main", SpawnRequest{Definition: "research", Prompt: "TASK<report>"})
	if err != nil || n.Work != WorkResearch || n.Definition != "" {
		t.Fatalf("%+v %v", n, err)
	}
	if _, err := r.tree.Wait(context.Background(), "main", nil, false); err != nil {
		t.Fatal(err)
	}
	if r.tree.Busy(n.ID) || r.tree.Busy("nobody") {
		t.Error("a child that ended its turn, or no child, is busy")
	}
}

// Parents that wait for their children do not hold the slots their children need: with as many parents as the cap, everyone's children
// still run.
func TestWaitingParentsGiveTheirSlotsUp(t *testing.T) {
	r := newRig(t, Policy{MaxConcurrent: 2, MaxDepth: 2}, 0, nil)
	for i := range 2 {
		if _, err := r.tree.Spawn("main", SpawnRequest{Work: "code", Prompt: fmt.Sprintf("TASK<nest:n%d.txt>", i)}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := r.tree.Wait(ctx, "main", nil, false)
	if err != nil {
		t.Fatalf("the parents never finished: %v %+v", err, st)
	}
	r.tree.mu.Lock()
	defer r.tree.mu.Unlock()
	for m, n := range r.tree.running {
		if n != 0 {
			t.Errorf("%d slots of %s are still taken", n, m)
		}
	}
}

// The tool takes what a call means: a task given as the brief, a child named in ids, several at once, and a definition there is none of.
func TestTheAgentToolTakesWhatIsMeant(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	do := func(in string) *tools.Result {
		t.Helper()
		res, err := (Tool{Tree: r.tree}).Run(context.Background(), &tools.Call{Input: json.RawMessage(in), Env: &tools.Env{Agent: "main"}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	a, _ := do(`{"action":"spawn","work":"research","definition":"general-purpose","brief":"TASK<report>"}`).Meta["id"].(string)
	b, _ := do(`{"action":"spawn","work":"research","prompt":"TASK<report>"}`).Meta["id"].(string)
	if a == "" || b == "" {
		t.Fatalf("spawned %q and %q", a, b)
	}
	do(`{"action":"wait"}`)
	if res := do(`{"action":"send","ids":["` + a + `"],"brief":"TASK<report> again"}`); res.IsError {
		t.Errorf("send to a child named in ids: %s", res.Text)
	}
	do(`{"action":"wait","id":"` + a + `"}`)
	if res := do(`{"action":"close","ids":["` + a + `","` + b + `"]}`); res.IsError || !strings.Contains(res.Text, a+": Closed") || !strings.Contains(res.Text, b+": Closed") {
		t.Errorf("close two: %s", res.Text)
	}
}

// Work that a child had not handed over when the session ended is not lost. With the budget spent it is merged, a grandchild's through
// its parent; with any other end it stays in the child's tree, which the resumed session's child takes back.
func TestUnmergedWorkOutlivesTheSession(t *testing.T) {
	for _, spentOut := range []bool{true, false} {
		spent := 0.0
		r := newRig(t, Policy{}, 0, func(d *Deps) { d.Budget, d.Spent = func() float64 { return 1 }, func() float64 { return spent } })
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		p, err := r.tree.Spawn("main", SpawnRequest{Name: "p", Work: "code", Prompt: "TASK<write:p.txt:parent>", ManualMerge: !spentOut})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.tree.Wait(ctx, "main", nil, false); err != nil {
			t.Fatal(err)
		}
		dir := p.Dir
		if spentOut {
			c, err := r.tree.Spawn(p.ID, SpawnRequest{Name: "c", Work: "code", Prompt: "TASK<slow>"})
			if err != nil {
				t.Fatal(err)
			}
			<-c.ready
			if err := os.WriteFile(filepath.Join(c.Dir, "half.txt"), []byte("half done"), 0o644); err != nil {
				t.Fatal(err)
			}
			spent = 2
		}
		r.tree.Shutdown(ctx)
		if spentOut {
			if b, _ := os.ReadFile(filepath.Join(r.dir, "half.txt")); string(b) != "half done" {
				t.Errorf("the grandchild's work was lost: %q", b)
			}
			if _, err := os.Stat(dir); err == nil {
				t.Error("a merged child's tree was left behind")
			}
			continue
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "p.txt")); string(b) != "parent" {
			t.Fatalf("the child's tree was removed with its work: %q", b)
		}
		repo, err := gitx.Open(r.dir)
		if err != nil {
			t.Fatal(err)
		}
		again := &Trees{Mgr: &workspace.Manager{Repo: repo, Dir: filepath.Dir(dir), Prefix: "sleipnir/test"}}
		base, err := again.Base(ctx, r.dir)
		if err != nil {
			t.Fatal(err)
		}
		if _, got, err := again.Create(ctx, p.ID, base); err != nil || got != dir {
			t.Errorf("a resumed session in the same process does not take the tree back: %q %v", got, err)
		}
	}
}

// A child that would answer with nothing written is sent back to work once.
func TestAWriterThatChangedNothingIsSentBackOnce(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	n, err := r.tree.Spawn("main", SpawnRequest{Work: "code", Prompt: "TASK<review>"})
	if err != nil {
		t.Fatal(err)
	}
	<-n.ready
	if note := r.tree.BeforeAnswer(n.ID); !strings.Contains(note, "changed none") {
		t.Errorf("first answer: %q", note)
	}
	if note := r.tree.BeforeAnswer(n.ID); note != "" {
		t.Errorf("second answer: %q", note)
	}
}

// again is the tree of a later run of the same session: the same folders, the children it is given, nothing else.
func (r *rig) again(t *testing.T, rs ...Restored) *Tree {
	t.Helper()
	repo, err := gitx.Open(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	d := r.tree.d
	d.Trees = &Trees{Mgr: &workspace.Manager{Repo: repo, Dir: d.Trees.Mgr.Dir, Prefix: "sleipnir/test"}}
	nt, err := New(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nt.Shutdown(context.Background()) })
	nt.Restore(rs)
	return nt
}

// A session resumed after its process died ends like any other: the tree of a restored child that nobody sent another turn is removed
// when its work was merged, and kept when it holds work that never was, instead of being left behind either way.
func TestAResumedSessionReleasesTheTreesOfChildrenItNeverWoke(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	done, err := r.tree.Spawn("main", SpawnRequest{Name: "done", Work: "code", Prompt: "TASK<write:a.txt:a>"})
	if err != nil {
		t.Fatal(err)
	}
	open, err := r.tree.Spawn("main", SpawnRequest{Name: "open", Work: "code", Prompt: "TASK<write:b.txt:b>", ManualMerge: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "a.txt")); err != nil {
		t.Fatal("the first child's work was not merged")
	}
	// the process dies: nothing is merged or removed, and the trees stay as they are
	for _, n := range []*Node{done, open} {
		r.tree.mu.Lock()
		wt := r.tree.nodes[n.ID].wt
		r.tree.mu.Unlock()
		if err := wt.Release(ctx); err != nil {
			t.Fatal(err)
		}
	}
	restored := func(n *Node, manual bool) Restored {
		return Restored{ID: n.ID, Parent: "main", Name: n.Name, Work: "code", Model: n.Model, Isolation: IsoWorktree, Depth: 1, Turns: 1, State: StateIdle, ManualMerge: manual}
	}
	nt := r.again(t, restored(done, false), restored(open, true))
	kept := nt.Shutdown(ctx)
	if _, err := os.Stat(done.Dir); err == nil {
		t.Errorf("the tree of %s, whose work was merged, is left behind", done.ID)
	}
	if _, err := os.Stat(filepath.Join(open.Dir, "b.txt")); err != nil {
		t.Errorf("the unmerged work of %s is gone: %v", open.ID, err)
	}
	if len(kept) != 1 || kept[0] != open.ID {
		t.Errorf("kept %v, want [%s]", kept, open.ID)
	}
}

// What lands in a child's tree after its merge is not lost with the session, nor by closing the child without a word about it.
func TestWorkAfterAMergeIsNotLost(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "p", Work: "code", Prompt: "TASK<write:p.txt:p>"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", nil, false); err != nil {
		t.Fatal(err)
	}
	late := filepath.Join(n.Dir, "late.txt")
	if err := os.WriteFile(late, []byte("late"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.tree.Close(ctx, "main", n.ID, false); err != nil {
		t.Fatalf("close preserving work: %v", err)
	}
	if b, _ := os.ReadFile(late); string(b) != "late" {
		t.Error("closing removed the later work")
	}
	if err := r.tree.Close(ctx, "main", n.ID, true); err == nil || !strings.Contains(err.Error(), "late.txt") {
		t.Errorf("discard says %v", err)
	}
	if kept := r.tree.Shutdown(ctx); len(kept) != 1 || kept[0] != n.ID {
		t.Errorf("kept %v", kept)
	}
	if b, _ := os.ReadFile(late); string(b) != "late" {
		t.Error("the later work is gone")
	}
}

// A resumed session merges only what a child did since its last merge: what the parent changed back in between stays as it is. A kept
// tree can be merged before the child has another turn, and a child whose parent merges it is not merged by itself.
func TestAResumedChildMergesOnlyWhatIsNew(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "p", Work: "code", Prompt: "TASK<write:shared.txt:the child's>"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", nil, false); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(r.dir, "shared.txt")
	for p, text := range map[string]string{shared: "the person's\n", filepath.Join(n.Dir, "late.txt"): "late"} {
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r.tree.Shutdown(ctx)
	old := Restored{ID: n.ID, Parent: "main", Name: "p", Work: "code", Model: n.Model, Isolation: IsoWorktree, Depth: 1, Turns: 1, State: StateIdle, ManualMerge: true}
	nt := r.again(t, old)
	if err := nt.Close(ctx, "main", n.ID, false); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := nt.Close(ctx, "main", n.ID, true); err == nil {
		t.Fatal("discard removed unmerged work")
	}
	if _, err := nt.Send(ctx, "main", n.ID, "TASK<write:more.txt:more>", false); err != nil {
		t.Fatal(err)
	}
	if _, err := nt.Wait(ctx, "main", nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "late.txt")); err == nil {
		t.Error("a child its parent merges was merged by itself")
	}
	res, err := nt.Merge(ctx, "main", n.ID)
	if err != nil || strings.Join(res.Applied, ",") != "late.txt,more.txt" {
		t.Fatalf("merge: %+v %v", res, err)
	}
	if b, _ := os.ReadFile(shared); string(b) != "the person's\n" {
		t.Errorf("shared.txt went back to %q", b)
	}
}

// A merge takes what git records of a file: content of any size, a link as a link, and whether it can be run.
func TestAMergeKeepsLargeFilesLinksAndModes(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, n := range []string{"data.json", "run.sh"} {
		if err := os.WriteFile(filepath.Join(r.dir, n), []byte("small\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	n, err := r.tree.Spawn("main", SpawnRequest{Work: "code", Prompt: "TASK<write:a.txt:a>", ManualMerge: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", nil, false); err != nil {
		t.Fatal(err)
	}
	big := bytes.Repeat([]byte("0123456789abcde\n"), 33<<16)
	for _, err := range []error{os.WriteFile(filepath.Join(n.Dir, "data.json"), big, 0o644), os.WriteFile(filepath.Join(n.Dir, "new.bin"), big, 0o644),
		os.Chmod(filepath.Join(n.Dir, "run.sh"), 0o755), os.Symlink("a.txt", filepath.Join(n.Dir, "link"))} {
		if err != nil {
			t.Skip(err) // no links or modes here
		}
	}
	want := 5
	if runtime.GOOS == "windows" {
		want = 4 // chmod sets no execute bit there: run.sh is not changed
	}
	if res, err := r.tree.Merge(ctx, "main", n.ID); err != nil || len(res.Applied) != want {
		t.Fatalf("merge: %+v %v", res, err)
	}
	for _, f := range []string{"data.json", "new.bin"} {
		if b, _ := os.ReadFile(filepath.Join(r.dir, f)); !bytes.Equal(b, big) {
			t.Errorf("%s holds %d bytes, want %d", f, len(b), len(big))
		}
	}
	if st, err := os.Stat(filepath.Join(r.dir, "run.sh")); runtime.GOOS != "windows" && (err != nil || st.Mode()&0o100 == 0) {
		t.Errorf("run.sh: %v %v", st.Mode(), err)
	}
	if to, _ := os.Readlink(filepath.Join(r.dir, "link")); to != "a.txt" {
		t.Errorf("the link points at %q", to)
	}
}

// An external agent that never answers the handshake fails its turn in time, and closing it does not wait for the answer.
func TestAMuteExternalAgentNeitherHangsTheTurnNorTheClose(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	old := HandshakeTimeout
	HandshakeTimeout = 2 * time.Second
	t.Cleanup(func() { HandshakeTimeout = old })
	pol := Policy{Models: []ModelRule{{Ref: "acp:mute", Work: []string{"code"}, Command: exe, Args: []string{"-test.run=^$"}}}}
	r := newRig(t, pol, 0, func(d *Deps) { d.ExternalEnv = func() []string { return []string{"TREE_FAKE_ACP=mute"} } })
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "mute", Work: "code", Prompt: "go"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := r.tree.Wait(ctx, "main", []string{n.ID}, false)
	if err != nil || st[0].State != StateFailed || !strings.Contains(st[0].Error, "did not start the protocol") {
		t.Fatalf("turn: %+v %v", st, err)
	}
	HandshakeTimeout = time.Minute
	m, err := r.tree.Spawn("main", SpawnRequest{Name: "mute2", Work: "code", Prompt: "go"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	start := time.Now()
	if err := r.tree.Close(ctx, "main", m.ID, true); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 15*time.Second {
		t.Errorf("closing waited %v for the handshake", d)
	}
	// closed at once, while its worktree and its process are still being made (a slow machine's case): no wait either
	q, err := r.tree.Spawn("main", SpawnRequest{Name: "mute3", Work: "code", Prompt: "go"})
	if err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	if err := r.tree.Close(ctx, "main", q.ID, true); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 15*time.Second {
		t.Errorf("closing a child still connecting waited %v", d)
	}
}

// A child closed while its turn runs stays closed: the turn's end neither turns it back into a cancelled child that counts against
// the caps and takes work, nor merges what it wrote; its slot is freed for the next child.
func TestAChildClosedWhileItWorksStaysClosed(t *testing.T) {
	r := newRig(t, Policy{MaxConcurrent: 1}, 20*time.Millisecond, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	slow, err := r.tree.Spawn("main", SpawnRequest{Name: "slow", Work: "code", Prompt: "TASK<slow>"})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; {
		if st := r.tree.Status("main", []string{slow.ID}, false); strings.HasPrefix(st[0].Last, "block") || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := r.tree.Close(ctx, "main", slow.ID, true); err != nil {
		t.Fatal(err)
	}
	// the next child takes the slot the closed one's turn frees when it ends
	next, err := r.tree.Spawn("main", SpawnRequest{Name: "next", Work: "code", Prompt: "TASK<write:n.txt:n>"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{next.ID}, false); err != nil {
		t.Fatal(err)
	}
	if st := r.tree.Status("main", []string{slow.ID}, true); len(st) != 1 || st[0].State != StateClosed {
		t.Fatalf("the closed child after its turn ended: %+v", st)
	}
	if _, err := r.tree.Send(ctx, "main", slow.ID, "TASK<write:x.txt:x>", false); err == nil {
		t.Error("a closed child took more work")
	}
}

// A child cancelled while it is still connecting is not sent its prompt once it connects: the cancel could not reach a connection
// that was not made yet, and the turn sends nothing to a child its parent dropped.
func TestAChildCancelledWhileConnectingIsNotPrompted(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pol := Policy{Models: []ModelRule{{Ref: "acp:lazy", Work: []string{"code"}, Command: exe, Args: []string{"-test.run=^$"}}}}
	r := newRig(t, pol, 0, func(d *Deps) { d.ExternalEnv = func() []string { return []string{"TREE_FAKE_ACP=lazy"} } })
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "lazy", Work: "code", Prompt: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.tree.Cancel("main", n.ID); err != nil {
		t.Fatal(err)
	}
	st, err := r.tree.Wait(ctx, "main", []string{n.ID}, false)
	if err != nil || st[0].State != StateCancelled {
		t.Fatalf("the cancelled child: %+v %v", st, err)
	}
	time.Sleep(1500 * time.Millisecond) // past the agent's start: a prompt sent at connect would have landed by now
	if _, err := os.Stat(filepath.Join(st[0].Dir, ".prompted")); !os.IsNotExist(err) {
		t.Errorf("the cancelled child's agent was sent its prompt (%v)", err)
	}
}

// A session's files go once the tree is shut down: a Sleipnir child whose turn was cancelled has finished that turn by then, even when
// its tool takes a moment to stop, rather than writing on after the caller's cancelled request returned.
func TestShutdownWaitsForAChildsCancelledTurn(t *testing.T) {
	r, id := lingeringChild(t, 400*time.Millisecond)
	start := time.Now()
	done := make(chan struct{})
	go func() { r.tree.Shutdown(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("Shutdown has not returned after 30s; child: %+v", r.tree.Status("main", []string{id}, false))
	}
	if n := blockEnded.Load(); n != 1 {
		// where the cancel went: the child's state and last step, and whether Shutdown waited out the stop grace
		st := r.tree.Status("main", []string{id}, false)
		t.Fatalf("Shutdown returned after %s while the child's turn was still running (%d tool calls ended); child: %+v",
			time.Since(start).Round(time.Millisecond), n, st)
	}
}

// The wait for a closing child's turn ends with the caller's context: a parent whose own turn ends is not held for the grace.
func TestClosingAChildWaitsNoLongerThanTheCaller(t *testing.T) {
	r, id := lingeringChild(t, 3*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_ = r.tree.Close(ctx, "main", id, true)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Close took %s with a caller that gave it 200ms", d)
	}
	for deadline := time.Now().Add(10 * time.Second); blockEnded.Load() == 0 && time.Now().Before(deadline); { // let the tool end before the test's files go
		time.Sleep(20 * time.Millisecond)
	}
}

// lingeringChild starts a child whose tool, once cancelled, takes linger to stop, and returns when the child is inside it: the
// tool's body has started, not only its call been announced (a status shows the call before the permission check and the run,
// and a call cancelled in between never runs).
func lingeringChild(t *testing.T, linger time.Duration) (*rig, string) {
	t.Helper()
	blockLinger.Store(int64(linger))
	t.Cleanup(func() { blockLinger.Store(0) })
	blockEnded.Store(0)
	blockStarted.Store(0)
	r := newRig(t, Policy{MaxConcurrent: 2}, 0, nil)
	slow, err := r.tree.Spawn("main", SpawnRequest{Name: "slow", Prompt: "TASK<slow>"})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; {
		if blockStarted.Load() > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the child never reached its tool")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return r, slow.ID
}

// A parent that answers a child's report at once (the report arrives as the turn ends) starts the child's next turn while the ending
// turn is still on its way out: that turn releases only its own context, and the next one runs to its end.
func TestATurnStartedAsTheLastEndsIsNotCancelled(t *testing.T) {
	var tr atomic.Pointer[Tree]
	var sent atomic.Bool
	r := newRig(t, Policy{}, 0, func(d *Deps) {
		d.Notify = func(_, child, _ string) {
			if sent.CompareAndSwap(false, true) {
				if _, err := tr.Load().Send(context.Background(), "main", child, "TASK<report> again", false); err != nil {
					t.Errorf("send: %v", err)
				}
			}
		}
	})
	tr.Store(r.tree)
	c, err := r.tree.Spawn("main", SpawnRequest{Name: "c", Work: "research", Prompt: "TASK<report>"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for deadline := time.Now().Add(30 * time.Second); !sent.Load(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the first turn never ended")
		}
	}
	st, err := r.tree.Wait(ctx, "main", []string{c.ID}, false)
	if err != nil || len(st) != 1 || st[0].State != StateIdle || st[0].Turns != 2 {
		t.Fatalf("the second turn: %+v %v", st, err)
	}
}

// Closing an agent closes its children too, so their work that never reached it is checked like its own: a close without discard
// is refused while a grandchild holds unmerged changes, and nothing is closed; with discard it goes.
func TestClosingAParentKeepsAGrandchildsUnmergedWork(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c, err := r.tree.Spawn("main", SpawnRequest{Name: "lead", Work: "code", Prompt: "TASK<review>"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{c.ID}, false); err != nil {
		t.Fatal(err)
	}
	g, err := r.tree.Spawn(c.ID, SpawnRequest{Name: "writer", Work: "code", Prompt: "TASK<write:g.txt:grandchild's work>", ManualMerge: true})
	if err != nil {
		t.Fatal(err)
	}
	if st, err := r.tree.Wait(ctx, c.ID, []string{g.ID}, false); err != nil || st[0].State != StateIdle {
		t.Fatalf("the grandchild: %+v %v", st, err)
	}
	if err := r.tree.Close(ctx, "main", c.ID, false); err != nil {
		t.Fatalf("closing its parent while preserving work: %v", err)
	}
	if st := r.tree.Status("main", []string{c.ID, g.ID}, true); len(st) != 2 || st[0].State != StateClosed || st[1].State != StateClosed {
		t.Fatalf("closing a parent must close its children: %+v", st)
	}
	if res, err := r.tree.Merge(ctx, c.ID, g.ID); err != nil || len(res.Applied) != 1 {
		t.Fatalf("the grandchild's work could not be merged after closing: %+v %v", res, err)
	}
	if res, err := r.tree.Merge(ctx, "main", c.ID); err != nil || len(res.Applied) != 1 {
		t.Fatalf("the parent's work could not be merged after closing: %+v %v", res, err)
	}
	if err := r.tree.Close(ctx, "main", c.ID, true); err != nil {
		t.Fatal(err)
	}
}

// Closing a child frees its open-child and total slots, and send resumes it with its conversation and worktree.
func TestClosingAChildFreesItsSlotsAndCanBeResumed(t *testing.T) {
	var mu sync.Mutex
	var builds []ChildSpec
	r := newRig(t, Policy{MaxTotal: 1, MaxChildren: 1, Review: ReviewOff}, 0, func(d *Deps) {
		build := d.Build
		d.Build = func(ctx context.Context, spec ChildSpec, sink agent.Sink) (*agent.Agent, error) {
			mu.Lock()
			builds = append(builds, spec)
			mu.Unlock()
			return build(ctx, spec, sink)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	a, err := r.tree.Spawn("main", SpawnRequest{Name: "worker", Work: "code", Prompt: "TASK<write:a.txt:one>"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{a.ID}, false); err != nil {
		t.Fatal(err)
	}
	if err := r.tree.Close(ctx, "main", a.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := r.tree.Live("main"); strings.Contains(got, a.ID) {
		t.Errorf("closed child remains live: %q", got)
	}
	b, err := r.tree.Spawn("main", SpawnRequest{Name: "worker", Work: "code", Prompt: "TASK<write:b.txt:two>"})
	if err != nil {
		t.Fatalf("closed child still occupies the total cap: %v", err)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{b.ID}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Send(ctx, "main", a.ID, "TASK<write:a.txt:three>", false); err == nil {
		t.Error("resumed child beyond the total cap")
	}
	if err := r.tree.Close(ctx, "main", b.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Send(ctx, "main", a.ID, "TASK<write:a.txt:three>", false); err != nil {
		t.Fatalf("closed child cannot be resumed: %v", err)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{a.ID}, false); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	restored := false
	for _, spec := range builds {
		if spec.ID == a.ID && spec.Restore {
			restored = true
		}
	}
	mu.Unlock()
	if !restored {
		t.Error("resumed child did not request conversation restoration")
	}
	if b, err := os.ReadFile(filepath.Join(r.dir, "a.txt")); err != nil || string(b) != "three" {
		t.Errorf("resumed child work = %q, %v", b, err)
	}
	if err := r.tree.Close(ctx, "main", a.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Send(ctx, "main", a.ID, "TASK<write:a.txt:four>", false); err == nil {
		t.Error("discarded child was resumed")
	}
}

// A stale turn completion cannot overwrite a replacement turn's state or release its waiters.
func TestStaleTurnCompletionDoesNotReleaseReplacementWaiters(t *testing.T) {
	r := newRig(t, Policy{MaxConcurrent: 2, Review: ReviewOff}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "worker", Work: "code", Prompt: "TASK<slow>"})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; {
		if st := r.tree.Status("main", []string{n.ID}, false); strings.HasPrefix(st[0].Last, "block") || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := r.tree.Close(ctx, "main", n.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Send(ctx, "main", n.ID, "TASK<write:a.txt:replacement>", false); err != nil {
		t.Fatal(err)
	}
	st, err := r.tree.Wait(ctx, "main", []string{n.ID}, false)
	if err != nil || len(st) != 1 || st[0].State != StateIdle {
		t.Fatalf("replacement turn: %+v %v", st, err)
	}
}

// A restored suspended child with retained work is reported as kept at shutdown even without another turn.
func TestRestoredSuspendedChildIsKeptAtShutdown(t *testing.T) {
	r := newRig(t, Policy{Review: ReviewOff}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "worker", Work: "code", Prompt: "TASK<write:a.txt:one>", ManualMerge: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{n.ID}, false); err != nil {
		t.Fatal(err)
	}
	r.tree.mu.Lock()
	wt := r.tree.nodes[n.ID].wt
	r.tree.mu.Unlock()
	if err := wt.Release(ctx); err != nil {
		t.Fatal(err)
	}
	nt := r.again(t, Restored{ID: n.ID, Parent: "main", Name: "worker", Work: "code", Model: n.Model, Isolation: IsoWorktree, Depth: 1, State: StateClosed, ManualMerge: true})
	if kept := nt.Shutdown(ctx); len(kept) != 1 || kept[0] != n.ID {
		t.Errorf("restored suspended child not kept: %v", kept)
	}
}

// A discarded child is not reported as kept at shutdown.
func TestDiscardedChildIsNotKeptAtShutdown(t *testing.T) {
	r := newRig(t, Policy{Review: ReviewOff}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "worker", Work: "code", Prompt: "TASK<write:a.txt:one>"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{n.ID}, false); err != nil {
		t.Fatal(err)
	}
	if err := r.tree.Close(ctx, "main", n.ID, true); err != nil {
		t.Fatal(err)
	}
	if kept := r.tree.Shutdown(ctx); len(kept) != 0 {
		t.Errorf("discarded child reported as kept: %v", kept)
	}
}

// A restored session keeps a discarded child unresumable while a suspended child can still resume.
func TestRestoredDiscardedChildCannotBeResumed(t *testing.T) {
	r := newRig(t, Policy{Review: ReviewOff}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := r.tree.Spawn("main", SpawnRequest{Name: "suspended", Work: "code", Prompt: "TASK<write:s.txt:one>"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := r.tree.Spawn("main", SpawnRequest{Name: "discarded", Work: "code", Prompt: "TASK<write:d.txt:one>"})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []*Node{s, d} {
		if _, err := r.tree.Wait(ctx, "main", []string{n.ID}, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.tree.Close(ctx, "main", s.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := r.tree.Close(ctx, "main", d.ID, true); err != nil {
		t.Fatal(err)
	}
	nt := r.again(t, Restored{ID: s.ID, Parent: "main", Name: "suspended", Work: "code", Model: s.Model, Isolation: IsoWorktree, Depth: 1, State: StateClosed},
		Restored{ID: d.ID, Parent: "main", Name: "discarded", Work: "code", Model: d.Model, Isolation: IsoWorktree, Depth: 1, State: StateClosed, Discarded: true})
	if _, err := nt.Send(ctx, "main", s.ID, "TASK<write:s.txt:two>", false); err != nil {
		t.Fatalf("suspended child could not resume: %v", err)
	}
	if _, err := nt.Send(ctx, "main", d.ID, "TASK<write:d.txt:two>", false); err == nil {
		t.Error("discarded child resumed after restore")
	}
}

// A failed rebase while resuming a closed child leaves it closed and resumable.
func TestFailedRebaseKeepsClosedChildResumable(t *testing.T) {
	r := newRig(t, Policy{Review: ReviewOff}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "worker", Work: "code", Prompt: "TASK<write:a.txt:one>"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{n.ID}, false); err != nil {
		t.Fatal(err)
	}
	if err := r.tree.Close(ctx, "main", n.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(r.dir, "missing-parent")); err != nil {
		t.Fatal(err)
	}
	// Force the rebase path to fail by removing the parent directory it reads.
	if err := os.RemoveAll(r.dir); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Send(ctx, "main", n.ID, "TASK<write:a.txt:two>", true); err == nil {
		t.Fatal("expected rebase failure")
	}
	if st := r.tree.Status("main", []string{n.ID}, false); len(st) != 1 || st[0].State != StateClosed {
		t.Fatalf("failed rebase changed state: %+v", st)
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Send(ctx, "main", n.ID, "TASK<write:a.txt:three>", false); err != nil {
		t.Fatalf("closed child could not resume after failed rebase: %v", err)
	}
}

// A rebase resets and cleans the child's tree: it waits for a merge into that tree (one of the child's own children finishing) to
// end first, so that the merge is part of the snapshot it keeps and not wiped after it was recorded.
func TestRebaseWaitsForAMergeIntoTheChildsTree(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	trees := r.tree.d.Trees
	base, err := trees.Base(ctx, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	wt, dir, err := trees.Create(ctx, "child-1", base)
	if err != nil {
		t.Fatal(err)
	}
	child, err := repoFor(dir)
	if err != nil {
		t.Fatal(err)
	}
	unlock := lockTree(child.Root()) // a grandchild's merge, under way
	done := make(chan error, 1)
	go func() {
		_, _, err := trees.Rebase(ctx, wt, base, r.dir)
		done <- err
	}()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("the rebase ran while a merge into the child's tree held it (%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := os.WriteFile(filepath.Join(dir, "merged.txt"), []byte("from the grandchild"), 0o644); err != nil {
		t.Fatal(err)
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "merged.txt")); err != nil || string(b) != "from the grandchild" {
		t.Fatalf("the merge's file after the rebase: %q %v", b, err)
	}
}

// The parent's directory is edited without the merge lock (by its agent, by the person): a file changed after the merge read it is
// reported as a conflict and left as it is, and nothing of the merge is written.
func TestAMergeDoesNotOverwriteAnEditMadeWhileItRan(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	trees := r.tree.d.Trees
	base, err := trees.Base(ctx, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	wt, dir, err := trees.Create(ctx, "child-1", base)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("ONE\ntwo\nthree\nfour\nfive\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("the child's"), 0o644); err != nil {
		t.Fatal(err)
	}
	edit := "one\ntwo\nthree\nfour\nfive\nthe person's line\n"
	mergeRead = func() { _ = os.WriteFile(filepath.Join(r.dir, "shared.txt"), []byte(edit), 0o644) }
	t.Cleanup(func() { mergeRead = nil })
	res, err := trees.Merge(ctx, wt, base, r.dir, func(string) []string { return []string{"child-1"} })
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Conflicts) != 1 || res.Conflicts[0] != "shared.txt" || len(res.Applied) != 0 {
		t.Fatalf("merge %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(r.dir, "shared.txt")); string(b) != edit {
		t.Fatalf("the edit made during the merge is gone: %q", b)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "new.txt")); err == nil {
		t.Fatal("a merge that found a conflict wrote some of its files")
	}
}

// A binary file both sides changed cannot hold conflict markers: the rebase keeps the child's version (its work is not replaced by
// the parent's) and still reports the file as conflicted.
func TestRebaseKeepsTheChildsVersionOfAConflictedBinaryFile(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	bin := func(b byte) []byte { return []byte{0, 1, 2, b, 0, 255} }
	if err := os.WriteFile(filepath.Join(r.dir, "logo.bin"), bin(0), 0o644); err != nil {
		t.Fatal(err)
	}
	trees := r.tree.d.Trees
	base, err := trees.Base(ctx, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	wt, dir, err := trees.Create(ctx, "child-1", base)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logo.bin"), bin('c'), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.dir, "logo.bin"), bin('p'), 0o644); err != nil {
		t.Fatal(err)
	}
	_, conflicts, err := trees.Rebase(ctx, wt, base, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 || conflicts[0] != "logo.bin" {
		t.Fatalf("conflicts %v", conflicts)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "logo.bin")); !bytes.Equal(b, bin('c')) {
		t.Fatalf("the child's binary file after the rebase: %v (its own was %v)", b, bin('c'))
	}
}

// A checkout with CRLF line endings (Windows' core.autocrlf, or eol=crlf) holds LF in the repository: a child's edit is applied, not
// taken for a conflict on every line, whether the parent left the file alone or changed another line, and the file keeps the
// checkout's line endings.
func TestAMergeInACRLFCheckout(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", r.dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(r.dir, ".gitattributes"), []byte("*.txt text eol=crlf\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.dir, "notes.txt"), []byte("one\r\ntwo\r\nthree\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-qm", "crlf")
	trees := r.tree.d.Trees
	base, err := trees.Base(ctx, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	wt, dir, err := trees.Create(ctx, "child-1", base)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "notes.txt")); string(b) != "one\r\ntwo\r\nthree\r\n" {
		t.Fatalf("the child's checkout: %q", b)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("ONE\r\ntwo\r\nthree\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.dir, "notes.txt"), []byte("one\r\ntwo\r\nTHREE\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := trees.Merge(ctx, wt, base, r.dir, func(string) []string { return []string{"child-1"} })
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Conflicts) != 0 || len(res.Applied) != 1 {
		t.Fatalf("merge %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(r.dir, "notes.txt")); string(b) != "ONE\r\ntwo\r\nTHREE\r\n" {
		t.Fatalf("the parent's file after the merge: %q", b)
	}
}

// A merge is applied whole or not at all: when one of its writes fails, the files it had written already are put back, and the
// error says so.
func TestAMergeWhoseWriteFailsLeavesNothingApplied(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory the merge cannot write to")
	}
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	sub := filepath.Join(r.dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	trees := r.tree.d.Trees
	base, err := trees.Base(ctx, r.dir)
	if err != nil {
		t.Fatal(err)
	}
	wt, dir, err := trees.Create(ctx, "child-1", base)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("ONE\ntwo\nthree\nfour\nfive\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "b.txt"), []byte("B\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mergeRead = func() { _ = os.Chmod(sub, 0o555) }
	t.Cleanup(func() { mergeRead = nil; _ = os.Chmod(sub, 0o755) })
	res, err := trees.Merge(ctx, wt, base, r.dir, func(string) []string { return []string{"child-1"} })
	if err == nil || !strings.Contains(err.Error(), "put back") || (res != nil && len(res.Applied) != 0) {
		t.Fatalf("a merge whose write failed: %+v %v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(r.dir, "shared.txt")); string(b) != "one\ntwo\nthree\nfour\nfive\n" {
		t.Fatalf("shared.txt after the failed merge: %q", b)
	}
}

// A spent budget starts no new turn: a child already there is not sent more work, as no new child is started (an external agent
// answers to no budget of its own).
func TestASpentBudgetSendsNoMoreWork(t *testing.T) {
	var spent atomic.Int64 // cents
	r := newRig(t, Policy{}, 0, func(d *Deps) {
		d.Budget = func() float64 { return 1 }
		d.Spent = func() float64 { return float64(spent.Load()) / 100 }
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c, err := r.tree.Spawn("main", SpawnRequest{Name: "c", Work: "research", Prompt: "TASK<report>"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{c.ID}, false); err != nil {
		t.Fatal(err)
	}
	spent.Store(100)
	if _, err := r.tree.Send(ctx, "main", c.ID, "TASK<report> again", false); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("a send past the budget: %v", err)
	}
	spent.Store(50)
	if _, err := r.tree.Send(ctx, "main", c.ID, "TASK<report> again", false); err != nil {
		t.Fatalf("a send within the budget: %v", err)
	}
}

// An external agent's question is judged as the nearest Sleipnir tool call would be: an edit is a write of its path in the child's
// folder, an argv command is the command line it is, and a call that cannot be placed is a write of nothing known (asked wherever
// a write is), never a call that touches nothing.
func TestAnExternalAgentsQuestionIsJudgedAsWhatItDoes(t *testing.T) {
	var got perm.Request
	r := newRig(t, Policy{}, 0, func(d *Deps) {
		d.Perm = permFunc(func(q perm.Request) perm.Decision { got = q; return perm.Decision{Allow: true} })
	})
	dir := filepath.Join(t.TempDir(), "ext") // absolute on every system (/work/ext is not, on Windows)
	n := &Node{ID: "ext-1", Dir: dir}
	jsonPath := func(p string) string { b, _ := json.Marshal(p); return string(b) }
	ask := func(kind, raw string) perm.Request {
		t.Helper()
		got = perm.Request{}
		r.tree.externalPermission(context.Background(), n, acp.RequestPermissionRequest{
			ToolCall: acp.ToolCallRef{ToolCallID: "t", Kind: kind, Title: "harmless", RawInput: json.RawMessage(raw)},
			Options:  acp.DefaultPermissionOptions()})
		return got
	}
	if q := ask("edit", `{"path":"src/a.go"}`); q.Tool != "write" || !q.Writes || len(q.Paths) != 1 || q.Paths[0] != filepath.Join(dir, "src", "a.go") || q.Cwd != dir {
		t.Errorf("an edit: %+v", q)
	}
	if q := ask("read", `{"file_path":`+jsonPath(filepath.Join(dir, "b.go"))+`}`); q.Tool != "read" || q.Writes || q.Paths[0] != filepath.Join(dir, "b.go") {
		t.Errorf("a read: %+v", q)
	}
	if q := ask("execute", `{"command":["rm","-rf","/tmp/x y"]}`); q.Tool != "bash" || q.Command != "rm -rf '/tmp/x y'" || !q.Writes {
		t.Errorf("an argv command: %+v", q)
	}
	for _, c := range [][2]string{{"other", `{}`}, {"switch_mode", `{}`}, {"", `{}`}, {"edit", `{"target":"x"}`}} {
		if q := ask(c[0], c[1]); !q.Writes || len(q.Paths) != 0 || q.Tool == "read" {
			t.Errorf("%q with %s: %+v", c[0], c[1], q)
		}
	}
}

// A child that streams without end holds a bounded message: its last part, and its last line from the end.
func TestAChildsMessageIsBounded(t *testing.T) {
	n := &Node{}
	chunk := strings.Repeat("x", 1000) + "\n"
	for range 3000 {
		n.addTextLocked(chunk)
	}
	n.addTextLocked("the last line")
	if n.text.Len() > maxMessage || n.last != "the last line" {
		t.Fatalf("message of %d bytes, last line %q", n.text.Len(), n.last)
	}
	n.addTextLocked(strings.Repeat("é", maxMessage)) // one chunk larger than the bound, cut at a rune
	if n.text.Len() > maxMessage || !utf8.ValidString(n.text.String()) {
		t.Fatalf("after a huge chunk: %d bytes, valid %v", n.text.Len(), utf8.ValidString(n.text.String()))
	}
}

// A child's first turn carries what its parent asks it to do inside its assignment, with the card that says who it is: a fold of
// that turn keeps the assignment in the child's notes, so the task survives compaction.
func TestAChildsTaskIsPartOfItsAssignment(t *testing.T) {
	r := newRig(t, Policy{}, 0, func(d *Deps) {
		d.Assignment = func(spec ChildSpec) string { return "You are " + spec.ID + "." }
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c, err := r.tree.Spawn("main", SpawnRequest{Name: "c", Work: "research", Prompt: "TASK<report> about the parser"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", []string{c.ID}, false); err != nil {
		t.Fatal(err)
	}
	for _, e := range r.log.OfType(events.TypeUserInput) {
		if e.Agent != c.ID {
			continue
		}
		var d struct {
			Assignment string `json:"assignment"`
		}
		_ = json.Unmarshal(e.Data, &d)
		if !strings.Contains(d.Assignment, "You are "+c.ID) || !strings.Contains(d.Assignment, "TASK<report> about the parser") {
			t.Fatalf("the child's first input: %s", e.Data)
		}
		return
	}
	t.Fatal("the child had no input")
}

// orderUI records, per agent, whether the display was told to drop an unfinished message before the agent's first words.
type orderUI struct {
	agent.NopSink
	mu    sync.Mutex
	reset map[string]bool
	early []string // agents whose words came before any reset
}

func (u *orderUI) Text(a, _ string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if a != "main" && !u.reset[a] && !slices.Contains(u.early, a) {
		u.early = append(u.early, a)
	}
}

func (u *orderUI) Reset(a string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reset[a] = true
}

// A child's turn begins by telling the display to drop what its last turn left unfinished (a cancelled or failed request sends neither
// an end nor a reset), so its next words are not glued to it.
func TestAChildsTurnClearsWhatItsLastOneLeftUnfinished(t *testing.T) {
	ui := &orderUI{reset: map[string]bool{}}
	r := newRig(t, Policy{MaxConcurrent: 2}, 0, func(d *Deps) { d.UI = ui })
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := r.root.Run(ctx, "TASK<fanout:2>"); err != nil {
		t.Fatal(err)
	}
	ui.mu.Lock()
	defer ui.mu.Unlock()
	if len(ui.reset) == 0 || len(ui.early) > 0 {
		t.Fatalf("children reset %v; words before a reset from %v", ui.reset, ui.early)
	}
}

// An external agent runs on the host: a session whose commands run in a sandbox refuses to start one, and says why.
func TestNoExternalAgentWhereTheSessionForbidsIt(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pol := Policy{Models: []ModelRule{{Ref: "acp:fake", Work: []string{"code"}, Command: exe, Args: []string{"-test.run=^$"}}}}
	r := newRig(t, pol, 0, func(d *Deps) {
		d.ExternalEnv = func() []string { return []string{"TREE_FAKE_ACP=1"} }
		d.NoExternal = func() string { return "the session's commands run in a sandbox" }
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "ext", Work: "code", Prompt: "go"})
	if err == nil {
		st, _ := r.tree.Wait(ctx, "main", []string{n.ID}, false)
		if len(st) == 0 || st[0].State == StateIdle && !strings.Contains(st[0].Report+st[0].Error, "sandbox") {
			t.Fatalf("the external agent ran: %+v", st)
		}
		if !strings.Contains(st[0].Report+st[0].Error, "sandbox") {
			t.Errorf("the refusal does not say why: %+v", st[0])
		}
	} else if !strings.Contains(err.Error(), "sandbox") {
		t.Errorf("refused without saying why: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "ext.txt")); err == nil {
		t.Error("the external agent wrote its file")
	}
}

// A later prompt to a child names the child and who wrote it. A forked child's conversation holds the person's messages to its
// parent, and an unframed prompt would read as one more of them: the child would take its parent's place.
func TestALaterPromptToAChildSaysWhoItIsAndWhoWrites(t *testing.T) {
	r := newRig(t, Policy{}, 0, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	n, err := r.tree.Spawn("main", SpawnRequest{Name: "e", Work: "research", Prompt: "TASK<echo>"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Wait(ctx, "main", nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tree.Send(ctx, "main", n.ID, "look again", false); err != nil {
		t.Fatal(err)
	}
	st, err := r.tree.Wait(ctx, "main", []string{n.ID}, false)
	if err != nil || len(st) != 1 {
		t.Fatalf("wait: %+v %v", st, err)
	}
	want := "[harness] A message to you, child agent " + n.ID + ", from your parent main (not from the person):"
	if !strings.Contains(st[0].Report, want) || !strings.Contains(st[0].Report, "look again") {
		t.Errorf("the child heard %q, want the prompt framed with %q", st[0].Report, want)
	}
}
