package main

// `sleipnir chat` on a terminal: the inline program of docs/UX.md (internal/tui/app, RunChat). This file is the part of it that
// knows about sessions. The program itself knows nothing of them: it draws, reads keys and keeps the order of things, and asks a
// ChatHost to run a turn or a slash command. What the session says while it works reaches it through the sink and the prompter of
// a ChatLink, which only forward.
//
// The session is made while the program already runs, in a goroutine of this file's: making it can take a while (the catalogue, the
// survey, tool servers), what a person types meanwhile is kept, Ctrl-C ends it, and a tool server that asks for approval is asked
// on the screen like any other question.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tools"
	"github.com/anemos-labs/sleipnir/internal/tui/app"
	"github.com/anemos-labs/sleipnir/internal/tui/input"
	"github.com/anemos-labs/sleipnir/internal/tui/state"
)

// chatTTY is what the program needs from the flags.
type chatTTY struct {
	resume  func() (string, error)
	options func(resume string) session.Options
	cwd     string
	verbose bool
	noAnim  bool
}

// chatOnTerminal runs the chat program and, when it ends, the session's end: its reason and the close. Everything it prints is printed once the terminal is back as it was.
func chatOnTerminal(ctx context.Context, f chatTTY) error {
	draft := os.Getenv(draftEnv) // the message a rewind put back (runAgain): the session and its commands are not given it
	os.Unsetenv(draftEnv)
	spec, err := f.resume()
	if err != nil {
		return err
	}
	o := f.options(spec)
	link := app.NewChatLink()
	sink := link.Sink()
	o.Sink = sink
	o.Prompter = link.Prompter()
	mainAgent := session.RootAgent
	// A child's report that waits while nothing runs wakes the main agent: the program runs a turn on it (sessionHost.Inbox).
	o.Wake = func() { link.Wake() }
	session.Version = version

	type made struct {
		s   *session.Session
		err error
	}
	startCtx, cancelStart := context.WithCancel(ctx)
	defer cancelStart()
	attach := make(chan app.ChatAttach, 1)
	startDone := make(chan made, 1)
	cwd := f.cwd
	host := &sessionHost{} // its session is made below; what a command leaves on it (host.first) is read when the program has ended
	go func() {
		s, err := session.New(startCtx, o)
		if err == nil && startCtx.Err() != nil {
			// Ctrl-C (or the end of the process) came while the start was finishing: the person asked for no session, and gets none
			s.SetEndReason(session.EndInterrupted)
			s.Close()
			s, err = nil, startCtx.Err()
		}
		host.s = s
		if err == nil {
			host.goal, _ = loadGoal(startCtx, s)           // what a judge asked here found is a notice of the session
			s.SetHost(ttyHarnessHost{h: host, link: link}) // the sleipnir tool's lines wait in the program's queue
		}
		startDone <- made{s, err}
		if err != nil {
			attach <- app.ChatAttach{Err: err}
			return
		}
		log, _ := s.Log.Subscribe(4096) // before the past is read: what comes between is in both, and the state ignores an event it has seen
		a := app.ChatAttach{Host: host, Info: chatInfo(s, cwd), Events: log, State: pastState(s), Commands: chatSlashCommands(s), Root: cwd, Roles: roleChoices(s), Sessions: resumeChoices(s), Points: rewindPoints(s), RewindTo: rewindTo}
		if host.menu = modelChoices(startCtx, s.Home()); host.menu != nil {
			a.Models = host.menu.Choices
		}
		attach <- a
		carryReload(s, link.Queue) // a reload the agent asked for: it is sent on, after the attach that lets the queue run
	}()

	var hist *input.History
	if home, herr := os.UserHomeDir(); herr == nil {
		hist, _ = input.OpenHistory(filepath.Join(stateDir(home), "history.jsonl")) // never nil; one that cannot be read or written still serves this session
	}
	var restartTo []string
	end, err := app.RunChatTTY(ctx, link, attach, app.ChatTTYOptions{RestartTo: &restartTo, NoAnim: f.noAnim, Verbose: f.verbose, MainAgent: mainAgent, History: hist, Draft: draft, CancelStart: cancelStart})

	// the program is over and the terminal is ours again; the session is whatever the start came to
	cancelled := startCtx.Err() != nil // Ctrl-C while the session was being made (the program cancels the start), or SIGTERM
	cancelStart()
	m := <-startDone
	if m.err != nil {
		switch {
		case ctx.Err() != nil:
			return ctx.Err() // SIGTERM: main says "interrupted" and ends with 143
		case cancelled:
			return &exitError{code: 130, err: errors.New("interrupted")}
		}
		return m.err
	}
	s := m.s
	defer func() {
		s.Close()
		if end == app.ChatRestart && restartTo != nil {
			runAgain(restartTo, host.first, host.draft) // a command asked for the chat again with other flags (/restart, /login, /rewind): it ends this process
		}
	}()
	switch end {
	case app.ChatRestart, app.ChatQuit:
		s.SetEndReason(session.EndExit)
	case app.ChatInterrupted:
		s.SetEndReason(session.EndInterrupted)
	default:
		s.SetEndReason(session.EndError)
	}
	if err != nil {
		return err
	}
	return nil
}

