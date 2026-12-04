package session

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tree"
)

func TestGoalEvidenceSurvivesNoiseAndKeepsObjectiveBoundaries(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	s := &Session{Dir: dir, Log: log, Blobs: events.NewMemBlobs()}
	log.Emit("worker", events.TypeToolCall, map[string]any{"name": "bash", "input": "old goal passed"})
	g := goal.New("ship current work")
	s.SaveGoal(g)
	body := strings.Repeat("prefix noise ", 900) + "UNIQUE PASS 37 tests" + strings.Repeat(" trailing noise", 900)
	ref, err := s.Blobs.Put([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	record, _ := log.Emit("ts-2", events.TypeToolResult, map[string]any{"id": "test-call", "name": "bash", "ref": ref, "error": false})
	for i := 0; i < 150; i++ {
		log.Emit("mgr", events.TypeToolCall, map[string]any{"name": "wait", "input": fmt.Sprint(i)})
	}
	cutoff, err := s.goalEvidenceCutoff()
	if err != nil {
		t.Fatal(err)
	}
	log.Emit("worker", events.TypeToolCall, map[string]any{"name": "bash", "input": "future goal passed"})
	log.Flush()
	for _, query := range []string{"old goal", "future goal"} {
		got, err := s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Query: query})
		if err != nil || !strings.Contains(got, "No matching evidence") {
			t.Fatalf("boundary %s: %s %v", query, got, err)
		}
	}
	got, err := s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Query: "UNIQUE PASS"})
	if err != nil || !strings.Contains(got, "UNIQUE PASS 37 tests") || !strings.Contains(got, "agent=ts-2") {
		t.Fatalf("lost long worker evidence: %s %v", got, err)
	}
	got, err = s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Record: record, Offset: 11000})
	if err != nil || !strings.Contains(got, "UNIQUE PASS 37 tests") {
		t.Fatalf("cannot page full output: %s %v", got, err)
	}
	got, err = s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Query: "wait", Offset: 140})
	if err != nil || !strings.Contains(got, "shown=10") {
		t.Fatalf("pagination: %s %v", got, err)
	}
	past, err := s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Records: []uint64{record, record + 1}, Offset: 1000000})
	if err != nil || !strings.Contains(past, fmt.Sprintf("record=%d offset past end", record)) || !strings.Contains(past, fmt.Sprintf("\nrecord=%d offset past end", record+1)) {
		t.Fatalf("past-end batch records: %s %v", past, err)
	}
	batch, err := s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Records: []uint64{record, record + 1}})
	if err != nil || !strings.Contains(batch, fmt.Sprintf("record=%d", record)) || !strings.Contains(batch, "wait") {
		t.Fatalf("batch read: %s %v", batch, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.goalEvidence(ctx, g, cutoff, evidenceRequest{}); err != context.Canceled {
		t.Fatalf("canceled scan continued: %v", err)
	}
	// The immutable log, not an agent's live/compacted thread, supplies the output.
	restored := &Session{Dir: dir, Log: log, Blobs: s.Blobs}
	got, err = restored.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Record: record, Offset: 11000})
	if err != nil || !strings.Contains(got, "UNIQUE PASS 37 tests") {
		t.Fatal("restore lost evidence")
	}
	if got := evidenceText(events.Event{Type: events.TypeTurnAppend, Data: []byte(`{"role":"assistant","blocks":[{"kind":"text","text":"everything passed"}]}`)}, nil); got != "" {
		t.Fatal("assistant claim became proof")
	}
}

func TestDeliveryCommandsBecomeDurableGoalEvidence(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "delivery-evidence")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	s := &Session{Dir: dir, Log: log, Blobs: events.NewMemBlobs()}
	g := goal.New("inspect delivery")
	s.SaveGoal(g)
	if _, err := s.deliveryExec(dir)(context.Background(), "git", "--version"); err != nil {
		t.Fatal(err)
	}
	cutoff, err := s.goalEvidenceCutoff()
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Query: "git version"})
	if err != nil || !strings.Contains(evidence, "delivery.evidence") || !strings.Contains(evidence, "git version") {
		t.Fatalf("missing controller proof: %s %v", evidence, err)
	}
}

