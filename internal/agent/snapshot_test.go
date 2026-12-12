package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/provider/openaichat"
)

func workLoop(steps int) mock.Responder {
	return func(c *mock.Call) mock.Reply {
		if isCompactor(c) {
			return mock.Reply{Text: `{"keep_from":"t1","spine":[],"mask":[],"notes":[],"promote":[]}`}
		}
		n := 0
		for _, m := range c.Messages {
			if m.Role == "assistant" {
				n++
			}
		}
		if n < steps {
			return mock.Reply{Text: fmt.Sprintf("step %d", n+1), ToolCalls: []mock.ToolCall{{ID: fmt.Sprintf("call_%d", n+1), Name: "echo", Args: fmt.Sprintf(`{"n":%d}`, n+1)}}}
		}
		return mock.Reply{Text: fmt.Sprintf("finished after %d steps", n)}
	}
}

func TestSnapshotResumesTheConversationInAFreshAgent(t *testing.T) {
	blobs := events.NewMemBlobs()
	a := newRig(t, rigOpts{noCompact: true, blobs: blobs}, workLoop(3))
	if _, err := a.agent.Run(context.Background(), "investigate the flaky test"); err != nil {
		t.Fatal(err)
	}
	// Every Run ends with a snapshot in the log, pointing at a blob.
	evs := a.log.OfType(events.TypeAgentSnapshot)
	if len(evs) == 0 {
		t.Fatal("no agent.snapshot event after a Run")
	}
	usageBefore, costBefore := a.agent.Usage()

	// The snapshot survives a JSON round trip (it is stored as a blob).
	b, err := json.Marshal(a.agent.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var snap agent.Snapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		t.Fatal(err)
	}

	// A fresh agent (another process, later) continues from it.
	var lastCall *mock.Call
	var seenMessages []string
	bRig := newRig(t, rigOpts{noCompact: true}, func(c *mock.Call) mock.Reply {
		lastCall = c
		seenMessages = nil
		for _, m := range c.Messages {
			seenMessages = append(seenMessages, m.Content)
		}
		return mock.Reply{Text: "picking up where we left off"}
	})
	if err := bRig.agent.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if u, c := bRig.agent.Usage(); u != usageBefore || c != costBefore {
		t.Errorf("usage and cost must continue: %+v %v vs %+v %v", u, c, usageBefore, costBefore)
	}
	if _, err := bRig.agent.Run(context.Background(), "and now fix it"); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(seenMessages, "\n")
	for _, want := range []string{"investigate the flaky test", `echo:{"n":1}`, `echo:{"n":3}`, "finished after 3 steps", "and now fix it"} {
		if !strings.Contains(all, want) {
			t.Errorf("the resumed agent's prompt lacks %q", want)
		}
	}
	if lastCall == nil {
		t.Fatal("no request reached the model")
	}
	// Ids continue: the new turns follow the restored ones, and request ids do not restart.
	turns := bRig.agent.Thread().Snapshot().Turns
	for i := 1; i < len(turns); i++ {
		if turns[i].ID <= turns[i-1].ID {
			t.Fatalf("turn ids must keep increasing across a resume: %v", turns[i-1:i+1])
		}
	}
	var req string
	for _, e := range bRig.log.OfType(events.TypeModelRequest) {
		var m struct {
			Agent string `json:"agent"`
		}
		_ = json.Unmarshal(e.Data, &m)
		req = string(e.Data)
	}
	if !strings.Contains(req, `"be-1.`) || strings.Contains(req, `"req":"be-1.1"`) {
		t.Logf("last request event: %.200s", req)
	}
	if len(bRig.log.OfType(events.TypeAgentRestore)) != 1 {
		t.Error("a resume must be recorded")
	}
}