// maxPastBytes is the longest log of earlier runs a resumed chat reads to show what the session had done: past it the pages start empty, as
// they do for a session that is new.
const maxPastBytes = 64 << 20

// pastState is what a resumed session had done before this run of the chat, for the pages that show the agents and the bill: the
// log of the earlier runs folded into a state. A session that is new has no past (nil), and neither has one whose log cannot be read.
func pastState(s *session.Session) *state.State {
	if !s.Resumed() {
		return nil
	}
	path := filepath.Join(s.Dir, "events.jsonl")
	if fi, err := os.Stat(path); err != nil || fi.Size() > maxPastBytes {
		return nil
	}
	_ = s.Log.Flush() // what this run has written so far is in the file too
	st := state.New()
	if err := state.FoldInto(st, path, 0); err != nil {
		return nil
	}
	return st
}

// favoriteLine stars the model ref names, or unstars it, and says which: through the menu /model completes from when there is one, so that
// the order of it changes at once.
func favoriteLine(menu *modelMenu, home, ref string) string {
	var starred bool
	var err error
	if menu != nil {
		starred, err = menu.Toggle(ref)
	} else {
		starred, err = toggleFavorite(home, ref)
	}
	switch {
	case err != nil:
		return "fav: " + tools.SanitizeForTerminal(err.Error())
	case starred:
		return "starred " + tools.SanitizeForTerminal(ref) + ": it comes first in /model and in `sleipnir models` (/fav again unstars it)"
	}
	return "unstarred " + tools.SanitizeForTerminal(ref)
}

// roleChoices is what `/roles ` completes to: the roles that can run on a model of their own (the default is /model's), each with the model it
// runs on now and where that came from.
func roleChoices(s *session.Session) func() []input.Choice {
	return func() []input.Choice {
		var out []input.Choice
		for _, r := range s.RoleModels() {
			if r.Role != "default" {
				out = append(out, input.Choice{Text: r.Role, Detail: r.Model + " · " + r.From})
			}
		}
		return out
	}
}

