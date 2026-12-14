package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/checkpoint"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/mcp"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tools"
	"github.com/anemos-labs/sleipnir/internal/tree"
	"github.com/anemos-labs/sleipnir/internal/trust"
	"github.com/anemos-labs/sleipnir/internal/tui/app"
	"github.com/anemos-labs/sleipnir/internal/tui/widget"
)

// init registers interactive chat and delegates interrupt handling to that command.
func init() {
	extraCommands["chat"] = cmdChat
	ownsInterrupt["chat"] = true
}

// quitHint is what a first Ctrl-C at the prompt says: the same line in the chat on a terminal and in this one.
const quitHint = app.QuitHint

// cmdChat is the interactive loop: type a goal, watch the agent work, steer with
// slash commands.
//
// Ctrl-C cancels what is running (a turn, and any question the turn is asking; a slash
// command; the start of the session) and nothing else. At the prompt a first Ctrl-C prints
// quitHint, and a second one within quitWindow, with nothing typed in between, quits. The
// handling is in one place, interrupts (chat_input.go), and main leaves SIGINT to it
// (ownsInterrupt): the process's context, which ends the session, is cancelled by SIGTERM only.
//
// The input is owned by one reader, stdinLines (chat_input.go): the prompt reads goals and an
// approval question reads its answer from it, and a line typed while a turn runs waits for the
// prompt instead of answering a question that comes later.
//
// A child agent that finishes while the main agent is idle wakes it (session.Options.Wake): the prompt gives way to a turn on the
// child's report, and comes back when that turn ends.
func cmdChat(ctx context.Context, args []string) error {
	fs := newFlagSet("chat", flag.ExitOnError)
	cf := registerChatFlags(fs) // chatflags.go: the same flags as `sleipnir web` parses for its sessions
	model, cwd, mode, trust, verbose, budget, noMCP := cf.model, cf.cwd, cf.mode, cf.trust, cf.verbose, cf.budget, cf.noMCP
	resume, allow, plain, noAnim := cf.resume, cf.allow, cf.plain, cf.noAnim
	if err := fs.Parse(args); err != nil {
		return err
	}
	limits, err := cf.agents.limits()
	if err != nil {
		return usageError(fs, "chat: "+err.Error())
	}
	if err := session.CheckCompactAt(*cf.compactAt); err != nil {
		return usageError(fs, "chat: "+err.Error())
	}
	box, err := sandboxSpec(*cf.sandbox, *cf.sandboxNetwork)
	if err != nil {
		return usageError(fs, "chat: "+err.Error())
	}
	checkForUpdateInBackground()
	// Nothing says which model to use: ask the provider what it has, once (pick.go).
	asking := bufio.NewReader(os.Stdin)
	if err := ensureModel(ctx, model, asking, os.Stderr, func() (string, error) { return readSecret(ctx, asking) }, term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))); err != nil {
		return err
	}
	sessionOptions := func(spec string) session.Options {
		return chatOptions(session.Options{AutoFix: *cf.autoFix, AutoMerge: *cf.autoMerge,
			Cwd: *cwd, Model: *model, Mode: perm.Mode(*mode), Git: *cf.git, AgentLimits: limits,
			TrustProject: *trust, BudgetUSD: *budget, CompactAtPercent: *cf.compactAt, Resume: spec, NoMCP: *noMCP, NoMemory: *cf.noMemory, Sandbox: box, TrainingLogs: *cf.trainingLogs,
			RoleModels: cf.roleModels.values(), Allow: expandAllow(*allow),
		})
	}
	// On a terminal that can be drawn on the chat is a program (internal/tui/app): a live region with a status line, the prompt
	// stack and the input, markdown, diffs, a dialog for approvals. Anything else, a pipe, a file, TERM=dumb or --plain, gets the
	// line chat below, byte for byte what it has always printed.
	if !*plain && app.CanDrawChat(os.Stdin, os.Stdout, os.Getenv) {
		dir := *cwd
		if dir == "" {
			dir, _ = os.Getwd()
		}
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		return chatOnTerminal(ctx, chatTTY{resume: resume, options: sessionOptions, cwd: dir, verbose: *verbose, noAnim: *noAnim})
	}
	// From here on Ctrl-C is this command's: registered before anything slow starts, so that
	// it never meets the default action, which would end the process.
	intr := newInterrupts()
	stopWatching := intr.watch()
	defer stopWatching()
	spec, err := resume()
	if err != nil {
		return err
	}
	isTerminal := term.IsTerminal(int(os.Stdin.Fd()))
	lines := newStdinLines(os.Stdin, !isTerminal)
	o := sessionOptions(spec)
	sink := session.NewTextSink(os.Stdout, os.Stderr, session.RootAgent, *verbose)
	if isTerminal {
		o.Prompter = session.LinePrompter(lines.Answer, os.Stderr)
	}
	o.Sink = sink
	// A child's report that waits while the prompt does wakes the main agent: the read below gives way to a turn on it.
	wake := make(chan struct{}, 1)
	o.Wake = func() { poke(wake) }
	session.Version = version
	// Starting can take a while (catalogue, recon, tool servers), and Ctrl-C ends it. The
	// context is not cancelled when New returns: what New starts may keep it.
	startCtx, cancelStart := context.WithCancel(ctx)
	defer cancelStart()
	intr.begin(cancelStart)
	s, err := session.New(startCtx, o)
	intr.end()
	if err != nil {
		return err
	}
	defer s.Close()

	fmt.Fprintln(os.Stderr, wrapFor(os.Stderr, fmt.Sprintf("sleipnir %s · %s%s · %s · session %s", version, tools.SanitizeForTerminal(s.Model.ID), budgetLabel(s), modeName(s), s.ID)))
	if a := s.Main(); s.Resumed() && a != nil {
		fmt.Fprintln(os.Stderr, resumedLine(s, a))
	}
	fmt.Fprintln(os.Stderr, "Type a message, or /help. Ctrl-C cancels the current turn (twice at the prompt quits); /exit or Ctrl-D quits.")
	if n := updateNotice(); n != "" {
		fmt.Fprintln(os.Stderr, wrapFor(os.Stderr, n))
	}
	if n := staleNotice(); n != "" {
		fmt.Fprintln(os.Stderr, wrapFor(os.Stderr, "sleipnir: "+n))
	}
	for {
		if ctx.Err() != nil { // SIGTERM, in the middle of a turn or not
			s.SetEndReason(session.EndInterrupted)
			fmt.Fprintln(os.Stderr)
			return nil
		}
		fmt.Fprint(os.Stderr, "\n› ")
		line, err := readWoken(ctx, lines, intr.idle, wake)
		switch {
		case errors.Is(err, errWoken):
			fmt.Fprintln(os.Stderr)
			runInboxTurn(ctx, intr, s, sink)
			continue
		case err == nil:
			intr.disarm() // whatever was typed, a Ctrl-C after it is a first one again
		case errors.Is(err, errInterrupted):
			if intr.pressed() {
				s.SetEndReason(session.EndInterrupted)
				fmt.Fprintln(os.Stderr)
				return nil
			}
			fmt.Fprintln(os.Stderr, "\n"+quitHint)
			continue
		case errors.Is(err, io.EOF):
			s.SetEndReason(session.EndExit)
			fmt.Fprintln(os.Stderr)
			return nil
		case errors.Is(err, context.Canceled):
			s.SetEndReason(session.EndInterrupted)
			fmt.Fprintln(os.Stderr)
			return nil
		default:
			s.SetEndReason(session.EndError)
			return err
		}
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "/"):
			var quit bool
			var send string
			intr.run(ctx, func(c context.Context) { quit, send = slash(c, s, line) })
			if quit {
				s.SetEndReason(session.EndExit)
				return nil
			}
			if send == "" {
				continue
			}
			line = send // a custom command or skill expanded into a prompt
		}
		runTurn(ctx, intr, s, sink, line)
	}
}

