package env

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/rl"
)

// waitFor polls cond for up to a minute.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// indexLen counts the records of a sample's savepoint index.
func indexLen(dir string) int {
	b, err := os.ReadFile(filepath.Join(dir, savepointDir, savepointIndex))
	if err != nil {
		return 0
	}
	return strings.Count(string(b), "\n")
}

// respond appends a model response that cost usd to a log.
func respond(t *testing.T, log *events.Log, usd float64) {
	t.Helper()
	if _, err := log.Emit("main", events.TypeModelResponse, map[string]any{"cost_usd": usd}); err != nil {
		t.Fatal(err)
	}
}

// An attempt that ends in an infra failure after a savepoint does not start
// over: the next attempt gets the workspace as the savepoint captured it, the
// log cut back to it (the cut-off tail kept aside) and what is left of the
// budgets, and it does not use up one of the retries. The ledger counts each
// response once.
func TestAnInfraFailureAfterASavepointResumes(t *testing.T) {
	f := newRunnerFixture(t, quickVerify, func(f *runnerFixture) {
		f.r.InfraRetries = -1
		f.r.SavepointEvery = 20 * time.Millisecond
		f.r.Concurrency = 1
		f.task.Budget.Requests = 10
	})
	var resumedOK atomic.Bool
	f.h.Func = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		if !spec.Resume {
			log, err := events.Open(spec.RunDir, "fake")
			if err != nil {
				return RunResult{}, err
			}
			defer log.Close()
			_, _ = log.Emit("", events.TypeSessionStart, map[string]any{})
			mustWrite(t, filepath.Join(spec.Workspace, "mathx.go"), fixedMath)
			respond(t, log, 0.5)
			n := 0
			spec.Savepoints.Bind(func(ctx context.Context, capture func(context.Context) error) (SavepointInfo, error) {
				size, err := log.FlushedSize()
				if err != nil {
					return SavepointInfo{}, err
				}
				n++
				return SavepointInfo{N: n, Consistent: true, LogBytes: size}, capture(ctx)
			})
			waitFor(t, "a savepoint", func() bool { return indexLen(spec.RunDir) > 0 })
			spec.Savepoints.Bind(nil)
			respond(t, log, 0.25) // after the savepoint: cut off by the resume
			mustWrite(t, filepath.Join(spec.Workspace, "late.txt"), "after the savepoint\n")
			return RunResult{}, Infraf("provider", "the endpoint went away")
		}
		if spec.Budget.Requests != 9 {
			t.Errorf("the resumed attempt's request budget is %d, want 10 less the 1 response kept", spec.Budget.Requests)
		}
		if b, err := os.ReadFile(filepath.Join(spec.Workspace, "mathx.go")); err != nil || string(b) != fixedMath {
			t.Errorf("the workspace lacks the work before the savepoint: %v", err)
		}
		if _, err := os.Stat(filepath.Join(spec.Workspace, "late.txt")); err == nil {
			t.Error("the workspace has what was written after the savepoint")
		}
		log, err := events.Open(spec.RunDir, "fake")
		if err != nil {
			return RunResult{}, err
		}
		defer log.Close()
		respond(t, log, 0.125)
		resumedOK.Store(true)
		return RunResult{Claimed: "done"}, nil
	}
	sum := f.rollout([]rl.Task{f.task}, 1, f.opts())
	r := sum.Results[0]
	if r.Status != StatusOK || !r.Pass || r.Attempts != 2 || !resumedOK.Load() {
		t.Fatalf("result %+v (infra %+v)", r, sum.InfraErrors)
	}
	dir := f.sampleDir(f.task.ID, 0)
	if got := spendOfRange(filepath.Join(dir, "events.rewound.1.jsonl"), 0, 1<<30); got.requests != 1 || got.usd != 0.25 {
		t.Errorf("the cut-off tail holds %+v, want the one response after the savepoint", got)
	}
	var requests int
	var usd float64
	for _, e := range readLedger(t, f.out) {
		requests += e.Requests
		usd += e.CostUSD
		if e.Status == StatusRewound {
			t.Errorf("a rewound entry for spend the infra attempt had recorded: %+v", e)
		}
	}
	if requests != 3 || usd != 0.875 {
		t.Errorf("the ledger counts %d responses for $%v, want 3 for $0.875", requests, usd)
	}
}

