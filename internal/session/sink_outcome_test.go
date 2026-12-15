package session_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

var (
	_ agent.Resetter = (*session.TextSink)(nil)
	_ agent.Resetter = (*session.JSONSink)(nil)
)

func bashCall(cmd string) core.Block {
	in, _ := json.Marshal(map[string]string{"command": cmd})
	return core.ToolUse("c1", "bash", in)
}

func TestTextSinkJobFollowups(t *testing.T) {
	var out, log strings.Builder
	sink := session.NewTextSink(&out, &log, "main", false)
	end := func(agent, tool, args, id string) {
		sink.ToolEnd(agent, core.ToolUse(id, tool, json.RawMessage(args)), &tools.Result{Meta: map[string]any{"job": id}}, time.Second)
	}
	end("main", "bash", `{"command":"make lint","run_in_background":true,"description":"Check formatting"}`, "job_1")
	end("main", "bash", `{"command":"make test","run_in_background":true}`, "job_2")
	log.Reset()
	end("worker", "bash_output", `{"job_id":"job_1"}`, "job_1")
	end("main", "bash_kill", `{"id":"job_2"}`, "job_2")
	end("main", "bash_output", `{"id":"job_3"}`, "job_3")
	want := "[worker] ✓ bash_output Check formatting (1s)\n✓ bash_kill make test (1s)\n✓ bash_output job_3 (1s)\n"
	if log.String() != want || out.Len() != 0 {
		t.Fatalf("log %q, answer %q", log.String(), out.String())
	}
}

func TestTextSinkFailedLaunchShowsCommand(t *testing.T) {
	var out, log strings.Builder
	sink := session.NewTextSink(&out, &log, "main", false)
	in := json.RawMessage(`{"command":"make lint","run_in_background":true,"description":"Check formatting"}`)
	sink.ToolEnd("main", core.ToolUse("c1", "bash", in), tools.Errorf("job limit reached"), time.Second)
	if got := log.String(); got != "✗ bash make lint (1s)\n    job limit reached\n" {
		t.Fatalf("failed launch: %q", got)
	}
}

func TestTextSinkBackgroundDescription(t *testing.T) {
	for _, tc := range []struct {
		bg         bool
		desc, want string
	}{
		{true, "  Check formatting\r\nthen report", "Check formatting …"},
		{true, " \u200b ", "make lint"},
		{false, "Check formatting", "make lint"},
	} {
		var out, log strings.Builder
		sink := session.NewTextSink(&out, &log, "main", false)
		in, _ := json.Marshal(map[string]any{"command": "make lint", "description": tc.desc, "run_in_background": tc.bg})
		sink.ToolEnd("main", core.ToolUse("c1", "bash", in), &tools.Result{}, time.Second)
		if got := log.String(); got != "✓ bash "+tc.want+" (1s)\n" {
			t.Errorf("description %q, background %v: %q", tc.desc, tc.bg, got)
		}
	}
}

func TestTextSinkClipsWholeCharacters(t *testing.T) {
	var out, log strings.Builder
	sink := session.NewTextSink(&out, &log, "main", false)
	cmd, reason := strings.Repeat("a", 99), strings.Repeat("b", 199)
	sink.ToolEnd("main", bashCall(cmd+"界"), tools.Errorf("%s界", reason), time.Second)
	if !strings.Contains(log.String(), cmd+"…") || !strings.Contains(log.String(), reason+"…") {
		t.Fatalf("split command or error: %q", log.String())
	}
}

// A command that exited with a status other than 0 is not a tool error, and used to be shown with the tick of a call that worked:
// a run whose tests failed scrolled past as a column of ✓.
func TestTextSinkMarksAFailedCommandAndSaysHowItEnded(t *testing.T) {
	var out, log strings.Builder
	sink := session.NewTextSink(&out, &log, "main", false)
	for _, tc := range []struct {
		name string
		res  *tools.Result
		want string
	}{
		{"success", &tools.Result{Text: "ok", Meta: map[string]any{"exit_code": 0}}, "✓ bash go test (1s)"},
		{"exit 1", &tools.Result{Text: "FAIL", Meta: map[string]any{"exit_code": 1}}, "✗ bash go test (1s, exit 1)"},
		{"a timeout", &tools.Result{Text: "stopped", Meta: map[string]any{"exit_code": -1, "timed_out": true}}, "✗ bash go test (1s, timed out)"},
		{"a tool error", &tools.Result{Text: "no such file", IsError: true}, "✗ bash go test (1s)\n    no such file"}, // a refusal says why, without --verbose
		{"no result", nil, "✓ bash go test (1s)"},
	} {
		log.Reset()
		call := bashCall("go test")
		sink.ToolStart("main", call)
		sink.ToolEnd("main", call, tc.res, time.Second)
		if got := strings.TrimSpace(log.String()); got != tc.want {
			t.Errorf("%s: the line is %q, want %q", tc.name, got, tc.want)
		}
	}
}