// chatOptions marks a session as interactive: a person is at the keyboard across
// turns, so children may outlive a turn and a finished child wakes the main agent
// instead; run is a batch run and does not set it.
func chatOptions(o session.Options) session.Options {
	o.Interactive = true
	return o
}

// modeName is the session's permission mode as the start line shows it.
func modeName(s *session.Session) string { return string(s.Perm.Mode()) }

// errWoken is readWoken's error when a child agent's report woke the main agent before a line came.
var errWoken = errors.New("woken by a child agent's report")

// readWoken is readInput that gives way when wake fires: a line typed meanwhile stays queued for the next read.
func readWoken(ctx context.Context, in *stdinLines, abort, wake <-chan struct{}) (string, error) {
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	woken := make(chan struct{})
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-wake:
			close(woken)
			cancel()
		case <-done:
		}
	}()
	line, err := readInput(rctx, in, abort)
	if err != nil && ctx.Err() == nil {
		select {
		case <-woken:
			return "", errWoken
		default:
		}
	}
	return line, err
}

// runInboxTurn runs a turn of the main agent on what waits in its inbox (a child's report), with Ctrl-C bound to it as to any turn.
func runInboxTurn(parent context.Context, intr *interrupts, s *session.Session, sink *session.TextSink) {
	var res *session.Result
	var err error
	calls := sink.ToolCalls()
	intr.run(parent, func(ctx context.Context) { res, err = s.RunInbox(ctx) })
	if res == nil && err == nil {
		return // nothing was waiting after all
	}
	fmt.Fprintln(os.Stdout)
	turnEnd(s, res, err, 0, sink.ToolCalls()-calls)
}

// runTurn runs one goal with Ctrl-C bound to that turn only (interrupts.run): it cancels the
// turn, and with it a question the turn is asking, and nothing else. parent is the process's
// context, which SIGTERM cancels.
func runTurn(parent context.Context, intr *interrupts, s *session.Session, sink *session.TextSink, goal string) {
	start := time.Now()
	var res *session.Result
	var err error
	calls := sink.ToolCalls()
	intr.run(parent, func(ctx context.Context) { res, err = s.Run(ctx, goal) })
	fmt.Fprintln(os.Stdout)
	turnEnd(s, res, err, time.Since(start), sink.ToolCalls()-calls)
}

