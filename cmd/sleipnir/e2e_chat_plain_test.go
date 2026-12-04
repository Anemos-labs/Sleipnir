package main

// `sleipnir chat --plain` on a terminal: the line chat. On a terminal that can be drawn on the chat is a program (e2e_chat_test.go);
// the line chat is what a pipe, a file, TERM=dumb and --plain get, and these tests run it on a pseudo-terminal, where it reads lines
// in the terminal's own line mode and Ctrl-C is the signal the terminal makes of it. The documentation says "Ctrl-C cancels the
// running turn (not the session)", and what Ctrl-C does is decided by the terminal and the signals the process registers for, so
// these tests press the key.
//
// The tests of the line chat from a pipe and of `run` are here too: they are the other half of what stayed as it was.

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/ptytest"
)

// chatTerm is a chat session on a terminal, and the ways a person drives it.
type chatTerm struct {
	t    *testing.T
	w    *world
	term *ptytest.Session
}

// startPlainChat starts `sleipnir chat --plain args...` and waits for its first prompt.
func startPlainChat(t *testing.T, w *world, args ...string) *chatTerm {
	t.Helper()
	c := &chatTerm{t: t, w: w, term: ptytest.Start(t, w.cmd(append([]string{"chat", "--plain"}, args...)...))}
	c.prompt()
	return c
}

func (c *chatTerm) expect(s string) {
	c.t.Helper()
	if err := c.term.ExpectString(s, e2eGuard); err != nil {
		c.t.Fatal(err)
	}
}

// prompt waits for the prompt the chat shows when it is ready for a goal.
func (c *chatTerm) prompt() { c.t.Helper(); c.expect("› ") }

// untilPrompt waits for the next prompt and returns what was printed before it.
func (c *chatTerm) untilPrompt() string {
	c.t.Helper()
	m, err := c.term.ExpectRegexp(`(?s)^(.*?)\n› `, e2eGuard)
	if err != nil {
		c.t.Fatal(err)
	}
	return m[1]
}

// send types a line.
func (c *chatTerm) send(line string) {
	c.t.Helper()
	if _, err := c.term.WriteString(line + "\n"); err != nil {
		c.t.Fatal(err)
	}
}

func (c *chatTerm) ctrlC() {
	c.t.Helper()
	if err := c.term.SendCtrlC(); err != nil {
		c.t.Fatal(err)
	}
}

func (c *chatTerm) ctrlD() {
	c.t.Helper()
	if err := c.term.SendCtrlD(); err != nil {
		c.t.Fatal(err)
	}
}

// quitWithCtrlC presses Ctrl-C at the prompt until the session ends. One press only says how to
// quit; a second, soon after and with nothing typed in between, quits. "Soon" is a clock (two
// seconds), so a machine that took longer than that between two presses makes the second a
// first one again, and the test presses again after each reminder. Only a session that never
// ends fails.
func (c *chatTerm) quitWithCtrlC() {
	c.t.Helper()
	for range 5 {
		c.ctrlC()
		err := c.term.ExpectString("Ctrl-C again", e2eGuard)
		switch {
		case errors.Is(err, ptytest.ErrEOF):
			return // the output ended: so did the session
		case err != nil:
			c.t.Fatal(err)
		}
	}
	c.t.Fatalf("five presses of Ctrl-C at the prompt did not end the session:\n%s", c.term.Transcript())
}