// Without a savepoint an infra failure still starts over, and uses up a retry.
func TestAnInfraFailureWithoutASavepointStartsOver(t *testing.T) {
	f := newRunnerFixture(t, quickVerify, func(f *runnerFixture) {
		f.r.InfraRetries = -1
		f.r.SavepointEvery = time.Hour
	})
	f.h.Func = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		return RunResult{}, Infraf("provider", "the endpoint went away")
	}
	sum := f.rollout([]rl.Task{f.task}, 1, f.opts())
	if r := sum.Results[0]; r.Status != StatusInfra || r.Attempts != 1 {
		t.Fatalf("result %+v", r)
	}
}

// A resume after the process died records the spend that no ledger entry has
// counted yet, keeps each cut-off tail under its own name, and accepts only a
// consistent savepoint of the same policy and seed whose log prefix exists.
func TestRewindAndTheSavepointsAResumeAccepts(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "s")
	if err != nil {
		t.Fatal(err)
	}
	respond(t, log, 1)
	kept, err := log.FlushedSize()
	if err != nil {
		t.Fatal(err)
	}
	respond(t, log, 2)
	respond(t, log, 4)
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dir, "episode.json"), `{"flags":["infra_error"]}`)
	good := savepointRecord{SavepointInfo: SavepointInfo{N: 1, Consistent: true, LogBytes: kept}, Tree: "t1", Policy: "p", Seed: 3}
	for _, rec := range []savepointRecord{
		good,
		{SavepointInfo: SavepointInfo{N: 2, Consistent: false, LogBytes: kept}, Tree: "t2", Policy: "p", Seed: 3},
		{SavepointInfo: SavepointInfo{N: 3, Consistent: true, LogBytes: kept}, Tree: "t3", Policy: "other", Seed: 3},
		{SavepointInfo: SavepointInfo{N: 4, Consistent: true, LogBytes: kept}, Tree: "t4", Policy: "p", Seed: 4},
		{SavepointInfo: SavepointInfo{N: 5, Consistent: true, LogBytes: 1 << 30}, Tree: "t5", Policy: "p", Seed: 3},
	} {
		if err := appendSavepoint(dir, rec); err != nil {
			t.Fatal(err)
		}
	}
	rec := lastSavepoint(dir, "p", 3)
	if rec == nil || rec.N != 1 {
		t.Fatalf("lastSavepoint = %+v, want savepoint 1", rec)
	}
	lost, err := rewindTo(dir, rec)
	if err != nil {
		t.Fatal(err)
	}
	if lost.requests != 3 || lost.usd != 7 {
		t.Errorf("unrecorded spend %+v, want all three responses", lost)
	}
	if fi, err := os.Stat(filepath.Join(dir, "events.jsonl")); err != nil || fi.Size() != kept {
		t.Errorf("the log was not cut back to %d bytes: %v %v", kept, fi, err)
	}
	if got := spendOfRange(filepath.Join(dir, "events.rewound.1.jsonl"), 0, 1<<30); got.requests != 2 || got.usd != 6 {
		t.Errorf("the cut-off tail holds %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "episode.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the earlier attempt's episode is still there: %v", err)
	}
	if recordedBytes(dir) != kept {
		t.Errorf("recorded offset %d, want %d", recordedBytes(dir), kept)
	}
	if n := indexLen(dir); n != 1 {
		t.Errorf("the index keeps %d records after the rewind, want only savepoint 1 (the later ones belong to the cut log)", n)
	}

	// A second resume to the same point: nothing new is unrecorded, and its tail gets the next name.
	log, err = events.Open(dir, "s")
	if err != nil {
		t.Fatal(err)
	}
	respond(t, log, 8)
	_ = log.Close()
	if err := setRecordedBytes(dir, 1<<30); err != nil {
		t.Fatal(err)
	}
	if lost, err := rewindTo(dir, rec); err != nil || !lost.zero() {
		t.Errorf("second rewind: lost %+v, err %v", lost, err)
	}
	if got := spendOfRange(filepath.Join(dir, "events.rewound.2.jsonl"), 0, 1<<30); got.usd != 8 {
		t.Errorf("the second tail holds %+v", got)
	}
}

// What is left of a budget after a resume: never below one, never turned off.
func TestRemainingBudget(t *testing.T) {
	b := remainingBudget(rl.Budget{Steps: 10, Requests: 20, WallS: 60}, spend{requests: 25, main: 4})
	if b.Requests != 1 || b.Steps != 6 || b.WallS != 60 {
		t.Errorf("remaining: %+v", b)
	}
	if b := remainingBudget(rl.Budget{Steps: 3}, spend{main: 4}); b.Steps != 1 {
		t.Errorf("a used-up step budget stays at one: %+v", b)
	}
	if b := remainingBudget(rl.Budget{}, spend{requests: 5, main: 5}); b.Requests != 0 || b.Steps != 0 {
		t.Errorf("an open budget stays open: %+v", b)
	}
}

