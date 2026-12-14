package app

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/tui/input"
	"github.com/anemos-labs/sleipnir/internal/tui/state/statetest"
)

func TestEffortChangesWhileTheTurnContinues(t *testing.T) {
	r := startChat(t, rigOpts{})
	started, finish := make(chan struct{}), make(chan struct{})
	r.host.turn = func(ctx context.Context, _ string) TurnResult {
		close(started)
		select {
		case <-ctx.Done():
			t.Error("effort cancelled the active turn")
		case <-finish:
		}
		return TurnResult{}
	}
	r.host.command = func(_ context.Context, line string, out io.Writer) CommandResult {
		if line != "/effort high" {
			t.Errorf("command = %q", line)
		}
		io.WriteString(out, "effort: high")
		return CommandResult{}
	}
	r.submit("work")
	<-started
	r.submit("/effort high")
	r.shows("effort: high")
	close(finish)
}

func TestGoalPauseInterruptsBeforeChangingGoalState(t *testing.T) {
	r := startChat(t, rigOpts{})
	started, stopped := make(chan struct{}), make(chan struct{})
	r.host.turn = func(ctx context.Context, _ string) TurnResult {
		close(started)
		<-ctx.Done()
		close(stopped)
		return TurnResult{Err: ctx.Err()}
	}
	r.host.command = func(_ context.Context, line string, out io.Writer) CommandResult {
		select {
		case <-stopped:
		default:
			t.Error("goal state changed before the turn stopped")
		}
		io.WriteString(out, "goal paused")
		return CommandResult{}
	}
	r.submit("work")
	<-started
	r.submit("/goal pause")
	r.shows("goal paused")
	if len(r.host.seen()) != 1 {
		t.Error("pause must not start another turn")
	}
}

func TestTypedLoopContinuesAfterQueuedStatusAndStopsDuringWork(t *testing.T) {
	r := startChat(t, rigOpts{})
	finish := make(chan struct{})
	r.host.command = func(_ context.Context, line string, out io.Writer) CommandResult {
		switch line {
		case "/goal loop forever improving help":
			return CommandResult{Send: "first cycle"}
		case "/goal":
			io.WriteString(out, "loop active")
		case "/loop stop":
			io.WriteString(out, "loop cleared")
		default:
			t.Errorf("unexpected command %q", line)
		}
		return CommandResult{}
	}
	r.host.turn = func(ctx context.Context, text string) TurnResult {
		switch text {
		case "first cycle":
			select {
			case <-finish:
			case <-ctx.Done():
			}
			return TurnResult{Next: "next cycle", Loop: true}
		case "next cycle":
			<-ctx.Done()
			return TurnResult{Next: "late continuation", Loop: true}
		}
		t.Errorf("unexpected turn %q", text)
		return TurnResult{}
	}
	r.submit("loop forever improving help")
	r.until("first cycle", func(string) bool { return len(r.host.seen()) == 1 })
	r.submit("/goal")
	r.shows("queued")
	close(finish)
	r.shows("loop active")
	r.until("second cycle", func(string) bool { return len(r.host.seen()) == 2 })
	r.submit("/loop stop")
	r.shows("loop cleared")
	if got := strings.Join(r.host.seen(), ","); got != "first cycle,next cycle" {
		t.Errorf("turns: %s", got)
	}
}

func TestLoopCommandQueuePriority(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{"/loop resume", "change direction,next cycle"},
		{"/loop check builds", "initial task,change direction,next cycle"},
	} {
		t.Run(tc.line, func(t *testing.T) {
			r := startChat(t, rigOpts{})
			started, release := make(chan struct{}), make(chan struct{})
			r.host.command = func(ctx context.Context, line string, out io.Writer) CommandResult {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
				}
				if line == "/loop resume" {
					return CommandResult{Send: "automatic continuation", Loop: true, LoopResume: true}
				}
				return CommandResult{Send: "initial task", Loop: true}
			}
			r.host.turn = func(_ context.Context, text string) TurnResult {
				if text == "next cycle" {
					return TurnResult{}
				}
				return TurnResult{Loop: true, Next: "next cycle"}
			}
			r.submit(tc.line)
			<-started
			r.submit("change direction")
			close(release)
			r.until("next cycle", func(string) bool { return strings.HasSuffix(strings.Join(r.host.seen(), ","), "next cycle") })
			if got := strings.Join(r.host.seen(), ","); got != tc.want {
				t.Errorf("turns: %s, want %s", got, tc.want)
			}
		})
	}
}

func TestLoopControlsDoNotCancelNonLoopWork(t *testing.T) {
	for _, line := range []string{"/loop stop", "/loop pause", "/loop clear"} {
		for _, prompt := range []string{"work", "/goal finish"} {
			t.Run(line+" during "+prompt, func(t *testing.T) {
				r := startChat(t, rigOpts{})
				started, release := make(chan context.Context, 1), make(chan struct{})
				r.host.command = func(_ context.Context, line string, _ io.Writer) CommandResult {
					if line == "/goal finish" {
						return CommandResult{Send: "finite goal"}
					}
					return CommandResult{}
				}
				r.host.turn = func(ctx context.Context, text string) TurnResult {
					started <- ctx
					select {
					case <-release:
					case <-ctx.Done():
					}
					return TurnResult{}
				}
				r.submit(prompt)
				ctx := <-started
				r.submit(line)
				if ctx.Err() != nil {
					t.Errorf("%s interrupted %s", line, prompt)
				}
				close(release)
			})
		}
	}
}