// With --verbose a failed command shows how its output ended: the last lines are the ones that say what failed.
func TestTextSinkVerboseShowsTheTailOfAFailedCommand(t *testing.T) {
	var out, log strings.Builder
	sink := session.NewTextSink(&out, &log, "main", true)
	call := bashCall("go test")
	sink.ToolEnd("main", call, &tools.Result{Text: "=== RUN TestA\n=== RUN TestB\n--- FAIL: TestA (0.00s)\n    a_test.go:9: got 1, want 2\nFAIL\nexit status 1\nFAIL\tx\t0.004s\n", Meta: map[string]any{"exit_code": 1}}, time.Second)
	got := log.String()
	for _, want := range []string{"✗ bash go test (1s, exit 1)", "a_test.go:9: got 1, want 2", "FAIL\tx"} {
		if !strings.Contains(got, want) {
			t.Errorf("the log lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "=== RUN") {
		t.Errorf("only the tail is shown:\n%s", got)
	}
}

// A retried response starts over: what was shown of the failed attempt stays (it was printed), and the new attempt begins on a line
// of its own instead of continuing the half line.
func TestTextSinkStartsARetriedAnswerOnANewLine(t *testing.T) {
	var out, log strings.Builder
	sink := session.NewTextSink(&out, &log, "main", false)
	sink.Text("main", "The bug is in the par")
	sink.Reset("main")
	sink.Text("main", "\n\nThe bug is in the parser.\n")
	if got, want := out.String(), "The bug is in the par\nThe bug is in the parser.\n"; got != want {
		t.Errorf("the answer stream is %q, want %q", got, want)
	}
	sink.Reset("main") // nothing is in progress: nothing to end
	sink.Text("main", "x\n")
	if strings.Contains(out.String(), "\n\n") {
		t.Errorf("a reset with nothing in progress wrote a blank line: %q", out.String())
	}
}

// Scripts read the JSON stream: the output of a tool is all of it (up to a bound), not its first line, and a retry is announced so
// that a consumer can drop the partial text of the attempt that failed.
func TestJSONSinkCarriesTheWholeOutputAndTheExitStatus(t *testing.T) {
	var b strings.Builder
	sink := session.NewJSONSink(&b)
	call := bashCall("make")
	text := "line one\nline two\nline three"
	sink.ToolEnd("main", call, &tools.Result{Text: text, Meta: map[string]any{"exit_code": 2}}, 1500*time.Millisecond)
	sink.Reset("main")
	var lines []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("%q: %v", l, err)
		}
		lines = append(lines, m)
	}
	if len(lines) != 2 {
		t.Fatalf("%d lines, want 2:\n%s", len(lines), b.String())
	}
	end := lines[0]
	if end["output"] != text || end["failed"] != true || end["error"] != false || end["exit_code"] != float64(2) || end["ms"] != float64(1500) {
		t.Errorf("tool_end = %v", end)
	}
	if lines[1]["type"] != "reset" || lines[1]["agent"] != "main" {
		t.Errorf("reset = %v", lines[1])
	}
	// a very long output is cut at a bound, and says so
	b.Reset()
	sink.ToolEnd("main", call, &tools.Result{Text: strings.Repeat("x", 300_000)}, time.Millisecond)
	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(b.String())), &m); err != nil {
		t.Fatal(err)
	}
	if o, _ := m["output"].(string); len(o) > 70_000 || !strings.Contains(o, "truncated") {
		t.Errorf("a huge output was carried whole (%d bytes) or cut without a word", len(o))
	}
}

