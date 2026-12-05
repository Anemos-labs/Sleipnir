package translate

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/tui/state"
)

// feedCase is an event that the terminal's feed has a line for and the page shows as a system row: the row's glyph, text and agent
// ("" text: the event has no row).
type feedCase struct {
	name       string
	agent, typ string
	data       map[string]any
	glyph      string
	text       string
	ag         string
}

// feedCases are the events whose rows are the State's feed lines, in the shapes the producers write (internal/tree, internal/agent,
// internal/tools/shell, internal/session).
var feedCases = []feedCase{
	{"a child started", "c1", "agent.spawn", spawn("c1", "main", "code", 1),
		"+", "started c1 (code, p/m2) · Write shop/catalogue and run its tests.", "c1"},
	{"a child of a child started", "c2", "agent.spawn", spawn("c2", "c1", "test", 2),
		"+", "started c2 (test, p/m2) for c1 · Write shop/catalogue and run its tests.", "c2"},
	{"a child queued", "c1", "agent.state", map[string]any{"id": "c1", "state": "queued"}, "", "", ""},
	{"a child's turn started", "c1", "agent.state", map[string]any{"id": "c1", "state": "running", "turn": 1}, "", "", ""},
	{"a child finished", "c1", "agent.state", map[string]any{"id": "c1", "state": "idle", "turn": 1, "report": "the catalogue is done"},
		"✓", "c1 finished · the catalogue is done", "c1"},
	{"a child finished a second turn", "c1", "agent.state", map[string]any{"id": "c1", "state": "idle", "turn": 2, "report": "fixed"},
		"✓", "c1 finished (turn 2) · fixed", "c1"},
	{"a child failed", "c1", "agent.state", map[string]any{"id": "c1", "state": "failed", "turn": 1, "error": "provider: 500"},
		"✗", "c1 failed · provider: 500", "c1"},
	{"a child cancelled", "c1", "agent.state", map[string]any{"id": "c1", "state": "cancelled", "turn": 1, "stop": "cancelled"},
		"■", "c1 was cancelled", "c1"},
	{"a child closed", "c1", "agent.state", map[string]any{"id": "c1", "state": "closed"}, "■", "c1 was closed", "c1"},
	{"a child's worktree", "c1", "agent.worktree", map[string]any{"id": "c1", "dir": "/state/c1", "base": "abc"}, "", "", ""},
	{"a merge", "c1", "agent.merge", map[string]any{"id": "c1", "applied": []string{"a.go", "b.go"}, "into": "main"},
		"▸", "merged 2 files of c1 into main · a.go, b.go", "c1"},
	{"a merge with a conflict", "c1", "agent.merge", map[string]any{"id": "c1", "applied": []string{"a.go"}, "conflicts": []string{"b.go"}, "into": "main"},
		"⚠", "c1's merge into main left 1 conflict · b.go", "c1"},
	{"a merge that did not happen", "c1", "agent.merge", map[string]any{"id": "c1", "error": "the parent's directory is not clean"},
		"✗", "c1's changes could not be merged into its parent · the parent's directory is not clean", "c1"},
	{"the budget spent", "", "swarm.budget", map[string]any{"budget_usd": 1.0, "spent_usd": 1.02},
		"⚠", "the budget of $1.00 is spent: running agents were stopped · $1.02 spent", ""},
	{"the budget nearly spent", "", "swarm.budget_low", map[string]any{"budget_usd": 1.0, "spent_usd": 0.9, "workers": 2},
		"⚠", "the budget of $1.00 is nearly spent: nothing new starts and 2 running agent(s) were asked to finish · $0.90 spent", ""},
	{"a panic of an output sink", "harness", "sink.panic", map[string]any{"agent": "c1", "panic": "index out of range [3] with length 2"},
		"✗", "a panic in c1's output sink was recovered · index out of range [3] with length 2", "c1"},
	{"a compaction rejected", "c1", "compact.reject", map[string]any{"stage": "stale", "reason": "the thread moved while the patch was made"},
		"⚠", "compaction rejected (stale) · the thread moved while the patch was made", "c1"},
	// routine: the mechanical compaction that follows says why on its own line
	{"a compactor's patch that was unusable", "c1", "compact.reject", map[string]any{"stage": "model_patch", "reason": "the patch dropped the last user turn", "fallback": "mechanical"},
		"", "", ""},
	{"a new epoch of the shared prefix", "harness", "layer.commit", map[string]any{"scope": "shared-epoch", "reason": "the constitution changed", "hash": "abc123def456"},
		"↻", "the shared prefix was re-written: a new epoch · the constitution changed", ""},
	{"an agent that took the new prefix", "c1", "layer.commit", map[string]any{"scope": "shared-sync", "reason": "the agent took the new prefix"}, "", "", ""},
	{"a background job that finished", "c1", "tool.job", map[string]any{"id": "j1", "agent": "c1", "command": "npm run build", "status": "finished", "exit": 0, "duration_ms": 61000},
		"✓", "background job j1 finished: npm run build · 1m01s", "c1"},
	{"a background job that exited with an error", "c1", "tool.job", map[string]any{"id": "j2", "agent": "c1", "command": "go test ./...", "status": "finished", "exit": 2, "duration_ms": 4200},
		"✗", "background job j2 exited 2: go test ./... · 4.2 s", "c1"},
	{"a background job that was killed", "c1", "tool.job", map[string]any{"id": "j3", "agent": "c1", "command": "sleep 600", "status": "killed", "duration_ms": 12000},
		"✗", "background job j3 was killed: sleep 600 · 12 s", "c1"},
	{"a background job that started", "c1", "tool.job", map[string]any{"id": "j4", "agent": "c1", "command": "sleep 600", "status": "started"}, "", "", ""},
}