// The step budget counts the root agent's loop, not its compactor's calls: a resumed run whose kept log holds compactions gets the
// steps it has left, not fewer.
func TestACompactorCallIsNotAStepOfTheResumedRun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	var lines []string
	for i, side := range []bool{false, true, false, true} {
		d, _ := json.Marshal(map[string]any{"cost_usd": 0.5, "side": side})
		e, _ := json.Marshal(events.Event{Seq: uint64(i + 1), Agent: "main", Type: events.TypeModelResponse, Data: d})
		lines = append(lines, string(e))
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := spendOfRange(path, 0, 1<<30)
	if got.main != 2 || got.requests != 4 || got.usd != 2 {
		t.Fatalf("spend %+v: two steps, four requests, $2", got)
	}
	if b := remainingBudget(rl.Budget{Steps: 10}, got); b.Steps != 8 {
		t.Errorf("remaining steps %d, want 8", b.Steps)
	}
}

// Unbinding the hook ends a savepoint in progress and waits for it.
func TestUnbindingTheHookEndsASavepointInProgress(t *testing.T) {
	h := newSavepointHook(time.Minute)
	if h.Polite != 30*time.Second || h.Firm != time.Minute {
		t.Errorf("polite %v firm %v", h.Polite, h.Firm)
	}
	if _, bound, _ := h.Take(context.Background(), nil); bound {
		t.Fatal("an unbound hook took a savepoint")
	}
	started, ended := make(chan struct{}), make(chan struct{})
	h.Bind(func(ctx context.Context, _ func(context.Context) error) (SavepointInfo, error) {
		close(started)
		<-ctx.Done()
		time.Sleep(20 * time.Millisecond)
		close(ended)
		return SavepointInfo{}, ctx.Err()
	})
	go func() { _, _, _ = h.Take(context.Background(), nil) }()
	<-started
	h.Bind(nil)
	select {
	case <-ended:
	default:
		t.Fatal("Bind(nil) returned while the savepoint still ran")
	}
}

// With ScoreSavepoints every savepoint's tree is scored by the task's verifier
// in progress mode (its environment carries SUITE_SAMPLE and SUITE_BUDGET_S),
// in a clean checkout, and the scores reach progress.jsonl and the episode; the
// final verification runs without them.
func TestSavepointsAreScoredInProgressMode(t *testing.T) {
	f := newRunnerFixture(t, func(f *runnerFixture) {
		f.r.InfraRetries = -1
		f.r.SavepointEvery = 20 * time.Millisecond
		f.r.ScoreSavepoints, f.r.ProgressSample, f.r.ProgressBudget = true, 7, 90*time.Second
		f.r.Concurrency = 1
		// 0.25 for a fixed tree in progress mode with the expected settings, 1 for it at the end, 0 for the start.
		f.task.Verifier = rl.Verifier{Pass: "json-score", TimeoutS: 60, Cmd: `if ! tr -d ' \t\n' < mathx.go | grep -q 'ifa>b{returna}'; then echo '{"score": 0}'; ` +
			`elif [ "$SUITE_SAMPLE/$SUITE_BUDGET_S" = 7/90 ]; then echo '{"score": 0.25}'; else echo '{"score": 1}'; fi`}
	})
	f.h.Func = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		log, err := events.Open(spec.RunDir, "fake")
		if err != nil {
			return RunResult{}, err
		}
		defer log.Close()
		mustWrite(t, filepath.Join(spec.Workspace, "mathx.go"), fixedMath)
		n := 0
		spec.Savepoints.Bind(func(ctx context.Context, capture func(context.Context) error) (SavepointInfo, error) {
			size, err := log.FlushedSize()
			if err != nil {
				return SavepointInfo{}, err
			}
			n++
			return SavepointInfo{N: n, Consistent: true, LogBytes: size}, capture(ctx)
		})
		waitFor(t, "a scored savepoint", func() bool { return len(readProgress(spec.RunDir)) > 0 })
		spec.Savepoints.Bind(nil)
		return RunResult{Claimed: "done"}, nil
	}
	sum := f.rollout([]rl.Task{f.task}, 1, f.opts())
	if r := sum.Results[0]; r.Status != StatusOK || !r.Pass || r.Score != 1 {
		t.Fatalf("result %+v", r)
	}
	ep := f.episode(f.task.ID, 0)
	if len(ep.Progress) == 0 || ep.Progress[0].Score != 0.25 || ep.Progress[0].Savepoint < 1 {
		t.Fatalf("progress %+v: want the savepoint scored 0.25 in progress mode", ep.Progress)
	}
}

