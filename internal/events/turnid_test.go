package events

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
)

// A reader that wants only a turn's id reads it from the line a Log wrote (Head.TurnID) and gets the id the turn has; a line of
// another shape says it cannot, and the reader decodes it.
func TestHeadTurnIDReadsTheIDALogWrote(t *testing.T) {
	dir := t.TempDir()
	l, err := Open(dir, "s")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []core.TurnID{1, 42, 1 << 40} {
		if _, err := l.Emit("main", TypeTurnAppend, core.Turn{ID: id, Role: core.RoleUser, Blocks: []core.Block{core.Text(`"data":{"id":7}`)}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	var got []uint64
	err = ScanFilter(filepath.Join(dir, "events.jsonl"), func(h Head) bool {
		if h.Type != TypeTurnAppend {
			return false
		}
		id, ok := h.TurnID()
		if !ok {
			t.Errorf("no id read from %s", h.Line)
		}
		got = append(got, id)
		return false
	}, func(Event) error { t.Error("a line keep turned away was decoded"); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if want := []uint64{1, 42, 1 << 40}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("ids %v, want %v", got, want)
	}

	for _, line := range []string{
		`{"seq":1,"type":"turn.append","data":{"role":"user","id":3}}`, // the id is not first
		`{"seq":1,"type":"turn.append","data":{"id":"3"}}`,
		`{"seq":1,"type":"turn.append","data":{"id":}}`,
		`{"seq":1,"type":"turn.append","data":{"id":3`,
		`{"seq":1,"type":"turn.append","data":{"id":3.5}}`,
		`{"seq":1,"type":"turn.append","data":{"id":12345678901234567890}}`, // more than an id holds
		`{"seq":1,"type":"turn.append"}`,
		`{"seq":1,"type":"turn.append","data":{"id":900,"role":}}`, // damaged after the id
	} {
		if id, ok := (Head{Line: []byte(line)}).TurnID(); ok {
			t.Errorf("%s: read id %d", line, id)
		}
	}
	// The line keep sees is the line as written, also for one whose envelope is read by decoding it first.
	path := filepath.Join(t.TempDir(), "events.jsonl")
	odd := `{"data":{"id":9},"type":"turn.append","seq":1,"ts":"2026-01-02T03:04:05Z","session":"s","agent":"main"}`
	if err := os.WriteFile(path, []byte(odd+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = ScanFilter(path, func(h Head) bool {
		if !strings.Contains(string(h.Line), `"data":{"id":9}`) || h.Agent != "main" {
			t.Errorf("head %+v, line %s", h, h.Line)
		}
		if id, ok := h.TurnID(); !ok || id != 9 {
			t.Errorf("id %d %v", id, ok)
		}
		return false
	}, func(Event) error { return nil })
}