// feedLog is the start of a session, and the case's event.
func feedLog(tc feedCase) []events.Event {
	b := newLog(t0)
	b.add(time.Second, "", "session.start", map[string]any{"model": "m1", "root": "/work"})
	b.add(time.Second, tc.agent, tc.typ, tc.data)
	return b.evs
}

// Each of these events becomes a system row of the main agent's channel that says what the terminal's feed says for it, in a hosted
// (followed) log and in a replayed one, with the agent it is about; the events that write no line of the feed write no row. The words are
// the State's own: the same events folded into a State of their own give the same line.
func TestFeedLinesBecomeSystemRows(t *testing.T) {
	for _, tc := range feedCases {
		t.Run(tc.name, func(t *testing.T) {
			evs := feedLog(tc)
			var ref *state.State
			if tc.text != "" {
				ref = state.New()
				for _, e := range evs {
					ref.Apply(e)
				}
			}
			for _, logOnly := range []bool{false, true} {
				h := translateLog(t, evs, "/work", logOnly)
				raws := h.raws()
				checkStream(t, raws)
				rows := ofKind(h.decoded(), "sys")
				if tc.text == "" {
					if len(rows) != 0 {
						t.Fatalf("logOnly %v: rows for an event without a line of the feed: %v", logOnly, rows)
					}
					continue
				}
				if len(rows) != 1 {
					t.Fatalf("logOnly %v: %d system rows: %v", logOnly, len(rows), rows)
				}
				r := rows[0]
				if r["ch"] != "main" || r["glyph"] != tc.glyph || r["text"] != tc.text {
					t.Errorf("logOnly %v: the row is %v, want %s %q", logOnly, r, tc.glyph, tc.text)
				}
				if got, _ := r["ag"].(string); got != tc.ag {
					t.Errorf("logOnly %v: the row is about %q, want %q", logOnly, got, tc.ag)
				}
				feed := ref.Snapshot().Feed
				last := feed[len(feed)-1]
				if want := last.Text + " · " + last.Detail; last.Detail == "" && r["text"] != last.Text || last.Detail != "" && r["text"] != want {
					t.Errorf("logOnly %v: the terminal's line is %q (%q), the page says %q", logOnly, last.Text, last.Detail, r["text"])
				}
			}
		})
	}
}

