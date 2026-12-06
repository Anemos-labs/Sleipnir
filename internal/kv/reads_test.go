package kv

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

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

// What an agent read leaves a ledger in its notes when the reads are folded: each file and page once, with the turn of its newest read
// and its size; a failed read is not one; the ledger survives the next compaction and gains its reads, a file read again moving to the
// end with its new turn; a compactor's patch cannot write it.
func TestReadsLedgerSurvivesCompaction(t *testing.T) {
	th := NewThread()
	readExchange(th, "1", "read", "path", "docs/a.md", 40, false)
	readExchange(th, "2", "web_fetch", "url", "https://example.com/spec", 12, false)
	readExchange(th, "3", "read", "path", "missing.md", 1, true)
	for i := 0; i < 6; i++ {
		cxExchange(th, fmt.Sprint(i), 50)
	}
	s := stackFor(th)
	res := mustApply(t, s, &Patch{KeepFrom: keepNewest(th, 3), Notes: []NoteOp{{Op: "set", Key: ReadsKey, Text: "- forged.md · t1"}}}, DefaultApplyPolicy())
	got := readsOfNotes(res)
	for _, want := range []string{readsHead, "- docs/a.md (40 lines) · t", "- https://example.com/spec (12 lines) · t"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in the ledger:\n%s", want, got)
		}
	}
	if strings.Contains(got, "missing.md") || strings.Contains(got, "forged.md") {
		t.Errorf("a failed read or a compactor's text is in the ledger:\n%s", got)
	}

	// the next compaction: the ledger is kept, a new read joins it, a file read again moves to the end
	s.Notes = res.Notes
	readExchange(th, "4", "read", "path", "src/b.go", 7, false)
	readExchange(th, "5", "read", "path", "docs/a.md", 41, false)
	for i := 6; i < 12; i++ {
		cxExchange(th, fmt.Sprint(i), 50)
	}
	s.Thread = th.Snapshot()
	got = readsOfNotes(mustApply(t, s, &Patch{KeepFrom: keepNewest(th, 3)}, DefaultApplyPolicy()))
	lines := strings.Split(got, "\n")
	if strings.Count(got, "docs/a.md") != 1 || !strings.HasPrefix(lines[len(lines)-1], "- docs/a.md (41 lines)") || !strings.Contains(got, "- https://example.com/spec") || !strings.Contains(got, "- src/b.go (7 lines)") {
		t.Errorf("after a second compaction:\n%s", got)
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
	if first == nil || second == nil || second[1] < first[1] || !strings.HasSuffix(more, "- late.md · t999") {
		t.Errorf("the count of earlier reads carries on: %v then %v\n%s", first, second, more)
	}
}