// A notice of the session itself (no agent) is not printed under an empty name: "[] warn: ...".
func TestTextSinkNoticeOfTheSessionHasNoEmptyBrackets(t *testing.T) {
	var out, log strings.Builder
	s := session.NewTextSink(&out, &log, "main", false)
	s.Notice("", "warn", "from the session")
	s.Notice("w1", "warn", "from an agent")
	if got, want := log.String(), "warn: from the session\n[w1] warn: from an agent\n"; got != want {
		t.Errorf("log %q, want %q", got, want)
	}
}

// A run on an endpoint whose cache keeps missing says so three times and then once that it will not say more.
func TestTextSinkSaysCacheMissesThreeTimes(t *testing.T) {
	var out, log strings.Builder
	s := session.NewTextSink(&out, &log, "main", false)
	for i := 0; i < 8; i++ {
		s.Notice("main", "warn", agent.CacheMissNoticePrefix+" ~100 tokens read from cache, got 0")
	}
	s.Notice("main", "warn", "something else")
	got := log.String()
	if n := strings.Count(got, agent.CacheMissNoticePrefix); n != 3 {
		t.Errorf("%d miss lines, want 3:\n%s", n, got)
	}
	if n := strings.Count(got, "further misses are not said here"); n != 1 || !strings.Contains(got, "something else") {
		t.Errorf("log:\n%s", got)
	}
}

// A run's answer streams without a closing newline; EndLine gives it one, once, so stdout ends with a line and what follows on the
// terminal starts on its own.
func TestTextSinkEndLineClosesTheAnswer(t *testing.T) {
	var out, log strings.Builder
	sink := session.NewTextSink(&out, &log, "main", false)
	sink.Text("main", "internal/perm/gitmode.go: NormalGitMode")
	sink.EndLine()
	sink.EndLine()
	if got := out.String(); got != "internal/perm/gitmode.go: NormalGitMode\n" {
		t.Errorf("stdout = %q", got)
	}
	var empty strings.Builder
	session.NewTextSink(&empty, &log, "main", false).EndLine()
	if empty.String() != "" {
		t.Errorf("with no line open EndLine wrote %q", empty.String())
	}
}

// On a terminal the answer (stdout) and the progress (stderr) share the screen. The main agent's message before its wait ends
// without a newline, and the lines of a child's tool calls and of a notice then ran on from it ("Waiting.[kid-1] ✓ bash ...");
// once that message is over they start on a line of their own. A line the main agent is still streaming is not broken, and
// stdout holds the same text either way.
func TestTextSinkStartsAChildsLineOnItsOwnAfterTheMainAgentsMessage(t *testing.T) {
	var screen strings.Builder
	sink := session.NewTextSink(&screen, &screen, "main", false)
	sink.Text("main", "Wait")
	sink.ToolEnd("kid-1", bashCall("ls"), &tools.Result{Text: "ok"}, time.Millisecond)
	sink.Text("main", "ing.")
	sink.Response("main", nil, 0)
	sink.ToolEnd("kid-1", bashCall("make"), &tools.Result{Text: "ok"}, time.Millisecond)
	sink.Notice("kid-1", "warn", "slow")
	sink.ToolEnd("main", bashCall("wait"), &tools.Result{Text: "ok"}, time.Millisecond)
	sink.Text("main", "Done.")
	sink.EndLine()
	want := "Wait[kid-1] ✓ bash ls (1ms)\ning.\n[kid-1] ✓ bash make (1ms)\n[kid-1] warn: slow\n✓ bash wait (1ms)\nDone.\n"
	if got := screen.String(); got != want {
		t.Errorf("the screen:\n%q\nwant\n%q", got, want)
	}
	var out, log strings.Builder
	sink = session.NewTextSink(&out, &log, "main", false)
	sink.Text("main", "Waiting.")
	sink.Response("main", nil, 0)
	sink.ToolEnd("kid-1", bashCall("make"), &tools.Result{Text: "ok"}, time.Millisecond)
	sink.Text("main", "Done.")
	sink.EndLine()
	if got := out.String(); got != "Waiting.\nDone.\n" {
		t.Errorf("stdout = %q", got)
	}
}