// exited waits for the session to end and checks its exit status.
func (c *chatTerm) exited(code int) {
	c.t.Helper()
	st, err := c.term.Wait(e2eGuard)
	if err != nil {
		c.t.Fatal(err)
	}
	if st.ExitCode() != code {
		c.t.Errorf("the chat exited with %v, want status %d.\n%s", st, code, c.term.Transcript())
	}
	if err := c.term.ExpectEOF(e2eGuard); err != nil {
		c.t.Error(err)
	}
	noCrash(c.t, c.term.Transcript())
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Ctrl-C cancels the turn that is running and nothing else: the session goes on, the next
// goal is answered, and Ctrl-D ends it with the status and the reason of a person leaving.
func TestPlainChatCtrlCCancelsTheTurnNotTheSession(t *testing.T) {
	m := startModel(t)
	slow := m.on("@slow", say("slow turn finished").held())
	m.on("@hello", say("hi there"))
	w := newWorld(t, m.url())
	c := startPlainChat(t, w)

	c.send("@slow")
	slow.wait(t) // the model has the request: the turn is running
	c.ctrlC()
	c.expect("(cancelled)")
	c.prompt() // a fresh prompt: the session is still there

	slow.release() // let the model's abandoned answer go; nothing is waiting for it
	c.send("@hello")
	c.expect("hi there")
	c.prompt()

	c.ctrlD()
	c.exited(0)
	if got, ok := w.sessionEnd(); !ok || got != "exit" {
		t.Errorf("the session ended with reason %q (recorded: %v), want \"exit\"", got, ok)
	}
	if got, want := m.seen(), []string{"@slow", "@hello"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the model got the goals %q, want %q", got, want)
	}
}

// A session that ended by two Ctrl-C at the prompt is a session that ended cleanly: it can be
// continued, with the turns it had.
func TestPlainChatResumesASessionThatCtrlCEnded(t *testing.T) {
	m := startModel(t)
	m.on("@hello", say("hi there"))
	m.on("@again", say("and again"))
	w := newWorld(t, m.url())

	c := startPlainChat(t, w)
	c.send("@hello")
	c.expect("hi there")
	c.prompt()
	c.quitWithCtrlC()
	c.exited(0)

	c = startPlainChat(t, w, "--continue")
	c.send("@again")
	c.expect("and again")
	c.prompt()
	c.ctrlD()
	c.exited(0)
	if got, want := m.seen(), []string{"@hello", "@again"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the model got the goals %q, want %q", got, want)
	}
}

// At the prompt Ctrl-C does not quit: it says how to, and a goal works afterwards. A second
// Ctrl-C, right after one, quits. Anything in between (a goal) makes the next one a first.
func TestPlainChatCtrlCAtThePromptAsksBeforeItQuits(t *testing.T) {
	m := startModel(t)
	m.on("@hello", say("hi there"))
	w := newWorld(t, m.url())
	c := startPlainChat(t, w)

	c.ctrlC()
	c.expect("Ctrl-C again") // the hint
	c.prompt()               // and a fresh prompt: the session is still there

	c.send("@hello")
	c.expect("hi there")
	c.prompt()

	c.ctrlC() // a goal ran since the last one: this is a first press again
	c.expect("Ctrl-C again")
	c.prompt()

	c.quitWithCtrlC()
	c.exited(0)
	if got, ok := w.sessionEnd(); !ok || got != "interrupted" {
		t.Errorf("the session ended with reason %q (recorded: %v), want \"interrupted\"", got, ok)
	}
}

// What was typed at the prompt and not sent is thrown away by Ctrl-C (the terminal does
// that), and the next goal is only what is typed after it.
func TestPlainChatCtrlCDropsAHalfTypedLine(t *testing.T) {
	m := startModel(t)
	m.on("@hello", say("hi there"))
	w := newWorld(t, m.url())
	c := startPlainChat(t, w)

	if _, err := c.term.WriteString("@hel"); err != nil { // no Enter
		t.Fatal(err)
	}
	c.expect("@hel")
	c.ctrlC()
	c.expect("Ctrl-C again")
	c.prompt()
	c.send("@hello")
	c.expect("hi there")
	c.prompt()
	c.ctrlD()
	c.exited(0)
	if got, want := m.seen(), []string{"@hello"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the model got the goals %q, want %q (the half-typed line must be gone)", got, want)
	}
}

// Ctrl-D is the end of input for whatever reads next. During a turn nothing reads the input
// for an answer, so it waits, like a line typed ahead, and ends the chat when the turn is over.
func TestPlainChatCtrlDDuringATurnQuitsAfterIt(t *testing.T) {
	m := startModel(t)
	slow := m.on("@slow", say("slow turn finished").held())
	w := newWorld(t, m.url())
	c := startPlainChat(t, w)

	c.send("@slow")
	slow.wait(t)
	c.ctrlD()
	slow.release()
	c.expect("slow turn finished") // the turn was not cut short
	c.exited(0)
	if got, ok := w.sessionEnd(); !ok || got != "exit" {
		t.Errorf("the session ended with reason %q (recorded: %v), want \"exit\"", got, ok)
	}
}

// Ctrl-D at an approval question is no answer: the action is refused, the chat goes on.
func TestPlainChatCtrlDAtAQuestionIsARefusal(t *testing.T) {
	m := startModel(t)
	m.on("@write", writes("approved.txt"))
	m.on("@hello", say("hi there"))
	w := newWorld(t, m.url())
	c := startPlainChat(t, w)

	c.send("@write")
	c.expect(linePrompt)
	c.ctrlD()
	if out := c.untilPrompt(); !strings.Contains(out, "✗ write approved.txt") {
		t.Errorf("the write should have been refused:\n%s", out)
	}
	c.send("@hello") // still here
	c.expect("hi there")
	c.prompt()
	c.ctrlD()
	c.exited(0)
	if exists(filepath.Join(w.project, "approved.txt")) {
		t.Error("the write was done")
	}
	if res := m.toolResults(); len(res) != 1 || !strings.Contains(res[0], "no answer") {
		t.Errorf("the model was told %q, want a refusal that says there was no answer", res)
	}
}

// SIGTERM still ends the process, at the prompt and in the middle of a turn, whatever Ctrl-C
// does: the turn is cancelled and the chat leaves, as a session that was interrupted.
func TestPlainChatSIGTERMEndsTheProcess(t *testing.T) {
	t.Run("at the prompt", func(t *testing.T) {
		m := startModel(t)
		w := newWorld(t, m.url())
		c := startPlainChat(t, w)
		if err := c.term.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		c.exited(0)
	})
	t.Run("in a turn", func(t *testing.T) {
		m := startModel(t)
		slow := m.on("@slow", say("slow turn finished").held())
		w := newWorld(t, m.url())
		c := startPlainChat(t, w)
		c.send("@slow")
		slow.wait(t)
		if err := c.term.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		c.expect("(cancelled)")
		c.exited(0)
		if got, ok := w.sessionEnd(); !ok || got != "interrupted" {
			t.Errorf("the session ended with reason %q (recorded: %v), want \"interrupted\"", got, ok)
		}
	})
}

// A tool that needs approval in the default mode asks on the terminal, and only what the
// person types after the question is the answer.
func TestPlainChatApproval(t *testing.T) {
	const ask = linePrompt
	for _, tc := range []struct {
		name, answer string
		allowed      bool
	}{
		{"yes", "y", true},
		{"yes, spelled out", "yes", true},
		{"always", "a", true},
		{"no", "n", false},
		{"anything else refuses", "maybe", false},
		{"an empty line refuses", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := startModel(t)
			m.on("@write", writes("approved.txt"))
			w := newWorld(t, m.url())
			c := startPlainChat(t, w)

			c.send("@write")
			c.expect("wants to: write approved.txt")
			c.expect(ask)
			c.send(tc.answer)
			out := c.untilPrompt()

			mark := "✗"
			if tc.allowed {
				mark = "✓"
			}
			if !strings.Contains(out, mark+" write approved.txt") {
				t.Errorf("the turn should show %q for the write:\n%s", mark+" write approved.txt", out)
			}
			if got := exists(filepath.Join(w.project, "approved.txt")); got != tc.allowed {
				t.Errorf("approved.txt exists: %v, want %v", got, tc.allowed)
			}
			c.ctrlD()
			c.exited(0)
			res := m.toolResults()
			if len(res) != 1 || strings.HasPrefix(res[0], "Created approved.txt") != tc.allowed {
				t.Errorf("the model was told %q, want the write to be reported as %v", res, map[bool]string{true: "done", false: "refused"}[tc.allowed])
			}
		})
	}
}