// A finished rollout's savepoint is continued K times: each branch gets the
// trunk's work tree as the savepoint captured it, a log that is the trunk's up
// to the savepoint plus an rl.fork event, and its own seed; the branches of
// one point are one group, and the run's ledger has only their own spend.
func TestBranchContinuesTheTrunkFromASavepoint(t *testing.T) {
	f := newRunnerFixture(t, quickVerify, func(f *runnerFixture) {
		f.r.InfraRetries = -1
		f.r.SavepointEvery = 20 * time.Millisecond
		f.r.Concurrency = 1
	})
	f.h.Func = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		log, err := events.Open(spec.RunDir, "trunk")
		if err != nil {
			return RunResult{}, err
		}
		defer log.Close()
		_, _ = log.Emit("", events.TypeSessionStart, map[string]any{})
		mustWrite(t, filepath.Join(spec.Workspace, "mathx.go"), fixedMath)
		respond(t, log, 1)
		n := 0
		spec.Savepoints.Bind(func(ctx context.Context, capture func(context.Context) error) (SavepointInfo, error) {
			size, err := log.FlushedSize()
			if err != nil {
				return SavepointInfo{}, err
			}
			n++
			return SavepointInfo{N: n, Consistent: true, LogBytes: size}, capture(ctx)
		})
		waitFor(t, "a savepoint", func() bool { return indexLen(spec.RunDir) > 0 })
		spec.Savepoints.Bind(nil)
		mustWrite(t, filepath.Join(spec.Workspace, "after.txt"), "after the savepoint\n")
		respond(t, log, 2)
		return RunResult{Claimed: "done"}, nil
	}
	f.rollout([]rl.Task{f.task}, 1, f.opts())
	trunk := f.sampleDir(f.task.ID, 0)
	points, err := TrunkSavepoints(trunk)
	if err != nil || len(points) == 0 {
		t.Fatalf("trunk savepoints %v %v", points, err)
	}

	var seeds []int64
	f.h.Func = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		if !spec.Resume {
			t.Error("a branch did not resume")
		}
		seeds = append(seeds, spec.Seed)
		if b, err := os.ReadFile(filepath.Join(spec.Workspace, "mathx.go")); err != nil || string(b) != fixedMath {
			t.Errorf("the branch lacks the trunk's work before the savepoint: %v", err)
		}
		if _, err := os.Stat(filepath.Join(spec.Workspace, "after.txt")); err == nil {
			t.Error("the branch has the trunk's work after the savepoint")
		}
		log, err := events.Open(spec.RunDir, "trunk")
		if err != nil {
			return RunResult{}, err
		}
		defer log.Close()
		respond(t, log, 0.5)
		return RunResult{Claimed: "done"}, nil
	}
	out := filepath.Join(t.TempDir(), "branches")
	f.r.Out = out
	sum, err := f.r.Branch(context.Background(), f.task, BranchRequest{Trunk: trunk, Points: points[:1], Siblings: 2}, f.opts())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Completed != 2 || len(seeds) != 2 || seeds[0] == seeds[1] {
		t.Fatalf("completed %d, seeds %v", sum.Completed, seeds)
	}
	var groups []string
	for s := 0; s < 2; s++ {
		ep := loadEpisode(t, filepath.Join(out, f.task.ID, strconv.Itoa(s)))
		if ep.Fork == nil || ep.Fork.Savepoint != points[0] || ep.Fork.Sibling != s+1 || ep.Fork.Siblings != 2 {
			t.Errorf("sample %d: fork %+v", s, ep.Fork)
			continue
		}
		groups = append(groups, ep.Group)
	}
	if len(groups) != 2 || groups[0] != groups[1] || !strings.Contains(groups[0], ":sp") {
		t.Errorf("the branches of one point are not one group: %v", groups)
	}
	var requests int
	for _, e := range readLedger(t, out) {
		requests += e.Requests
	}
	if requests != 2 {
		t.Errorf("the branch run's ledger counts %d responses, want the 2 the branches made", requests)
	}
	if _, err := f.r.Branch(context.Background(), f.task, BranchRequest{Trunk: trunk, Points: []int{99}, Siblings: 1}, f.opts()); err == nil {
		t.Error("a branch from a savepoint the trunk does not have was accepted")
	}
	// The same request again keeps the finished branches; another one into the same directory is refused.
	if sum, err := f.r.Branch(context.Background(), f.task, BranchRequest{Trunk: trunk, Points: points[:1], Siblings: 2}, f.opts()); err != nil || len(seeds) != 2 {
		t.Errorf("the same branches again: %+v, %v (%d runs)", sum, err, len(seeds))
	}
	if _, err := f.r.Branch(context.Background(), f.task, BranchRequest{Trunk: trunk, Points: points[:1], Siblings: 2, Horizon: time.Minute}, f.opts()); err == nil ||
		!strings.Contains(err.Error(), "already holds another branch") {
		t.Errorf("other branches into the same directory: %v", err)
	}
}