// turnEnd writes the lines a turn of the line chat ends on: its summary, and how it ended when it did not end well. took is how
// long it ran (0: not measured, and the summary leaves it out) and calls the tool calls every agent made while it ran (none is not
// said), as the chat on a terminal and the page say them.
func turnEnd(s *session.Session, res *session.Result, err error, took time.Duration, calls int) {
	if res != nil {
		head := ""
		if took > 0 {
			head = widget.Elapsed(took) + " · "
		}
		if calls > 0 {
			head += fmt.Sprintf("%d %s · ", calls, plural(calls, "tool call", "tool calls"))
		}
		fmt.Fprintf(os.Stderr, "── %s%s · cache hit %.0f%%\n",
			head, spentText(s.Cost(), res.ListUSD, res.Plan), res.Usage.HitRatio()*100) // the session's: a cancelled or failed turn's own figure leaves the main agent out
	}
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(os.Stderr, "(cancelled)")
	case errors.Is(err, agent.ErrBudget):
		fmt.Fprintln(os.Stderr, tools.SanitizeForTerminal(budgetStopped(s, res, "/budget").Error()))
	default:
		fmt.Fprintln(os.Stderr, "error:", tools.SanitizeForTerminal(err.Error()))
	}
}

const chatHelp = `conversation
/delivery [mode]   stands until changed: fix | merge | both | off | resume
/goal TEXT         work until it is met, judged on evidence (/goal: status)
/loop [TEXT]       keep working until stopped (/loop pause, resume or stop)
/research [d] Q    research Q on the web into a wiki (/research: the runs)
/scan [d] [DIR]    map and hunt the repo, report what it proves (/scan: list)
/pentest [d] T     attack a live target, report what it confirmed
/new               start again, empty (same model and mode)
/clear             the same as /new
/resume [id]       pick an earlier session from a menu, and continue it
/sessions          the newest sessions
/rename [NAME]     name this session (the name /resume and the web show)
/compact [focus]   fold the older thread now; focus says what to keep in view
/rewind [N what]   go back to before message N: both | conversation | code
/diff [id]         what changed in the newest checkpoint, or in <id>
/exit              quit (Ctrl-D, or Ctrl-C twice at the prompt)

model and cost
/model [ref]       pick a model from a menu; the conversation carries over
/effort [level]    show or change reasoning effort (closest supported level)
/fav [ref]         star a model, or unstar it; starred ones lead in /model
/login [provider]  add a key, or sign in with ChatGPT (the chat comes back)
/budget [usd|off]  the dollar budget for the turns from now on
/cost              tokens, cost and cache hit ratio so far
/stats             the stats page (ctrl+t): cost, cache, savings, layers
/context           what each layer of the prompt weighs
/status            model, mode, session, budget and cost at a glance

permissions
/mode <m>          default | accept-edits | plan | bypass | yolo
/plan [prompt]     switch to read-only mode; with a prompt, start planning it
/allow <rule>      allow, this session, what would ask: tests, Bash(go test:*)
/permissions       the mode and the rules in force
/trust             this project's own instructions and settings, and your yes

agents, and the program
/agents [stop ID]  the child agents (ctrl+g: the agents page); stop one
/roles [role=m]    which model each service role runs on; change one (restarts)
/restart [flags]   start again with other flags: --no-mcp, --agents-max N, ...
/plugins [on|off]  the plugins: list them, or switch one (/plugins off web)
/steer TEXT        tell the running turn something, without stopping it
/queue [drop N]    what waits for the turn: list, drop one, or clear all
/verbose [on|off]  notices and tool errors
/anim [on|off]     motion
/jobs [stop ID]    background jobs (dev servers) and their local addresses
/browser [point]   the browser's tabs, agents and screenshot; point at a spot
/cwd               the directory this session works in

what the model knows
/recon             the project map in the shared layer
/memory [list]     the agents' notes by scope; add, remove N, search Q
/skills            the skills the model can load
/mcp               tool servers: state and tools (/mcp reconnect NAME)
/help              this text, and your custom commands and skills`

// maxSessionName is the most characters a session's name holds, in the terminal's /rename and the web's rename alike.
const maxSessionName = 60

// sessionNameProblem says what is wrong with a session name, "" when nothing is: a name is 1 to 60 characters of valid UTF-8,
// without control characters. It is the rule the web interface's rename applies.
func sessionNameProblem(name string) string {
	if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > maxSessionName || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "a name is 1 to 60 characters, without control characters"
	}
	return ""
}

// renameSlash is /rename [NAME]: alone, it says the session's name; with a name, it checks it as the web interface's rename does
// and writes it to the session's sidecar (session.Meta), where /resume, `sleipnir sessions` and the web's Sessions page read it.
// It returns the line to show.
func renameSlash(s *session.Session, name string) string {
	if name == "" {
		m, err := session.LoadMeta(s.Dir)
		switch {
		case err != nil:
			return "rename: " + err.Error()
		case strings.TrimSpace(m.Name) == "":
			return "this session has no name (give it one: /rename NAME)"
		}
		return "name: " + tools.SanitizeForTerminal(m.Name)
	}
	if p := sessionNameProblem(name); p != "" {
		return "rename: " + p
	}
	if err := session.UpdateMeta(s.Dir, func(m *session.Meta) { m.Name = name }); err != nil {
		return "rename: " + err.Error()
	}
	return "name: " + tools.SanitizeForTerminal(name)
}

// slash handles a slash command. It reports whether to quit, and the prompt to
// send when the command starts a task or expands a custom command or skill.
// It writes to the process's standard streams, as the line chat always has.
func slash(ctx context.Context, s *session.Session, line string) (quit bool, send string) {
	return slashTo(ctx, s, line, os.Stdout, os.Stderr)
}