// The rows of these events are in the history of a resumed session, at t 0 with their real time, and in a Replay of the recorded log.
func TestFeedRowsAreInTheHistoryAndTheReplay(t *testing.T) {
	b := newLog(t0)
	b.add(time.Second, "", "session.start", map[string]any{"model": "m1", "root": "/work"})
	b.add(time.Second, "c1", "agent.spawn", map[string]any{"id": "c1", "parent": "main", "work": "code", "model": "m1", "depth": 1})
	b.add(time.Second, "c1", "agent.state", map[string]any{"id": "c1", "state": "idle", "turn": 1, "report": "done"})
	b.add(time.Second, "c1", "agent.merge", map[string]any{"id": "c1", "applied": []string{"a.go"}, "into": "main"})
	b.add(time.Second, "", "session.end", map[string]any{})
	dir := t.TempDir()
	var buf []byte
	for _, e := range b.evs {
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(append(buf, line...), '\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), buf, 0o600); err != nil {
		t.Fatal(err)
	}
	want := []string{"started c1 (code, m1)", "c1 finished · done", "merged 1 file of c1 into main · a.go"}
	texts := func(raws []string) (out []string) {
		for _, r := range raws {
			var e map[string]any
			if err := json.Unmarshal([]byte(r), &e); err != nil {
				t.Fatal(err)
			}
			if e["k"] == "sys" {
				out = append(out, e["text"].(string))
			}
		}
		return out
	}

	raws, err := Replay(context.Background(), dir, Config{Tab: "r", Root: "/work"})
	if err != nil {
		t.Fatal(err)
	}
	var replayed []string
	for _, r := range raws {
		replayed = append(replayed, string(r))
	}
	if got := texts(replayed); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the replay's rows: %q, want %q", got, want)
	}

	h := newHarness(t, Config{Root: "/work"})
	h.set(t0.Add(time.Hour))
	log := openLog(t, dir, "s1", h.now)
	detach := h.tr.Attach(log, dir)
	defer detach()
	var history []string
	for _, e := range h.decoded() {
		if e["k"] == "sys" {
			if e["t"] != 0.0 || e["at"] == nil {
				t.Errorf("a row of the history is not at t 0 with its real time: %v", e)
			}
			history = append(history, e["text"].(string))
		}
	}
	if strings.Join(history, "\n") != strings.Join(want, "\n") {
		t.Errorf("the history's rows: %q, want %q", history, want)
	}
}

// Text the log carries is data: escape sequences, control and bidirectional characters are removed, a secret is masked, markup stays
// text, and a row is one line of at most 300 characters, whichever field the text came in.
func TestFeedRowsPassHostileTextAsData(t *testing.T) {
	hostile := "<script>window.__pwn=1</script>\x1b[2J\x1b]52;c;ZXZpbA==\x07 ‮gnp.exe key=" + secret + "​\nsecond line " + strings.Repeat("x", 2000)
	for _, tc := range []feedCase{
		{agent: "c1", typ: "agent.spawn", data: map[string]any{"id": "c1", "parent": "main", "work": "code", "prompt": hostile}},
		{agent: "c1", typ: "agent.state", data: map[string]any{"id": "c1", "state": "failed", "error": hostile}},
		{agent: "c1", typ: "agent.merge", data: map[string]any{"id": "c1", "error": hostile}},
		{agent: "harness", typ: "sink.panic", data: map[string]any{"agent": "<img src=x onerror=alert(1)>", "panic": hostile}},
		{agent: "c1", typ: "compact.reject", data: map[string]any{"stage": "<b>stage</b>", "reason": hostile}},
		{agent: "harness", typ: "layer.commit", data: map[string]any{"scope": "shared-epoch", "reason": hostile}},
		{agent: "c1", typ: "tool.job", data: map[string]any{"id": "<i>j</i>", "agent": "c1", "command": hostile, "status": "finished", "exit": 1}},
		{agent: "c1", typ: "agent.state", data: map[string]any{"state": "closed"}},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			if tc.typ == "agent.state" && tc.data["state"] == "closed" {
				tc.agent = hostile // an agent id is data too
			}
			h := translateLog(t, feedLog(tc), "/work", false)
			rows := ofKind(h.decoded(), "sys")
			if len(rows) != 1 {
				t.Fatalf("%d rows: %v", len(rows), rows)
			}
			raw := string(lines(h.raws()))
			for _, bad := range []string{"\x1b", "\u001b", "‮", "​", "\x07", secret, "<script>", "<img", "<b>", "<i>"} {
				if strings.Contains(raw, bad) {
					t.Errorf("the output carries %q: %s", bad, raw)
				}
			}
			txt, _ := rows[0]["text"].(string)
			if n := utf8.RuneCountInString(txt); n == 0 || n > capReason || strings.ContainsAny(txt, "\n\r") {
				t.Errorf("the row is %d characters on %d lines", n, strings.Count(txt, "\n")+1)
			}
		})
	}
}