// resumeChoices is what `/resume ` completes to: the earlier sessions of this project that can be continued, newest first, each with when it
// was, what it cost, its name (/rename) and what was asked first. They are read in the background (a log can be large); a menu that is opened before they are read
// waits for them for up to a second, because it would otherwise open empty and stay so until the next key (a slow machine did that in CI).
func resumeChoices(s *session.Session) func() []input.Choice {
	var mu sync.Mutex
	var list []input.Choice
	loaded := make(chan struct{})
	go func() {
		defer close(loaded)
		var out []input.Choice
		for _, d := range s.EarlierSessions(12) {
			var model, prompt string
			var usd float64
			var plan bool
			summarize(filepath.Join(d, "events.jsonl"), &model, &prompt, &usd, &plan)
			if m, err := session.LoadMeta(d); err == nil && strings.TrimSpace(m.Name) != "" {
				prompt = oneLineCLI(m.Name, 60) + " · " + prompt // the name /rename or the web gave it, as `sleipnir sessions` shows it
			}
			detail := fmt.Sprintf("%s  %s", spentText(usd, 0, plan), prompt)
			if fi, err := os.Stat(d); err == nil {
				detail = ago(time.Since(fi.ModTime())) + "  " + detail
			}
			out = append(out, input.Choice{Text: filepath.Base(d), Detail: detail})
		}
		mu.Lock()
		list = out
		mu.Unlock()
	}()
	return func() []input.Choice {
		select {
		case <-loaded:
		case <-time.After(time.Second):
		}
		mu.Lock()
		defer mu.Unlock()
		return list
	}
}

// ago says how long ago something was, in the largest unit that is at least one: "5m ago", "3h ago", "2d ago".
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

// chatInfo is what the banner says about a session.
func chatInfo(s *session.Session, cwd string) app.ChatInfo {
	info := app.ChatInfo{Version: version, Model: s.Model.ID, Cwd: tildePath(cwd), SessionID: s.ID,
		Budget: strings.TrimPrefix(budgetLabel(s), " · "), Update: updateNotice(), Stale: staleNotice()}
	if a := s.Main(); s.Resumed() && a != nil {
		info.Resumed = resumedLine(s, a)
		info.Recap = recapLines(a.Stack().Thread.Turns)
	}
	return info
}

// codeFence is the marker of a code block in an answer (and its language): in the one line of a recap it is noise.
var codeFence = regexp.MustCompile("```[A-Za-z0-9_+-]*")

// recapLines say where a resumed conversation was: the last thing the person asked and the start of what it answered. The screen would be
// empty otherwise, and whoever comes back to a session should see what it was doing.
func recapLines(turns []core.Turn) []string {
	var asked, answer string
	for _, t := range turns {
		switch {
		case t.Role == core.RoleUser && (t.Origin == "" || t.Origin == core.OriginUser):
			if txt := strings.TrimSpace(kv.AnswerText(t)); txt != "" {
				asked, answer = txt, "" // an answer belongs to the goal before it: a goal that was cancelled has none
			}
		case t.Role == core.RoleAssistant:
			if txt := strings.TrimSpace(kv.AnswerText(t)); txt != "" {
				answer = txt
			}
		}
	}
	var out []string
	if asked != "" {
		out = append(out, "you asked: "+oneLineCLI(tools.SanitizeForTerminal(goal.Plain(asked)), 160))
	}
	if answer != "" {
		out = append(out, "it said: "+oneLineCLI(codeFence.ReplaceAllString(tools.SanitizeForTerminal(answer), ""), 240))
	} else if asked != "" {
		out = append(out, "it had not answered yet: that turn was interrupted")
	}
	return out
}

// resumedLine describes the recovered conversation and the permissions that came back with it.
func resumedLine(s *session.Session, a *agent.Agent) string {
	n := len(a.Stack().Thread.Turns)
	turns := "turns"
	if n == 1 {
		turns = "turn"
	}
	children := ""
	if s.Tree != nil {
		switch c := len(s.Tree.Snapshot()); c {
		case 0:
		case 1:
			children = ", its child agent back idle"
		default:
			children = fmt.Sprintf(", its %d child agents back idle", c)
		}
	}
	line := fmt.Sprintf("resumed: %d %s restored%s; the first request writes the cached prefix again, once", n, turns, children)
	if n == 0 { // a rewind to before the first message
		line = "the conversation starts empty"
	}
	if mode, n := s.RestoredPermissions(); mode != "" || n > 0 {
		var back []string
		if mode != "" {
			back = append(back, "the mode "+mode)
		}
		if n > 0 {
			word := "allow rules"
			if n == 1 {
				word = "allow rule"
			}
			back = append(back, fmt.Sprintf("%d %s", n, word))
		}
		line += ". Back as they were: " + strings.Join(back, " and ")
	}
	return line
}