// slashTo is slash with the streams given: what a command says goes to stderr (a diff, which is output, goes to stdout). The chat on a
// terminal gives both the same buffer, because nothing but its program may write to the terminal.
func slashTo(ctx context.Context, s *session.Session, line string, stdout, stderr io.Writer) (quit bool, send string) {
	f := strings.Fields(line)
	if msg, off := s.SlashOff(f[0]); off {
		fmt.Fprintln(stderr, msg)
		return false, ""
	}
	switch f[0] {
	case "/plugins":
		fmt.Fprintln(stderr, pluginsSlash(s, strings.TrimSpace(strings.TrimPrefix(line, "/plugins"))))
		return false, ""
	case "/exit", "/quit":
		return true, ""
	case "/help", "/?":
		fmt.Fprintln(stderr, chatHelp)
		printCustom(s, stderr)
	case "/skills":
		printSkills(s, stderr)
	case "/mcp":
		if len(f) == 3 && f[1] == "reconnect" {
			name := tools.SanitizeForTerminal(f[2])
			switch err := s.MCPReconnect(f[2]); {
			case errors.Is(err, mcp.ErrUnknownServer):
				fmt.Fprintf(stderr, "mcp: no server named %q in this session; /mcp lists them\n", name)
			case err != nil:
				fmt.Fprintln(stderr, "mcp: reconnect refused:", strings.TrimPrefix(err.Error(), "mcp: "))
			default:
				fmt.Fprintf(stderr, "reconnecting %s: /mcp shows its state when it answers\n", name)
			}
			break
		}
		printMCP(s, stderr)
	case "/status":
		printStatus(stderr, s)
	case "/permissions":
		printPermissions(stderr, s)
	case "/trust":
		home, _ := os.UserHomeDir()
		dir := s.Cwd() // the session's project, which --cwd (or a tab of sleipnir web) chooses: not the process's directory
		if err := trustShow(stderr, trust.OpenLedger(session.TrustLedgerPath(home)), home, dir); err != nil {
			fmt.Fprintln(stderr, "trust:", err)
		}
	case "/cost":
		printCost(stderr, s)
	case "/stats": // in the terminal program the page is drawn by the program itself (internal/tui/app, page); this is the line chat's
		printCost(stderr, s)
		printContext(stderr, s)
	case "/context":
		printContext(stderr, s)
	case "/compact":
		compactNow(ctx, s, strings.TrimSpace(strings.TrimPrefix(line, f[0])), stderr)
	case "/agents":
		agentsSlash(stderr, s, f[1:])
	case "/steer":
		text := strings.TrimSpace(strings.TrimPrefix(line, f[0]))
		if text == "" {
			fmt.Fprintln(stderr, "usage: /steer TEXT: tell the running turn something without stopping it (use the other file, skip the tests); it is read with the agent's next step")
			break
		}
		a := s.Main()
		if a == nil || !s.TurnRunning() {
			// a steer typed between turns would wait in the inbox and be read as a steer of the next one: the web page refuses it too
			fmt.Fprintln(stderr, "no turn is running: send it as a message")
			break
		}
		a.Steer(text)
		fmt.Fprintln(stderr, "steering sent: the agent reads it with its next step")
	case "/queue":
		// the line chat reads a line when the turn before it is over, so nothing ever waits in a queue of its own
		out, _ := app.QueueCommand(line, nil)
		fmt.Fprintln(stderr, out)
	case "/plan":
		s.SetMode(perm.ModePlan)
		fmt.Fprintln(stderr, "plan mode: read-only")
		if prompt := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), f[0])); prompt != "" {
			return false, "Plan the task below. Inspect the project and present a concrete plan; do not implement changes. Keep any delegated work read-only.\n\n" + prompt
		}
	case "/model":
		if len(f) < 2 {
			fmt.Fprintf(stderr, "model: %s (change it with /model provider/model; list them with `sleipnir models`)\n", s.Model.ID)
			break
		}
		if ref, err := s.SwitchModel(ctx, f[1]); err != nil {
			fmt.Fprintln(stderr, tools.SanitizeForTerminal(err.Error()))
		} else {
			fmt.Fprintf(stderr, "model: %s (the conversation carries over; the prompt cache starts over)\n", ref)
		}
	case "/effort":
		if len(f) > 1 {
			level := strings.Join(f[1:], " ")
			if !effortLevel(level) {
				// a word that names no level would have reset the effort to the default: it is refused, as the web page refuses it
				fmt.Fprintln(stderr, "effort: "+effortLevelsText+"; got "+strconv.Quote(level))
				break
			}
			s.SetEffort(level)
		}
		wanted, applied := s.Effort()
		if wanted == "" {
			wanted = "default"
		}
		if applied == "" {
			applied = "provider default"
		}
		fmt.Fprintf(stderr, "effort: %s (this model: %s)\n", wanted, applied)
		if len(f) > 1 {
			fmt.Fprintln(stderr, "Applies to subsequent requests; child agents use their closest supported level.")
		} else {
			fmt.Fprintln(stderr, "Choose: /effort default|none|minimal|low|medium|high|xhigh|max")
		}
	case "/fav":
		ref := s.ModelRef()
		if len(f) > 1 {
			ref = f[1]
		}
		if len(f) > 2 || ref == "" {
			fmt.Fprintln(stderr, "usage: /fav [provider/model]: star the model, or unstar it; this session's model when none is named")
			break
		}
		fmt.Fprintln(stderr, favoriteLine(nil, s.Home(), ref))
	case "/budget":
		if len(f) < 2 {
			if b := s.Budget(); b > 0 {
				fmt.Fprintf(stderr, "budget: $%.2f, spent $%.4f (change it with /budget <dollars>, /budget off removes it)\n", b, s.Cost())
			} else {
				fmt.Fprintf(stderr, "budget: none, spent $%.4f (set one with /budget <dollars>)\n", s.Cost())
			}
			break
		}
		usd, err := parseBudget(f[1])
		if err == nil {
			err = s.SetBudget(usd)
		}
		switch {
		case err != nil:
			fmt.Fprintln(stderr, "budget:", err)
		case usd == 0:
			fmt.Fprintln(stderr, "budget: removed")
		default:
			fmt.Fprintf(stderr, "budget: $%.2f for the turns from now on (spent so far $%.4f)\n", usd, s.Cost())
		}
	case "/allow":
		rules := expandAllow(f[1:])
		if len(rules) == 0 {
			fmt.Fprintln(stderr, "usage: /allow tests | /allow 'Bash(go test:*)' | /allow 'Edit(src/**)' ...: allow for the rest of this session what would otherwise ask; tests is the build and test commands of most projects ("+testsPresetSummary+")")
			break
		}
		var done []string
		for _, r := range rules {
			if err := s.AllowForSession(r); err != nil {
				fmt.Fprintf(stderr, "allow %s: %v\n", tools.SanitizeForTerminal(r), err)
			} else {
				done = append(done, tools.SanitizeForTerminal(r))
			}
		}
		switch {
		case slices.Contains(f[1:], testsPreset) && len(done) >= len(testsAllow): // the "tests" preset: its rules are one idea, and not a Go one
			fmt.Fprintf(stderr, "allowed for this session: the build and test commands (%s; %d rules)\n", testsPresetSummary, len(done))
		case len(done) > 4:
			fmt.Fprintf(stderr, "allowed for this session: %d rules, among them %s, %s\n", len(done), done[0], done[1])
		case len(done) > 0:
			fmt.Fprintf(stderr, "allowed for this session: %s\n", strings.Join(done, ", "))
		}
	case "/jobs":
		jobsSlash(stderr, s, f[1:])
	case "/browser":
		if text := browserSlash(ctx, stderr, s, f[1:]); text != "" {
			return false, text
		}
	case "/cwd":
		fmt.Fprintf(stderr, "cwd: %s (a session works in one directory: start sleipnir there, or /restart --cwd DIR)\n", tildePath(s.Cwd()))
	case "/sessions":
		if err := printSessions(stdout, stderr, "", 10); err != nil {
			fmt.Fprintln(stderr, "sessions:", err)
		}
	case "/rename":
		fmt.Fprintln(stderr, renameSlash(s, strings.TrimSpace(strings.TrimPrefix(line, f[0]))))
	case "/mode":
		if len(f) < 2 {
			fmt.Fprintln(stderr, "mode:", s.Perm.Mode(), "(change it: /mode default | accept-edits | plan | bypass | yolo)")
			break
		}
		switch m := perm.Mode(f[1]); m {
		case perm.ModeDefault, perm.ModeAcceptEdits, perm.ModePlan, perm.ModeBypass, perm.ModeYolo:
			s.SetMode(m)
			fmt.Fprintln(stderr, "mode:", m)
		default:
			fmt.Fprintln(stderr, "unknown mode; use default, accept-edits, plan, bypass or yolo")
		}
	case "/rewind":
		rewind(stderr, s, f[1:])
	case "/diff":
		showDiff(stdout, stderr, s, f[1:])
	case "/memory":
		fmt.Fprintln(stderr, s.MemoryCommand(ctx, strings.TrimSpace(strings.TrimPrefix(line, f[0]))))
	case "/recon":
		if s.Shared != nil {
			fmt.Fprintln(stderr, tools.SanitizeForTerminal(s.Shared.Text()))
		}
	default:
		args := strings.TrimSpace(strings.TrimPrefix(line, f[0]))
		prompt, notices, ok, err := expandSlash(ctx, s, strings.TrimPrefix(f[0], "/"), args)
		for _, n := range notices {
			fmt.Fprintln(stderr, "note:", tools.SanitizeForTerminal(n))
		}
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "%s: %v\n", f[0], err)
		case !ok && f[0] == "/fork": // the web page's Fork: one session runs here at a time
			fmt.Fprintln(stderr, "a fork here is /rewind N conversation: the chat goes on from before your message N, and /resume reaches the session it leaves")
		case !ok:
			fmt.Fprintf(stderr, "unknown command %s; %stry /help\n", f[0], didYouMean(f[0]))
		default:
			return false, prompt
		}
	}
	return false, ""
}