// "Always this session" is an exact rule: the same request is not asked again, another one is.
func TestPlainChatApprovalAlwaysRemembersTheExactRequest(t *testing.T) {
	m := startModel(t)
	m.on("@touch-a", runs("touch a.marker"))
	m.on("@touch-a-again", runs("touch a.marker"))
	m.on("@touch-b", runs("touch b.marker"))
	w := newWorld(t, m.url())
	c := startPlainChat(t, w)

	c.send("@touch-a")
	c.expect(linePrompt)
	c.send("a")
	c.untilPrompt()

	c.send("@touch-a-again") // the same command: no question, the turn runs to its end
	if out := c.untilPrompt(); strings.Contains(out, linePrompt) {
		t.Errorf("the same command was asked about again:\n%s", out)
	}

	c.send("@touch-b") // another command: a question
	c.expect(linePrompt)
	c.send("n")
	c.untilPrompt()

	c.ctrlD()
	c.exited(0)
	for name, want := range map[string]bool{"a.marker": true, "b.marker": false} {
		if got := exists(filepath.Join(w.project, name)); got != want {
			t.Errorf("%s exists: %v, want %v", name, got, want)
		}
	}
}

// Ctrl-C while the question is on the screen cancels the turn and its question. The line
// typed next is a goal: it is not the answer to the question that was cancelled, and nothing
// that is still reading the terminal takes it away.
func TestPlainChatCtrlCDuringAnApprovalThenAGoal(t *testing.T) {
	m := startModel(t)
	m.on("@write", writes("approved.txt"))
	m.on("@hello", say("hi there"))
	w := newWorld(t, m.url())
	c := startPlainChat(t, w)

	c.send("@write")
	c.expect(linePrompt)
	c.ctrlC()
	c.expect("(cancelled)")
	c.prompt()

	c.send("@hello")
	c.expect("hi there") // the goal was not swallowed
	c.prompt()

	if exists(filepath.Join(w.project, "approved.txt")) {
		t.Error("the write was done, though its question was cancelled and the next line was a goal")
	}
	c.ctrlD()
	c.exited(0)
	if got, want := m.seen(), []string{"@write", "@hello"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the model got the goals %q, want %q", got, want)
	}
	if res := m.toolResults(); len(res) != 0 {
		t.Errorf("a cancelled question produced tool results for the model: %q", res)
	}
}