// tildePath shows a path under the home directory as ~/....
func tildePath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || p == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}

// sessionHost is a session as the chat program sees it. first is a command to run on the terminal before the chat comes back (/login:
// a key is typed hidden and a browser sign-in prints its address, which the program cannot host while it owns the terminal); draft is
// what the prompt of the chat that comes back holds (the message a rewind of the conversation went back to before).
type sessionHost struct {
	s     *session.Session
	goal  *goal.State // the standing goal (/goal), nil when there is none
	first []string
	draft string
	menu  *modelMenu // what /model completes from, and /fav changes (nil until the session is made, and when the configuration cannot be read)
}

// Turn runs a goal. What the model says, the tools it calls and what they answer reach the screen through the sink; what comes back
// is how it ended, and the program draws the record of it.
func (h *sessionHost) Turn(ctx context.Context, goal string) app.TurnResult {
	res, err := h.s.Run(ctx, goal)
	return h.turnResult(ctx, res, err)
}

// Inbox runs a turn of the main agent on the child agents' reports that wait in its inbox (session.RunInbox); with none waiting it
// runs nothing and returns a zero result.
func (h *sessionHost) Inbox(ctx context.Context) app.TurnResult {
	res, err := h.s.RunInbox(ctx)
	if res == nil && err == nil {
		return app.TurnResult{}
	}
	return h.turnResult(ctx, res, err)
}

// turnResult is how a turn of the main agent ended, as the program draws it, with a standing goal judged after it.
func (h *sessionHost) turnResult(ctx context.Context, res *session.Result, err error) app.TurnResult {
	out := app.TurnResult{Err: err}
	if res != nil {
		// the session's spend, as the web page's turn line has it: a turn that was cancelled or failed carries no figure of the main agent's
		out.Steps, out.CostUSD, out.HitRatio = res.Steps, h.s.Cost(), res.Usage.HitRatio()
		out.ListUSD, out.Plan = res.ListUSD, res.Plan
	}
	if errors.Is(err, agent.ErrBudget) {
		out.Message = tools.SanitizeForTerminal(budgetStopped(h.s, res, "/budget").Error())
	}
	if hint := providerHint(err, "/login"); hint != "" {
		out.Message = tools.SanitizeForTerminal(err.Error()) + "\n" + hint
	}
	h.judgeGoal(ctx, err, &out)
	return out
}

// judgeGoal is what a standing goal does after a turn (session.GoalTurn): the verdict becomes a note, and a goal that is not met the next turn.
func (h *sessionHost) judgeGoal(ctx context.Context, err error, out *app.TurnResult) {
	out.Note, out.Next, _ = judgeTurn(ctx, h.s, &h.goal, err) // web_goal.go, shared with the web interface
	out.Loop = h.goal != nil && h.goal.Loop && h.goal.Paused == ""
}

// goalCommand is /goal: with text it sets the goal and starts on it; alone it says where the goal stands; pause, resume and clear are what they say.
func (h *sessionHost) goalCommand(ctx context.Context, f []string, line string, out io.Writer) app.CommandResult {
	arg := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), f[0]))
	if f[0] == "/loop" {
		if arg == "" && h.goal == nil && (h.s.Main() == nil || len(h.s.Main().Stack().Thread.Turns) == 0) {
			fmt.Fprintln(out, "no task yet: /loop TEXT starts one")
			return app.CommandResult{}
		}
		arg = loopArg(arg, h.goal)
	}
	send := goalCommandTo(ctx, h.s, &h.goal, arg, out)
	active := h.goal != nil && h.goal.Loop && h.goal.Paused == ""
	return app.CommandResult{Send: send, Loop: active, LoopResume: active && strings.EqualFold(arg, "resume")}
}