func TestLoopStopDuringCommandSuppressesLateStart(t *testing.T) {
	r := startChat(t, rigOpts{})
	started := make(chan struct{})
	r.host.command = func(ctx context.Context, line string, out io.Writer) CommandResult {
		if line == "/loop resume" {
			close(started)
			<-ctx.Done()
			return CommandResult{Send: "late cycle", Loop: true}
		}
		io.WriteString(out, "stopped by "+line)
		return CommandResult{}
	}
	r.submit("/loop resume")
	<-started
	r.submit("/loop stop")
	r.shows("stopped by /loop stop")
	if len(r.host.seen()) != 0 {
		t.Error("loop started after stop")
	}
}

func TestLoopEscapePausesAfterLateSuccess(t *testing.T) {
	r := startChat(t, rigOpts{})
	r.host.turn = func(ctx context.Context, _ string) TurnResult {
		<-ctx.Done()
		return TurnResult{Next: "late cycle", Loop: true}
	}
	r.host.command = func(_ context.Context, line string, out io.Writer) CommandResult {
		io.WriteString(out, "host received "+line)
		return CommandResult{}
	}
	r.submit("work")
	r.until("first cycle", func(string) bool { return len(r.host.seen()) == 1 })
	r.special(input.Esc)
	r.shows("host received /loop pause")
}

func TestStatsPanelUpdatesAndLeavesNoTranscriptSnapshots(t *testing.T) {
	r := startChat(t, rigOpts{cols: 100, rows: 20})
	r.ctrl('t')
	r.shows("nothing has been sent yet")
	b := statetest.NewBuilder()
	r.emit(sessionLog(b, 4, 0)...)
	r.shows("4 requests")
	if !r.altScreen() {
		t.Fatal("statistics must use a live panel")
	}
	r.special(input.Esc)
	r.shows("Message Sleipnir")
	if r.altScreen() || strings.Contains(r.visible(), "4 requests") {
		t.Error("stats leaked into the chat")
	}
}

func TestStatsFromTheAgentsPageReturnsToChat(t *testing.T) {
	r := startChat(t, rigOpts{cols: 100, rows: 30})
	r.ctrl('g')
	r.shows("ctrl+g back to the chat")
	r.ctrl('t')
	r.shows("nothing has been sent yet")
	r.special(input.Esc)
	r.shows("Message Sleipnir")
	if r.altScreen() {
		t.Fatal("closing statistics must restore the chat, not an obscured agents page")
	}
}

func TestExitInterruptsAnActiveTurn(t *testing.T) {
	// /quit is the same command as /exit (the help, the host and the browser say so), and neither waits for the turn
	for _, line := range []string{"/exit", "/quit", "/exit now"} {
		t.Run(line, func(t *testing.T) {
			r := startChat(t, rigOpts{})
			started := make(chan struct{})
			r.host.turn = func(ctx context.Context, _ string) TurnResult {
				close(started)
				<-ctx.Done()
				return TurnResult{Err: ctx.Err()}
			}
			r.submit("work")
			<-started
			r.typeText(line)
			r.send(input.SpecialKey(input.Enter, 0))
			if e := r.wait(); e.end != ChatQuit || e.err != nil {
				t.Fatalf("exit: %+v", e)
			}
		})
	}
}

// A change of width while a code block streams goes on inside the code block: the code after it is still code, its closing fence ends
// it, and the prose after that is prose (not drawn in a code box with its asterisks showing).
func TestAResizeInsideACodeBlockKeepsItACodeBlock(t *testing.T) {
	r := startChat(t, rigOpts{cols: 80, rows: 30})
	step1 := make(chan struct{})
	gate := make(chan struct{})
	r.host.turn = func(ctx context.Context, goal string) TurnResult {
		r.sink.Text("main", "Here:\n\n```go\nfunc a() {}\nfunc b() {}\n")
		close(step1)
		<-gate
		r.sink.Text("main", "func c() {}\n```\n\nAfter **bold** text\n")
		r.sink.Response("main", nil, 0)
		return TurnResult{Steps: 1}
	}
	r.submit("go")
	<-step1
	r.shows("func b() {}")
	r.resize(70, 30)
	close(gate)
	s := r.shows(turnRecord)
	if strings.Contains(s, "**bold**") || strings.Contains(s, "```") || strings.Contains(s, "● func c") {
		t.Errorf("after a resize inside a code block the rest of the message is drawn wrongly:\n%s", s)
	}
	if !strings.Contains(s, "func c() {}") || !strings.Contains(s, "After bold text") {
		t.Errorf("the rest of the message is missing:\n%s", s)
	}
}
