package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/sandbox"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// chatFlagSet is the flags of `sleipnir chat` registered on a flag set: one definition for the command itself (cmdChat), for the
// in-process restarts of `sleipnir web` (restartArgs, then parseChatFlags) and for its New session dialog (argsFor, then
// parseChatFlags), so that the three accept the same words with the same defaults and messages.
type chatFlagSet struct {
	autoFix, autoMerge    *bool
	model, cwd, mode, git *string
	trust, verbose, noMCP *bool
	noMemory              *bool
	sandbox               *string
	sandboxNetwork        *bool
	trainingLogs          *bool
	budget                *float64
	compactAt             *int
	agents                *agentFlagSet
	roleModels            *roleModelFlag
	resume                func() (string, error)
	allow                 *allowFlag
	plain, noAnim         *bool
}

// registerChatFlags defines every flag of `sleipnir chat` on fs, with the descriptions the help prints.
func registerChatFlags(fs *flag.FlagSet) *chatFlagSet {
	f := &chatFlagSet{}
	f.autoFix = fs.Bool("auto-fix", false, "repair CI and PR review findings (the choice stands until changed)")
	f.autoMerge = fs.Bool("auto-merge", false, "merge the PR when checks and repository requirements pass (the choice stands until changed)")
	f.model = fs.String("model", "", "model: provider/model or a bare id for the default provider")
	f.cwd = fs.String("cwd", "", "working directory")
	f.mode = fs.String("mode", "", "permissions: default | accept-edits | plan | bypass | yolo")
	f.git = fs.String("git", "", gitHelp)
	f.trust = fs.Bool("trust-project", false, trustProjectHelp)
	f.verbose = fs.Bool("verbose", false, "print notices and tool errors")
	f.budget = fs.Float64("budget-usd", 0, "stop when spend reaches this many US dollars, child agents included")
	f.compactAt = fs.Int("compact-at", 0, compactAtHelp)
	f.noMCP = fs.Bool("no-mcp", false, "start no MCP tool servers")
	f.noMemory = fs.Bool("no-memory", false, noMemoryHelp)
	f.sandbox, f.sandboxNetwork = sandboxFlags(fs)
	f.trainingLogs = fs.Bool("training-logs", false, trainingLogsHelp)
	f.agents = registerAgentFlags(fs)
	f.roleModels = &roleModelFlag{}
	fs.Var(f.roleModels, "role-model", roleModelHelp)
	f.resume = resumeFlags(fs)
	f.allow = allowFlags(fs)
	f.plain = fs.Bool("plain", false, "plain lines, as when the input or the output is not a terminal: no colour, no status line, no redrawing, approvals answered by the dialog's numbers or by y, a, t or n")
	f.noAnim = fs.Bool("no-anim", false, "no animation: the spinner stands still, and nothing sweeps, folds or flashes (also SLEIPNIR_ANIM=0, REDUCE_MOTION=1 and NO_COLOR)")
	return f
}

// chatFlags is a parsed `sleipnir chat` command line.
type chatFlags struct {
	autoFix, autoMerge bool
	model, cwd, mode   string
	git                string
	trust              bool
	verbose            bool
	noMCP              bool
	noMemory           bool
	sandbox            sandbox.Spec
	training           bool
	budget             float64
	// agents are --agents-max, --agents-depth, --agent-model and --no-agents.
	agents     session.AgentLimits
	roleModels map[string]string
	resume     string
	allow      []string // as typed: the name tests is not expanded
	plain      bool
	noAnim     bool
	// compactAt is --compact-at: a percentage of each model's context window, 0 for the configuration's.
	compactAt int
}