// Command runs a slash command. Both of its streams are the one the program is given, so that they come back in the order they were
// written and nothing reaches the terminal but through the program.
func (h *sessionHost) Command(ctx context.Context, line string, out io.Writer) app.CommandResult {
	if res, ok := h.programCommand(ctx, line, out); ok {
		return res
	}
	before := h.s.Model.ID
	quit, send := slashTo(ctx, h.s, line, out, out)
	res := app.CommandResult{Quit: quit, Send: send}
	if h.s.Model.ID != before {
		res.Model = h.s.Model.ID
	}
	return res
}

// programCommand runs the slash commands that act on the terminal program, not the session: /verbose and /anim change what is shown, and
// /restart starts the chat again with other flags (the ones that decide the shape of a session: the delegation policy, tool servers,
// trust), carrying the conversation over when it can be.
func (h *sessionHost) programCommand(ctx context.Context, line string, out io.Writer) (app.CommandResult, bool) {
	f := strings.Fields(line)
	onOff := func(name string) (string, bool) {
		if len(f) < 2 {
			return "on", true
		}
		switch strings.ToLower(f[1]) {
		case "on", "off":
			return strings.ToLower(f[1]), true
		}
		fmt.Fprintf(out, "usage: %s [on|off]\n", name)
		return "", false
	}
	if msg, off := h.s.SlashOff(f[0]); off {
		fmt.Fprintln(out, msg)
		return app.CommandResult{}, true
	}
	switch f[0] {
	case "/plugins":
		fmt.Fprintln(out, pluginsSlash(h.s, strings.TrimSpace(strings.TrimPrefix(line, "/plugins"))))
		return app.CommandResult{}, true
	case "/delivery":
		fmt.Fprintln(out, h.s.DeliveryCommand(strings.TrimSpace(strings.TrimPrefix(line, "/delivery"))))
		return app.CommandResult{}, true
	case "/goal", "/loop":
		return h.goalCommand(ctx, f, line, out), true
	case "/research":
		goalText, msg := h.s.ResearchCommand(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "/research")))
		if msg != "" {
			fmt.Fprintln(out, msg)
		}
		if goalText == "" {
			return app.CommandResult{}, true
		}
		return app.CommandResult{Send: goalCommandTo(ctx, h.s, &h.goal, goalText, out)}, true
	case "/scan":
		goalText, msg := h.s.ScanCommand(context.Background(), strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "/scan")))
		if msg != "" {
			fmt.Fprintln(out, msg)
		}
		if goalText == "" {
			return app.CommandResult{}, true
		}
		return app.CommandResult{Send: goalCommandTo(ctx, h.s, &h.goal, goalText, out)}, true
	case "/pentest":
		goalText, msg, err := h.s.PentestCommand(ctx, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "/pentest")), h.s.ConfirmPentest)
		if err != nil {
			msg = "test not started: " + err.Error()
		}
		if msg != "" {
			fmt.Fprintln(out, msg)
		}
		if goalText == "" {
			return app.CommandResult{}, true
		}
		return app.CommandResult{Send: goalCommandTo(ctx, h.s, &h.goal, goalText, out)}, true
	case "/verbose":
		if v, ok := onOff("/verbose"); ok {
			fmt.Fprintf(out, "verbose: %s (notices and tool errors %s)\n", v, map[string]string{"on": "are shown", "off": "show only warnings"}[v])
			return app.CommandResult{Verbose: v}, true
		}
		return app.CommandResult{}, true
	case "/anim":
		if v, ok := onOff("/anim"); ok {
			fmt.Fprintf(out, "animation: %s\n", v)
			return app.CommandResult{Anim: v}, true
		}
		return app.CommandResult{}, true
	case "/fav":
		ref := h.s.ModelRef()
		if len(f) > 1 {
			ref = f[1]
		}
		if len(f) > 2 || ref == "" {
			fmt.Fprintln(out, "usage: /fav [provider/model]: star the model, or unstar it; this session's model when none is named")
			return app.CommandResult{}, true
		}
		fmt.Fprintln(out, favoriteLine(h.menu, h.s.Home(), ref))
		return app.CommandResult{}, true
	case "/roles":
		if len(f) == 1 {
			fmt.Fprintln(out, "which model each service role runs on (change one with /roles role=provider/model; the chat restarts with it; the models child agents may use are the delegation policy's, --agent-model):")
			for _, r := range h.s.RoleModels() {
				fmt.Fprintf(out, "  %-10s %-44s %s\n", r.Role, r.Model, r.From)
			}
			return app.CommandResult{}, true
		}
		var typed []string
		for _, kv := range f[1:] {
			role, ref, ok := strings.Cut(kv, "=")
			if !ok || role == "" || ref == "" {
				fmt.Fprintln(out, "usage: /roles [role=provider/model ...]: show the table, or change service roles (e.g. /roles compactor=ollama/qwen3:8b judge=anthropic/claude-opus-5-5)")
				return app.CommandResult{}, true
			}
			if !session.ServiceRole(role) {
				fmt.Fprintf(out, "roles: %s is not a service role: the main agent's model is /model's, child agents' the delegation policy's (--agent-model); the service roles are %s\n", tools.SanitizeForTerminal(role), strings.Join(serviceRoles, ", "))
				return app.CommandResult{}, true
			}
			if _, err := h.s.CheckModel(ref); err != nil {
				fmt.Fprintf(out, "roles: %s=%s: %v\n", role, ref, err)
				return app.CommandResult{}, true
			}
			typed = append(typed, "--role-model", role+"="+ref)
		}
		args, err := restartArgs(h.s, typed, false)
		if err != nil {
			fmt.Fprintln(out, "roles:", err)
			return app.CommandResult{}, true
		}
		fmt.Fprintf(out, "restarting: sleipnir chat %s\n", strings.Join(args, " "))
		return app.CommandResult{Restart: args}, true
	case "/login":
		// The terminal is the program's while it runs, and a key is typed hidden or a browser sign-in prints its address: so the chat is
		// left, `sleipnir login` runs on the terminal, and the chat comes back with its conversation.
		if len(f) > 2 {
			fmt.Fprintln(out, "usage: /login [provider]: sign in, or paste a key, for a provider (none named: a menu asks); chatgpt is your ChatGPT plan")
			return app.CommandResult{}, true
		}
		cfg, _, err := config.Load(config.LoadOpts{UntrustedProject: true})
		if err == nil && len(f) == 2 {
			err = loginName(cfg, f[1])
		}
		if err != nil {
			fmt.Fprintln(out, strings.TrimPrefix(tools.SanitizeForTerminal(err.Error()), "login: "))
			return app.CommandResult{}, true
		}
		args, err := restartArgs(h.s, nil, false)
		if err != nil {
			fmt.Fprintln(out, "login:", err)
			return app.CommandResult{}, true
		}
		h.first = append([]string{"login"}, f[1:]...)
		fmt.Fprintln(out, "leaving the chat to sign in; it comes back where you were")
		return app.CommandResult{Restart: args}, true
	case "/new", "/clear", "/resume":
		var typed []string
		switch {
		case f[0] == "/resume" && len(f) > 1:
			typed = []string{"--resume", f[1]}
		case f[0] == "/resume":
			typed = []string{"--continue"}
		}
		if f[0] == "/resume" {
			spec := ""
			if len(f) > 1 {
				spec = f[1]
			}
			if err := h.s.CheckResume(spec); err != nil { // the chat stays: a start that cannot happen would end it
				fmt.Fprintln(out, "resume:", tools.SanitizeForTerminal(err.Error()))
				return app.CommandResult{}, true
			}
		}
		args, err := restartArgs(h.s, typed, f[0] != "/resume")
		if err != nil {
			fmt.Fprintln(out, f[0]+":", err)
			return app.CommandResult{}, true
		}
		fmt.Fprintf(out, "restarting: sleipnir chat %s\n", strings.Join(args, " "))
		return app.CommandResult{Restart: args}, true
	case "/rewind":
		return h.rewind(f[1:], out), true
	case "/restart":
		rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), f[0]))
		args, err := restartArgs(h.s, splitArgs(rest), false)
		if err != nil {
			fmt.Fprintln(out, f[0]+":", err)
			return app.CommandResult{}, true
		}
		fmt.Fprintf(out, "restarting: sleipnir chat %s\n", strings.Join(args, " "))
		return app.CommandResult{Restart: args}, true
	}
	return app.CommandResult{}, false
}

