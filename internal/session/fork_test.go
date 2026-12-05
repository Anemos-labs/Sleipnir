package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/events"
)

// writeForkLog writes a session log of the given events (seq is their position from 1) into dir.
func writeForkLog(t *testing.T, dir string, evs ...events.Event) {
	t.Helper()
	var b strings.Builder
	for i, e := range evs {
		e.Seq = uint64(i + 1)
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestForkLogKeepsTheConversationBeforeThePoint(t *testing.T) {
	home := t.TempDir()
	src := filepath.Join(home, "src")
	blobs, err := events.NewDirBlobs(filepath.Join(src, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	turn := func(id int, role, text string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"id":%d,"role":%q,"blocks":[{"kind":"text","text":%q}]}`, id, role, text))
	}
	// the newest snapshot holds all four turns; the one of the first turn was dropped when it was superseded, as an agent does
	full, _ := json.Marshal(map[string]any{"version": 1, "agent": RootAgent, "turns": []json.RawMessage{turn(1, "user", "one"), turn(2, "assistant", "ok"), turn(3, "user", "two"), turn(4, "assistant", "ok")}, "next_turn": 5, "requests": 2})
	latest, err := blobs.Put(full)
	if err != nil {
		t.Fatal(err)
	}
	snapEv := func(h string) events.Event {
		return events.Event{Type: events.TypeAgentSnapshot, Agent: RootAgent, Data: json.RawMessage(`{"blob":"` + h + `"}`)}
	}
	writeForkLog(t, src,
		events.Event{Type: events.TypeSessionStart, Data: json.RawMessage(`{"root":"/p"}`)},                 // 1
		events.Event{Type: events.TypeUserInput, Agent: RootAgent, Data: json.RawMessage(`{"text":"one"}`)}, // 2
		events.Event{Type: events.TypeTurnAppend, Agent: RootAgent, Data: turn(1, "user", "one")},           // 3
		events.Event{Type: events.TypeTurnAppend, Agent: RootAgent, Data: turn(2, "assistant", "ok")},       // 4
		snapEv("0000000000000000000000000000000000000000000000000000000000000000"),                          // 5: its blob is gone
		events.Event{Type: events.TypeUserInput, Agent: RootAgent, Data: json.RawMessage(`{"text":"two"}`)}, // 6
		events.Event{Type: events.TypeTurnAppend, Agent: RootAgent, Data: turn(3, "user", "two")},           // 7
		events.Event{Type: events.TypeTurnAppend, Agent: RootAgent, Data: turn(4, "assistant", "ok")},       // 8
		snapEv(string(latest)), // 9
	)
	before, _ := os.ReadFile(filepath.Join(src, "events.jsonl"))

	id, dir, fresh, err := ForkLog(home, src, 6) // before the second message
	if err != nil {
		t.Fatal(err)
	}
	if fresh || !ValidID(id) || dir != filepath.Join(SessionsDir(home), id) {
		t.Errorf("the fork is %q in %q, fresh %v", id, dir, fresh)
	}
	if !Resumable(dir) {
		t.Error("the fork can be resumed")
	}
	snap, err := agent.LatestSnapshot(dir, RootAgent)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Turns) != 2 || snap.Turns[1].ID != 2 || snap.NextTurn != 3 {
		t.Errorf("the fork's conversation is %+v, next %d; want the first two turns", snap.Turns, snap.NextTurn)
	}
	var seqs []uint64
	_ = events.Scan(filepath.Join(dir, "events.jsonl"), func(e events.Event) error { seqs = append(seqs, e.Seq); return nil })
	if len(seqs) != 7 || seqs[4] != 5 || seqs[5] != 6 || seqs[6] != 7 {
		t.Errorf("the fork holds the events %v, want 1 to 5, its snapshot and its end", seqs)
	}
	// a copy nobody went on with is not a run that was interrupted
	if sum := Summarize(filepath.Join(dir, "events.jsonl")); sum.Open || sum.EndReason != EndFork {
		t.Errorf("the fork's run is open %v, ended by %q", sum.Open, sum.EndReason)
	}
	if rs, err := ListRecordedDir(SessionsDir(home), time.Now().Add(time.Hour)); err != nil || len(rs) != 1 || rs[0].Interrupted {
		t.Errorf("the fork is listed as %+v, %v; want one session, not interrupted", rs, err)
	}
	if after, _ := os.ReadFile(filepath.Join(src, "events.jsonl")); string(after) != string(before) {
		t.Error("the source log was changed")
	}

	// before the first message the conversation is empty
	_, first, fresh, err := ForkLog(home, src, 2)
	if err != nil || !fresh || !Resumable(first) {
		t.Errorf("a fork before the first message: fresh %v, resumable %v, %v", fresh, Resumable(first), err)
	}
	if snap, err := agent.LatestSnapshot(first, RootAgent); err != nil || len(snap.Turns) != 0 {
		t.Errorf("its conversation: %+v, %v", snap, err)
	}

	// a point the log does not reach is refused, and nothing is left behind
	n := len(mustDir(t, SessionsDir(home)))
	if _, _, _, err := ForkLog(home, src, 99); err == nil {
		t.Error("a point past the log was accepted")
	}
	if _, _, _, err := ForkLog(home, src, 0); err == nil {
		t.Error("no point was accepted")
	}
	if m := len(mustDir(t, SessionsDir(home))); m != n {
		t.Errorf("a refused fork left %d directories behind", m-n)
	}
}

// mustDir lists a directory.
func mustDir(t *testing.T, dir string) []os.DirEntry {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return ents
}
