package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

type blockingProvider struct {
	do func(context.Context, *provider.Request) (*provider.Response, error)
}

func (p blockingProvider) Profile() provider.Profile {
	return provider.Profile{Name: "test", Dialect: "openai-chat", Cache: cost.OpenAICacheModel()}
}

func (p blockingProvider) Do(ctx context.Context, req *provider.Request, _ func(provider.Event)) (*provider.Response, error) {
	return p.do(ctx, req)
}

func blockingReply(text string) *provider.Response {
	return &provider.Response{Turn: core.Turn{Role: core.RoleAssistant, Origin: core.OriginModel, Blocks: []core.Block{core.Text(text)}}, Stop: core.StopEnd}
}

func newBlockingAgent(t *testing.T, p blockingProvider) (*Agent, *events.MemLog) {
	t.Helper()
	pl := tokenPlanner()
	pl.SoftThreadTokens, pl.HardThreadTokens = 1, 1
	log := events.NewMemLog()
	a, err := New(Config{
		ID: "worker", Provider: p, Model: cost.Model{ID: "test", ContextTokens: 100000, Cache: p.Profile().Cache},
		Tools: tools.NewRegistry(), Events: log, Planner: pl, BlockingCompaction: true,
		Notes: kv.NewLayer("notes", kv.KindNotes, 1, []kv.Segment{{Key: "assignment", Text: "Use the accepted shared HTTP contract."}}),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	for i := 0; i < 10; i++ {
		a.thread.Append(core.Turn{Role: core.RoleUser, Origin: core.OriginSystem, Blocks: []core.Block{core.Text("Inspect another file.")}})
		a.thread.Append(core.Turn{Role: core.RoleAssistant, Origin: core.OriginModel, Blocks: []core.Block{core.Text(strings.Repeat("Existing implementation details and test results. ", 100))}})
	}
	return a, log
}

func TestModelCompactExplainsShortHistory(t *testing.T) {
	a, _ := newBlockingAgent(t, blockingProvider{})
	a.thread = kv.NewThread()
	a.cfg.ApplyPolicy.MinKeepUnits = 1
	a.thread.Append(core.Turn{Role: core.RoleUser, Origin: core.OriginUser, Blocks: []core.Block{core.Text("hello")}})
	a.thread.Append(core.Turn{Role: core.RoleAssistant, Origin: core.OriginModel, Blocks: []core.Block{core.Text("ok")}})
	if err := a.requestCompact(); err != nil {
		t.Fatal(err)
	}
	a.boundary(context.Background())
	turns := a.thread.Snapshot().Turns
	if got := turns[len(turns)-1].PlainText(); !strings.Contains(got, "No older content was eligible") {
		t.Fatalf("missing reason: %s", got)
	}
}

func TestModelCompactRejectsGrowth(t *testing.T) {
	a, log := newBlockingAgent(t, blockingProvider{do: func(context.Context, *provider.Request) (*provider.Response, error) {
		return blockingReply(`{"keep_from":"t5","spine":[{"turns":"t1-t4","line":"` + strings.Repeat("verbose detail ", 17) + `"}]}`), nil
	}})
	a.thread = kv.NewThread()
	for i := 0; i < 10; i++ {
		a.thread.Append(core.Turn{Role: core.RoleUser, Origin: core.OriginSystem, Blocks: []core.Block{core.Text("ok")}})
		a.thread.Append(core.Turn{Role: core.RoleAssistant, Origin: core.OriginModel, Blocks: []core.Block{core.Text("ok")}})
	}
	if err := a.requestCompact(); err != nil {
		t.Fatal(err)
	}
	a.boundary(context.Background())
	rejects := log.OfType(events.TypeCompactReject)
	turns := a.thread.Snapshot().Turns
	if got := turns[len(turns)-1].PlainText(); !strings.Contains(got, "No compaction committed") || strings.Contains(got, "No older content was eligible") {
		t.Errorf("unexpected growth rejection receipt: %s", got)
	}
	if a.comp.count != 0 || len(rejects) != 1 || !strings.Contains(string(rejects[0].Data), "summary would not shrink") {
		t.Fatalf("commits=%d rejects=%v", a.comp.count, log.OfType(events.TypeCompactReject))
	}
}

type scopedBlockingProvider struct{ blockingProvider }

func (p scopedBlockingProvider) Profile() provider.Profile {
	return provider.Profile{Name: "test", Dialect: "anthropic", TurnScopedSystem: true, Cache: cost.AnthropicCacheModel(512)}
}

func TestModelCompactStepLimitKeepsScopedViewOnResume(t *testing.T) {
	var a *Agent
	var resumed *core.Prompt
	calls := 0
	p := blockingProvider{do: func(_ context.Context, req *provider.Request) (*provider.Response, error) {
		calls++
		if calls == 1 {
			if err := a.requestCompact(); err != nil {
				return nil, err
			}
			return &provider.Response{Turn: core.Turn{Role: core.RoleAssistant, Origin: core.OriginModel, Blocks: []core.Block{core.ToolUse("c", "compact", []byte(`{}`))}}, Stop: core.StopToolUse}, nil
		}
		resumed = req.Prompt
		return blockingReply("done"), nil
	}}
	a, _ = newBlockingAgent(t, p)
	a.cfg.Planner = kv.DefaultPlanner()
	a.cfg.MaxSteps = 1
	a.cfg.Provider = scopedBlockingProvider{p}
	a.cfg.HotMode = kv.HotTurnScoped
	a.cfg.Hot = func(string) []core.Block { return []core.Block{core.Text("<live>current plan</live>")} }
	if _, err := a.Run(context.Background(), "compact"); !errors.Is(err, ErrStepLimit) {
		t.Fatalf("expected step limit, got %v", err)
	}
	if _, err := a.Run(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	last := resumed.Messages[len(resumed.Messages)-1]
	if last.Role != core.RoleSystem || last.ClearAt != kv.ClearAtNextUser || !strings.Contains(last.Blocks[0].Text, "current plan") {
		t.Fatal("empty-input resume lost the tool batch's scoped plan")
	}
}

func TestModelCompactRejectedReceiptKeepsScopedLiveView(t *testing.T) {
	ctx := context.Background()
	var prompts []*core.Prompt
	p := blockingProvider{do: func(_ context.Context, req *provider.Request) (*provider.Response, error) {
		prompts = append(prompts, req.Prompt)
		return blockingReply(`{"keep_from":"t5","spine":[{"turns":"t1-t4","line":"` + strings.Repeat("verbose detail ", 17) + `"}]}`), nil
	}}
	a, _ := newBlockingAgent(t, p)
	a.cfg.Provider = scopedBlockingProvider{p}
	a.cfg.HotMode = kv.HotTurnScoped
	live := "<live>old plan</live>"
	a.cfg.Hot = func(string) []core.Block { return []core.Block{core.Text(live)} }
	a.thread = kv.NewThread()
	for range 10 {
		a.push(core.Turn{Role: core.RoleUser, Origin: core.OriginSystem, Blocks: []core.Block{core.Text("ok")}})
		a.push(core.Turn{Role: core.RoleAssistant, Origin: core.OriginModel, Blocks: []core.Block{core.Text("ok")}})
	}
	a.pushUser(core.OriginUser, []core.Block{core.Text("compact")})
	a.push(core.Turn{Role: core.RoleAssistant, Origin: core.OriginModel, Blocks: []core.Block{core.ToolUse("c", "compact", []byte(`{}`))}})
	if err := a.requestCompact(); err != nil {
		t.Fatal(err)
	}
	a.pushUser(core.OriginTool, []core.Block{core.ToolResult("c", false, core.Text("queued"))})
	a.boundary(ctx)
	for i := range 2 {
		if _, _, err := a.request(ctx); err != nil {
			t.Fatal(err)
		}
		msgs := prompts[len(prompts)-1].Messages
		n := len(msgs) - 1 - 3*i
		if n < 1 || msgs[n].Role != core.RoleSystem || msgs[n].ClearAt != kv.ClearAtNextUser || len(msgs[n].Blocks) != 1 || !strings.Contains(msgs[n].Blocks[0].Text, "old plan") {
			t.Fatalf("request %d lost scoped plan after receipt", i)
		}
		b := msgs[n-1].Blocks
		if msgs[n-1].Role != core.RoleUser || len(b) != 2 || b[0].ToolID != "c" || !strings.Contains(b[1].Text, "No compaction committed") {
			t.Fatalf("expected tool result then rejection receipt, got %v", b)
		}
		if i == 0 {
			a.push(core.Turn{Role: core.RoleAssistant, Origin: core.OriginModel, Blocks: []core.Block{core.Text("done")}})
			live = "<live>new plan</live>"
			a.pushUser(core.OriginUser, []core.Block{core.Text("continue")})
		} else if msgs[n+1].Role != core.RoleAssistant || msgs[n+2].Role != core.RoleUser || msgs[n+3].ClearAt != kv.ClearAtNextUser || !strings.Contains(msgs[n+3].Blocks[0].Text, "new plan") {
			t.Fatal("following user turn did not get its own scoped plan")
		}
	}
}

func TestModelCompactRejectsLateResult(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	called := false
	a, _ := newBlockingAgent(t, blockingProvider{do: func(job context.Context, _ *provider.Request) (*provider.Response, error) {
		called = true
		if _, ok := job.Deadline(); !ok {
			t.Error("unbounded compaction request")
		}
		cancel()
		return blockingReply(`{"keep_from":"t17","spine":[{"turns":"t1-t16","line":"Inspected implementation files and tests."}]}`), nil
	}})
	if err := a.requestCompact(); err != nil {
		t.Fatal(err)
	}
	a.boundary(ctx)
	if !called || a.comp.count != 0 || a.comp.running {
		t.Fatal("cancelled request must leave history intact and release its slot")
	}
}

func TestModelCompactAtBoundary(t *testing.T) {
	forks := 0
	a, log := newBlockingAgent(t, blockingProvider{do: func(_ context.Context, req *provider.Request) (*provider.Response, error) {
		forks++
		return blockingReply(`{"keep_from":"t17","spine":[{"turns":"t1-t16","line":"Inspected implementation files and tests."}]}`), nil
	}})
	a.cfg.Planner = kv.DefaultPlanner()
	a.cfg.NoCompaction = true
	if a.env().RequestCompact() == nil {
		t.Fatal("requested despite disabled compaction")
	}
	a.cfg.NoCompaction = false
	if err := a.env().RequestCompact(); err != nil {
		t.Fatal(err)
	}
	if forks != 0 || a.comp.count != 0 {
		t.Fatal("compacted inside the tool batch")
	}
	a.thread.Append(core.Turn{Role: core.RoleUser, Origin: core.OriginSystem, Blocks: []core.Block{core.Text("theme=blue")}})
	a.boundary(context.Background())
	turns := a.thread.Snapshot().Turns
	if len(turns) < 2 || !strings.Contains(turns[len(turns)-1].PlainText(), "Compaction committed") {
		t.Fatal("missing commit receipt")
	}
	if forks != 1 || len(log.OfType(events.TypeCompactCommit)) != 1 || len(turns) >= 21 || turns[len(turns)-2].PlainText() != "theme=blue" {
		t.Fatalf("forks=%d commits=%d turns=%d", forks, a.comp.count, len(turns))
	}
	if a.env().RequestCompact() == nil {
		t.Fatal("allowed a second paid request in one run")
	}
}

func TestBlockingCompactionCommitsBeforeForegroundRequest(t *testing.T) {
	for _, response := range []string{"valid", "malformed", "error"} {
		t.Run(response, func(t *testing.T) {
			var a *Agent
			forks, foreground := 0, 0
			p := blockingProvider{do: func(_ context.Context, req *provider.Request) (*provider.Response, error) {
				if strings.Contains(req.Label, ".c") {
					forks++
					switch response {
					case "valid":
						return blockingReply(`{"keep_from":"t17","spine":[{"turns":"t1-t16","line":"Inspected implementation files and tests."}]}`), nil
					case "error":
						return nil, errors.New("compactor unavailable")
					default:
						return blockingReply("not a compaction patch"), nil
					}
				}
				foreground++
				if a.comp.count != 1 || a.comp.running || len(a.thread.Snapshot().Turns) >= 20 {
					t.Error("foreground request preceded the compaction commit")
				}
				if !strings.Contains(a.stack.Notes.Text(), "accepted shared HTTP contract") {
					t.Error("compaction lost the protected assignment")
				}
				return blockingReply("finished"), nil
			}}
			var log *events.MemLog
			a, log = newBlockingAgent(t, p)
			if _, err := a.Run(context.Background(), ""); err != nil {
				t.Fatal(err)
			}
			if forks != 1 || foreground != 1 || len(log.OfType(events.TypeCompactCommit)) != 1 {
				t.Fatalf("forks=%d foreground=%d commits=%d", forks, foreground, len(log.OfType(events.TypeCompactCommit)))
			}
			if response == "valid" && len(log.OfType(events.TypeCompactReject)) != 0 {
				t.Fatal("valid model patch fell back")
			}
		})
	}
}

func TestBlockingCompactionCancellationAndClosePreventForegroundRequest(t *testing.T) {
	for _, closeAgent := range []bool{false, true} {
		name := "cancel"
		if closeAgent {
			name = "close"
		}
		t.Run(name, func(t *testing.T) {
			entered := make(chan struct{})
			var foreground atomic.Int32
			p := blockingProvider{do: func(ctx context.Context, req *provider.Request) (*provider.Response, error) {
				if !strings.Contains(req.Label, ".c") {
					foreground.Add(1)
					return blockingReply("finished"), nil
				}
				close(entered)
				<-ctx.Done()
				return nil, ctx.Err()
			}}
			a, _ := newBlockingAgent(t, p)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := a.Run(ctx, ""); done <- err }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("compactor never started")
			}
			// A different agent can complete while this one's compactor is blocked.
			other, _ := newBlockingAgent(t, blockingProvider{do: func(context.Context, *provider.Request) (*provider.Response, error) {
				return blockingReply("independent work finished"), nil
			}})
			other.cfg.NoCompaction = true
			if _, err := other.Run(ctx, ""); err != nil {
				t.Fatal(err)
			}
			want := context.Canceled
			if closeAgent {
				want = ErrClosed
				if err := a.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, want) {
					t.Fatalf("got %v, want %v", err, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("blocking compaction did not stop")
			}
			if foreground.Load() != 0 || a.comp.running {
				t.Fatalf("foreground=%d compactor still running=%v", foreground.Load(), a.comp.running)
			}
		})
	}
}

func TestBlockingCompactionExhaustsBudgetBeforeForegroundRequest(t *testing.T) {
	for _, charge := range []float64{0.5, 0.75} {
		t.Run(fmt.Sprint(charge), func(t *testing.T) {
			forks, foreground := 0, 0
			a, _ := newBlockingAgent(t, blockingProvider{do: func(_ context.Context, req *provider.Request) (*provider.Response, error) {
				if !strings.Contains(req.Label, ".c") {
					foreground++
					return blockingReply("finished"), nil
				}
				forks++
				resp := blockingReply(`{"keep_from":"t17","spine":[{"turns":"t1-t16","line":"Inspected implementation files and tests."}]}`)
				resp.CostUSD = &charge
				return resp, nil
			}})
			if err := a.SetBudget(0.5); err != nil {
				t.Fatal(err)
			}
			if _, err := a.Run(context.Background(), ""); !errors.Is(err, ErrBudget) {
				t.Fatalf("got %v, want ErrBudget", err)
			}
			if _, spent := a.Usage(); spent != charge || forks != 1 || foreground != 0 {
				t.Fatalf("spent=%v forks=%d foreground=%d", spent, forks, foreground)
			}
		})
	}
}

func TestReadyCompactionSurvivesLargeAppendOnlyGrowth(t *testing.T) {
	a, log := newBlockingAgent(t, blockingProvider{do: func(context.Context, *provider.Request) (*provider.Response, error) {
		return blockingReply(`{"keep_from":"t17","spine":[{"turns":"t1-t16","line":"Inspected implementation and tests."}]}`), nil
	}})
	a.startCompaction(context.Background(), "test")
	a.jobs.Wait()
	if a.comp.ready == nil {
		t.Fatal("no ready patch")
	}
	for i := 0; i < 12; i++ {
		a.thread.Append(core.Turn{Role: core.RoleUser, Blocks: []core.Block{core.Text(strings.Repeat("New evidence must survive. ", 300))}})
	}
	a.boundary(context.Background())
	if a.comp.count != 1 {
		t.Fatalf("ready useful patch discarded: commits=%d rejects=%v", a.comp.count, log.OfType(events.TypeCompactReject))
	}
	turns := a.thread.Snapshot().Turns
	for _, turn := range turns[len(turns)-12:] {
		if !strings.Contains(turn.PlainText(), "New evidence must survive.") {
			t.Fatal("lost appended evidence")
		}
	}
}

// tokenPlanner is the default planner on its token limits (kv.Planner.CompactAt negative), as the blocking-compaction tests
// set them on a mock model whose window is a million tokens.
func tokenPlanner() kv.Planner {
	p := kv.DefaultPlanner()
	p.CompactAt = -1
	return p
}