// loadEpisode reads a sample's episode.json.
func loadEpisode(t *testing.T, dir string) *rl.Episode {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "episode.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ep rl.Episode
	if err := json.Unmarshal(b, &ep); err != nil {
		t.Fatal(err)
	}
	return &ep
}

// Branch points by what happened in the trunk: before each compaction, where
// the progress score rose, where it stalled.
func TestTrunkPointsAt(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "s")
	if err != nil {
		t.Fatal(err)
	}
	var seqs []uint64
	for i := 0; i < 6; i++ {
		seq, err := log.Emit("main", events.TypeModelResponse, map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, seq)
	}
	c1, _ := log.Emit("main", events.TypeCompactCommit, map[string]any{})
	c2, _ := log.Emit("main", events.TypeCompactCommit, map[string]any{})
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	// Savepoints 1-4 at the responses' seqs; both compactions come after savepoint 4.
	for i, seq := range seqs[:4] {
		if err := appendSavepoint(dir, savepointRecord{SavepointInfo: SavepointInfo{N: i + 1, Consistent: true, Seq: seq, LogBytes: 1}, Tree: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	if pts, err := TrunkPointsAt(dir, "compaction"); err != nil || !reflect.DeepEqual(pts, []int{4}) || c1 >= c2 {
		t.Errorf("compaction points %v %v", pts, err)
	}
	for i, score := range []float64{0, 0.2, 0.2, 0.2, 0.5} {
		if err := appendJSONLine(filepath.Join(dir, progressFile), rl.ProgressPoint{Savepoint: i + 1, Score: score}); err != nil {
			t.Fatal(err)
		}
	}
	if pts, _ := TrunkPointsAt(dir, "milestone"); !reflect.DeepEqual(pts, []int{2, 5}) {
		t.Errorf("milestone points %v, want [2 5]", pts)
	}
	if pts, _ := TrunkPointsAt(dir, "plateau"); !reflect.DeepEqual(pts, []int{4}) {
		t.Errorf("plateau points %v, want [4]", pts)
	}
	if _, err := TrunkPointsAt(dir, "random"); err == nil {
		t.Error("an unknown mode was accepted")
	}
}

// Progress points written without their time (by an earlier version) take it from the savepoint index, so a failed
// run can still be cut at its best savepoint (rl export --sft-prefix best).
func TestProgressWithoutTimesTakesThemFromTheIndex(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 10, 11, 18, 50, 30, 0, time.UTC)
	if err := appendSavepoint(dir, savepointRecord{SavepointInfo: SavepointInfo{N: 1, Consistent: true, Seq: 9, LogBytes: 1}, Tree: "t", At: at}); err != nil {
		t.Fatal(err)
	}
	own := at.Add(time.Hour)
	for _, p := range []rl.ProgressPoint{{Savepoint: 1, Score: 0.4}, {Savepoint: 2, Score: 0.6, At: own}, {Savepoint: 3, Score: 0.7}} {
		if err := appendJSONLine(filepath.Join(dir, progressFile), p); err != nil {
			t.Fatal(err)
		}
	}
	pts := readProgress(dir)
	if len(pts) != 3 || !pts[0].At.Equal(at) || !pts[1].At.Equal(own) || !pts[2].At.IsZero() {
		t.Errorf("progress %+v: want savepoint 1 at %v from the index, 2 at its own time, 3 (not in the index) without", pts, at)
	}
}