// A flood of these events is held to the rate limit of notices: 20 rows in 10 seconds, and one row counts the rest; the journal does not
// grow with the flood.
func TestFeedRowsAreLimited(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	b := newLog(t0)
	h.feed(b.add(time.Second, "", "session.start", map[string]any{"model": "m1", "root": "/work"}))
	for i := 0; i < 500; i++ {
		h.feed(b.add(5*time.Millisecond, "c1", "tool.job", map[string]any{"id": "j", "agent": "c1", "command": "make", "status": "finished", "exit": 0, "duration_ms": 10}))
	}
	h.advance(11 * time.Second)
	rows := ofKind(h.decoded(), "sys")
	if len(rows) != 21 || rows[20]["text"] != "480 more notices" {
		t.Fatalf("%d rows, the last %v", len(rows), rows[len(rows)-1])
	}
	// The row that counts them opens to show them: the first hundred, then how many more the log keeps.
	more, _ := rows[20]["more"].([]any)
	if len(more) != heldMax+1 {
		t.Fatalf("the counting row lists %d lines", len(more))
	}
	first, last := more[0].(map[string]any), more[heldMax].(map[string]any)
	if first["text"] != rows[19]["text"] || first["glyph"] != rows[19]["glyph"] || first["ag"] != "c1" {
		t.Errorf("the first held line is %v, want the line of the 21st job", first)
	}
	if last["text"] != "380 more: the session's log keeps them" {
		t.Errorf("the last line is %v", last)
	}
}

// A child agent's start, end and merge are part of the conversation: a wide fan-out has every one of its rows however fast they come,
// and they leave the rate limit of notices to the notices.
func TestChildLifecycleRowsAreNotLimited(t *testing.T) {
	h := newHarness(t, Config{Root: "/work", StartedAt: t0})
	b := newLog(t0)
	h.feed(b.add(time.Second, "", "session.start", map[string]any{"model": "m1", "root": "/work"}))
	const n = 30
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("c%d", i)
		h.feed(b.add(time.Millisecond, id, "agent.spawn", spawn(id, "main", "code", 1)))
	}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("c%d", i)
		h.feed(b.add(time.Millisecond, id, "agent.state", map[string]any{"id": id, "state": "idle", "turn": 1, "report": "done"}))
		h.feed(b.add(time.Millisecond, id, "agent.merge", map[string]any{"id": id, "applied": []string{id + ".go"}, "into": "main"}))
	}
	for i := 0; i < gateMax; i++ {
		h.feed(b.add(time.Millisecond, "", "notice", map[string]any{"level": "info", "msg": fmt.Sprintf("mcp: server %d started", i)}))
	}
	h.advance(11 * time.Second)
	rows := ofKind(h.decoded(), "sys")
	if len(rows) != 3*n+gateMax {
		t.Fatalf("%d rows, want %d (every child's start, end and merge, and the notices): the last %v", len(rows), 3*n+gateMax, rows[len(rows)-1])
	}
	for _, r := range rows {
		if strings.Contains(r["text"].(string), "more notice") {
			t.Fatalf("a row counts held-back lines: %v", r)
		}
	}
}