// expandSlash turns a custom command or a user-invocable skill into the prompt
// to send. ok is false when nothing of that name exists.
func expandSlash(ctx context.Context, s *session.Session, name, args string) (prompt string, notices []string, ok bool, err error) {
	if strings.HasPrefix(name, "mcp__") {
		for _, p := range s.MCPPrompts() {
			if p.Command == "/"+name {
				text, err := s.MCPPrompt(ctx, p.Command, mcpPromptArgs(p, args))
				if err != nil {
					return "", nil, true, err
				}
				return text, nil, true, nil
			}
		}
	}
	if reg := s.Commands(); reg != nil {
		if _, found := reg.Get(name); found {
			exp, err := reg.Expand(ctx, name, args)
			if err != nil {
				return "", nil, true, err
			}
			return exp.Prompt, exp.Notices, true, nil
		}
	}
	if s.Skills != nil {
		if _, found := s.Skills.Get(name); found {
			l, err := s.Skills.LoadForUser(name, args)
			if err != nil {
				return "", nil, true, err
			}
			return l.Text(), nil, true, nil
		}
	}
	return "", nil, false, nil
}

// printCustom lists the user's own commands and skills under /help.
func printCustom(s *session.Session, w io.Writer) {
	if reg := s.Commands(); reg != nil {
		cmds := reg.List()
		if len(cmds) > 0 {
			fmt.Fprintln(w, "\ncustom commands:")
		}
		for _, c := range cmds {
			helpRow(w, c.Name, c.Description)
		}
	}
	if s.Skills != nil && s.Skills.Len() > 0 {
		fmt.Fprintln(w, "\nskills (also loadable by the model; /skills lists them):")
		for _, k := range s.Skills.Skills() {
			helpRow(w, k.Name, k.Summary())
		}
	}
}