// A line typed while a turn runs is not the answer to a question that comes later: the
// question waits for a line typed after it was shown, and the line typed before is kept for
// the next prompt, where it is a goal.
func TestPlainChatALineTypedAheadIsNotTheAnswer(t *testing.T) {
	m := startModel(t)
	held := m.on("@hold-write", writes("approved.txt").held())
	m.on("@hello", say("hi there"))
	w := newWorld(t, m.url())
	c := startPlainChat(t, w)

	c.send("@hold-write")
	held.wait(t)     // the turn is running, and will ask when the model answers
	c.send("@hello") // typed ahead
	c.expect("@hello")
	// The terminal has the line. Wait for the chat to have read it too (a chat that reads the
	// terminal while a turn runs does, at once; one that does not never will, so a wait that
	// runs out is not a failure here: what follows is). The wait is the hang guard: it ends the
	// moment the line is read, and five seconds were not enough on a loaded machine, where the
	// test then went on with a line the chat had not read yet and failed for it.
	if err := c.term.WaitInputRead(e2eGuard); err != nil && !errors.Is(err, ptytest.ErrTimeout) {
		t.Fatal(err)
	}
	held.release() // the model asks for approval

	c.expect(linePrompt)
	c.send("y") // typed after the question: the answer
	out := c.untilPrompt()
	if !strings.Contains(out, "✓ write approved.txt") {
		t.Fatalf("the write should have been approved by the line typed after the question, not refused on the line typed before it:\n%s", out)
	}
	c.expect("hi there") // and the line typed ahead ran as a goal, once the turn was over
	c.prompt()
	c.ctrlD()
	c.exited(0)

	if !exists(filepath.Join(w.project, "approved.txt")) {
		t.Error("approved.txt does not exist")
	}
	if got, want := m.seen(), []string{"@hold-write", "@hello"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the model got the goals %q, want %q", got, want)
	}
}

// A line that is already typed when Ctrl-C cancels the turn is not thrown away with it: it runs
// next. (A terminal discards what was typed and not yet read when Ctrl-C is pressed; the chat
// reads while the turn runs, so a finished line is its own by then. The test waits for that.)
func TestPlainChatALineTypedAheadSurvivesCtrlC(t *testing.T) {
	m := startModel(t)
	slow := m.on("@slow", say("slow turn finished").held())
	m.on("@hello", say("hi there"))
	w := newWorld(t, m.url())
	c := startPlainChat(t, w)

	c.send("@slow")
	slow.wait(t)
	c.send("@hello") // typed ahead
	c.expect("@hello")
	if err := c.term.WaitInputRead(e2eGuard); err != nil {
		t.Fatalf("the chat did not read the line typed while the turn ran: %v", err)
	}
	c.ctrlC()
	c.expect("(cancelled)")
	c.expect("hi there") // the line typed ahead ran, without anything being typed after the Ctrl-C
	c.prompt()
	c.ctrlD()
	c.exited(0)
	if got, want := m.seen(), []string{"@slow", "@hello"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the model got the goals %q, want %q", got, want)
	}
}

