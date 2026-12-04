package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/checkpoint"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tools"
	"github.com/anemos-labs/sleipnir/internal/tui/widget"
)

// init registers runs and repository reconnaissance.
func init() {
	extraCommands["run"] = cmdRun
	extraCommands["recon"] = cmdRecon
}

type kvFlags map[string]string

// String formats the accumulated key/value overrides as a Go map for flag display.
func (k kvFlags) String() string { return fmt.Sprint(map[string]string(k)) }

// Set stores a nonempty role=model pair in an initialized map, replacing any prior value for the
// role.
func (k kvFlags) Set(v string) error {
	name, val, ok := strings.Cut(v, "=")
	if !ok || name == "" || val == "" {
		return fmt.Errorf("want role=model, got %q", v)
	}
	k[name] = val
	return nil
}

// cmdRun runs one goal through the harness: the main agent, and the child agents it starts within the delegation policy.
func cmdRun(ctx context.Context, args []string) error {
	const name = "run"
	fs := newFlagSet(name, flag.ExitOnError)
	model := fs.String("model", "", "model: provider/model or a bare id for the default provider (default: config models.default)")
	cwd := fs.String("cwd", "", "working directory (default: current)")
	mode := fs.String("mode", "", "permissions: default | accept-edits | plan | bypass | yolo (default: config, then default)")
	gitMode := fs.String("git", "", gitHelp)
	autoFix := fs.Bool("auto-fix", false, "repair CI and PR review findings for this objective")
	autoMerge := fs.Bool("auto-merge", false, "merge this objective PR after checks and repository requirements pass")
	maxSteps := fs.Int("max-steps", 0, "step cap of the main agent's run (unset: windows of 200 steps that go on while the agent keeps editing)")
	budget := fs.Float64("budget-usd", 0, "stop when spend reaches this many US dollars, child agents included")
	agents := registerAgentFlags(fs)
	asJSON := fs.Bool("json", false, "stream events as JSON lines on stdout")
	quiet := fs.Bool("quiet", false, "print only the final answer")
	verbose := fs.Bool("verbose", false, "print notices and tool errors")
	noRecon := fs.Bool("no-recon", false, "do not survey the project into the shared prompt layer")
	trust := fs.Bool("trust-project", false, trustProjectHelp)
	delegated := fs.Bool("delegated", false, "another program chose this run's goal and --resume (sleipnir mcp serve sets it): a resume brings back no recorded allow rules and no wider mode")
	dir := fs.String("session-dir", "", "directory for this run's recording (events.jsonl, blobs/, checkpoints/); default <state>/sessions/<id>, <state> being $SLEIPNIR_HOME or ~/.sleipnir")
	ctxWin := fs.Int("context-window", 0, "override the model's context window (small values force frequent compaction)")
	capture := fs.Bool("capture", false, "ask the endpoint for token ids and logprobs (self-hosted policy servers; RL data); keeps training logs, as --training-logs does")
	noWeb := fs.Bool("no-web", false, "disable the web tools")
	noMCP := fs.Bool("no-mcp", false, "start no MCP tool servers")
	mcpConfigs := mcpConfigFlags(fs)
	noMemory := fs.Bool("no-memory", false, noMemoryHelp)
	sandboxFlag, sandboxNet := sandboxFlags(fs)
	trainingLogs := fs.Bool("training-logs", false, trainingLogsHelp)
	resume := resumeFlags(fs)
	roleFlag := &roleModelFlag{}
	fs.Var(roleFlag, "role-model", roleModelHelp)
	allow := allowFlags(fs)
	effort := fs.String("effort", "", "reasoning effort of the requests: default | none | minimal | low | medium | high | xhigh | max; each model uses its closest supported level, as /effort does (unset: the provider's own default, or what a resumed session had)")
	askTimeout := fs.Duration("ask-timeout", 0, "refuse a question to the person that nobody answers within this time, and tell the agent that asked (default: wait for the person); for a run that is left alone")
	fs.Usage = func() {
		printHelp(os.Stderr, "usage: sleipnir run [flags] <prompt | ->\n\nRuns one goal through the harness: the main agent, and the child agents it starts within the delegation policy.\nThe prompt may be '-' to read stdin.\n\nflags:\n")
		printFlags(fs)
	}
	words, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	spec, err := resume()
	if err != nil {
		return err
	}
	prompt, note, err := readGoal(words, os.Stdin)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if note != "" {
		fmt.Fprintln(os.Stderr, "sleipnir:", note)
	}
	if prompt == "" {
		return usageError(fs, name+`: a prompt is required, as in sleipnir run "fix the failing test"`)
	}

	if *askTimeout < 0 {
		return fmt.Errorf("%s: --ask-timeout must not be negative", name)
	}
	*effort = strings.ToLower(strings.TrimSpace(*effort))
	if *effort != "" && !slices.Contains(effortLevels, *effort) {
		return usageError(fs, name+": --effort is one of "+strings.Join(effortLevels, ", "))
	}
	if *noMCP && len(*mcpConfigs) > 0 {
		return usageError(fs, name+": --mcp-config names servers that --no-mcp would not start; give one of them")
	}
	mcpServers, err := mcpConfigs.servers()
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	limits, err := agents.limits()
	if err != nil {
		return usageError(fs, name+": "+err.Error())
	}
	box, err := sandboxSpec(*sandboxFlag, *sandboxNet)
	if err != nil {
		return usageError(fs, name+": "+err.Error())
	}
	interactive := term.IsTerminal(int(os.Stdin.Fd()))
	o := session.Options{Sandbox: box, AutoFix: *autoFix, AutoMerge: *autoMerge,
		AskTimeout: *askTimeout,
		Cwd:        *cwd, Model: *model, Mode: perm.Mode(*mode), Git: *gitMode, AgentLimits: limits,
		MaxSteps: *maxSteps, FixedSteps: *maxSteps > 0, BudgetUSD: *budget, NoRecon: *noRecon, TrustProject: *trust, Delegated: *delegated,
		Dir: *dir, ContextWindow: *ctxWin, CaptureTokens: *capture, NoWeb: *noWeb, RoleModels: roleFlag.values(),
		Resume: spec, NoMCP: *noMCP, MCPServers: mcpServers, NoMemory: *noMemory, TrainingLogs: *trainingLogs || *capture, Allow: expandAllow(*allow),
		Unattended: !interactive,
	}
	if interactive {
		o.Prompter = session.TerminalPrompter(os.Stdin, os.Stderr)
	}
	var sink agent.Sink
	mainAgent := session.RootAgent
	switch {
	case *asJSON:
		sink = session.NewJSONSink(os.Stdout)
	case *quiet:
		sink = agent.NopSink{}
	default:
		sink = session.NewTextSink(os.Stdout, os.Stderr, mainAgent, *verbose)
	}
	o.Sink = sink
	session.Version = version

	s, err := session.New(ctx, o)
	if err != nil {
		return err
	}
	defer s.Close()
	if *effort != "" {
		// After New, so that it also replaces the preference a resumed session restores.
		s.SetEffort(*effort)
	}
	unattended, bypassed := "", ""
	if !interactive {
		unattended = noOneToAskNote(s.Perm.Mode(), *allow) // the effective mode: a configured one when --mode is not given
	}
	if s.UnattendedBypass() {
		bypassed = unattendedBypassNote
	}
	if !*quiet && !*asJSON {
		fmt.Fprintln(os.Stderr, wrapFor(os.Stderr, fmt.Sprintf("sleipnir %s · %s%s · session %s", version, tools.SanitizeForTerminal(s.Model.ID), budgetLabel(s), s.ID)))
		for _, n := range []string{unattended, bypassed} {
			if n != "" {
				fmt.Fprintln(os.Stderr, wrapFor(os.Stderr, n))
			}
		}
	}
	if *asJSON {
		// a script reads the stream, not stderr: the note is its first event
		if unattended != "" {
			sink.Notice(mainAgent, "warn", unattended)
		}
		if bypassed != "" {
			sink.Notice(mainAgent, "info", bypassed)
		}
	}
	start := time.Now()
	res, err := s.Run(ctx, prompt)
	if ts, ok := sink.(*session.TextSink); ok {
		ts.EndLine() // the answer's last line, which the stream left open
	}
	err = withRemedy(err, unattended)
	s.SetEndReason(endReasonOf(ctx, err))
	if res != nil {
		switch {
		case *asJSON:
			out := map[string]any{
				"type": "result", "text": res.Text, "steps": res.Steps, "cost_usd": res.CostUSD, "usage": res.Usage,
				"hit_ratio": res.Usage.HitRatio(), "compactions": res.Compactions, "stop": res.Stop, "session": res.SessionID,
				"dir": res.Dir, "elapsed_ms": time.Since(start).Milliseconds(), "error": errString(err),
			}
			if res.Unfinished != "" {
				out["unfinished"] = res.Unfinished
			}
			if res.Plan {
				// a subscription plan's session: cost_usd is what was billed (nothing per token), list_usd its usage at the API list price
				out["list_usd"], out["plan"] = res.ListUSD, true
			}
			if ref := s.RefusedWithNoOneToAsk(); len(ref) > 0 {
				out["refused_no_one_to_ask"] = ref
			}
			_ = json.NewEncoder(os.Stdout).Encode(out)
		case !*quiet:
			fmt.Fprintln(os.Stderr, "\n"+runSummary(os.Stderr, time.Since(start), res))
			if s.Ckpt != nil {
				fmt.Fprintln(os.Stderr, changedLine(s.Ckpt.List()))
			}
			printRefusals(os.Stderr, s.RefusedWithNoOneToAsk(), s.Cwd())
		}
	}
	if *quiet && res != nil && !*asJSON {
		// --quiet prints only the final answer: the sink shows nothing, so the answer is written here. With --json the
		// answer is in the result event, and stdout carries events only.
		if ans := strings.TrimRight(res.Text, "\n"); strings.TrimSpace(ans) != "" {
			if term.IsTerminal(int(os.Stdout.Fd())) {
				ans = tools.SanitizeForTerminal(ans) // a pipe gets the answer as it is; a terminal does not act on what it holds
			}
			fmt.Fprintln(os.Stdout, ans)
		}
	}
	if err != nil && errors.Is(err, agent.ErrBudget) {
		return budgetStopped(s, res, "--budget-usd")
	}
	if err == nil && res != nil && res.Unfinished != "" {
		return unfinishedError(res.Unfinished)
	}
	return err
}