func TestGoalRejectsMissingBoundaryAfterFailedSave(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "missing-boundary")
	if err != nil {
		t.Fatal(err)
	}
	s := &Session{Dir: dir, Log: log, Blobs: events.NewMemBlobs()}
	log.Emit("old-worker", events.TypeToolCall, map[string]string{"name": "old objective passed"})
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	g := goal.New("new objective")
	s.SaveGoal(g)
	if g.StartSeq != 0 {
		t.Fatal("failed save assigned a boundary")
	}
	reopened, err := events.Open(dir, "missing-boundary")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	s.Log = reopened
	cutoff, err := s.goalEvidenceCutoff()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{}); err == nil {
		t.Fatal("unsaved goal searched prior objectives")
	}
	if _, _, err := s.JudgeGoal(context.Background(), g); err == nil || !strings.Contains(err.Error(), "evidence boundary") {
		t.Fatalf("judge accepted unsaved goal: %v", err)
	}
}

// The judge's search lists the newest matches first (tool output and coordination each), so the last run of a check is what it sees before the runs that came before
// it; offsets count back from the newest, and the rosters of earlier judgments are not search results. In a team trial the judge's
// searches surfaced the first test runs of a long session and it asked again and again for "the final test run", which existed.
func TestGoalEvidenceListsTheNewestFirst(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	s := &Session{Dir: dir, Log: log, Blobs: events.NewMemBlobs()}
	g := goal.New("ship")
	s.SaveGoal(g)
	var runs []uint64
	for _, n := range []int{3, 5, 9} {
		seq, _ := log.Emit("be-1", events.TypeToolCall, map[string]any{"name": "bash", "input": fmt.Sprintf("pytest: %d passed", n)})
		runs = append(runs, seq)
		if _, err := s.goalEvidenceCutoff(); err != nil { // a judgment in between
			t.Fatal(err)
		}
	}
	cutoff, err := s.goalEvidenceCutoff()
	if err != nil {
		t.Fatal(err)
	}
	first := func(got string) string { return strings.SplitN(got, "\n", 2)[0] }
	got, err := s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Query: "passed"})
	if err != nil || !strings.HasPrefix(first(got), fmt.Sprintf("record=%d ", runs[2])) || !strings.Contains(got, "matching records=3 (3 tool output, then 0 ") {
		t.Fatalf("search, newest first: %s %v", got, err)
	}
	got, err = s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Query: "passed", Offset: 1})
	if err != nil || !strings.HasPrefix(first(got), fmt.Sprintf("record=%d ", runs[1])) || !strings.Contains(got, "shown=2") {
		t.Fatalf("search from offset 1: %s %v", got, err)
	}
	got, err = s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{})
	if err != nil || !strings.HasPrefix(first(got), fmt.Sprintf("record=%d ", runs[2])) || strings.Contains(got, "goal.evidence") {
		t.Fatalf("the first page: %s %v", got, err)
	}
}

// A coordination tool is known by the name the agent dispatches, whatever namespace or chat format a model left on the name it
// wrote; anything else is tool output.
func TestCoordinationToolsAreKnownByTheDispatchedName(t *testing.T) {
	for label, want := range map[string]bool{
		"agent wait c1": true, "agent.wait c1": true, "functions.agent.wait c1": true, "tools.plan set": true, "agent<|channel|>commentary": true, "'agent' wait c1": true, "`memory`": true,
		"note.add": true, "task get T7": false, "mail send": false, "bash go test ./...": false, "functions.bash ls": false, "read internal/cp/ws.go": false, "agentic": false, "": false,
	} {
		if got := coordinationTool(label); got != want {
			t.Errorf("coordinationTool(%q) = %v, want %v", label, got, want)
		}
	}
	for _, name := range []string{"functions.agent.wait", "'agent'"} {
		calls := map[string]string{"p1": name + " c1"}
		result := events.Event{Type: events.TypeTurnAppend, Data: []byte(`{"role":"user","blocks":[{"kind":"tool_result","tool_id":"p1","content":[{"kind":"text","text":"c1 done"}]}]}`)}
		call := events.Event{Type: events.TypeToolCall, Data: fmt.Appendf(nil, `{"id":"p1","name":%q,"input":{}}`, name)}
		if !relayed(result, calls) || !relayed(call, calls) {
			t.Errorf("an agent call written %s, or its result, was taken for tool output", name)
		}
	}
}

