package app

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/tui/cell"
	"github.com/anemos-labs/sleipnir/internal/tui/input"
	"github.com/anemos-labs/sleipnir/internal/tui/state"
	"github.com/anemos-labs/sleipnir/internal/tui/state/statetest"
	"github.com/anemos-labs/sleipnir/internal/tui/widget"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// demoSnapshot is the end of the recorded demo session of an older release, folded.
func demoSnapshot(t *testing.T) *state.Snapshot {
	t.Helper()
	st, err := state.Fold(statetest.DemoLogFile(t))
	if err != nil {
		t.Fatal(err)
	}
	return st.Snapshot()
}

// plainText is the text of the lines, one to a row.
func plainText(lines []cell.Line) string {
	var b strings.Builder
	for _, l := range lines {
		for _, sp := range l {
			b.WriteString(sp.Text)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// golden compares got with testdata/<name>, or rewrites it with -update.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run the test with -update to write it)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from what is drawn (run the test with -update and read the diff):\n--- got\n%s", path, got)
	}
}

// treeLog is a session with a tree of agents: the main agent starts three children, one of them starts its own, one finishes and is
// merged, one fails, one is still at work, one waits for a slot.
func treeLog(b *statetest.Builder) []events.Event {
	out := sessionLog(b, 1, 0)
	add := func(e ...events.Event) { out = append(out, e...) }
	b.Advance(time.Second)
	add(b.Spawn("auth-1", "main", "code"), b.Spawn("docs-2", "main", "docs"), b.Spawn("look-3", "main", "review"))
	add(b.TreeState("auth-1", "running", 1, "", 0, ""), b.TreeState("docs-2", "running", 1, "", 0, ""), b.TreeState("look-3", "running", 1, "", 0, ""))
	add(b.Request("auth-1", "a1", "mock-1", "pk2"), b.Response("auth-1", "a1", "mock-1", 900, 3000, 0, 120, 0.0042))
	add(b.Call("auth-1", "c1", "agent", map[string]any{"action": "spawn", "work": "test", "name": "auth-tests", "prompt": "cover the refresh"}))
	add(b.Spawn("auth-tests-4", "auth-1", "test"))
	add(b.Call("auth-tests-4", "t1", "bash", map[string]any{"command": "go test ./auth/..."}))
	add(b.Request("docs-2", "d1", "mock-1", "pk3"), b.Response("docs-2", "d1", "mock-1", 500, 3000, 0, 300, 0.0021))
	add(b.Merge("docs-2", "main", []string{"docs/auth.md", "README.md"}, nil))
	add(b.TreeState("docs-2", "idle", 1, "Documented the token refresh in docs/auth.md.", 0.0021, ""))
	add(b.TreeState("look-3", "failed", 1, "", 0.0009, "provider: rate limited"))
	return out
}

// The tree draws every agent under the one that started it, with how it stands, its kind of work, its model and its cost, and the
// last thing it did; at 60 and 120 columns, in colour and in ASCII, no line is wider than the width.
func TestAgentTreeGolden(t *testing.T) {
	b := statetest.NewBuilder()
	st := state.New()
	for _, e := range treeLog(b) {
		st.Apply(e)
	}
	sn := st.Snapshot()
	var all strings.Builder
	for _, c := range []struct {
		w     int
		ascii bool
	}{{60, false}, {120, false}, {60, true}} {
		lines, _ := agentTree(sn, c.w, widget.DefaultPalette(), c.ascii, "")
		for i, l := range lines {
			if l.Width() > c.w {
				t.Errorf("width %d line %d is %d wide: %q", c.w, i, l.Width(), l.Plain())
			}
			if c.ascii {
				for _, r := range l.Plain() {
					if r > 0x7e {
						t.Fatalf("ASCII tree has %q: %q", r, l.Plain())
					}
				}
			}
		}
		all.WriteString("--- width " + strconv.Itoa(c.w))
		if c.ascii {
			all.WriteString(" ascii")
		}
		all.WriteString("\n" + plainText(lines))
	}
	s := all.String()
	for _, want := range []string{"main", "├─ ● auth-1", "│  └─ ● auth-tests-4", "✓ docs-2", "merged 2 files", "✗ look-3", "failed", "provider: rate limited", "bash go test ./auth/..."} {
		if !strings.Contains(s, want) {
			t.Errorf("the tree lacks %q:\n%s", want, s)
		}
	}
	golden(t, "agents_tree.txt", s)
	// the chosen agent is reversed, and its line is found
	lines, at := agentTree(sn, 80, widget.DefaultPalette(), false, "docs-2")
	if at < 0 || !strings.Contains(lines[at].Plain(), "docs-2") {
		t.Fatalf("selected at %d", at)
	}
	rev := false
	for _, sp := range lines[at] {
		rev = rev || (sp.Text == "docs-2" && sp.Style.Has(cell.Reverse))
	}
	if !rev {
		t.Errorf("the chosen agent is not reversed: %+v", lines[at])
	}
	if out, at := agentTree(nil, 80, widget.DefaultPalette(), false, ""); out != nil || at != -1 {
		t.Error("no snapshot, no tree")
	}
}

// An agent's row says what it cost itself, and an agent whose children cost something says also what it and they cost together,
// labelled, as the page's Agents tab does: a column of figures that each include the rows under them would count those twice.
func TestAgentTreeSaysOwnCostAndWithChildren(t *testing.T) {
	b := statetest.NewBuilder()
	st := state.New()
	for _, e := range treeLog(b) {
		st.Apply(e)
	}
	lines, _ := agentTree(st.Snapshot(), 120, widget.MonoPalette(), false, "")
	row := func(id string) string {
		for _, l := range lines {
			if strings.Contains(l.Plain(), " "+id+" ") || strings.HasPrefix(l.Plain(), id+" ") {
				return l.Plain()
			}
		}
		t.Fatalf("no row of %s:\n%s", id, plainText(lines))
		return ""
	}
	if r := row("docs-2"); !strings.Contains(r, widget.USD(0.0021)) || strings.Contains(r, "with children") {
		t.Errorf("a child without children says its own cost alone: %q", r)
	}
	main := row("main")
	own := widget.USD(st.Snapshot().Agents[0].Spend().Shown())
	if !strings.Contains(main, own+" · ") || !strings.Contains(main, "with children") {
		t.Errorf("the main agent's row says %q, want its own cost (%s) and, labelled, its cost with its children", main, own)
	}
}

// altScreen reports whether the terminal is on its alternate screen, as the program writes to it from another goroutine.
func (r *chatRig) altScreen() bool {
	r.bridge.mu.Lock()
	defer r.bridge.mu.Unlock()
	return r.bridge.v.AltScreen()
}

// ctrl+g is the agents page, on the alternate screen with the prompt under it; ctrl+g again (or Esc) and the chat is back as it was.
// The footer names the key once the session has a child agent.
func TestChatCtrlGOpensTheAgentsPageAndGivesTheChatBack(t *testing.T) {
	r := startChat(t, rigOpts{cols: 110, rows: 34})
	if strings.Contains(r.visible(), "ctrl+g") {
		t.Fatalf("a session without child agents does not name the agents page:\n%s", r.visible())
	}
	r.ctrl('g')
	r.shows("ctrl+g back to the chat", "no child agents yet", "Message Sleipnir")
	if !r.altScreen() {
		t.Error("the agents page is a page of the whole screen")
	}
	r.ctrl('g')
	r.shows("Message Sleipnir")
	if r.altScreen() {
		t.Error("the alternate screen is left with the page")
	}
	b := statetest.NewBuilder()
	log := treeLog(b)
	r.at(b.Now().Add(2 * time.Second))
	r.emit(log...)
	r.shows("ctrl+g agents")
	r.submit("/agents")
	s := r.shows("ctrl+g back to the chat", "auth-tests-4", "4 child agents")
	if !strings.Contains(s, "└─") {
		t.Errorf("the page is a tree:\n%s", s)
	}
	r.special(input.Esc)
	r.shows("Message Sleipnir")
	if r.altScreen() {
		t.Error("Esc closes the page")
	}
}

// The agents page never opens by itself: the chat stays the centre while children work, and the status line says how many do.
func TestChatTheAgentsPageDoesNotOpenByItself(t *testing.T) {
	r := startChat(t, rigOpts{cols: 110, rows: 34, mainAgent: "main", tickClock: true})
	started, finish := make(chan struct{}), make(chan struct{})
	r.host.turn = func(ctx context.Context, goal string) TurnResult {
		close(started)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return TurnResult{Steps: 3}
	}
	r.submit("build it")
	<-started
	b := statetest.NewBuilder()
	log := treeLog(b)
	r.at(b.Now().Add(time.Second))
	r.emit(log...)
	r.step(100 * time.Millisecond)
	r.shows("2 agents working")
	if r.altScreen() {
		t.Fatal("a child started: the chat stays")
	}
	close(finish)
	r.until("the turn ended", func(s string) bool { return strings.Contains(s, "ctrl+g to see them") })
	if r.altScreen() {
		t.Fatal("the page opened")
	}
}

// What a child agent says is not streamed: it is printed when its message is complete, under its id, a few lines at most, and the
// whole of it is a ctrl+o away. Its tool calls are one line each, behind its id. The main agent's own words are printed as before.
func TestChatAChildsWordsAreAFewLinesUnderItsID(t *testing.T) {
	r := startChat(t, rigOpts{cols: 80, rows: 30, mainAgent: "main"})
	r.sink.Text("main", "I will start two agents.")
	r.sink.Response("main", nil, 0)
	r.sink.Text("auth-1", "Reading the auth package. ")
	if strings.Contains(r.visible(), "Reading the auth package") {
		t.Fatal("a child's words are printed before its message is complete")
	}
	long := strings.Repeat("The refresh token is rotated on every use and the old one is revoked at once. ", 6)
	r.sink.Text("auth-1", long)
	r.sink.Text("docs-2", "Docs done.")
	r.sink.Response("auth-1", nil, 0)
	r.sink.Response("docs-2", nil, 0)
	call := toolCall("c1", "bash", map[string]any{"command": "go test ./auth/..."})
	r.sink.ToolStart("auth-1", call)
	r.sink.ToolEnd("auth-1", call, okResult("ok\n", nil), 1200*time.Millisecond)
	s := r.shows("I will start two agents.", "auth-1 › Reading the auth package.", "docs-2 › Docs done.", "auth-1 › ● Bash go test ./auth/...", "ctrl+o to expand")
	if strings.Count(s, "rotated on every use") > 3 {
		t.Errorf("a child's message is clipped to a few lines:\n%s", s)
	}
	if strings.Contains(s, "  ok") {
		t.Errorf("a child's tool output is its own business:\n%s", s)
	}
	r.ctrl('o')
	r.shows("auth-1 said (whole output)")
}

// A model's reasoning is not printed as it comes: when the agent goes on to its words or a tool call, one faint line says that it
// thought and how much, and ctrl+o brings the reasoning back.
func TestChatReasoningIsOneLineAndCtrlOReadsIt(t *testing.T) {
	r := startChat(t, rigOpts{cols: 80, rows: 30, mainAgent: "main"})
	r.sink.Thinking("main", "The person wants the list sorted. ")
	if strings.Contains(r.visible(), "sorted") {
		t.Fatal("reasoning is printed as it comes")
	}
	r.sink.Thinking("main", "I will read the file first.")
	r.sink.Text("main", "Here is the sorted list.")
	r.sink.Response("main", nil, 0)
	s := r.shows("thought, 12 words (ctrl+o to read)", "Here is the sorted list.")
	if strings.Contains(s, "I will read the file first") {
		t.Errorf("the reasoning is in the scrollback:\n%s", s)
	}
	r.ctrl('o')
	r.shows("main thought", "I will read the file first.")
}

// ctrl+o lays a long paragraph of reasoning out over as many rows as it needs: its end is there, at a normal and a narrow width.
func TestChatReasoningWrapsWhenCtrlOReadsIt(t *testing.T) {
	for _, cols := range []int{80, 40} {
		r := startChat(t, rigOpts{cols: cols, rows: 40, mainAgent: "main"})
		r.sink.Thinking("main", strings.Repeat("the list must be sorted by date before it is shown, ", 4)+"ENDOFTHOUGHT")
		r.sink.Text("main", "Sorted.")
		r.sink.Response("main", nil, 0)
		r.shows("thought, ", "Sorted.")
		r.ctrl('o')
		r.shows("main thought", "ENDOFTHOUGHT")
	}
}

// A retried attempt keeps its reasoning as one faint line, as the web page keeps it as a row; the retry's words follow.
func TestChatReasoningOfARetriedAttemptStays(t *testing.T) {
	r := startChat(t, rigOpts{cols: 80, rows: 30, mainAgent: "main"})
	r.sink.Thinking("main", "first try reasoning")
	r.sink.Reset("main")
	r.sink.Text("main", "The retry answered.")
	r.sink.Response("main", nil, 0)
	r.shows("thought, 3 words (ctrl+o to read)", "The retry answered.")
}

// Reasoning left unfinished when a turn ends (cancelled, or failed before any words) is the turn's own line: the next turn's words
// do not carry it.
func TestChatReasoningOfAnEndedTurnDoesNotJoinTheNext(t *testing.T) {
	r := startChat(t, rigOpts{cols: 80, rows: 30, mainAgent: "main"})
	n := 0
	r.host.mu.Lock()
	r.host.turn = func(ctx context.Context, goal string) TurnResult {
		n++
		if n == 1 {
			r.sink.Thinking("main", "stale reasoning of the first turn")
			return TurnResult{Steps: 1, Err: context.Canceled}
		}
		r.sink.Text("main", "Second answer.")
		r.sink.Response("main", nil, 0)
		return TurnResult{Steps: 1}
	}
	r.host.mu.Unlock()
	r.submit("first")
	r.shows("thought, 6 words (ctrl+o to read)")
	r.submit("second")
	s := r.shows("Second answer.")
	if c := strings.Count(s, "thought, "); c != 1 {
		t.Errorf("%d thought lines, want the first turn's only:\n%s", c, s)
	}
}

// A child that reasoned and was cancelled before it said anything: its reasoning ends with its turn's terminal state, as a faint
// line; a child still running keeps its reasoning open.
func TestChatAChildsReasoningEndsWithItsCancelledTurn(t *testing.T) {
	r := startChat(t, rigOpts{cols: 100, rows: 30, mainAgent: "main", tickClock: true})
	started, finish := make(chan struct{}), make(chan struct{})
	r.host.turn = func(ctx context.Context, goal string) TurnResult {
		close(started)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return TurnResult{Steps: 1}
	}
	defer close(finish)
	r.submit("build it")
	<-started
	b := statetest.NewBuilder()
	log := sessionLog(b, 1, 0)
	b.Advance(time.Second)
	log = append(log, b.Spawn("acp-1", "main", "code"), b.Spawn("run-2", "main", "code"),
		b.TreeState("acp-1", "running", 1, "", 0, ""), b.TreeState("run-2", "running", 1, "", 0, ""))
	r.at(b.Now().Add(time.Second))
	r.emit(log...)
	r.sink.Thinking("acp-1", "weighing the two parsers carefully")
	r.sink.Thinking("run-2", "still reading the tokenizer")
	r.step(100 * time.Millisecond)
	r.emit(b.TreeState("acp-1", "cancelled", 1, "", 0, ""))
	r.step(100 * time.Millisecond)
	s := r.shows("thought, 5 words")
	if strings.Count(s, "thought, ") != 1 {
		t.Errorf("only the cancelled child's reasoning ends:\n%s", s)
	}
}