// unfinishedError is the error of a run whose turn ended with child agents still running or queued: status 3 (docs/CLI.md), so that
// a script can tell a run that did what it was asked from one that stopped. What was done is in place; the message says what was not.
func unfinishedError(left string) error {
	return &exitError{code: exitUnfinished, err: fmt.Errorf("the run stopped with unfinished work (%s); what was done is in place", left)}
}

// maxPromptInput bounds what is read from standard input as part of a goal.
const maxPromptInput = 8 << 20

// stdinGrace is how long a goal given in words waits for piped data to begin arriving. A pipe that nobody writes to and nobody
// closes (a parent process that spawned us with an open stdin and forgot it) would otherwise hold the run for ever; a command that
// takes longer than this to print its first byte is told so, and the run goes on without it.
var stdinGrace = 3 * time.Second

// readGoal is the goal of a run: the words on the command line, what is piped in, or both. A lone "-" stands for the piped input
// (as the last word it means "the input goes with these words"). With words and input both, the input comes first in a block of
// its own and the words last: the instruction is read after the material it is about. Input that is not data (a terminal, /dev/null,
// a socket) is not input; with no words at all anything that is not a terminal is read, as it always was. note is something the
// person should be told (input that never came).
func readGoal(words []string, stdin *os.File) (goal, note string, err error) {
	explicit := false // a "-" asked for the input: it is waited for
	if n := len(words); n > 1 && words[n-1] == "-" {
		words, explicit = words[:n-1], true
	}
	prompt := strings.TrimSpace(strings.Join(words, " "))
	if prompt == "-" {
		prompt, explicit = "", true
	}
	if prompt != "" && !explicit && !stdinHasData(stdin) {
		return prompt, "", nil
	}
	if prompt == "" && !explicit && term.IsTerminal(int(stdin.Fd())) {
		return "", "", nil
	}
	grace := stdinGrace
	if prompt == "" || explicit {
		grace = 0 // the input is all there is to go on: wait for it
	}
	b, arrived, err := readPipedInput(stdin, maxPromptInput, grace)
	if err != nil {
		return "", "", err
	}
	if !arrived {
		return prompt, fmt.Sprintf("no data came on standard input within %s; going on with the prompt alone (redirect < /dev/null to skip this wait, or pipe from a command that prints sooner, or say - to wait for it)", grace), nil
	}
	input := strings.TrimSpace(string(b))
	switch {
	case prompt == "":
		return input, "", nil
	case input == "":
		return prompt, "", nil
	}
	return "<stdin>\n" + input + "\n</stdin>\n\n" + prompt, "", nil
}