// A search lists tool output before the records of coordination tools, which restate what agents claimed: children's reports would
// otherwise fill the first page for nearly every query, and the command that proved the claim would be pages down.
func TestGoalEvidenceListsToolOutputBeforeCoordination(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	s := &Session{Dir: dir, Log: log, Blobs: events.NewMemBlobs()}
	g := goal.New("ship")
	s.SaveGoal(g)
	call := func(agent, id, name, input string) uint64 {
		seq, _ := log.Emit(agent, events.TypeToolCall, map[string]any{"id": id, "name": name, "input": map[string]any{"command": input}})
		return seq
	}
	result := func(agent string, blocks ...core.Block) uint64 {
		seq, _ := log.Emit(agent, events.TypeTurnAppend, core.Turn{Role: core.RoleUser, Blocks: blocks})
		return seq
	}
	ran := call("c1-tests", "c1", "bash", "go test -run TestWsLiveUpdate ./internal/cp")
	proof := result("c1-tests", core.ToolResult("c1", false, core.Text("--- PASS: TestWsLiveUpdate (0.02s)")))
	call("main", "m0", "agent", "wait c1-tests")
	call("c2-read", "c2", "read", "internal/cp/ws_test.go")
	mixed := result("c2-read", core.ToolResult("m0", false, core.Text("c1-tests: TestWsLiveUpdate PASS")), core.ToolResult("c2", false, core.Text("func TestWsLiveUpdate(t *testing.T) {")))
	var echoes []uint64
	for i := range 25 {
		id := fmt.Sprintf("t%d", i)
		call("main", id, "agent.wait", "c1-tests")
		echoes = append(echoes, result("main", core.ToolResult(id, false, core.Text("c1-tests done: TestWsLiveUpdate PASS on :0"))))
	}
	cutoff, err := s.goalEvidenceCutoff()
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Query: "TestWsLiveUpdate"})
	lines := strings.Split(got, "\n")
	// The tool output, newest first: the read beside a child's report, the test's output, the command that ran it.
	if err != nil || len(lines) < 4 || !strings.HasPrefix(lines[0], fmt.Sprintf("record=%d ", mixed)) || !strings.HasPrefix(lines[1], fmt.Sprintf("record=%d ", proof)) ||
		!strings.HasPrefix(lines[2], fmt.Sprintf("record=%d ", ran)) || !strings.HasPrefix(lines[3], fmt.Sprintf("record=%d ", echoes[24])) ||
		!strings.Contains(got, "matching records=28 (3 tool output, then 25 of coordination tools") {
		t.Fatalf("the first page does not lead with tool output:\n%s %v", got, err)
	}
	got, err = s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Query: "TestWsLiveUpdate", Offset: 20})
	if err != nil || !strings.HasPrefix(got, fmt.Sprintf("record=%d ", echoes[7])) || !strings.Contains(got, "shown=8 offset=20") {
		t.Fatalf("the second page does not go on down the coordination records:\n%s %v", got, err)
	}
}

// A shell call and its output are separate records: the output names the command that produced it, so a search for the command
// finds it, and the call names the record of its output. A judge that searched for "make cross" found only the calls, and read one
// of them three times looking for the output.
func TestAToolCallAndItsResultPointAtEachOther(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	s := &Session{Dir: dir, Log: log, Blobs: events.NewMemBlobs()}
	g := goal.New("cross-build")
	s.SaveGoal(g)
	call, _ := log.Emit("be-1", events.TypeToolCall, map[string]any{"id": "c1", "name": "bash", "input": map[string]any{"command": "make cross", "description": "build"}})
	log.Emit("be-1", events.TypeToolCall, map[string]any{"id": "c2", "name": "bash", "input": map[string]any{"command": "make lint"}})
	result, _ := log.Emit("be-1", events.TypeTurnAppend, map[string]any{"role": "user", "blocks": []map[string]any{
		{"kind": "tool_result", "tool_id": "c1", "result": []map[string]any{{"kind": "text", "text": "built 16 of 16 targets"}}},
	}})
	cutoff, err := s.goalEvidenceCutoff()
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Query: "make cross"})
	if err != nil || !strings.Contains(got, fmt.Sprintf("record=%d agent=be-1 type=turn.append tool result c1 of bash make cross error=false built 16 of 16 targets", result)) {
		t.Fatalf("the output was not found by its command: %s %v", got, err)
	}
	if !strings.Contains(got, fmt.Sprintf("record=%d agent=be-1 type=tool.call (its result: record=%d)", call, result)) {
		t.Fatalf("the call did not name its result: %s", got)
	}
	got, err = s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Records: []uint64{call, call + 1}})
	if err != nil || !strings.Contains(got, fmt.Sprintf("type=tool.call (its result: record=%d) runes=", result)) || !strings.Contains(got, "type=tool.call (no result within the cutoff) runes=") {
		t.Fatalf("reading the calls: %s %v", got, err)
	}
	if strings.Contains(got, "\x00") {
		t.Fatalf("a mark was left in the evidence: %q", got)
	}
}