// values reads what was parsed into a chatFlags.
func (f *chatFlagSet) values() (chatFlags, error) {
	spec, err := f.resume()
	if err != nil {
		return chatFlags{}, err
	}
	out := chatFlags{autoFix: *f.autoFix, autoMerge: *f.autoMerge,
		model: *f.model, cwd: *f.cwd, mode: *f.mode, git: *f.git,
		trust: *f.trust, verbose: *f.verbose, noMCP: *f.noMCP, noMemory: *f.noMemory, training: *f.trainingLogs, budget: *f.budget, compactAt: *f.compactAt,
		roleModels: f.roleModels.values(), resume: spec, allow: append([]string(nil), (*f.allow)...), plain: *f.plain, noAnim: *f.noAnim,
	}
	if out.sandbox, err = sandboxSpec(*f.sandbox, *f.sandboxNetwork); err != nil {
		return chatFlags{}, err
	}
	if out.agents, err = f.agents.limits(); err != nil {
		return chatFlags{}, err
	}
	return out, nil
}

// parseChatFlags parses chat arguments with the same defaults, validation and messages as `sleipnir chat` (ContinueOnError: an
// error is returned, nothing is printed and nothing exits). It also refuses what `sleipnir chat` would refuse only when the session
// starts (an unknown mode, a negative budget, a compaction share outside 10 to 90), and positional arguments,
// which the chat does not take.
func parseChatFlags(args []string) (chatFlags, error) {
	fs := flag.NewFlagSet("chat", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	set := registerChatFlags(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return chatFlags{}, errors.New("-h asks for help; it is not a session setting")
		}
		return chatFlags{}, err
	}
	if fs.NArg() > 0 {
		return chatFlags{}, fmt.Errorf("only flags are taken here, got %q", fs.Arg(0))
	}
	f, err := set.values()
	if err != nil {
		return chatFlags{}, err
	}
	if f.mode != "" {
		if err := oneOf("mode", f.mode, "default", "accept-edits", "plan", "bypass", "yolo"); err != nil {
			return chatFlags{}, err
		}
	}
	if _, err := perm.NormalGitMode(f.git); err != nil {
		return chatFlags{}, fmt.Errorf("--git: %w", err)
	}
	if f.budget < 0 || f.budget != f.budget {
		return chatFlags{}, errors.New("--budget-usd must not be negative")
	}
	if err := session.CheckCompactAt(f.compactAt); err != nil {
		return chatFlags{}, err
	}
	return f, nil
}

// options turns parsed flags into session options for an interactive session (chatOptions), the way cmdChat does: the named sets of
// --allow are expanded.
func (f chatFlags) options() session.Options {
	var rm map[string]string
	if len(f.roleModels) > 0 {
		rm = make(map[string]string, len(f.roleModels))
		for k, v := range f.roleModels {
			rm[k] = v
		}
	}
	return chatOptions(session.Options{AutoFix: f.autoFix, AutoMerge: f.autoMerge,
		Cwd: f.cwd, Model: f.model, Mode: perm.Mode(f.mode), Git: f.git, AgentLimits: f.agents,
		TrustProject: f.trust, BudgetUSD: f.budget, CompactAtPercent: f.compactAt, Resume: f.resume, NoMCP: f.noMCP, NoMemory: f.noMemory, Sandbox: f.sandbox, TrainingLogs: f.training,
		RoleModels: rm, Allow: expandAllow(f.allow),
	})
}

// gitHelp is the help of --git of `sleipnir chat` and `sleipnir run`.
const gitHelp = "GitHub access, what agents may do on a code host: local = off (nothing leaves this computer: no git push, no gh command that changes anything) | fork = fork only (push branches to your own fork; no pull requests, issues or repository changes) | github = full (push, pull requests, issues, as the permission mode allows; needed by --auto-fix and --auto-merge) (default: config permissions.git, else local)"

// compactAtHelp is the help of --compact-at of `sleipnir chat`.
const compactAtHelp = "start compacting an agent's conversation when it fills this percentage of its model's context window, from 10 to 90: higher keeps more of what it read in view and costs more per request (default: config cache.compact_at_percent, else 25)"

// newSessionRequest is the body of POST /api/sessions: the New session dialog's fields (wire.NewSessionRequest), the session it
// resumes with those settings (Resume), and the page's idempotency key.
type newSessionRequest struct {
	wire.NewSessionRequest
	Resume   string `json:"resume,omitempty"`
	ClientID string `json:"clientId,omitempty"`
}

