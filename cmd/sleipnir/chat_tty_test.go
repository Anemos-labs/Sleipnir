package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// What the chat program is given of a session (chat_tty.go): the commands it completes, the host that runs its turns and commands,
// and what it says of the session in its banner.

func TestLoopCommandStartsContinuesAndStops(t *testing.T) {
	h := &sessionHost{s: chatSession(t, false, nil)}
	ctx := context.Background()
	var out strings.Builder
	run := func(line string) string { return h.Command(ctx, line, &out).Send }
	if send := run("/loop"); send != "" || h.goal != nil || !strings.Contains(out.String(), "/loop TEXT") {
		t.Fatalf("empty chat needs a task, got %q, %q", send, out.String())
	}
	if send := run("/loop polish the editor"); !strings.Contains(send, "polish the editor") || h.goal == nil {
		t.Fatalf("loop did not start: send=%q output=%q", send, out.String())
	}
	if result := h.turnResult(ctx, &session.Result{Text: "Delivery complete"}, nil); !strings.Contains(result.Next, "polish the editor") {
		t.Fatalf("loop stopped after a successful turn: %+v", result)
	}
	if result := h.turnResult(ctx, nil, context.Canceled); result.Next != "" || h.goal == nil || h.goal.Paused == "" {
		t.Fatalf("interrupt did not pause the loop: %+v", result)
	}
	if send := run("/loop resume"); !strings.Contains(send, "polish the editor") {
		t.Fatalf("missing continuation on resume: %q", send)
	}
	if send := run("/loop stop"); send != "" || h.goal != nil {
		t.Fatal("stopped loop persisted")
	}
	run("/goal update help")
	if send := run("/loop"); !strings.Contains(send, "update help") || h.goal == nil || !h.goal.Loop {
		t.Fatalf("bare /loop did not reuse the current goal: %q", send)
	}
}

// The palette of the program and the help of the line chat are two lists of the same commands, kept together by this test.
func TestChatHelpListsEveryCommandOfThePalette(t *testing.T) {
	for _, c := range chatCommands {
		if !strings.Contains(chatHelp, "/"+c.name) {
			t.Errorf("/%s is in the palette and not in /help", c.name)
		}
	}
	for _, line := range strings.Split(chatHelp, "\n") {
		if !strings.HasPrefix(line, "/") {
			continue
		}
		name := strings.TrimPrefix(strings.Fields(line)[0], "/")
		found := false
		for _, c := range chatCommands {
			found = found || c.name == name
		}
		if !found {
			t.Errorf("/%s is in /help and not in the palette", name)
		}
	}
	seen := map[string]bool{}
	for _, c := range chatCommands {
		if seen[c.name] || c.name == "" || c.desc == "" {
			t.Errorf("the palette entry %+v is empty or repeated", c)
		}
		seen[c.name] = true
	}
}

// /help is for a terminal of 80 columns, the size most windows open at: a line that is longer is broken with its rest at the left edge, under
// the names, and a description that starts a column early is the one that was typed wrong.
func TestChatHelpFitsEightyColumnsAndLinesUp(t *testing.T) {
	for _, line := range strings.Split(chatHelp, "\n") {
		if n := utf8.RuneCountInString(line); n > 79 {
			t.Errorf("%d characters: %q", n, line)
		}
		if strings.HasPrefix(line, "/") && len(line) > 19 && (line[18] != ' ' || line[19] == ' ') {
			t.Errorf("the description does not start in column 19: %q", line)
		}
	}
}

// Every command of the palette is one the chat answers, and none of them is "unknown".
func TestEveryCommandOfThePaletteIsAnswered(t *testing.T) {
	s := chatSession(t, false, nil)
	for _, c := range chatCommands {
		if c.name == "exit" || c.name == "compact" { // /exit ends the chat; /compact needs a thread
			continue
		}
		var out strings.Builder
		if _, ok := (&sessionHost{s: s}).programCommand(context.Background(), "/"+c.name, &out); ok {
			continue // a command of the terminal program, answered by the host (restart.go)
		}
		slashTo(context.Background(), s, "/"+c.name, &out, &out)
		if strings.Contains(out.String(), "unknown command") {
			t.Errorf("/%s is in the palette and the chat does not know it: %q", c.name, out.String())
		}
	}
}