// Without a terminal nothing can be asked, and the chat reads its goals line by line until
// the input ends.
func TestChatFromAPipe(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		goals       []string
		replies     []string
	}{
		{"one goal", "@hello\n", []string{"@hello"}, []string{"hi there"}},
		{"two goals", "@hello\n@hello\n", []string{"@hello", "@hello"}, []string{"hi there", "hi there"}},
		{"no newline at the end", "@hello", []string{"@hello"}, []string{"hi there"}},
		{"CRLF line ends", "@hello\r\n", []string{"@hello"}, []string{"hi there"}},
		{"blank lines are skipped", "\n\n@hello\n\n", []string{"@hello"}, []string{"hi there"}},
		{"a backslash continues the line", "@two\\\nlines\n", []string{"@two\nlines"}, []string{"one goal of two lines"}},
		{"a slash command does not reach the model", "/help\n@hello\n", []string{"@hello"}, []string{"hi there"}},
		{"empty input", "", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := startModel(t)
			m.on("@hello", say("hi there"))
			m.on("@two\nlines", say("one goal of two lines"))
			w := newWorld(t, m.url())
			r := w.run(tc.input, "chat")
			if r.code != 0 {
				t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
			}
			if got := m.seen(); !reflect.DeepEqual(got, tc.goals) {
				t.Errorf("the model got the goals %q, want %q", got, tc.goals)
			}
			for _, want := range tc.replies {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
				}
			}
			if !strings.Contains(r.stderr, "› ") {
				t.Errorf("stderr has no prompt:\n%s", r.stderr)
			}
		})
	}
}

// Every slash command answers, on stderr, and /quit ends the chat at once: what was typed
// after it is not a goal (the chat reads ahead, so it has it, and must leave it).
func TestChatSlashCommandsFromAPipe(t *testing.T) {
	m := startModel(t)
	m.on("@hello", say("hi there"))
	m.on("@never", say("this goal must not run"))
	w := newWorld(t, m.url())
	r := w.run(strings.Join([]string{
		"@hello", "/help", "/cost", "/context", "/agents", "/mode", "/mode plan", "/mode bogus", "/plan",
		"/rewind", "/rewind nope", "/diff", "/diff nope", "/recon", "/skills", "/mcp", "/mcp reconnect x",
		"/compact", "/nothing", "/?", "/quit", "@never", "",
	}, "\n"), "chat")
	assertRun(t, r, 0, []string{"hi there", "!this goal must not run"}, []string{
		"/cost              tokens, cost and cache hit ratio so far",
		"constitution", "thread (verbatim)",
		"no child agents yet",
		"mode: default", "mode: plan", "unknown mode; use default, accept-edits, plan, bypass or yolo", "plan mode: read-only",
		"no checkpoints yet (one is kept for each turn that changes a file)", "!cp_0001", `rewind: checkpoint: unknown checkpoint: "nope"`,
		"usage: /diff <checkpoint id>", `diff: checkpoint: unknown checkpoint: "nope"`,
		"## project", "reverse-engineering-ui", "no MCP servers in this session", "nothing to compact yet",
		"mcp: reconnect refused: no MCP servers are configured", "!mcp: mcp:",
		"unknown command /nothing; try /help",
	})
	if !regexp.MustCompile(`input \d+ \(uncached\) \+ \d+ cached-read \+ \d+ cache-write · output \d+ · hit \d+% · \$\d+\.\d{4}`).MatchString(r.stderr) {
		t.Errorf("no cost line in:\n%s", r.stderr)
	}
	// /context counts the tool definitions too, and its rows add up to its total
	rows := regexp.MustCompile(`(?m)(?:^|› )  (tools|constitution|shared pin|role pin|notes|spine|thread \(verbatim\)|total)\s+(\d+) tokens`).FindAllStringSubmatch(r.stderr, -1)
	sum, total, tools := 0, -1, 0
	for _, m := range rows {
		n, _ := strconv.Atoi(m[2])
		switch m[1] {
		case "total":
			total = n
		case "tools":
			tools = n
			sum += n
		default:
			sum += n
		}
	}
	if tools == 0 || total != sum {
		t.Errorf("/context: tools %d, rows add to %d, total %d:\n%s", tools, sum, total, r.stderr)
	}
	if n := strings.Count(r.stderr, "/exit              quit"); n != 2 { // /help and /?
		t.Errorf("the help was printed %d times, want 2", n)
	}
	if got, want := m.seen(), []string{"@hello"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the model got the goals %q, want %q", got, want)
	}
	if got, ok := w.sessionEnd(); !ok || got != "exit" {
		t.Errorf("the session ended with reason %q (recorded: %v), want \"exit\"", got, ok)
	}
}