// argsFor renders the New session dialog's request as chat arguments, in the order the dialog's command line shows them: --cwd,
// --model, --mode, --budget-usd, --compact-at, --allow, --trust-project, --no-mcp, --no-memory, --sandbox, --sandbox-network, then
// --role-model in the order of the roles' names. The delegation policy (req.Agents) is not a chat flag: it may name what flags cannot
// (an external agent's command, the caps of each model), so the host passes it as the session's policy. The name, the first goal
// and the effort are not chat flags either: the host applies them once the session has started.
func argsFor(req wire.NewSessionRequest) []string {
	var a []string
	if req.Cwd != "" {
		a = append(a, "--cwd", req.Cwd)
	}
	if req.Model != "" {
		a = append(a, "--model", req.Model)
	}
	if req.Mode != "" {
		a = append(a, "--mode", req.Mode)
	}
	if req.Git != "" {
		a = append(a, "--git", req.Git)
	}
	if req.Budget != nil && *req.Budget != 0 {
		a = append(a, "--budget-usd", strconv.FormatFloat(*req.Budget, 'f', -1, 64))
	}
	if req.CompactAt != nil && *req.CompactAt != 0 {
		a = append(a, "--compact-at", strconv.Itoa(*req.CompactAt))
	}
	for _, r := range req.Rules {
		if strings.TrimSpace(r) != "" {
			a = append(a, "--allow", r)
		}
	}
	if f := req.Frontier; f != nil && f.Enabled {
		a = append(a, "--frontier")
		if f.Access != "" {
			a = append(a, "--frontier-access", f.Access)
		}
		if f.MaxCalls > 0 {
			a = append(a, "--frontier-calls", strconv.Itoa(f.MaxCalls))
		}
		if g := strings.TrimSpace(f.Guidance); g != "" {
			a = append(a, "--frontier-guidance", g)
		}
	}
	if req.TrustProject {
		a = append(a, "--trust-project")
	}
	if req.NoMcp {
		a = append(a, "--no-mcp")
	}
	if req.NoMemory {
		a = append(a, "--no-memory")
	}
	if req.Sandbox != "" {
		a = append(a, "--sandbox", req.Sandbox)
		if req.SandboxNetwork {
			a = append(a, "--sandbox-network")
		}
	}
	roles := make([]string, 0, len(req.RoleModels))
	for role := range req.RoleModels {
		roles = append(roles, role)
	}
	sort.Strings(roles)
	for _, role := range roles {
		a = append(a, "--role-model", role+"="+req.RoleModels[role])
	}
	return a
}

// commandLine is a chat argument list as a person would type it after `sleipnir chat`: words with a space, a quote or nothing in them
// are quoted.
func commandLine(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t'\"{}$*?;&|<>()") {
			out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
			continue
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}

// sandboxHelp and sandboxNetworkHelp are the help of --sandbox and --sandbox-network.
const (
	sandboxHelp        = "run every shell command of the session inside a container of its own: docker (an image for the project's language: golang for a go.mod, rust, node, python, ruby, a JDK, else " + sandbox.DefaultImage + "; a Go module's dependencies are fetched before the network goes off) or docker=IMAGE. The project is mounted at its own path, the network is off, capabilities are dropped and the harness, its keys and the rest of the machine stay outside; edits are still made by the agents' file tools"
	sandboxNetworkHelp = "with --sandbox: let commands in the container use the network (to install dependencies); it is off otherwise"
)

// sandboxFlags defines --sandbox and --sandbox-network on fs (chat, run).
func sandboxFlags(fs *flag.FlagSet) (spec *string, network *bool) {
	return fs.String("sandbox", "", sandboxHelp), fs.Bool("sandbox-network", false, sandboxNetworkHelp)
}

// sandboxSpec reads --sandbox and --sandbox-network; the network flag without a sandbox is an error, not a quiet no-op.
func sandboxSpec(v string, network bool) (sandbox.Spec, error) {
	spec, err := sandbox.Parse(v)
	if err != nil {
		return sandbox.Spec{}, err
	}
	if network && !spec.Enabled() {
		return sandbox.Spec{}, errors.New("--sandbox-network needs --sandbox")
	}
	spec.Network = network
	return spec, nil
}