// helpRow is a line of /help for a command of the person's or a skill: its name and as much of its description as keeps the line
// within 79 columns, as the table of the built-in commands is.
func helpRow(w io.Writer, name, desc string) {
	fmt.Fprintf(w, "/%-17s %s\n", name, firstText(desc, max(20, 60-max(0, len(name)-17))))
}

// printSkills lists available skills with bounded summaries and user-only markers, or explains
// where to place skill files when none exist.
func printSkills(s *session.Session, w io.Writer) {
	if s.Skills == nil || s.Skills.Len() == 0 {
		fmt.Fprintln(w, "no skills (put SKILL.md files under .sleipnir/skills/<name>/ or ~/.sleipnir/skills/<name>/)")
		return
	}
	for _, k := range s.Skills.Skills() {
		who := ""
		if k.DisableModelInvocation {
			who = " (you only)"
		}
		fmt.Fprintf(w, "  %-20s %s%s\n", k.Name, firstText(k.Summary(), 90), who)
	}
}

// printStatus is /status: what a person looks for when unsure what this session is doing.
func printStatus(w io.Writer, s *session.Session) {
	kind := "delegation off"
	if s.Tree != nil && !s.Tree.Policy().Off {
		kind = "main agent; " + plural(len(s.Tree.Snapshot()), "child agent", "child agents")
	}
	fmt.Fprintf(w, "model    %s (%s)\nmode     %s\nsession  %s (%s)\nversion  sleipnir %s\n", s.Model.ID, kind, s.Perm.Mode(), s.ID, tildePath(s.Dir), buildDescription())
	if b := s.Budget(); b > 0 {
		fmt.Fprintf(w, "budget   $%.2f\n", b)
	}
	printCost(w, s)
}

// gitAccess names each git mode as the web page does, with what it lets the agents do.
var gitAccess = map[string]string{
	perm.GitLocal: "Off (--git local): nothing leaves this computer; the agents push nothing and open no pull request or issue",
	perm.GitFork:  "Fork only (--git fork): the agents may push branches to your own fork, and open no pull request or issue",
	perm.GitHub:   "Full (--git github): the agents may push, open pull requests and issues, and comment, as the mode allows",
}

// printPermissions is /permissions: the mode, the GitHub access and every rule in force, so that "what did I allow?" has an answer.
// Rules that came from "don't ask again" are in the allow list with the rest.
func printPermissions(w io.Writer, s *session.Session) {
	fmt.Fprintln(w, "mode:", s.Perm.Mode())
	fmt.Fprintln(w, "GitHub access:", gitAccess[s.Perm.GitMode()]+"; /restart --git changes it")
	for _, a := range []perm.Action{perm.Allow, perm.Deny, perm.Ask} { // what a person gave first: deny and ask lists open with the built-in protections
		rules := s.Perm.Rules(a)
		if len(rules) == 0 {
			continue
		}
		fmt.Fprintf(w, "%s (%d):\n", a, len(rules))
		for i, r := range rules {
			if i == 40 || a != perm.Allow && i == 6 {
				fmt.Fprintf(w, "  ... %d more\n", len(rules)-i)
				break
			}
			fmt.Fprintln(w, "  "+tools.SanitizeForTerminal(r))
		}
	}
}

// costText is a cost to four places, and "<$0.0001" for a cost that is not nothing and would show as $0.0000.
func costText(usd float64) string {
	if usd > 0 && usd < 0.00005 {
		return "<$0.0001"
	}
	return fmt.Sprintf("$%.4f", usd)
}

// printCost shows the main agent's usage and what the session has spent, child agents included.
func printCost(w io.Writer, s *session.Session) {
	var u core.Usage
	if a := s.Main(); a != nil {
		u, _ = a.Usage()
	}
	usd := s.Cost()
	fmt.Fprintf(w, "input %d (uncached) + %d cached-read + %d cache-write · output %d · hit %.0f%% · %s\n",
		u.InputTokens, u.CacheReadTokens, u.CacheWriteTokens(), u.OutputTokens, u.HitRatio()*100, costText(usd))
}