// Mode is the permission mode in force.
func (h *sessionHost) Mode() string { return string(h.s.Perm.Mode()) }

// SetMode sets the mode and reports the one in force.
func (h *sessionHost) SetMode(mode string) string {
	h.s.SetMode(perm.Mode(mode))
	return string(h.s.Perm.Mode())
}

// chatCommand is a slash command of the chat's own, for the list the prompt completes from. The text of /help is chatHelp, and a
// test keeps the two together.
type chatCommand struct{ name, args, desc string }

var chatCommands = []chatCommand{
	{"help", "", "this text (and your custom commands and skills)"},
	{"delivery", "[fix|merge|both|off|resume]", "GitHub automation that stands until changed"},
	{"goal", "[text|pause|resume|clear|clear-plan]", "keep working until a goal is met, judged on evidence (--research=DEPTH researches first)"},
	{"loop", "[text|pause|resume|stop]", "keep working on a task or the current goal until stopped"},
	{"research", "[quick|standard|deep] QUESTION", "the agents research the question on the web and publish a wiki; alone, the runs; status|build|open|export RUN"},
	{"scan", "[survey|standard|deep] [DIR]", "the agents map the repository at HEAD, hunt it for holes and report what they proved; alone, the scans; status|report|rerun|compare SCAN"},
	{"pentest", "[quick|standard|deep] TARGET [GOAL]", "the agents attack a live target over the network, record every exchange and report what they confirmed; alone, the runs; status|report|check|coverage|close RUN"},
	{"plugins", "[enable|disable|reset ID]", "the plugins of this session: list them, or switch one on or off (it applies when the session starts again)"},
	{"status", "", "model, mode, session, budget and cost at a glance"},
	{"permissions", "", "the mode and the rules in force, among them what you allowed this session"},
	{"trust", "", "this project's own instructions and settings: what they are, and whether you trusted them"},
	{"cost", "", "tokens, cost and cache hit ratio so far"},
	{"stats", "", "the stats page (ctrl+t): cost, cache, what it saved, the prompt's layers"},
	{"context", "", "layer sizes of the current prompt"},
	{"compact", "[focus]", "fold the older thread now"},
	{"agents", "[stop ID|stop all]", "the agents page (ctrl+g): the child agents as a tree; stop a child's turn and everything below it"},
	{"steer", "TEXT", "tell the running turn something without stopping it: the agent reads it with its next step"},
	{"queue", "[drop N|clear]", "the lines typed while a turn runs, sent when it is over: list them, drop one, or clear them"},
	{"model", "[provider/model]", "show the model, or change it: the main agent moves its conversation (the prompt cache starts over)"},
	{"effort", "[level]", "show or change reasoning effort; each model uses its closest supported level"},
	{"fav", "[provider/model]", "star a model, or unstar it (this one when none is named): starred models come first in /model and `sleipnir models`"},
	{"login", "[provider]", "add a key, or sign in with your ChatGPT plan, for a provider; the chat comes back where you were"},
	{"budget", "[usd|off]", "show or set the dollar budget for the turns from now on"},
	{"allow", "<rule>", "allow for the rest of this session what would otherwise ask: tests, Bash(go test:*), Edit(src/**)"},
	{"verbose", "[on|off]", "show or hide notices and tool errors"},
	{"anim", "[on|off]", "turn the motion on or off"},
	{"roles", "[role=model]", "which model each service role runs on (compactor, judge, fallback, embedder, reranker, vision); change one (the chat restarts with it)"},
	{"new", "", "start the conversation again, empty (the same model and mode)"},
	{"clear", "", "the same as /new"},
	{"resume", "[id]", "continue an earlier session: the newest of this project, or one of the earlier ones listed as you type"},
	{"restart", "[flags]", "start the chat again with other flags: --no-mcp, --agents-max N, --cwd DIR, ... (the conversation comes along when it can)"},
	{"sessions", "", "the newest sessions; resume one with sleipnir --resume <id>"},
	{"rename", "[NAME]", "name this session, or say its name: /resume, sleipnir sessions and the web show it (1 to 60 characters)"},
	{"jobs", "[stop ID | log ID]", "the background jobs the agents started (dev servers, watchers) with the local addresses they serve, and the processes their finished commands left running; stop one, or read a job's output"},
	{"browser", "[shot|open URL|back|forward|reload|tab ID|point X Y [W H] NOTE]", "the session's browser: its tabs, which agent drives each, and the newest screenshot saved to a file; open a page, or point the agent at a spot of it"},
	{"cwd", "", "the directory this session works in"},
	{"mode", "<m>", "default | accept-edits | plan | bypass | yolo"},
	{"plan", "[prompt]", "switch to read-only mode; with a prompt, start planning it"},
	{"rewind", "[N both|conversation|code]", "go back to before one of your messages: the code, the conversation or both; a checkpoint id restores files only; undo takes it back"},
	{"diff", "[id]", "show what changed in the newest checkpoint that changed a file, or in checkpoint <id>"},
	{"recon", "", "show the project map pinned in the shared layer"},
	{"memory", "[list|add|remove|search] [user|project|session|code] [TEXT]", "the agents' notes by scope: list them, add or remove one, search them (scope code: the code, by meaning)"},
	{"skills", "", "list the skills the model can load"},
	{"mcp", "", "MCP tool servers: state and tools"},
	{"exit", "", "quit (also Ctrl-D, or Ctrl-C twice at the prompt)"},
}