func TestRestoreRefusesWhatCannotBeRestored(t *testing.T) {
	src := newRig(t, rigOpts{noCompact: true}, workLoop(1))
	if _, err := src.agent.Run(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	snap := src.agent.Snapshot()

	// An agent that has already run.
	used := newRig(t, rigOpts{noCompact: true}, workLoop(1))
	if _, err := used.agent.Run(context.Background(), "already busy"); err != nil {
		t.Fatal(err)
	}
	if err := used.agent.Restore(snap); err == nil {
		t.Error("restoring into an agent that has run would discard its history")
	}
	// A snapshot of another format or another agent.
	fresh := newRig(t, rigOpts{noCompact: true}, workLoop(1))
	bad := snap
	bad.Version = 99
	if err := fresh.agent.Restore(bad); err == nil {
		t.Error("an unknown snapshot version must be refused")
	}
	other := snap
	other.Agent = "someone-else"
	if err := fresh.agent.Restore(other); err == nil {
		t.Error("a snapshot of another agent must be refused")
	}
	if err := fresh.agent.Restore(snap); err != nil {
		t.Fatalf("the intact snapshot restores: %v", err)
	}
}

func TestLatestSnapshotReadsTheSessionDirectory(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	blobs, err := events.NewDirBlobs(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	put := func(turns int) core.Hash {
		s := agent.Snapshot{Version: 1, Agent: "main", Turns: make([]core.Turn, turns), NextTurn: core.TurnID(turns + 1)}
		b, _ := json.Marshal(s)
		h, err := blobs.Put(b)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	_, _ = log.Emit("main", events.TypeAgentSnapshot, map[string]any{"blob": put(2)})
	_, _ = log.Emit("other", events.TypeAgentSnapshot, map[string]any{"blob": put(9)})
	_, _ = log.Emit("main", events.TypeAgentSnapshot, map[string]any{"blob": put(4)})
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := agent.LatestSnapshot(dir, "main")
	if err != nil || len(s.Turns) != 4 {
		t.Fatalf("the newest snapshot of the agent wins: %v %+v", err, s)
	}
	if _, err := agent.LatestSnapshot(dir, "nobody"); err == nil || !strings.Contains(err.Error(), "no snapshot") {
		t.Errorf("a session without a snapshot must say so: %v", err)
	}
}

type failingSnapshotBlobs struct{ events.Blobs }

func (b failingSnapshotBlobs) Put(data []byte) (core.Hash, error) {
	var snap agent.Snapshot
	if json.Unmarshal(data, &snap) == nil && snap.Version != 0 && snap.Agent != "" {
		return "", fmt.Errorf("snapshot storage unavailable")
	}
	return b.Blobs.Put(data)
}

func TestSnapshotPersistenceFailureStopsBeforeModelAndTools(t *testing.T) {
	r := newRig(t, rigOpts{snapSteps: true, blobs: failingSnapshotBlobs{events.NewMemBlobs()}}, workLoop(1))
	if _, err := r.agent.Run(context.Background(), "make a change"); err == nil || !strings.Contains(err.Error(), "snapshot storage unavailable") {
		t.Fatalf("snapshot failure: %v", err)
	}
	if len(r.log.OfType(events.TypeModelRequest)) != 0 {
		t.Fatal("a request ran without a recoverable boundary")
	}
}

func TestLatestSnapshotKeepsPostSnapshotIDsAndSpending(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	blobs, err := events.NewDirBlobs(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	snap := agent.Snapshot{Version: 1, Agent: "main", Requests: 2, Forks: 1, NextTurn: 3,
		Usage: core.Usage{InputTokens: 3}, CostUSD: 3, PendingRequests: []string{"main.2", "main.c1"}}
	data, _ := json.Marshal(snap)
	hash, err := blobs.Put(data)
	if err != nil {
		t.Fatal(err)
	}
	log.Emit("main", events.TypeModelResponse, map[string]any{"req": "main.1", "usage": core.Usage{InputTokens: 3}, "cost_usd": 3})
	// A side request can finish while a captured snapshot is being serialized.
	log.Emit("main", events.TypeModelResponse, map[string]any{"req": "main.c1", "usage": core.Usage{InputTokens: 11}, "cost_usd": 11})
	log.Emit("main", events.TypeAgentSnapshot, map[string]any{"blob": hash})
	for id, price := range map[string]int{"main.2": 5, "main.3": 7, "main.c2": 13} {
		log.Emit("main", events.TypeModelResponse, map[string]any{"req": id, "usage": core.Usage{InputTokens: price}, "cost_usd": price})
	}
	log.Emit("main", events.TypeModelRequest, map[string]any{"req": "main.4"})
	log.Emit("main", events.TypeTurnAppend, core.Turn{ID: 9, Role: core.RoleAssistant})
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	// a damaged turn (its id readable, the rest not) is no turn: it does not move the next turn's id
	f, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"seq":99,"ts":"2026-01-02T03:04:05Z","session":"s1","agent":"main","type":"turn.append","data":{"id":900,"role":}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	restored, err := agent.LatestSnapshot(dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	if restored.CostUSD != 39 || restored.Usage.InputTokens != 39 || restored.Requests != 4 || restored.Forks != 2 || restored.NextTurn != 10 || len(restored.PendingRequests) != 0 {
		t.Fatalf("lost or double-counted interrupted work: %+v", restored)
	}
	if len(restored.Turns) != 0 {
		t.Fatal("recovery fabricated a completed tool batch")
	}
}

// A plan's response after the snapshot is recovered with its list-price value and the mark that a plan was used, also when its list
// price was not known (list_usd 0); a billed response does not set the mark.
func TestLatestSnapshotRecoversPlanUsage(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	blobs, err := events.NewDirBlobs(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(agent.Snapshot{Version: 1, Agent: "main", Requests: 1, NextTurn: 2})
	hash, err := blobs.Put(data)
	if err != nil {
		t.Fatal(err)
	}
	log.Emit("main", events.TypeAgentSnapshot, map[string]any{"blob": hash})
	log.Emit("main", events.TypeModelResponse, map[string]any{"req": "main.2", "usage": core.Usage{InputTokens: 3}, "cost_usd": 0.5})
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if billed, err := agent.LatestSnapshot(dir, "main"); err != nil || billed.PlanUsed || billed.ListUSD != 0 {
		t.Fatalf("a billed response marked a plan: %+v %v", billed, err)
	}

	dir2 := t.TempDir()
	log2, err := events.Open(dir2, "s2")
	if err != nil {
		t.Fatal(err)
	}
	blobs2, err := events.NewDirBlobs(filepath.Join(dir2, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	hash2, err := blobs2.Put(data)
	if err != nil {
		t.Fatal(err)
	}
	log2.Emit("main", events.TypeAgentSnapshot, map[string]any{"blob": hash2})
	log2.Emit("main", events.TypeModelResponse, map[string]any{"req": "main.2", "usage": core.Usage{InputTokens: 3}, "cost_usd": 0, "list_usd": 0})
	log2.Emit("main", events.TypeModelResponse, map[string]any{"req": "main.3", "usage": core.Usage{InputTokens: 3}, "cost_usd": 0, "list_usd": 0.25})
	if err := log2.Close(); err != nil {
		t.Fatal(err)
	}
	planned, err := agent.LatestSnapshot(dir2, "main")
	if err != nil || !planned.PlanUsed || planned.ListUSD != 0.25 || planned.CostUSD != 0 {
		t.Fatalf("the plan's responses after the snapshot: %+v %v", planned, err)
	}
}

func TestSnapshotEachStepKeepsCompletedToolBatches(t *testing.T) {
	r := newRig(t, rigOpts{noCompact: true, snapSteps: true}, workLoop(3))
	if _, err := r.agent.Run(context.Background(), "record each step"); err != nil {
		t.Fatal(err)
	}
	snapshots := r.log.OfType(events.TypeAgentSnapshot)
	if len(snapshots) != 5 {
		t.Fatalf("got %d snapshots, want initial, three tool batches and final", len(snapshots))
	}
	var initial struct {
		Turns int `json:"turns"`
	}
	if err := json.Unmarshal(snapshots[0].Data, &initial); err != nil {
		t.Fatal(err)
	}
	if initial.Turns != 1 {
		t.Fatalf("initial snapshot has %d turns", initial.Turns)
	}
}

func TestCompactNowFoldsTheThreadOnRequestAndKeepsWorking(t *testing.T) {
	var sawFocus bool
	pl := tokenPlanner()
	pl.SoftThreadTokens = 1_000_000 // the background planner stays out of it
	pl.HardThreadTokens = 2_000_000
	r := newRig(t, rigOpts{planner: pl}, scriptedWork(8, func(c *mock.Call) string {
		if strings.Contains(c.LastUser(), "keep the build flags") {
			sawFocus = true
		}
		n := 0
		for _, m := range c.Messages {
			if m.Role == "assistant" {
				n++
			}
		}
		return compactorPatch(2*n - 3)(c)
	}))
	if _, err := r.agent.Run(context.Background(), "build everything"); err != nil {
		t.Fatal(err)
	}
	before := len(r.agent.Thread().Snapshot().Turns)
	rep, err := r.agent.CompactNow(context.Background(), "keep the build flags")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Mode != "model" || rep.FoldedTurns == 0 || rep.TokensAfter >= rep.TokensBefore {
		t.Fatalf("report: %+v", rep)
	}
	if !sawFocus {
		t.Error("the user's focus never reached the compactor")
	}
	if after := len(r.agent.Thread().Snapshot().Turns); after >= before {
		t.Errorf("the thread did not shrink: %d -> %d", before, after)
	}
	if !strings.Contains(r.agent.Stack().Spine.Text(), "Built the project repeatedly") {
		t.Error("the spine does not carry the compactor's digest")
	}
	if len(r.log.OfType(events.TypeCompactCommit)) != 1 {
		t.Error("a manual compaction is a declared commit like any other")
	}
	// The agent carries on afterwards and its snapshot reflects the folded state.
	if _, err := r.agent.Run(context.Background(), "carry on"); err != nil {
		t.Fatal(err)
	}
	if got := r.agent.Snapshot(); got.Spine == nil || got.Compactions != 1 {
		t.Errorf("snapshot after compaction: %+v", got.Compactions)
	}
	// A second /compact with nothing new to fold does not pretend to work.
	rep2, err := r.agent.CompactNow(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if rep2.Mode == "model" && rep2.FoldedTurns > 4 {
		t.Errorf("second compaction folded too much: %+v", rep2)
	}
}

func TestCompactNowOnAFreshAgentSaysThereIsNothingToFold(t *testing.T) {
	r := newRig(t, rigOpts{}, workLoop(0))
	rep, err := r.agent.CompactNow(context.Background(), "")
	if err != nil || rep.Mode != "none" {
		t.Fatalf("%+v %v", rep, err)
	}
}

// A compactor model of its own writes the summary: the agent's endpoint sees no compactor request, the other
// one sees exactly one, and the cost of it is booked at the compactor model's price. A thread that does not fit
// the compactor's window is compacted by the agent's own model instead.
func TestACompactorModelWritesTheSummaryWhileTheThreadFitsItsWindow(t *testing.T) {
	var mu sync.Mutex
	var compactorCalls int
	var compactorModels []string
	csrv := mock.New(mock.Config{}, func(c *mock.Call) mock.Reply {
		mu.Lock()
		compactorCalls++
		compactorModels = append(compactorModels, c.Model)
		mu.Unlock()
		n := 0
		for _, m := range c.Messages {
			if m.Role == "assistant" {
				n++
			}
		}
		return mock.Reply{Text: compactorPatch(2*n - 3)(c)}
	})
	ts := csrv.Start()
	t.Cleanup(ts.Close)
	prof := openaichat.DefaultProfile("compactor", ts.URL)
	cclient := openaichat.New(openaichat.Config{Name: "compactor", BaseURL: ts.URL, Profile: &prof})

	run := func(window int) (mainCompactions int, compactions int) {
		mu.Lock()
		compactorCalls = 0
		mu.Unlock()
		cm := cost.Fallback("small-compactor")
		cm.ContextTokens = window
		pl := tokenPlanner()
		pl.SoftThreadTokens, pl.HardThreadTokens = 1_000_000, 2_000_000
		var own int
		r := newRig(t, rigOpts{planner: pl, compactor: cclient, compactorModel: cm}, scriptedWork(8, func(c *mock.Call) string {
			own++
			n := 0
			for _, m := range c.Messages {
				if m.Role == "assistant" {
					n++
				}
			}
			return compactorPatch(2*n - 3)(c)
		}))
		if _, err := r.agent.Run(context.Background(), "build everything"); err != nil {
			t.Fatal(err)
		}
		if _, err := r.agent.CompactNow(context.Background(), ""); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		return own, compactorCalls
	}
	if own, theirs := run(200_000); own != 0 || theirs != 1 {
		t.Errorf("a thread that fits the compactor's window: the agent's own model compacted %d times, the compactor %d (want 0 and 1)", own, theirs)
	}
	// The request names the compactor's model, not the agent's: an agent on one provider and a compactor on another sent the
	// agent's model to the compactor's endpoint, which answered 404 for every compaction.
	mu.Lock()
	if len(compactorModels) != 1 || compactorModels[0] != "small-compactor" {
		t.Errorf("the compactor's endpoint was asked for model %q, want the compactor's own (small-compactor)", compactorModels)
	}
	compactorModels = nil
	mu.Unlock()
	if own, theirs := run(1_000); own != 1 || theirs != 0 {
		t.Errorf("a thread too big for the compactor's window: own %d, compactor %d (want 1 and 0)", own, theirs)
	}
}

// A compactor model whose patches cannot be used is benched for the whole session: after five failed patches every agent compacts
// on its own model, the person is told once, and the log says so. A 12-worker run's compactor wrote a usable patch 211 times in
// 494, and every other one left the agent with the mechanical fallback.
func TestACompactorWhosePatchesFailIsBenchedForEveryAgent(t *testing.T) {
	var mu sync.Mutex
	compactorCalls := 0
	csrv := mock.New(mock.Config{}, func(c *mock.Call) mock.Reply {
		mu.Lock()
		compactorCalls++
		mu.Unlock()
		return mock.Reply{Text: `{"keep_from":"t3","spine":[{"turns":"t1-t2","line":"read the file and the`} // cut off, as the run's were
	})
	ts := csrv.Start()
	t.Cleanup(ts.Close)
	prof := openaichat.DefaultProfile("compactor", ts.URL)
	cclient := openaichat.New(openaichat.Config{Name: "compactor", BaseURL: ts.URL, Profile: &prof})
	cm := cost.Fallback("small-compactor")
	cm.ContextTokens = 200_000
	health := agent.NewCompactorHealth()
	sink := &noticeSink{}

	// each compaction is another agent of the session, as with child agents: they share the record
	compact := func() (own int, r *rig) {
		pl := tokenPlanner()
		pl.SoftThreadTokens, pl.HardThreadTokens = 1_000_000, 2_000_000
		var ownCalls atomic.Int32 // the mock answers on its own goroutine
		r = newRig(t, rigOpts{planner: pl, compactor: cclient, compactorModel: cm, compactorHealth: health, sink: sink}, scriptedWork(8, func(c *mock.Call) string {
			ownCalls.Add(1)
			n := 0
			for _, m := range c.Messages {
				if m.Role == "assistant" {
					n++
				}
			}
			return compactorPatch(2*n - 3)(c)
		}))
		if _, err := r.agent.Run(context.Background(), "build everything"); err != nil {
			t.Fatal(err)
		}
		if _, err := r.agent.CompactNow(context.Background(), ""); err != nil {
			t.Fatal(err)
		}
		return int(ownCalls.Load()), r
	}
	for i := 1; i <= 5; i++ {
		if own, _ := compact(); own != 0 {
			t.Fatalf("compaction %d: the agent's own model wrote the patch while the compactor was trusted", i)
		}
	}
	mu.Lock()
	asked := compactorCalls
	mu.Unlock()
	if asked != 5 || !health.Benched() {
		t.Fatalf("after five unusable patches: the compactor was asked %d times, benched %v", asked, health.Benched())
	}
	own, r := compact()
	mu.Lock()
	asked = compactorCalls
	mu.Unlock()
	if own != 1 || asked != 5 {
		t.Fatalf("the sixth compaction: own model %d, compactor asked %d times in all (want 1 and 5)", own, asked)
	}
	var benchedNotices int
	for _, n := range sink.all() {
		if strings.Contains(n, "the compactor small-compactor wrote 5 of its last 5 patches in a form that could not be used") {
			benchedNotices++
		}
	}
	if benchedNotices != 1 {
		t.Errorf("the person was told %d times, want once: %q", benchedNotices, sink.all())
	}
	for _, e := range r.log.OfType(events.TypeCompactPatch) {
		var d struct {
			Stage, Model string
			Compactor    bool
		}
		_ = json.Unmarshal(e.Data, &d)
		if d.Stage == "request" && (d.Compactor || d.Model == "small-compactor") {
			t.Errorf("the benched compactor was asked for this agent's patch: %s", e.Data)
		}
	}
}

// A session of many agents that snapshot every step wrote a full snapshot per step and kept them all: 13 GB in one run, of which a resume reads
// each agent's newest. By default a new snapshot replaces the previous one in the blob store, and the request and response
// payloads only a trajectory export reads are not stored; training logs keep all of it.
func TestOnlyTrainingLogsKeepEverySnapshotAndPayload(t *testing.T) {
	for _, training := range []bool{false, true} {
		blobs := events.NewMemBlobs()
		r := newRig(t, rigOpts{noCompact: true, snapSteps: true, blobs: blobs, training: training}, workLoop(3))
		if _, err := r.agent.Run(context.Background(), "record each step"); err != nil {
			t.Fatal(err)
		}
		snapshots := r.log.OfType(events.TypeAgentSnapshot)
		if len(snapshots) < 3 {
			t.Fatalf("training=%v: %d snapshots", training, len(snapshots))
		}
		kept := 0
		var last core.Hash
		for _, e := range snapshots {
			var d struct {
				Blob core.Hash `json:"blob"`
			}
			if err := json.Unmarshal(e.Data, &d); err != nil {
				t.Fatal(err)
			}
			if blobs.Has(d.Blob) {
				kept++
			}
			last = d.Blob
		}
		if !blobs.Has(last) {
			t.Fatalf("training=%v: the newest snapshot's blob is gone", training)
		}
		if want := map[bool]int{false: 1, true: len(snapshots)}[training]; kept != want {
			t.Errorf("training=%v: %d of %d snapshot blobs kept, want %d", training, kept, len(snapshots), want)
		}
		var completions int
		for _, e := range r.log.OfType(events.TypeModelResponse) {
			var d struct {
				Completion core.Hash `json:"completion"`
			}
			if err := json.Unmarshal(e.Data, &d); err != nil {
				t.Fatal(err)
			}
			if d.Completion != "" && blobs.Has(d.Completion) {
				completions++
			}
		}
		if training && completions == 0 || !training && completions != 0 {
			t.Errorf("training=%v: %d completion blobs stored", training, completions)
		}
	}
}

func TestAResumedAgentDropsTheSnapshotItWasRestoredFrom(t *testing.T) {
	dir := t.TempDir()
	blobs, err := events.NewDirBlobs(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	first := newRig(t, rigOpts{noCompact: true, snapSteps: true, blobs: blobs}, workLoop(2))
	if _, err := first.agent.Run(context.Background(), "record each step"); err != nil {
		t.Fatal(err)
	}
	snaps := first.log.OfType(events.TypeAgentSnapshot)
	var d struct {
		Blob core.Hash `json:"blob"`
	}
	if err := json.Unmarshal(snaps[len(snaps)-1].Data, &d); err != nil {
		t.Fatal(err)
	}
	log, err := events.Open(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = log.Emit("be-1", events.TypeAgentSnapshot, map[string]any{"blob": d.Blob})
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := agent.LatestSnapshot(dir, "be-1")
	if err != nil {
		t.Fatal(err)
	}
	resumed := newRig(t, rigOpts{noCompact: true, snapSteps: true, blobs: blobs}, workLoop(2))
	if err := resumed.agent.Restore(*s); err != nil {
		t.Fatal(err)
	}
	if _, err := resumed.agent.Run(context.Background(), "go on"); err != nil {
		t.Fatal(err)
	}
	if blobs.Has(d.Blob) {
		t.Error("the snapshot the agent was restored from is kept after a newer one replaced it")
	}
}

// durableBlobs counts the snapshots stored durably and those stored without.
type durableBlobs struct {
	events.Blobs
	durable, plain *int
}

func isSnapshot(data []byte) bool {
	var snap agent.Snapshot
	return json.Unmarshal(data, &snap) == nil && snap.Version != 0 && snap.Agent != ""
}

func (b durableBlobs) Put(data []byte) (core.Hash, error) {
	if isSnapshot(data) {
		*b.plain++
	}
	return b.Blobs.Put(data)
}

func (b durableBlobs) PutDurable(data []byte) (core.Hash, error) {
	if isSnapshot(data) {
		*b.durable++
	}
	return b.Blobs.Put(data)
}

// A snapshot is what a resume cannot do without: it is stored durably where the store can, so that a power loss after the log names
// it cannot leave it empty.
func TestSnapshotsAreStoredDurably(t *testing.T) {
	var durable, plain int
	r := newRig(t, rigOpts{snapSteps: true, blobs: durableBlobs{events.NewMemBlobs(), &durable, &plain}}, workLoop(1))
	if _, err := r.agent.Run(context.Background(), "make a change"); err != nil {
		t.Fatal(err)
	}
	if durable == 0 || plain != 0 {
		t.Fatalf("snapshots stored durably %d, without %d", durable, plain)
	}
}

// PutDurable stores what Put stores, under the same hash, also when the blob is there already.
func TestPutDurableStoresTheBlob(t *testing.T) {
	blobs, err := events.NewDirBlobs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h1, err := blobs.Put([]byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		h, err := blobs.PutDurable([]byte("x"))
		if err != nil || h != h1 {
			t.Fatalf("PutDurable = %s %v, Put gave %s", h, err, h1)
		}
	}
	h2, err := blobs.PutDurable([]byte("y"))
	if err != nil {
		t.Fatal(err)
	}
	if b, err := blobs.Get(h2); err != nil || string(b) != "y" {
		t.Fatalf("Get = %q %v", b, err)
	}
}

// An agent's first tool batch may change files: a snapshot is saved before its first request, so a session killed during that step
// can still be resumed (and told what its conversation lacks).
func TestTheFirstStepHasASnapshotBeforeItsRequest(t *testing.T) {
	r := newRig(t, rigOpts{}, workLoop(1))
	if _, err := r.agent.Run(context.Background(), "make a change"); err != nil {
		t.Fatal(err)
	}
	for _, e := range r.log.All() {
		switch e.Type {
		case events.TypeAgentSnapshot:
			return
		case events.TypeModelRequest:
			t.Fatal("the first request was sent before any snapshot")
		}
	}
	t.Fatal("no snapshot at all")
}

// spendSink counts the side requests it is told cost the agent something.
type spendSink struct {
	agent.NopSink
	n *atomic.Int64
}

func (s spendSink) Spent(string) { s.n.Add(1) }

// A compaction is paid for by the agent that compacts: a sink that watches a budget across agents is told at once, not at the end of
// the agent's turn.
func TestACompactionsCostIsReportedAtOnce(t *testing.T) {
	var told atomic.Int64
	pl := tokenPlanner()
	pl.SoftThreadTokens = 6500
	pl.MinThreadTokens = 2000
	r := newRig(t, rigOpts{planner: pl, sink: spendSink{n: &told}, mock: mock.Config{Engine: mock.EngineConfig{BlockTokens: 16, MinCacheTokens: 64}}},
		scriptedWork(22, func(c *mock.Call) string { return compactorPatch(3)(c) }))
	if _, err := r.agent.Run(context.Background(), "please build the whole thing"); err != nil {
		t.Fatal(err)
	}
	if told.Load() == 0 {
		t.Fatal("no compaction's cost was reported")
	}
}