func TestChatSlashCommandsAreTheChatsOwnThenTheCustomOnesAndSkills(t *testing.T) {
	s := chatSession(t, true, map[string]string{
		".sleipnir/commands/fix.md":          "---\ndescription: fix an issue\nargument-hint: <n>\n---\nFix issue $1.\n",
		"~/.sleipnir/skills/deploy/SKILL.md": "---\nname: deploy\ndescription: deploy the service\ndisable-model-invocation: true\n---\nRun the checklist.\n",
	})
	got := chatSlashCommands(s)
	if len(got) < len(chatCommands)+2 {
		t.Fatalf("%d commands: %+v", len(got), got)
	}
	for i, c := range chatCommands {
		if got[i].Name != c.name || got[i].Description != c.desc || got[i].Args != c.args {
			t.Errorf("command %d is %+v, want the chat's own %+v first", i, got[i], c)
		}
	}
	byName := map[string]string{}
	for _, c := range got {
		byName[c.Name] = c.Description
		if c.Name == "" || strings.HasPrefix(c.Name, "/") {
			t.Errorf("a command is named without its slash: %q", c.Name)
		}
	}
	if byName["fix"] != "fix an issue" || byName["deploy"] != "deploy the service" {
		t.Errorf("the custom command and the skill are in the list with their descriptions: %v", byName)
	}
	seen := map[string]bool{}
	for _, c := range got {
		if seen[c.Name] {
			t.Errorf("/%s is listed twice", c.Name)
		}
		seen[c.Name] = true
	}
}

// What a command says, on either stream, comes back in one writer and in the order it was said: the program prints it, and nothing
// else may write to the terminal.
func TestASessionHostRunsACommandIntoOneWriter(t *testing.T) {
	s := chatSession(t, false, nil)
	h := &sessionHost{s: s}
	var out strings.Builder
	if res := h.Command(context.Background(), "/mode plan", &out); res.Quit || res.Send != "" {
		t.Errorf("a mode is not a quit nor a prompt: %+v", res)
	}
	if h.Mode() != "plan" || !strings.Contains(out.String(), "mode: plan") {
		t.Errorf("the mode is %q, said %q", h.Mode(), out.String())
	}
	if got := h.SetMode("accept-edits"); got != "accept-edits" || h.Mode() != "accept-edits" {
		t.Errorf("SetMode reports the mode in force: %q", got)
	}
	out.Reset()
	h.Command(context.Background(), "/diff", &out) // usage goes to stderr
	h.Command(context.Background(), "/rewind", &out)
	h.Command(context.Background(), "/nothing", &out)
	h.Command(context.Background(), "/modle", &out)
	h.Command(context.Background(), "/fork", &out)
	for _, want := range []string{"usage: /diff <checkpoint id>", "no checkpoints yet", "unknown command /nothing; try /help", "unknown command /modle; did you mean /model? try /help", "a fork here is /rewind N conversation"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the output lacks %q:\n%s", want, out.String())
		}
	}
	if !strings.HasPrefix(out.String(), "usage: /diff") {
		t.Errorf("what was said first comes first:\n%s", out.String())
	}
	if res := h.Command(context.Background(), "/exit", &out); !res.Quit {
		t.Errorf("/exit quits: %+v", res)
	}
	if res := h.Command(context.Background(), "/quit", &out); !res.Quit {
		t.Errorf("/quit quits: %+v", res)
	}
}

func TestASessionHostExpandsACustomCommandIntoAPrompt(t *testing.T) {
	s := chatSession(t, true, map[string]string{".sleipnir/commands/fix.md": "---\ndescription: fix an issue\n---\nFix issue $1 and add a regression test.\n"})
	h := &sessionHost{s: s}
	var out strings.Builder
	res := h.Command(context.Background(), "/fix 12", &out)
	if res.Quit || res.Send != "Fix issue 12 and add a regression test." {
		t.Errorf("%+v %q", res, out.String())
	}
}