// readPipedInput reads r to its end, at most limit bytes (more is an error). With a grace period it gives up, and says so (arrived is false),
// if the first byte has not come by then; once data has begun it waits for the rest as long as it takes.
func readPipedInput(r io.Reader, limit int, grace time.Duration) (b []byte, arrived bool, err error) {
	br := bufio.NewReader(io.LimitReader(r, int64(limit)+1))
	if grace > 0 {
		first := make(chan error, 1)
		go func() { _, e := br.Peek(1); first <- e }()
		select {
		case e := <-first:
			if e != nil && e != io.EOF {
				return nil, true, e
			}
		case <-time.After(grace):
			return nil, false, nil // the goroutine stays with the pipe until the process ends
		}
	}
	b, err = io.ReadAll(br)
	if err != nil {
		return nil, true, err
	}
	if len(b) > limit {
		return nil, true, fmt.Errorf("standard input is larger than %d MiB: name the file in the prompt instead", limit>>20)
	}
	return b, true, nil
}

// stdinHasData reports whether f is something a person piped data into: a pipe or a file, not a terminal, /dev/null or a socket.
func stdinHasData(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && (fi.Mode()&os.ModeNamedPipe != 0 || fi.Mode().IsRegular())
}

// budgetLabel is " · budget $N" for a session that has one: a cap that will stop a run
// should be visible when the run starts.
func budgetLabel(s *session.Session) string {
	if b := s.Budget(); b > 0 {
		return " · budget " + cost.Dollars(b)
	}
	return ""
}