// compactNow folds the thread on request and says what happened. focus tells the compactor
// what the user cares about. ctx is one that Ctrl-C cancels (the slash command runs under
// interrupts.run).
func compactNow(ctx context.Context, s *session.Session, focus string, w io.Writer) {
	rep, err := s.Compact(ctx, focus)
	switch {
	case err != nil:
		fmt.Fprintln(w, "compact:", err)
	case rep.Mode == "none":
		fmt.Fprintln(w, "nothing to compact yet")
	default:
		fmt.Fprintf(w, "compacted (%s): %d turns folded, %d → %d tokens; the next request writes the cached prefix again, once\n",
			rep.Mode, rep.FoldedTurns, rep.TokensBefore, rep.TokensAfter)
	}
}

func printContext(w io.Writer, s *session.Session) {
	a := s.Main()
	if a == nil {
		fmt.Fprintln(w, "no agent yet; send a goal first")
		return
	}
	est := core.NewBytesEstimator()
	st := a.Stack()
	total := 0
	row := func(name string, tokens int) { total += tokens; fmt.Fprintf(w, "  %-17s %7d tokens\n", name, tokens) }
	// the tool definitions are sent with every request, first, as the constitution is: without them the rows do not add up to the
	// prompt the over-window warning and the web's "constitution + tools" layer count
	tools := 0
	for _, t := range st.Tools {
		tools += est.Tokens(t.Name) + est.Tokens(t.Description) + est.Tokens(string(t.InputSchema))
	}
	row("tools", tools)
	row("constitution", st.Const.Tokens(est))
	row("shared pin", st.Shared.Tokens(est))
	row("role pin", st.RoleL.Tokens(est))
	row("notes", st.Notes.Tokens(est))
	row("spine", st.Spine.Tokens(est))
	row("thread (verbatim)", st.Thread.Tokens(est))
	fmt.Fprintf(w, "  %-17s %7d tokens (estimated from the text)\n", "total", total)
}

// agentsSlash is /agents: the session's child agents as a tree, one line each, or, with `stop ID`, stops a child (stopAgent: its turn
// and everything below it, and every process those agents started; its parent is told when it next looks); `stop all` stops every
// child of the main agent.
func agentsSlash(w io.Writer, s *session.Session, args []string) {
	switch {
	case len(args) == 0:
		printAgents(w, s)
	case len(args) == 2 && strings.EqualFold(args[0], "stop"):
		if s.Tree == nil {
			fmt.Fprintln(w, "agents: this session has no child agents")
			return
		}
		var stopped []string
		for _, st := range s.Tree.Snapshot() {
			id := st.ID
			parent := s.Tree.ParentOf(id)
			all := strings.EqualFold(args[1], "all")
			if all && parent != session.RootAgent || !all && id != args[1] {
				continue
			}
			if st.State != tree.StateRunning && st.State != tree.StateQueued {
				if !all {
					fmt.Fprintf(w, "agents: %s is %s, not working\n", firstText(id, 40), st.State)
					return
				}
				continue
			}
			if err := stopAgent(s, parent, id); err != nil {
				fmt.Fprintln(w, "agents:", tools.SanitizeForTerminal(err.Error()))
				return
			}
			stopped = append(stopped, id)
		}
		switch {
		case len(stopped) > 0:
			fmt.Fprintf(w, "stopped %s and what each started\n", firstText(strings.Join(stopped, ", "), 200))
		case strings.EqualFold(args[1], "all"):
			fmt.Fprintln(w, "agents: no child agent is working")
		default:
			fmt.Fprintf(w, "agents: no child agent %s\n", firstText(args[1], 40))
		}
	default:
		fmt.Fprintln(w, "usage: /agents lists the child agents; /agents stop ID stops a child's turn and everything below it; /agents stop all stops every child of the main agent")
	}
}

// stopAgent stops the child id of parent: its turn and every turn below it are cancelled (tree.Cancel), and every process those agents
// started is ended at once (Session.KillAgentWork), the command running now included: a command stuck in a loop does not outlive the stop,
// nor does a background job.
func stopAgent(s *session.Session, parent, id string) error {
	if err := s.Tree.Cancel(parent, id); err != nil {
		return err
	}
	below := map[string]bool{id: true}
	for changed := true; changed; { // the agents under id, at any depth, in whatever order the snapshot lists them
		changed = false
		for _, st := range s.Tree.Snapshot() {
			if !below[st.ID] && below[s.Tree.ParentOf(st.ID)] {
				below[st.ID], changed = true, true
			}
		}
	}
	var wg sync.WaitGroup // each kill may wait out a grace period: together, not one after another
	for a := range below {
		wg.Go(func() { s.KillAgentWork(a) })
	}
	wg.Wait()
	return nil
}

// stopChildren stops every child of the main agent that works or waits for a slot (stopAgent: its turn and everything below it, and
// every process those agents started); it returns their ids.
func stopChildren(s *session.Session) []string {
	if s == nil || s.Tree == nil {
		return nil
	}
	var out []string
	for _, st := range s.Tree.Status(session.RootAgent, nil, true) {
		if st.State != tree.StateRunning && st.State != tree.StateQueued {
			continue
		}
		if stopAgent(s, session.RootAgent, st.ID) == nil {
			out = append(out, st.ID)
		}
	}
	return out
}