// A solo session's delivery commands are judged as its worker's: a deny rule of the worker's profile refuses them.
func TestDeliveryCommandsAreJudgedAsTheMainAgentsRole(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "delivery-role")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	eng, err := perm.NewEngine(perm.Config{Root: dir, Roles: map[string]perm.RoleProfile{agentRole: {Deny: []string{"Bash(git --version)"}}}})
	if err != nil {
		t.Fatal(err)
	}
	s := &Session{Dir: dir, Log: log, Blobs: events.NewMemBlobs(), Perm: eng}
	if _, err := s.deliveryExec(dir)(context.Background(), "git", "--version"); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("the worker's deny rule did not hold: %v", err)
	}
}

// A child's merge into its parent's directory is evidence: a check a child ran in its own worktree before its merge did not run on
// what the checkout holds after it, and a merge that conflicted brought nothing at all.
func TestAChildsMergeIsGoalEvidence(t *testing.T) {
	dir := t.TempDir()
	log, err := events.Open(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	s := &Session{Dir: dir, Log: log, Blobs: events.NewMemBlobs()}
	g := goal.New("ship")
	s.SaveGoal(g)
	merged, _ := log.Emit("c1-api", tree.EventMerge, map[string]any{"applied": []string{"api/server.go"}, "conflicts": []string{}, "into": RootAgent})
	conflicted, _ := log.Emit("c2-ui", tree.EventMerge, map[string]any{"applied": []string{}, "conflicts": []string{"web/app.js"}, "into": RootAgent})
	cutoff, err := s.goalEvidenceCutoff()
	if err != nil {
		t.Fatal(err)
	}
	for seq, query := range map[uint64]string{merged: "api/server.go", conflicted: "web/app.js"} {
		got, err := s.goalEvidence(context.Background(), g, cutoff, evidenceRequest{Query: query})
		if err != nil || !strings.HasPrefix(got, fmt.Sprintf("record=%d agent=", seq)) || !strings.Contains(got, "type="+tree.EventMerge) {
			t.Errorf("the merge is not in the evidence for %q:\n%s %v", query, got, err)
		}
	}
}

// /delivery fix, merge or both in a session without full GitHub access is refused with what would allow it, instead of being
// confirmed and then dropped when the objective runs; with full access it is set.
func TestDeliveryNeedsFullGitHubAccessWhenItIsAsked(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ git, line, want string }{
		{perm.GitLocal, "fix", "auto-fix and auto-merge need full GitHub access; this session's is Off (--git local): /restart --git github allows them"},
		{perm.GitFork, "both", "auto-fix and auto-merge need full GitHub access; this session's is Fork only (--git fork): /restart --git github allows them"},
		{perm.GitHub, "merge", "GitHub automation set for the next objective: merge"},
		{perm.GitLocal, "off", "GitHub automation set for the next objective: off"},
	} {
		eng, err := perm.NewEngine(perm.Config{Root: dir, Git: tc.git})
		if err != nil {
			t.Fatal(err)
		}
		s := &Session{Dir: dir, Perm: eng}
		if got := s.DeliveryCommand(tc.line); got != tc.want {
			t.Errorf("%s with --git %s: %q, want %q", tc.line, tc.git, got, tc.want)
		}
		if s.deliveryOptions.AutoFix || s.deliveryOptions.AutoMerge {
			if tc.git != perm.GitHub {
				t.Errorf("%s with --git %s set %+v", tc.line, tc.git, s.deliveryOptions)
			}
		}
	}
}