func TestASessionHostRunsATurnAndReportsHowItWent(t *testing.T) {
	s := chatSession(t, false, nil)
	h := &sessionHost{s: s}
	res := h.Turn(context.Background(), "hello")
	if res.Err != nil || res.Steps != 1 || res.CostUSD <= 0 {
		t.Errorf("a turn of one step: %+v", res)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if res := h.Turn(cancelled, "again"); !errors.Is(res.Err, context.Canceled) {
		t.Errorf("a turn that was cancelled says so: %+v", res)
	}
}

// A turn that the budget stopped has the sentence that says what was spent and how to raise it in the chat, and has been through the
// sanitiser. (It said "$0.00 spent", the turn's own figure, which a stopped turn does not have, and named the flag of a run.)
func TestASessionHostSaysHowTheBudgetStoppedATurn(t *testing.T) {
	// the model keeps asking for a tool, so that the turn goes on to a second step, where the budget is looked at
	s := chatSessionWith(t, false, nil, func(o *session.Options) { o.BudgetUSD = 1e-9 }, func(*mock.Call) mock.Reply {
		return mock.Reply{ToolCalls: []mock.ToolCall{{ID: "c1", Name: "ls", Args: `{}`}}}
	})
	h := &sessionHost{s: s}
	res := h.Turn(context.Background(), "hello")
	if !errors.Is(res.Err, agent.ErrBudget) || !strings.Contains(res.Message, "raise it with /budget") || strings.Contains(res.Message, "$0.00 spent") {
		t.Errorf("the budget stopped the turn: %+v", res)
	}
	if strings.ContainsAny(res.Message, "\x1b\r") {
		t.Errorf("what is said is clean: %q", res.Message)
	}
}

func TestChatInfoIsWhatTheBannerSays(t *testing.T) {
	s := chatSession(t, false, nil)
	info := chatInfo(s, "/work/proj")
	if info.Model != "mock-1" || info.SessionID != s.ID || info.Cwd != "/work/proj" || info.Resumed != "" || info.Budget != "" {
		t.Errorf("%+v", info)
	}
	b := chatSessionWith(t, false, nil, func(o *session.Options) { o.BudgetUSD = 5 }, nil)
	if got := chatInfo(b, "/work/proj").Budget; !strings.Contains(got, "$5") {
		t.Errorf("a session with a budget says so: %q", got)
	}
}

func TestTildePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, tc := range []struct{ in, want string }{
		{home, "~"},
		{filepath.Join(home, "proj", "x"), filepath.Join("~", "proj", "x")},
		{home + "2", home + "2"}, // a sibling whose name starts with the home directory's
		{"/elsewhere", "/elsewhere"},
		{"", ""},
	} {
		if got := tildePath(tc.in); got != tc.want {
			t.Errorf("tildePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if _, err := os.UserHomeDir(); err != nil {
		t.Fatal(err)
	}
}

// /status and /permissions answer what a person asks when unsure: what is this session, and what did I allow (its GitHub access
// named as the web page's Permissions page names it).
func TestStatusAndPermissionsCommands(t *testing.T) {
	s := chatSession(t, false, nil)
	s.Perm.AddRule(perm.ScopeSession, perm.Rule{Action: perm.Allow, Tool: "Bash", Pattern: "go test:*"})
	var out strings.Builder
	slashTo(context.Background(), s, "/status", &out, &out)
	for _, want := range []string{"model    ", "mode     " + string(s.Perm.Mode()), "session  " + s.ID, "version  sleipnir ", "input "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("/status lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	slashTo(context.Background(), s, "/permissions", &out, &out)
	for _, want := range []string{"mode: " + string(s.Perm.Mode()), "GitHub access: Off (--git local)", "allow (", "Bash(go test:*)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("/permissions lacks %q:\n%s", want, out.String())
		}
	}
}

func TestCostTextNeverShowsARealCostAsNothing(t *testing.T) {
	for usd, want := range map[float64]string{0: "$0.0000", 0.00002: "<$0.0001", 0.0001: "$0.0001", 0.0141: "$0.0141"} {
		if got := costText(usd); got != want {
			t.Errorf("costText(%v) = %q, want %q", usd, got, want)
		}
	}
}

// /allow tests says what it allowed: the build and test commands of the usual toolchains, not the first two rules of a list that begins with
// Go (a trial of a Node project could not tell whether npm was covered). Typed with nothing, it says what tests means.
func TestAllowTestsSaysWhatItCovers(t *testing.T) {
	s := chatSession(t, false, nil)
	h := &sessionHost{s: s}
	var out strings.Builder
	h.Command(context.Background(), "/allow tests", &out)
	for _, want := range []string{"allowed for this session: the build and test commands", "npm", "pytest", "cargo", "go,"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("/allow tests said %q, which lacks %q", out.String(), want)
		}
	}
	out.Reset()
	h.Command(context.Background(), "/allow", &out)
	if !strings.Contains(out.String(), "tests is the build and test commands") {
		t.Errorf("/allow with nothing does not say what tests is: %q", out.String())
	}
}

// /steer tells the agent something while its turn runs, without stopping it: the text rides with the next tool results. What was typed ahead
// waited for the turn to end, which is too late for "use the other file". Between turns there is nothing to steer: the line is refused, as the
// web page refuses it, instead of waiting in the inbox to be read as a steer of the next turn.
func TestSteerTellsTheRunningAgentWithoutStoppingIt(t *testing.T) {
	called, release := make(chan struct{}, 1), make(chan struct{})
	s := chatSessionWith(t, false, nil, nil, func(*mock.Call) mock.Reply {
		select {
		case called <- struct{}{}:
		default:
		}
		<-release
		return mock.Reply{Text: "ok"}
	})
	h := &sessionHost{s: s}
	var out strings.Builder
	h.Command(context.Background(), "/steer use the other file", &out)
	if n := s.Main().PendingInbox(); n != 0 || !strings.Contains(out.String(), "no turn is running") {
		t.Fatalf("between turns: %d messages wait, and it said %q", n, out.String())
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.Run(context.Background(), "work")
	}()
	<-called
	out.Reset()
	h.Command(context.Background(), "/steer use the other file", &out)
	if n := s.Main().PendingInbox(); n != 1 {
		t.Errorf("%d messages wait for the next step, want 1 (%q)", n, out.String())
	}
	if !strings.Contains(out.String(), "next step") {
		t.Errorf("it does not say when the agent reads it: %q", out.String())
	}
	out.Reset()
	h.Command(context.Background(), "/steer", &out)
	if !strings.Contains(out.String(), "usage: /steer") || s.Main().PendingInbox() != 1 {
		t.Errorf("with nothing to say: %q", out.String())
	}
	close(release)
	<-done
}

// /rename checks a name as the web interface's rename does, keeps it in the session's sidecar, and says it back; alone, it says the
// name. The /resume menu of a later session of the project shows it beside what was asked first.
func TestRenameNamesTheSessionAndResumeShowsIt(t *testing.T) {
	repo, home := t.TempDir(), t.TempDir()
	t.Setenv("SLEIPNIR_HOME", filepath.Join(home, ".sleipnir"))
	at := func(id string) func(*session.Options) {
		return func(o *session.Options) {
			o.Cwd, o.Root, o.Home, o.Dir = repo, repo, home, filepath.Join(home, ".sleipnir", "sessions", id)
		}
	}
	first := chatSessionWith(t, false, nil, at("20260101-000000-aaaaaa"), nil)
	if _, err := first.Run(context.Background(), "refactor the auth package"); err != nil {
		t.Fatal(err)
	}
	slash := func(s *session.Session, line string) string {
		var out strings.Builder
		slashTo(context.Background(), s, line, &out, &out)
		return out.String()
	}
	if got := slash(first, "/rename"); !strings.Contains(got, "no name") {
		t.Errorf("/rename alone on a session without a name: %q", got)
	}
	for _, bad := range []string{"/rename " + strings.Repeat("x", 61), "/rename a\x1bb"} {
		if got := slash(first, bad); !strings.Contains(got, "1 to 60 characters") {
			t.Errorf("%q: %q", bad, got)
		}
	}
	if m, _ := session.LoadMeta(first.Dir); m.Name != "" {
		t.Fatalf("a refused name was kept: %q", m.Name)
	}
	if got := slash(first, "/rename   auth refactor  "); got != "name: auth refactor\n" {
		t.Errorf("/rename NAME said %q", got)
	}
	if m, err := session.LoadMeta(first.Dir); err != nil || m.Name != "auth refactor" {
		t.Fatalf("the sidecar holds %q (%v)", m.Name, err)
	}
	if got := slash(first, "/rename"); got != "name: auth refactor\n" {
		t.Errorf("/rename alone said %q", got)
	}
	first.Close()

	second := chatSessionWith(t, false, nil, at("20260102-000000-bbbbbb"), nil)
	choices := resumeChoices(second)()
	if len(choices) != 1 || choices[0].Text != "20260101-000000-aaaaaa" || !strings.Contains(choices[0].Detail, "auth refactor · refactor the auth package") {
		t.Errorf("the /resume menu offers %+v", choices)
	}
}

func TestSessionNameProblem(t *testing.T) {
	for name, ok := range map[string]bool{"auth": true, strings.Repeat("é", 60): true, "": false, "   ": false, strings.Repeat("x", 61): false, "a\nb": false, "a\x00": false, "\xff": false} {
		if got := sessionNameProblem(name) == ""; got != ok {
			t.Errorf("sessionNameProblem(%q) accepts: %v, want %v", name, got, ok)
		}
	}
}