// With no one to ask, an action that needs approval is refused, and the model is told so.
func TestChatFromAPipeRefusesWhatNeedsApproval(t *testing.T) {
	m := startModel(t)
	m.on("@write", writes("approved.txt"))
	w := newWorld(t, m.url())
	r := w.run("@write\n", "chat")
	if r.code != 0 {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
	if strings.Contains(r.stderr, linePrompt) {
		t.Errorf("a question was asked with no one to answer it:\n%s", r.stderr)
	}
	if exists(filepath.Join(w.project, "approved.txt")) {
		t.Error("the write was done")
	}
	if res := m.toolResults(); len(res) != 1 || !strings.Contains(res[0], "approval required") {
		t.Errorf("the model was told %q, want an \"approval required\" refusal", res)
	}
}

// `run` reads its answers from the terminal directly.
func TestRunAsksOnTheTerminal(t *testing.T) {
	for _, tc := range []struct {
		answer  string
		allowed bool
	}{{"y", true}, {"n", false}} {
		t.Run(tc.answer, func(t *testing.T) {
			m := startModel(t)
			m.on("@write", writes("approved.txt"))
			w := newWorld(t, m.url())
			term := ptytest.Start(t, w.cmd("run", "@write"))
			c := &chatTerm{t: t, w: w, term: term}
			c.expect(linePrompt)
			c.send(tc.answer)
			c.expect("2 steps") // the footer: the tool call, then the answer
			c.exited(0)
			if got := exists(filepath.Join(w.project, "approved.txt")); got != tc.allowed {
				t.Errorf("approved.txt exists: %v, want %v", got, tc.allowed)
			}
		})
	}
}

// A write is shown as the change it makes before it is asked about, in the line chat and in run, as the full chat and the web page show
// it; and the line the call leaves says how long the tool worked once it was allowed, not how long the question waited.
func TestLineQuestionShowsTheChangeAndTheToolsOwnTime(t *testing.T) {
	for _, args := range [][]string{{"chat", "--plain"}, {"run", "@write"}} {
		t.Run(args[0], func(t *testing.T) {
			m := startModel(t)
			m.on("@write", writes("approved.txt"))
			w := newWorld(t, m.url())
			c := &chatTerm{t: t, w: w, term: ptytest.Start(t, w.cmd(args...))}
			if args[0] == "chat" {
				c.prompt()
				c.send("@write")
			}
			c.expect("wants to: write approved.txt")
			c.expect("+from the model")
			c.expect(linePrompt)
			time.Sleep(1500 * time.Millisecond) // the person reads the change
			c.send("y")
			line, err := c.term.ExpectRegexp(`✓ write approved\.txt \(([^)]+)\)`, e2eGuard)
			if err != nil {
				t.Fatal(err)
			}
			if took, err := time.ParseDuration(line[1]); err != nil || took >= time.Second {
				t.Errorf("the write took %s by its line: the time the question waited is counted as the tool's", line[1])
			}
			if args[0] == "chat" {
				c.expect("· 1 tool call · ") // the line the turn ends on counts the calls of every agent, as the chat on a terminal and the page do
				c.prompt()
				c.ctrlD()
			} else {
				c.expect("2 steps")
			}
			c.exited(0)
		})
	}
}

// A run that is left alone says how long a question may wait (--ask-timeout): nobody answers, the write is refused, the model is told so in
// words it can act on, and the run goes on to its end instead of waiting for a person who is not there (dogfood 4 waited two hours).
func TestRunAskTimeoutRefusesAQuestionNobodyAnswers(t *testing.T) {
	m := startModel(t)
	m.on("@write", writes("approved.txt"))
	w := newWorld(t, m.url())
	term := ptytest.Start(t, w.cmd("run", "--ask-timeout", "300ms", "@write"))
	c := &chatTerm{t: t, w: w, term: term}
	c.expect(linePrompt) // the question is on the screen, and nobody types
	c.expect("2 steps")  // the tool call, then the answer: the run went on
	c.exited(0)
	if exists(filepath.Join(w.project, "approved.txt")) {
		t.Error("the write was done though nobody answered")
	}
	res := m.toolResults()
	if len(res) != 1 || !strings.Contains(res[0], "nobody answered within 300ms") || !strings.Contains(res[0], "finish and say which permission you needed") {
		t.Errorf("the model was told %q, want a refusal that says nobody answered", res)
	}
}

// A negative time is a mistake that is said, not a run that does not wait.
func TestRunAskTimeoutMustNotBeNegative(t *testing.T) {
	w := newWorld(t, "")
	r := w.run("", "run", "--ask-timeout", "-5s", "hi")
	assertRun(t, r, 1, nil, []string{"--ask-timeout must not be negative"})
}

// A run left alone has no /effort to type: --effort sets the reasoning effort of its requests, and
// without it none is sent, so the provider's own default holds.
func TestRunEffortFlagSetsTheRequestsEffort(t *testing.T) {
	m := startModel(t)
	m.on("@think", say("thought"))
	w := newWorld(t, m.url())
	assertRun(t, w.run("", "run", "--effort", "LOW", "@think"), 0, []string{"thought"}, nil)
	for _, e := range m.sentEfforts() {
		if e != `"low"` {
			t.Fatalf("with --effort low the requests carried %q", m.sentEfforts())
		}
	}
	n := len(m.sentEfforts())
	if n == 0 {
		t.Fatal("the model got no request")
	}
	assertRun(t, w.run("", "run", "@think"), 0, []string{"thought"}, nil)
	for _, e := range m.sentEfforts()[n:] {
		if e != "" {
			t.Fatalf("without --effort the requests carried %q", m.sentEfforts()[n:])
		}
	}
	assertRun(t, w.run("", "run", "--effort", "medum", "@think"), 1, nil, []string{"--effort is one of default, none"})
}

// Ctrl-C while the question is open ends the run like any Ctrl-C: the question goes with it, nothing is written, the run says it was
// interrupted and the log has its end. (Dogfood 4 left a swarm at a question for two hours; the Ctrl-C that finally came ended its
// process with no end in its log.)
func TestRunCtrlCAtAQuestionEndsTheRun(t *testing.T) {
	m := startModel(t)
	m.on("@write", writes("approved.txt"))
	w := newWorld(t, m.url())
	term := ptytest.Start(t, w.cmd("run", "@write"))
	c := &chatTerm{t: t, w: w, term: term}
	c.expect(linePrompt)
	c.ctrlC()
	c.expect("sleipnir: interrupted")
	c.exited(130)
	if got, ok := w.sessionEnd(); !ok || got != "interrupted" {
		t.Errorf("the session ended with reason %q (recorded: %v), want \"interrupted\"", got, ok)
	}
	if exists(filepath.Join(w.project, "approved.txt")) {
		t.Error("the write was done")
	}
}

// `run` is not a chat: Ctrl-C ends the run, says so, and exits with the status a shell gives a process that Ctrl-C ended (130).
func TestRunCtrlCEndsTheRun(t *testing.T) {
	m := startModel(t)
	slow := m.on("@slow", say("slow turn finished").held())
	w := newWorld(t, m.url())
	term := ptytest.Start(t, w.cmd("run", "@slow"))
	c := &chatTerm{t: t, w: w, term: term}
	slow.wait(t)
	c.ctrlC()
	c.expect("sleipnir: interrupted")
	c.exited(130)
	if got, ok := w.sessionEnd(); !ok || got != "interrupted" {
		t.Errorf("the session ended with reason %q (recorded: %v), want \"interrupted\"", got, ok)
	}
}

// `/diff` with no id shows the newest checkpoint that changed a file, where it asked for an id that /rewind had to list first.
func TestChatDiffWithoutAnIdShowsTheLastChange(t *testing.T) {
	m := startModel(t)
	m.on("@write", writes("approved.txt"))
	w := newWorld(t, m.url())
	r := w.run("@write\n/diff\n/quit\n", "chat", "--mode", "accept-edits")
	assertRun(t, r, 0, []string{"approved.txt (added, by main)"}, []string{"the newest that changed a file", "approved.txt"})
}
