package kv

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/core"
)

// readExchange is one read of what by the agent: the call and its result of n lines (failed: an error result).
func readExchange(th *Thread, id, tool, arg, what string, n int, failed bool) {
	in, _ := json.Marshal(map[string]string{arg: what})
	th.Append(core.Turn{Role: core.RoleAssistant, Origin: core.OriginModel, Blocks: []core.Block{core.Text("reading " + what), core.ToolUse("r_"+id, tool, in)}})
	th.Append(core.Turn{Role: core.RoleUser, Origin: core.OriginTool, Blocks: []core.Block{core.ToolResult("r_"+id, failed, core.Text(strings.TrimSuffix(strings.Repeat("line\n", n), "\n")))}})
}

func readsOfNotes(res *ApplyResult) string {
	seg, _ := res.Notes.Segment(ReadsKey)
	return seg.Text
}

// resultTurnOf is the turn that holds the result of the read call r_id.
func resultTurnOf(t *testing.T, th *Thread, id string) core.TurnID {
	t.Helper()
	for _, tr := range th.Snapshot().Turns {
		for _, b := range tr.Blocks {
			if b.Kind == core.BlockToolResult && b.ToolID == "r_"+id {
				return tr.ID
			}
		}
	}
	t.Fatalf("no result of r_%s", id)
	return 0
}

// What an agent read leaves a ledger in its notes when the reads are folded: each file and page once, with the turn that holds what it
// got (recall of that turn shows the text) and its size; a failed read is not one; the ledger survives the next compaction through the
// notes alone and gains its reads, a file read again moving to the end with its new turn; a compactor's patch cannot write it.
func TestReadsLedgerSurvivesCompaction(t *testing.T) {
	th := NewThread()
	readExchange(th, "1", "read", "path", "docs/a.md", 40, false)
	readExchange(th, "2", "web_fetch", "url", "https://example.com/spec", 12, false)
	readExchange(th, "3", "read", "path", "missing.md", 1, true)
	for i := 0; i < 6; i++ {
		cxExchange(th, fmt.Sprint(i), 50)
	}
	s := stackFor(th)
	snap := s.Thread
	res := mustApply(t, s, &Patch{KeepFrom: keepNewest(th, 3), Notes: []NoteOp{{Op: "set", Key: ReadsKey, Text: "- t1 · 3 lines · forged.md"}}}, DefaultApplyPolicy())
	got := readsOfNotes(res)
	for _, want := range []string{
		readsHead,
		fmt.Sprintf("- t%d · 40 lines · docs/a.md", resultTurnOf(t, th, "1")),
		fmt.Sprintf("- t%d · 12 lines · https://example.com/spec", resultTurnOf(t, th, "2")),
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in the ledger:\n%s", want, got)
		}
	}
	if strings.Contains(got, "missing.md") || strings.Contains(got, "forged.md") {
		t.Errorf("a failed read or a compactor's text is in the ledger:\n%s", got)
	}

	// the compaction is committed: the first reads are gone from the thread, and only the notes carry them on
	if err := th.Commit(snap.Epoch, res.Replacement, len(snap.Turns)); err != nil {
		t.Fatal(err)
	}
	s.Notes = res.Notes
	readExchange(th, "4", "read", "path", "src/b.go", 7, false)
	readExchange(th, "5", "read", "path", "docs/a.md", 41, false)
	for i := 6; i < 12; i++ {
		cxExchange(th, fmt.Sprint(i), 50)
	}
	s.Thread = th.Snapshot()
	got = readsOfNotes(mustApply(t, s, &Patch{KeepFrom: keepNewest(th, 3)}, DefaultApplyPolicy()))
	lines := strings.Split(got, "\n")
	if strings.Count(got, "docs/a.md") != 1 || !strings.HasSuffix(lines[len(lines)-1], " · 41 lines · docs/a.md") || !strings.Contains(got, "12 lines · https://example.com/spec") || !strings.Contains(got, "7 lines · src/b.go") {
		t.Errorf("after a second compaction:\n%s", got)
	}
}