// budgetStopped is the error of a run that hit its budget: what was spent, the cap, and how to raise it (raise: the flag of a run, the
// command of a chat).
func budgetStopped(s *session.Session, res *session.Result, raise string) error {
	spent := ""
	if res != nil {
		// the session's spend: a turn the budget stopped carries no figure of the main agent's, only its children's
		spent = " (" + cost.Dollars(max(res.CostUSD, s.Cost())) + " spent)"
	}
	return fmt.Errorf("stopped: the budget of %s is exhausted%s; raise it with %s", cost.Dollars(s.Budget()), spent, raise)
}

// endReasonOf is the SessionEnd reason of a run that returned err: how it ended, for
// hooks that care whether a run was finished, interrupted, out of budget or broken.
func endReasonOf(ctx context.Context, err error) string {
	switch {
	case err == nil:
		return session.EndCompleted
	case errors.Is(err, agent.ErrBudget):
		return session.EndBudget
	case ctx.Err() != nil || errors.Is(err, context.Canceled):
		return session.EndInterrupted
	}
	return session.EndError
}

// errString returns an empty string for nil and the error message otherwise.
func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// trainingLogsHelp is the help of --training-logs.
const trainingLogsHelp = "keep the full record a trajectory export reads (every prompt manifest and completion, the layer texts, every snapshot); off, the session keeps what a resume needs, each agent's newest snapshot among it"

// noMemoryHelp is the help of --no-memory.
const noMemoryHelp = "start without the global memory: the notes in ~/.sleipnir/MEMORY.md and the lesson memory are neither shown to the agents nor saved"

// cmdRecon prints the deterministic project survey that seeds the shared prompt
// layer, so its size and content can be inspected before a run.
func cmdRecon(ctx context.Context, args []string) error {
	fs := newFlagSet("recon", flag.ExitOnError)
	budget := fs.Int("budget", 5000, "token budget for the survey")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root := "."
	if fs.NArg() > 0 {
		root = fs.Arg(0)
	}
	r, err := session.BuildRecon(ctx, session.ReconOptions{Root: root, BudgetTokens: *budget})
	if err != nil {
		return err
	}
	for _, s := range r.Segments {
		fmt.Printf("## %s\n%s\n", s.Key, s.Text)
	}
	fmt.Fprintf(os.Stderr, "[%d tokens, %d files considered]\n", r.Tokens, r.Files)
	return nil
}

// spentText is a cost as the line chat, `run` and the session lists write it: "$0.0123", or for a session on a subscription plan (a
// ChatGPT sign-in) the bill plus what the plan covered at the API list price, "≈$0.0123 plan" (state.PlanHelp says what that is).
func spentText(billed, list float64, plan bool) string {
	if plan {
		return fmt.Sprintf("≈$%.4f plan", billed+list)
	}
	return fmt.Sprintf("$%.4f", billed)
}

// runSummary is the line a run ends on: how long, how many steps, what it cost, and where the session is kept. On a terminal too narrow for all
// of it on one line, the directory (the long part) is on a line of its own, under the rest, shortened with ~ where it can be.
func runSummary(out io.Writer, took time.Duration, res *session.Result) string {
	line := fmt.Sprintf("── %s · %d %s · %s · cache hit %.0f%% · %d %s", widget.Elapsed(took), res.Steps, plural(res.Steps, "step", "steps"),
		spentText(res.CostUSD, res.ListUSD, res.Plan), res.Usage.HitRatio()*100, res.Compactions, plural(res.Compactions, "compaction", "compactions"))
	if w := termWidth(out); w > 0 && utf8.RuneCountInString(line)+3+utf8.RuneCountInString(res.Dir) >= w {
		return line + "\n   " + tildePath(res.Dir)
	}
	return line + " · " + res.Dir
}

// changedLine is the line after a run's summary that says which files it changed (the checkpoints of the session know, merges of
// child agents' worktrees included), or that it changed none: a run that was refused its edits ends with a diagnosis, and a person
// reading the summary alone could not tell.
func changedLine(list []checkpoint.Info) string {
	seen := map[string]bool{}
	var files []string
	add := func(f string) {
		if !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	for _, cp := range list {
		for _, f := range cp.Files {
			add(f)
		}
	}
	switch n := len(files); {
	case n == 0:
		return "   no file was changed"
	case n <= 5:
		return "   changed: " + tools.SanitizeForTerminal(strings.Join(files, ", "))
	default:
		return fmt.Sprintf("   changed: %s and %d more", tools.SanitizeForTerminal(strings.Join(files[:5], ", ")), n-5)
	}
}