// chatSlashCommands is every slash command the session answers: the chat's own, then the custom commands, the skills a person may
// invoke and the prompts of the tool servers.
func chatSlashCommands(s *session.Session) []input.Command {
	var out []input.Command
	for _, c := range chatCommands {
		out = append(out, input.Command{Name: c.name, Args: c.args, Description: c.desc})
	}
	have := map[string]bool{}
	for _, c := range out {
		have[c.Name] = true
	}
	add := func(c input.Command) {
		if !have[c.Name] {
			have[c.Name] = true
			out = append(out, c)
		}
	}
	if reg := s.Commands(); reg != nil {
		for _, c := range reg.List() {
			add(input.Command{Name: c.Name, Args: c.ArgumentHint, Description: firstText(c.Description, 70)})
		}
	}
	if s.Skills != nil {
		for _, k := range s.Skills.Skills() {
			add(input.Command{Name: k.Name, Description: firstText(k.Summary(), 70)})
		}
	}
	prompts := s.MCPPrompts()
	sort.Slice(prompts, func(i, j int) bool { return prompts[i].Command < prompts[j].Command })
	for _, p := range prompts {
		add(input.Command{Name: strings.TrimPrefix(p.Command, "/"), Description: firstText(p.Description, 70)})
	}
	return out
}