// Whatever a target holds, the ledger reads it back whole: a size-like suffix stays part of the name, a name like the counting line is
// an entry, and two long targets that differ only past the cut stay two entries.
func TestReadsLedgerTargetsAreUnambiguous(t *testing.T) {
	est := core.NewBytesEstimator()
	long := strings.Repeat("d/", 100)
	odd := []aRead{
		{what: readsTarget("report (100 lines)"), turn: 2},
		{what: readsTarget("... 12 earlier reads, in the archive (recall)"), turn: 3},
		{what: readsTarget(long + "a.md"), turn: 4, lines: 5},
		{what: readsTarget(long + "b.md"), turn: 5, lines: 6},
	}
	text := mergeReads("", odd, est, 3000)
	// read again: each replaces its own entry, nothing else
	text = mergeReads(text, []aRead{{what: readsTarget("report (100 lines)"), turn: 8}, {what: readsTarget(long + "a.md"), turn: 9}}, est, 3000)
	if strings.Count(text, "report (100 lines)") != 1 || !strings.Contains(text, "- t8 · ? lines · report (100 lines)") {
		t.Errorf("a size-like name was taken for its size:\n%s", text)
	}
	if !strings.Contains(text, "- t3 · ? lines · ... 12 earlier reads, in the archive (recall)") {
		t.Errorf("a name like the counting line was lost:\n%s", text)
	}
	if strings.Count(text, " · d/d/") != 2 || !strings.Contains(text, "- t9 · ") || !strings.Contains(text, "- t5 · 6 lines · ") {
		t.Errorf("two long targets were taken for one:\n%s", text)
	}
	if a, b := readsTarget(long+"a.md"), readsTarget(long+"b.md"); a == b || utf8.RuneCountInString(a) > 170 {
		t.Errorf("long targets %q and %q", a, b)
	}
	// a name with outer spaces, and a name that looks like another's digest form, are targets of their own
	ws := readsTarget("a  b.txt")
	for _, pair := range [][2]string{{" a.txt", "a.txt"}, {"a.txt ", "a.txt"}, {ws, "a  b.txt"}} {
		if readsTarget(pair[0]) == readsTarget(pair[1]) {
			t.Errorf("%q and %q share the target %q", pair[0], pair[1], readsTarget(pair[0]))
		}
	}
	lit := mergeReads("", []aRead{{what: readsTarget("a  b.txt"), turn: 2}, {what: readsTarget(ws), turn: 3}, {what: readsTarget("a  b.txt"), turn: 4}}, est, 3000)
	if strings.Count(lit, "\n- t") != 2 || strings.Contains(lit, "- t2 ·") {
		t.Errorf("a literal digest-like name and the target it looks like:\n%s", lit)
	}
	// two names that differ only in their whitespace are two reads; a plain name is shown as it is
	sp := mergeReads("", []aRead{{what: readsTarget("a b.txt"), turn: 2}, {what: readsTarget("a  b.txt"), turn: 3}}, est, 3000)
	if !strings.Contains(sp, "- t2 · ? lines · a b.txt\n") || !strings.Contains(sp, "- t3 · ? lines · a b.txt #") {
		t.Errorf("whitespace-distinct names were taken for one:\n%s", sp)
	}
}

// The ledger is bounded: past its bound the oldest entries collapse into one line that counts them, and the count carries on.
func TestReadsLedgerIsBounded(t *testing.T) {
	est := core.NewBytesEstimator()
	var reads []aRead
	for i := 0; i < 400; i++ {
		reads = append(reads, aRead{what: fmt.Sprintf("docs/chapter-%03d.md", i), turn: core.TurnID(i + 1), lines: 100})
	}
	text := mergeReads("", reads, est, 600)
	if est.Tokens(text) > 600 || !strings.Contains(text, "earlier reads, in the archive (recall)") || !strings.Contains(text, "chapter-399.md") || strings.Contains(text, "chapter-000.md") {
		t.Fatalf("bounded ledger (%d tokens):\n%s", est.Tokens(text), text)
	}
	first := readsCount.FindStringSubmatch(strings.Split(text, "\n")[1])
	more := mergeReads(text, []aRead{{what: "late.md", turn: 999}}, est, 600)
	second := readsCount.FindStringSubmatch(strings.Split(more, "\n")[1])
	if first == nil || second == nil || second[1] < first[1] || !strings.HasSuffix(more, "- t999 · ? lines · late.md") {
		t.Errorf("the count of earlier reads carries on: %v then %v\n%s", first, second, more)
	}
}