// printAgents writes the session's child agents in tree order, indented by depth: id, kind of work, state, model and last activity.
func printAgents(w io.Writer, s *session.Session) {
	var snap []tree.Status
	if s.Tree != nil {
		snap = s.Tree.Snapshot()
	}
	if len(snap) == 0 {
		if s.Tree == nil || s.Tree.Policy().Off {
			fmt.Fprintln(w, "no child agents: delegation is off in this session")
			return
		}
		fmt.Fprintln(w, "no child agents yet: the main agent starts them with the agent tool when a job splits")
		return
	}
	depth := func(id string) int {
		d := 0
		for p := s.Tree.ParentOf(id); p != "" && p != session.RootAgent && d < 16; p = s.Tree.ParentOf(p) {
			d++
		}
		return d
	}
	for _, st := range snap {
		line := st.Last
		if line == "" {
			line = st.Report
		}
		fmt.Fprintf(w, "  %s%-14s %-8s %-9s %-24s %s\n", strings.Repeat("  ", depth(st.ID)), firstText(st.ID, 40), st.Work, st.State,
			firstText(st.Model, 40), firstText(oneLine(line), 80))
	}
}

// oneLine is the first line of s.
func oneLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// firstText is s cut to at most n bytes, on a character's boundary, and cleaned for a terminal: it is used for
// text somebody else wrote (a skill's description, a child agent's status line, a
// task title).
func firstText(s string, n int) string {
	s = tools.SanitizeForTerminal(s)
	if len(s) > n {
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		return s[:n] + "…"
	}
	return s
}

// rewindNote is what the agent is told after a /rewind: the files that were put back no longer hold the edits it remembers making, and a trial
// found it quoting one of them as if it were still on disk. Empty when nothing was changed.
func rewindNote(rep checkpoint.RestoreReport) string {
	if rep.DryRun {
		return ""
	}
	var files []string
	for _, f := range rep.Files {
		if f.Outcome == checkpoint.OutcomeDone && f.Action != checkpoint.ActionRmdir {
			files = append(files, f.Path)
		}
	}
	if len(files) == 0 {
		return ""
	}
	return "Notice from the harness: the person rewound the project's files to checkpoint " + rep.ID + " (/rewind). These were put back as they were before the edits you made after it, so they no longer hold those edits: " +
		tools.SanitizeForTerminal(strings.Join(files, ", ")) + ". Read them again before you rely on what you remember of them."
}

// showDiff is /diff: what changed since a checkpoint (without an id, the newest that changed a file), each file with its status
// and the agents that wrote it.
func showDiff(stdout, stderr io.Writer, s *session.Session, args []string) {
	id := ""
	if len(args) > 0 {
		id = args[0]
	} else {
		// no id: the newest checkpoint that changed a file (a trial's person typed /diff after an edit and was told to look up an id first)
		list := s.Ckpt.List()
		for i := len(list) - 1; i >= 0 && id == ""; i-- {
			if len(list[i].Files) > 0 {
				id = list[i].ID
			}
		}
		if id == "" {
			fmt.Fprintln(stderr, "usage: /diff <checkpoint id>   (no checkpoint has changed a file yet)")
			return
		}
		fmt.Fprintf(stderr, "checkpoint %s, the newest that changed a file\n", id)
	}
	diffs, err := s.Ckpt.Diff(id)
	if err != nil {
		fmt.Fprintln(stderr, "diff:", err)
		return
	}
	for _, d := range diffs {
		how := string(d.Status)
		if len(d.Agents) > 0 { // who wrote it, as the web page's Changes says by agent
			how += ", by " + strings.Join(d.Agents, ", ")
		}
		fmt.Fprintf(stdout, "%s (%s)\n%s\n", tools.SanitizeForTerminal(d.Path), tools.SanitizeForTerminal(how), tools.SanitizeForTerminal(d.Unified))
	}
}

// mcpPromptArgs maps what the user typed after a server prompt's command onto its
// declared arguments: name=value pairs, or bare words filling the arguments in
// order (the last one takes the rest of the line).
func mcpPromptArgs(p mcp.PromptEntry, line string) map[string]string {
	out := map[string]string{}
	line = strings.TrimSpace(line)
	if line == "" {
		return out
	}
	var bare []string
	for _, w := range strings.Fields(line) {
		if k, v, ok := strings.Cut(w, "="); ok && k != "" {
			out[k] = v
			continue
		}
		bare = append(bare, w)
	}
	var free []string
	for _, a := range p.Arguments {
		if _, set := out[a.Name]; !set {
			free = append(free, a.Name)
		}
	}
	for i, w := range bare {
		if i >= len(free) {
			break
		}
		if i == len(free)-1 {
			out[free[i]] = strings.Join(bare[i:], " ")
			break
		}
		out[free[i]] = w
	}
	return out
}

// parseBudget reads a dollar amount for /budget: "5", "$5", "0.50"; "off", "none" and "0" remove the budget.
func parseBudget(s string) (float64, error) {
	t := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "$"))
	if t == "off" || t == "none" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(t, 64)
	if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("want dollars such as 5 or 0.50, or off; got %q", s)
	}
	return v, nil
}

// didYouMean is "did you mean /model? " for a slash command that is a typo of one the chat has (a swapped or a missing letter), else "".
func didYouMean(typed string) string {
	name := strings.TrimPrefix(typed, "/")
	for _, c := range chatCommands {
		if len(name) >= 3 && editDistance(name, c.name) <= 2 && name != c.name {
			return "did you mean /" + c.name + "? "
		}
	}
	return ""
}

// editDistance is the number of single-letter changes, and swaps of two neighbours, between two words.
func editDistance(a, b string) int {
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}
