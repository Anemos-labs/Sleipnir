// Package session assembles a working Sleipnir: it builds the provider, tools,
// permission engine, checkpoints, layered prompt (constitution, shared project
// pin, role pin), event log, the agent the person talks to and the tree of child
// agents it may start (internal/tree), and runs goals through them.
//
// Everything here is wiring. The policies (what to cache, when to compact, who
// may write) live in the packages it connects; the session's job is to connect
// them the same way for the CLI, the RL rollout harness and tests, so a run
// recorded in one place behaves like a run in another.
package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	iofs "io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/browser"
	"github.com/anemos-labs/sleipnir/internal/checkpoint"
	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/delivery"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/harden"
	"github.com/anemos-labs/sleipnir/internal/hooks"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/machine"
	"github.com/anemos-labs/sleipnir/internal/memory"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/plan"
	"github.com/anemos-labs/sleipnir/internal/plugin"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/provider/gateway"
	"github.com/anemos-labs/sleipnir/internal/research"
	"github.com/anemos-labs/sleipnir/internal/review"
	"github.com/anemos-labs/sleipnir/internal/sandbox"
	"github.com/anemos-labs/sleipnir/internal/skills"
	"github.com/anemos-labs/sleipnir/internal/toolgroups"
	"github.com/anemos-labs/sleipnir/internal/tools"
	browsertool "github.com/anemos-labs/sleipnir/internal/tools/browser"
	"github.com/anemos-labs/sleipnir/internal/tools/fs"
	"github.com/anemos-labs/sleipnir/internal/tools/memtool"
	"github.com/anemos-labs/sleipnir/internal/tools/plantool"
	"github.com/anemos-labs/sleipnir/internal/tools/recall"
	"github.com/anemos-labs/sleipnir/internal/tools/shell"
	"github.com/anemos-labs/sleipnir/internal/tools/skilltool"
	"github.com/anemos-labs/sleipnir/internal/tools/web"
	"github.com/anemos-labs/sleipnir/internal/tree"
	webui "github.com/anemos-labs/sleipnir/internal/web"
)

// Version is stamped into session.start; the CLI overrides it at build time.
var Version = "dev"

// Options describes one session. Zero values mean "sensible default".
type Options struct {
	// AutoFix and AutoMerge authorize the GitHub lifecycle of the next objective only.
	AutoFix, AutoMerge bool
	// Cwd is where the agent works; Root is the project root (default: found by
	// walking up from Cwd to a .git or .sleipnir directory).
	Cwd, Root string
	Home      string
	// Config is the resolved configuration; nil loads it from Cwd/Root/Home.
	Config *config.Config
	// Model is "provider/model" or a bare model id (see ResolveModel).
	Model string
	// Provider and ModelInfo, when set, replace provider construction (tests, the
	// RL harness with its own policy client).
	Provider  provider.Provider
	ModelInfo *cost.Model
	// CaptureTokens asks the endpoint for token ids and logprobs (RL rollouts).
	CaptureTokens bool
	// TrainingLogs keeps the full record a trajectory export needs: every request's prompt manifest blobs, every response's
	// completion blob, the stable layer texts and every snapshot an agent writes. Off, the session keeps what a resume reads:
	// the event log, tool outputs and each agent's newest snapshot (a run of 32 agents wrote 13 GB of superseded snapshots).
	TrainingLogs bool

	// ID names the session; Dir is where events.jsonl and blobs/ live (default
	// <state>/sessions/<id>). With Resume, ID is the resumed directory's name
	// unless set (a rollout's log names its session otherwise).
	ID, Dir string
	// Resume continues an earlier session instead of starting a new
	// one: a session id, a session directory, or "latest" (the newest session of
	// this project). The conversation, notes and spine come back from the newest
	// snapshot, the log and checkpoints continue in the same directory, and the
	// first request re-writes the cached prefix once (see agent.Snapshot). Child agents
	// come back idle with their conversations (Tree.Restore).
	Resume string

	// CatalogDir is where kept model lists are read from in an offline session, for the models its children run on (window, output
	// limit, prices); empty reads none.
	CatalogDir string

	// Permissions.
	Mode perm.Mode
	// Git is what the session may publish to a code host (perm.GitLocal, perm.GitFork, perm.GitHub); empty takes the
	// configuration's permissions.git, whose own default is local.
	Git      string
	Prompter perm.Prompter
	// Unattended says that nobody is there to answer a question (sleipnir run with stdin not a terminal). When the session would
	// run in the default mode and neither Mode nor an Allow rule chose the policy, it runs in bypass mode instead: a question it
	// could not ask would only be refused, and a run that may not edit what it was asked to change does nothing useful. The
	// configuration's permissions.mode counts only when it is another mode (sleipnir init writes "default" for every user). Built-in
	// protections, deny rules and guarded paths hold in bypass as always.
	Unattended bool
	// AskTimeout is how long a question to the person waits for its answer before it is refused (perm.Config.AskTimeout); zero waits.
	AskTimeout time.Duration
	// Allow are rules that need no question in this run, on top of the configuration's (sleipnir run --allow): what the person
	// who started the run pre-approved on the command line, which is the one place a run with nobody to ask can get an answer.
	Allow []string
	// OutagePatience is how long an agent keeps retrying a request that fails because the endpoint is down or overloaded (an HTTP
	// status of 500 or more, or 429), counted from the request's first failure, beyond the six attempts every failure gets. Zero
	// is DefaultOutagePatience; negative is the six attempts only.
	OutagePatience time.Duration
	// WaitUnreachable makes a failure in which nothing answered (a refused or reset connection, no response in time) an outage
	// too, for OutagePatience (agent.Config.WaitUnreachable): for an endpoint known to exist, such as a rollout's gateway.
	WaitUnreachable bool
	// WrapProvider, if set, is put in front of every provider the session builds from the configuration (the main model when
	// Provider is nil, the children's models, the service roles' models, a /model switch): a rollout watches them all for outages. The
	// Provider given here is the caller's and is used as given.
	WrapProvider func(provider.Provider) provider.Provider
	// Savepoints makes the session's agents keep recoverable snapshots at tool-batch boundaries and share a barrier that
	// Savepoint uses to pause writes for a moment: what a long rollout needs to be resumed mid-run.
	Savepoints bool

	// Agents, when set, replaces the configuration's delegation policy (config.Agents) for this session.
	Agents *tree.Policy
	// AgentLimits adjust the delegation policy (Agents, else the configuration's) field by field: the command line's
	// --agents-max, --agents-depth, --agent-model and --no-agents. StartFlags gives them back.
	AgentLimits AgentLimits
	// Wake, when set, is called when a child agent finished while the agent the person talks to was idle and its report waits
	// in that agent's inbox: an interactive interface runs RunInbox then.
	Wake func()
	// RoleModels names the models of the service roles (compactor, judge, embedder, reranker, fallback, vision; ServiceRole) for
	// this session, over models.roles.
	RoleModels map[string]string
	// Interactive says a person is at the keyboard across turns (sleipnir chat). Batch runs (run, RL rollouts) leave it false.
	Interactive bool

	// Limits.
	MaxSteps int
	// FixedSteps keeps MaxSteps a ceiling on one run (agent.Config.ExtendSteps off): a
	// rollout's step budget is part of its task, and a person who names a limit means it. Without it a run that is still
	// making edits at its limit goes on for another window of the same length.
	FixedSteps    bool
	BudgetUSD     float64
	ContextWindow int // overrides the model's window (RL: small windows force compaction)
	Params        core.Params
	// CompactAtPercent, when set, overrides cache.compact_at_percent for this session (--compact-at): the share of each model's
	// context window, in percent from 10 to 90, that an agent's conversation may fill before compaction is considered. 0 leaves
	// it to the configuration.
	CompactAtPercent int

	// Shared-layer contents.
	NoRecon     bool
	ReconBudget int // tokens (default 5000)
	// TrustProject allows project-level instruction files to be loaded. Headless
	// callers set it explicitly: a hostile repository's AGENTS.md is a prompt
	// injection vector.
	TrustProject bool
	// Delegated marks a run whose goal and Resume another program chose (sleipnir mcp serve): a resume brings back only what
	// restricts the run.
	Delegated bool
	// TrustDigest, with TrustProject, is the digest of the project's files (trust.Footprint) that the person confirmed: the
	// session trusts them only while they still have it, and otherwise resolves trust as if TrustProject were unset. Empty, the
	// files are trusted whatever they hold.
	TrustDigest string

	// UI.
	Sink    agent.Sink
	NewSink func(agentID string) agent.Sink

	Now func() time.Time
	// ShellEnv, when non-nil, is the whole environment shell commands start from
	// (RL rollouts: a private HOME, no credentials); nil inherits the process's.
	ShellEnv []string
	// ShellWrap is an argv prefix every shell command runs under (a network-less
	// namespace for RL rollouts).
	ShellWrap []string
	// Sandbox, when enabled, runs every shell command of the session (the agents',
	// the verification's) inside one container of its own (--sandbox): the project
	// and the child agents' trees are mounted at their own paths, the network is off
	// unless Sandbox.Network, and the harness, its keys and its files stay outside.
	// It is started as the session opens and removed when it closes.
	Sandbox sandbox.Spec
	// Meta is recorded on the session.start event (run provenance: task, sample,
	// seed, policy and sampling of an RL rollout).
	Meta map[string]any
	// NoWeb omits the web tools.
	NoWeb bool
	// NoMCP starts no MCP servers (RL rollouts, tests): the tool list is then the
	// built-in one whatever the configuration says.
	NoMCP bool
	// MCPServers are MCP server entries the command line names (run --mcp-config), by server name, in
	// the shape of the configuration's mcp section. They are the person's own word, trusted as the user
	// configuration is, and an entry replaces a configured server of the same name for this session.
	MCPServers map[string]json.RawMessage
	// Offline skips network lookups made for convenience (model catalogue).
	Offline bool
	// NoMemory starts the session without the global memory: the notes in ~/.sleipnir/MEMORY.md are not read, and the memory tool
	// (still in the tool list, which never depends on the session) neither reads nor writes them (--no-memory).
	NoMemory bool
}

// Session is a running assembly. Run may be called repeatedly; the agent keeps its
// thread between calls.
type Session struct {
	// mcpRefused is set when a server the command line names (run --mcp-config) cannot start because the
	// configuration's server limit leaves it out; the session then fails to build rather than run without it.
	mcpRefused error
	// shownAtStart are the warnings of the session itself an earlier start of this resumed session logged (startNotice).
	shownAtStart    map[string]bool
	delivery        *delivery.Controller
	deliveryOptions delivery.Options // the next objective's one-shot authorization: Run consumes it
	// deliveryIntent is the person's standing delivery state (the composer's switches): SetDelivery keeps it, Run does not consume
	// it, and DeliverySettings reports it, so the page can compare a message's switches with the state it shows.
	deliveryIntent delivery.Options
	// deliveryChanged records that SetDelivery changed the standing state since the last objective: a choice made after a pause,
	// which may start a new objective over a paused one (claimDelivery), unlike the standing state left as it was.
	deliveryChanged bool
	// deliveryCommand builds the executor delivery's git and gh commands run through; nil runs the real commands
	// (delivery.Command). Tests replace it to answer those commands without a network.
	deliveryCommand func(dir string) delivery.Exec
	opts            Options
	// newSolo builds the single agent again on the session's current Provider and Model (SwitchModel).
	newSolo func() (*agent.Agent, error)
	plans   *plan.Store // each agent's plan, which a standing goal reads as its requirements (goal.go)
	// judgeUSD is the session's spend that is no agent's, under mu: a standing goal's judge (goal.go), the lessons and the memory's
	// embeddings and reranks, and on a resume what earlier runs spent that the restored agents do not carry (carrySpend).
	judgeUSD float64
	// the command reviewer (review.go): its judge, its level, what it has cost, and what it reads besides the command
	reviewer    *review.Judge
	reviewLevel string
	reviewUSD   float64
	reviewPrice cost.Price // the reviewer model's price, for a response that states no cost of its own
	recent      recentTurns
	// judgeListUSD is the API list-price value of the judge's usage when its model is on a subscription plan, and judgePlan says the
	// judge used one, under mu.
	judgeListUSD float64
	judgePlan    bool
	// judgeP and judgeModel are the model a standing goal is judged on when the judge role names one (buildJudge), judgeRef its
	// provider/model; judgeP is nil when none is named and the session's own model judges.
	judgeP     provider.Provider
	judgeModel cost.Model
	judgeRef   string
	// fallbackP is the model every other model of the session falls back to while its endpoint is out (buildFallback),
	// fallbackRef its provider/model; nil when none is named.
	fallbackP      provider.Provider
	fallbackModel  string
	fallbackPrice  cost.Price // what the fallback's tokens cost (zero on a plan)
	fallbackMaxOut int        // the fallback model's output maximum (0: unknown)
	fallbackRef    string
	// lessons is the lesson memory (buildLessons), nil when the lessons plugin is off or the session has no global memory.
	lessons *lessonMemory
	// semantic ranks memory searches by meaning (buildSemantic), nil when the session has no global memory or neither the memory
	// tool nor the lessons plugin is on.
	semantic *semanticMemory
	// code is the search of code of the memory tool's scope code (searchCode).
	code codeSearch

	lastPerm         string     // the permission state last written to the log (keepPermissions)
	permMu           sync.Mutex // held while keepPermissions reads the permission state and writes it to the log
	restoredMode     string     // what a resumed session got back (restorePermissions)
	unattendedBypass bool       // bypass was chosen because nobody can answer (Options.Unattended)
	restoredRules    int
	// modelRef is the provider/model the session runs on (empty when the provider was given as a value).
	modelRef string
	cfg      *config.Config

	ID, Dir string
	tmp     string // the private TMPDIR of the session's commands (under Dir); "" when the run brings its own environment
	Log     *events.Log
	Blobs   events.Blobs

	Model    cost.Model
	Provider provider.Provider
	// described are the models the session may call (the main one and the roles'), with
	// where each description came from; session.start records them.
	described map[string]described
	// unlisted are the providers' model lists (models.go) that could not be read: none is asked twice in a session. unlistedMu
	// guards it: the model sheets ask the catalogues from several goroutines.
	unlistedMu sync.Mutex
	unlisted   map[string]bool
	// served are the windows servers of this machine said they serve models with (served.go), by server and model, 0 for none: each
	// is asked once in a session.
	served map[string]int

	Registry *tools.Registry
	Specs    []core.ToolSpec
	// toolsGen counts the tool-list publications (Load) and
	// agentToolGen records the generation of the list each agent holds: an
	// install of an older list than the newest published is refused, so a child
	// attaching while a load publishes cannot leave itself on a stale list.
	// s.mu guards toolsGen together with Specs: a load bumps toolsGen inside the
	// s.mu section that sets Specs (the one consistent publication of the pair),
	// and every reader of the pair takes it under s.mu alone (currentSpecs).
	// toolsGenMu guards agentToolGen and serializes the check-install-record
	// sequence in syncToolsTo, so two concurrent loads cannot interleave it.
	toolsGen     uint64
	agentToolGen map[*agent.Agent]uint64
	toolsGenMu   sync.Mutex
	// childAgents remembers each attached child's agent by id: the tree tells the session a child closed by id, and the
	// session must forget the agent it recorded for that child (forgetAgent) so a closed child stays unreachable.
	childMu     sync.Mutex
	childAgents map[string]*agent.Agent
	// groups are the built-in tools held aside at the freeze (by group name) and
	// the groups already loaded into the list. groupMu guards both; the tools
	// tool reads them through Load. groupLoading records a load under way (the
	// channel it signals on completion), so a second caller waits for the outcome
	// instead of guessing from a mark that is set before the tools are registered.
	groupMu      sync.Mutex
	groupsHeld   map[string][]tools.Tool
	groupsLoaded map[string]bool
	groupLoading map[string]chan struct{}
	Perm         *perm.Engine
	Ckpt         *checkpoint.Store
	Shared       *kv.Layer
	// frontier is the session's frontier help, resolved once (frontierHelp).
	frontierOnce sync.Once
	frontier     tree.Frontier
	Recon        *Recon
	Memory       []memory.Source

	Agent *agent.Agent
	// Tree is the session's child agents.
	Tree *tree.Tree
	// treeStop ends the tree's life; children caches the models children run on.
	treeStop context.CancelFunc
	children childModels
	// research is the project's research runs and researchTool the tool over them (nil when the research plugin is off);
	// researchPinned and researchText are the published kickoff run whose context is in the shared layer.
	research       *research.Store
	git            gitHold      // what holds the git mode for what the commands run (gitenv.go)
	box            *sandbox.Box // the container commands run in (Options.Sandbox); nil when they run on the host
	boxCleanup     func()       // removes the private copy of the helper binary the sandbox runs, if one was made
	webReader      *web.Reader
	browser        *browser.Manager // the session's browser (browser.go); nil when its plugin is off
	researchFonts  iofs.FS
	researchPinned string
	researchText   string
	researchSite   *researchRender
	// scan is the project's deep scans (nil when the scan plugin is off).
	scan    *scanState
	pentest *pentestState
	// barrier is shared by the agents when Options.Savepoints is set (Savepoint).
	barrier *agent.SavepointBarrier
	// savepoints counts the savepoints written (Savepoint), under mu.
	savepoints int

	// Skills is the catalogue of skills the session discovered.
	Skills *skills.Catalog

	cfgRep        *config.Report // where each configuration value came from (nil when Options.Config was given)
	plugins       *plugin.Set    // the plugins on when the session started (plugins.go)
	kernel        *plugin.Kernel // activates the plugins that register tools (build)
	trust         *trustInfo     // how the project's own files came to be used, or why not (nil when it has none)
	mcp           *mcpState
	archive       *kv.Archive       // folded turns, for recall
	sheets        sheets            // what agents are told about each model they may start children on (modelsheet.go)
	prices        gateway.PriceList // the public price list (priceList), loaded once
	priceListOnce sync.Once
	past          pastArchives   // earlier sessions' turns, for recall session=…
	handles       *tools.Handles // recall handles of truncated output
	unlock        func()         // releases the lock on the session directory
	ckptLog       *checkpointLog // writes the "checkpoint" events (web_access.go)
	ext           *extensions
	hooks         *hooks.Runner
	hookAdapter   *hookAdapter
	shell         *shell.Manager
	// machine is the share of the computer the agents' commands and verification runs live in (resources configuration).
	machine *machine.Budget

	// refused are the commands that were refused for want of anyone to ask (permaudit.go), for the hint a run prints at its end.
	refusedMu sync.Mutex
	refused   []refusedCommand

	mu     sync.Mutex
	host   Host // the program the session runs in (SetHost), under mu; nil for a headless run
	effort provider.EffortSetting
	// objective is the standing goal's objective as last saved or loaded (goal.go), under mu.
	objective string
	// goalMarks are the standing goal's milestones as last saved (goal.go), under mu, and goalOn whether a goal is set: the plan
	// tool holds the main agent's plan to them (planCheck).
	goalMarks []plan.Mark
	goalOn    bool
	// goal is the standing goal's state as last saved or judged (goal.go), under mu, for the plan tool's change marker: a plan
	// changed after a verdict says the verdict predates the new plan.
	goal    *goal.State
	started bool
	closed  bool
	// endReason is why the session ended (SetEndReason), for the SessionEnd hooks.
	endReason string
	// budget is the most the session may spend (0: no limit): --budget-usd.
	budget float64
	turn   int
	// interrupted says that the last turn was cancelled by the person (an interrupt), under mu: the next turn's message is then
	// headed by InterruptNote, so that it is what the model answers instead of the work that was cut short.
	interrupted bool
	// resumedNote heads the first message after a resume whose log holds work past the newest snapshot (restore), under mu: the
	// restored conversation ends earlier than what was done, and the model is told so before it acts again.
	resumedNote string
	// running counts the turns in progress (runTurnWith), under mu: TurnRunning.
	running int
}

// TurnRunning reports whether a turn of the main agent is in progress: a steer is read by it, and between turns there is nothing to
// steer.
func (s *Session) TurnRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running > 0
}

// Result is what a Run produced.
type Result struct {
	Text        string
	Steps       int
	Usage       core.Usage
	CostUSD     float64
	Stop        core.StopReason
	Compactions int
	SessionID   string
	Dir         string
	// Unfinished says what was still going on when the turn ended: child agents still running or queued. Empty when nothing
	// was. A caller that wants to know whether the run did what it was asked reads it here instead of parsing the answer.
	Unfinished string
	// ListUSD is the value at the API list price of the usage a subscription plan covered, and Plan says the session ran on one (see
	// cost.Model.Plan): a summary shows CostUSD+ListUSD marked as the plan's. Budgets count CostUSD only.
	ListUSD float64
	Plan    bool
}

// New builds a session.
func New(ctx context.Context, o Options) (*Session, error) {
	if o.Cwd == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		o.Cwd = wd
	}
	cwd, err := filepath.Abs(o.Cwd)
	if err != nil {
		return nil, err
	}
	// Said at once: a directory that is not there otherwise fails in whatever first tries to use it (the survey, the first command),
	// with a message about that and not about the directory.
	switch fi, serr := os.Stat(cwd); {
	case errors.Is(serr, os.ErrNotExist):
		return nil, fmt.Errorf("working directory %s does not exist", cwd)
	case serr != nil:
		return nil, fmt.Errorf("working directory %s: %w", cwd, serr)
	case !fi.IsDir():
		return nil, fmt.Errorf("working directory %s is not a directory", cwd)
	}
	o.Cwd = cwd
	if o.Root == "" {
		o.Root, _ = config.FindRoot(cwd)
	}
	if root, err := filepath.Abs(o.Root); err == nil {
		o.Root = root
	}
	if o.Home == "" {
		o.Home, _ = os.UserHomeDir()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Resume != "" {
		dir, err := ResolveResume(o.Home, o.Root, o.Resume)
		if err != nil {
			return nil, err
		}
		o.Dir = dir
		if o.ID == "" {
			o.ID = filepath.Base(dir)
		}
		if prior := LatestStart(dir); !o.Sandbox.Enabled() && prior.Sandbox != "" {
			// a session that ran its commands in a sandbox resumes in one: resuming it on the host would quietly drop the confinement
			// its commands were started under
			spec, err := sandbox.Parse(prior.Sandbox)
			if err != nil {
				return nil, fmt.Errorf("the session ran in the sandbox %q, which cannot be started again: %w", prior.Sandbox, err)
			}
			spec.Network = prior.SandboxNetwork
			o.Sandbox = spec
		}
	}
	tinfo, err := resolveTrust(ctx, &o)
	if err != nil {
		return nil, err
	}
	cfg := o.Config
	var rep *config.Report
	if cfg == nil {
		var err error
		cfg, rep, err = config.Load(config.LoadOpts{Cwd: cwd, Root: o.Root, Home: o.Home, UntrustedProject: !o.TrustProject})
		if err != nil {
			return nil, fmt.Errorf("config: %w", err)
		}
		if !o.TrustProject && rep != nil && len(rep.ProjectRisks) > 0 && o.Sink != nil {
			var names []string
			for _, r := range rep.ProjectRisks {
				names = append(names, r.Path)
			}
			o.Sink.Notice("", "warn", "ignored security-sensitive settings from the project's config ("+strings.Join(names, ", ")+"); "+trustHint("apply"))
		}
	}
	// Plugins: what is on in this session.
	plugs, plugWarns := resolvePlugins(cfg, rep, o)
	if b := o.BudgetUSD; math.IsNaN(b) || math.IsInf(b, 0) || b < 0 {
		// Anything but a positive number reads as "no budget" below; a typo must not do that.
		return nil, fmt.Errorf("budget: --budget-usd must be zero (no limit) or a positive amount, got %v", b)
	}
	if err := CheckCompactAt(o.CompactAtPercent); err != nil {
		return nil, err
	}
	if !plugs.On(plugin.Delivery) {
		o.AutoFix, o.AutoMerge = false, false
	}
	// The variables the configuration names as provider keys are credentials whatever they are called: they leave the
	// environment before any command could inherit them.
	for _, p := range cfg.Providers {
		harden.Register(p.APIKeyEnv)
	}
	if o.Git, err = sessionGitMode(o, cfg.Permissions.Git); err != nil {
		return nil, fmt.Errorf("permissions: %w", err)
	}
	s := &Session{opts: o, cfg: cfg, cfgRep: rep, trust: tinfo, plugins: plugs, deliveryOptions: delivery.Options{AutoFix: o.AutoFix, AutoMerge: o.AutoMerge}, deliveryIntent: delivery.Options{AutoFix: o.AutoFix, AutoMerge: o.AutoMerge}}
	if o.Savepoints {
		s.barrier = agent.NewSavepointBarrier()
	}

	// Identity and storage.
	s.ID = o.ID
	if s.ID == "" {
		s.ID = newID(o.Now())
	}
	s.Dir = o.Dir
	if s.Dir == "" {
		s.Dir = filepath.Join(stateRoot(o.Home), "sessions", s.ID)
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return nil, err
	}
	if o.ShellEnv == nil {
		// Commands get a private TMPDIR: the scratch files of a build or a test run are
		// otherwise refused in the shared /tmp (and would be readable there).
		if tmp := filepath.Join(s.Dir, "tmp"); os.MkdirAll(tmp, 0o700) == nil {
			s.tmp = tmp
		}
	}
	unlock, err := lockDir(s.Dir)
	if err != nil {
		return nil, err
	}
	built := false
	defer func() {
		if !built {
			s.git.stop()
			unlock()
		}
	}()
	s.unlock = unlock
	if _, err := os.Stat(filepath.Join(s.Dir, prunedMarker)); err == nil {
		return nil, errors.New("this session is being pruned and cannot be resumed")
	}
	if o.Resume != "" && !hasLog(s.Dir) {
		return nil, errors.New("this session was removed before it could be resumed")
	}
	if o.Resume != "" {
		s.shownAtStart = loggedStartNotices(s.Dir)
	}
	shown := s.shownAtStart
	if s.Log, err = events.Open(s.Dir, s.ID); err != nil {
		return nil, err
	}
	s.emitPlugins()
	for _, w := range plugWarns {
		s.startNotice(w)
	}
	s.effort.Set(o.Params.Effort)
	if o.Resume != "" {
		s.restoreEffort()
	}
	if s.Blobs, err = events.NewDirBlobs(filepath.Join(s.Dir, "blobs")); err != nil {
		return nil, err
	}

	// Model and provider.
	if err := s.buildProvider(ctx); err != nil {
		s.Log.Close()
		return nil, err
	}
	if o.ContextWindow > 0 {
		s.Model.ContextTokens, s.Model.WindowGuessed = o.ContextWindow, false
	}
	if err := s.buildJudge(ctx); err != nil {
		s.Log.Close()
		return nil, err
	}
	if err := s.buildReviewer(ctx); err != nil {
		s.Log.Close()
		return nil, err
	}
	if err := s.buildLessons(ctx); err != nil {
		s.Log.Close()
		return nil, err
	}

	// Hooks, then skills and agent definitions, then permissions (which need the
	// definitions' profiles and put PermissionRequest hooks in front of the prompter).
	var hookWarns []string
	hookCfg, extWarns := s.externalHooks(cfg)
	if !s.pluginOn(plugin.Hooks) {
		hookCfg = &config.Config{}
	}
	if s.hooks, hookWarns = newHookRunner(hookCfg, s.ID, o.Root); s.hooks != nil {
		s.hookAdapter = &hookAdapter{s: s, run: s.hooks}
	}
	s.loadExtensions()
	s.ext.warnings = append(s.ext.warnings, hookWarns...)
	s.ext.warnings = append(s.ext.warnings, extWarns...)
	s.Skills = s.ext.skills
	fresh := slices.DeleteFunc(slices.Clone(s.ext.warnings), func(w string) bool { return shown[w] })
	for _, w := range fresh {
		s.Log.Emit("", "notice", map[string]any{"level": "warn", "msg": w})
	}
	if o.Sink != nil {
		for _, w := range shownWarnings(fresh) {
			o.Sink.Notice("", "warn", w)
		}
	}

	// Permissions and checkpoints.
	if err := s.buildPerm(); err != nil {
		s.Log.Close()
		return nil, err
	}
	if s.Ckpt, err = checkpoint.New(filepath.Join(s.Dir, "checkpoints"), s.Blobs, o.Root); err != nil {
		s.Log.Close()
		return nil, fmt.Errorf("checkpoints: %w", err)
	}
	s.logCheckpoints() // web_access.go: each checkpoint that begins or changes is a "checkpoint" log event

	// Detect the command shell for shared runtime guidance before building agents.
	if o.Sandbox.Enabled() {
		if err := s.startSandbox(ctx); err != nil {
			s.Log.Close()
			return nil, err
		}
		o = s.opts
		defer func() {
			if !built {
				s.stopSandbox() // a session that failed to open leaves no container behind
			}
		}()
	}
	// One share of the machine for every agent's commands and every verification run, shared through slot files with the
	// other Sleipnir processes of the same state directory.
	s.machine = machine.New(MachineSettings(s.cfg.Resources), filepath.Join(stateRoot(o.Home), "run", "slots"))
	if err := s.startGitHold(ctx); err != nil {
		s.Log.Close()
		return nil, err
	}
	shOpts := shell.Options{BaseEnv: o.ShellEnv, Wrap: o.ShellWrap, Tmp: s.tmp, Machine: s.machine, ExtraEnv: s.git.env, Review: s.reviewCommand,
		Children: s.childrenWorking}
	if s.git.bin != "" {
		shOpts.Path = []string{s.git.bin}
	}
	if o.ShellEnv == nil {
		// Programs a plugin needs that were located or found outside PATH (plugin.PrepareNeeds).
		if bin := plugin.PrepareNeeds(stateRoot(o.Home), plugs); bin != "" {
			shOpts.Path = append(shOpts.Path, bin)
		}
	}
	s.shell = shell.NewManager(shOpts)
	// Prompt layers, then tools, then the agent and its tree.
	if err := s.buildShared(ctx); err != nil {
		s.Log.Close()
		return nil, err
	}
	if err := s.build(ctx); err != nil {
		s.Log.Close()
		return nil, err
	}
	if o.Resume != "" {
		if err := s.restore(); err != nil {
			s.Log.Close()
			return nil, fmt.Errorf("resume: %w", err)
		}
		s.restorePermissions()
	}
	built = true
	if o.Interactive && !o.Offline {
		go s.checkReach(s.Provider)
	}
	return s, nil
}

// newID combines a UTC timestamp with three random bytes to distinguish sessions started in the
// same second.
func newID(t time.Time) string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return t.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

// MachineSettings are the machine-share settings of the resources configuration.
func MachineSettings(r config.Resources) machine.Settings {
	return machine.Settings{CPUs: r.CPUs, HeavySlots: r.HeavySlots, MemoryReserveMB: r.MemoryReserveMB, Priority: r.Priority, Unlimited: r.Unlimited,
		NoMemoryLimit: r.MemoryLimit == "off"}
}

// stateRoot is where sessions are stored: $SLEIPNIR_HOME, else ~/.sleipnir.
func stateRoot(home string) string {
	if v := os.Getenv("SLEIPNIR_HOME"); v != "" {
		return v
	}
	return filepath.Join(home, ".sleipnir")
}

func (s *Session) buildProvider(ctx context.Context) error {
	o := s.opts
	if o.Provider != nil {
		s.Provider = o.Provider
		src := sourceGiven
		if o.ModelInfo != nil {
			s.Model = *o.ModelInfo
		} else {
			id := o.Model
			if id == "" {
				id = "unknown"
			}
			if m, ok := cost.Defaults().Lookup(id); ok {
				s.Model, src = m, sourceTable
			} else {
				s.Model, src = cost.Fallback(id), sourceFallback
				s.Model.Cache = o.Provider.Profile().Cache
			}
		}
		s.noteModel(s.Model, src)
		return nil
	}
	ref, err := ResolveModel(s.cfg, o.Model)
	if err != nil {
		return err
	}
	if err := s.buildFallback(); err != nil {
		return err
	}
	p, m, err := s.clientFor(ref)
	if err != nil {
		return err
	}
	s.Provider, s.Model, s.modelRef = p, s.describe(ctx, p, m), ref.String()
	return nil
}

// FallbackRole is the name under which models.roles and --role-model give the model that the session's other models fall back to
// while their endpoint is out. Like the compactor it is a service role: no agent has it.
const FallbackRole = "fallback"

// FallbackAfter is how long a model's endpoint stays in an outage before its requests go to the fallback model, and
// FallbackRetry how long they stay there before the model's own endpoint is tried again.
var (
	FallbackAfter = 60 * time.Second
	FallbackRetry = 10 * time.Minute
)

// buildFallback builds the model named for the fallback (--role-model fallback=M, else models.roles.fallback), which clientFor
// puts behind every other model of the session (provider.Failover); nothing when none is named.
func (s *Session) buildFallback() error {
	ref := s.roleRef(FallbackRole)
	if ref == "" {
		return nil
	}
	mr, err := ResolveModel(s.cfg, ref)
	if err != nil {
		return fmt.Errorf("fallback model %s: %w", ref, err)
	}
	p, m, err := s.clientFor(mr)
	if err != nil {
		return fmt.Errorf("fallback model %s: %w", ref, err)
	}
	s.markTextOnly(context.Background(), p, m) // the fallback renders its own requests: a text-only one gets notes in place of images
	s.fallbackP, s.fallbackModel, s.fallbackRef, s.fallbackPrice, s.fallbackMaxOut = p, m.ID, mr.String(), m.Price, m.MaxOutput
	return nil
}

// clientFor is BuildProvider for this session: the client of ref, with the session's token capture, behind Options.WrapProvider
// when one is set.
func (s *Session) clientFor(ref ModelRef) (provider.Provider, cost.Model, error) {
	p, m, err := BuildProvider(s.cfg, ref, ProviderOptions{CaptureTokens: s.opts.CaptureTokens, Media: BlobMedia(s.Blobs)})
	if err == nil && s.opts.WrapProvider != nil {
		p = s.opts.WrapProvider(p)
	}
	if err == nil && s.fallbackP != nil && ref.String() != s.fallbackRef {
		name, to := ref.String(), s.fallbackRef
		p = &provider.Failover{Primary: p, Secondary: s.fallbackP, SecondaryModel: s.fallbackModel, SecondaryMaxOutput: s.fallbackMaxOut, SecondaryPrice: s.fallbackPrice.USD, After: FallbackAfter, Retry: FallbackRetry,
			OnSwitch: func(toFallback bool, cause error) {
				if toFallback {
					s.notice("", fmt.Sprintf("%s has been out for %s (%v): its requests go to the fallback model %s, and %s is tried again in %s", name, FallbackAfter, cause, to, name, FallbackRetry))
					return
				}
				s.noticeInfo("", name+" answers again: its requests are back on it")
			}}
	}
	return p, m, err
}

// UnattendedBypass says whether the session runs in bypass mode because nobody can answer a question and nothing else chose a
// mode (Options.Unattended).
func (s *Session) UnattendedBypass() bool { return s.unattendedBypass }

func (s *Session) buildPerm() error {
	o := s.opts
	mode := o.Mode
	if mode == "" {
		mode = perm.Mode(s.cfg.Permissions.Mode)
		if o.Unattended && len(o.Allow) == 0 && (mode == perm.ModeDefault || mode == "") {
			mode, s.unattendedBypass = perm.ModeBypass, true
		}
	}
	roles := map[string]perm.RoleProfile{}
	for name, rp := range s.cfg.Permissions.Roles {
		roles[name] = perm.RoleProfile{Mode: perm.Mode(rp.Mode), Allow: rp.Allow, Ask: rp.Ask, Deny: rp.Deny}
	}
	// An agent definition can only tighten what its role may do: with a configuration entry of the same name as well, each is
	// judged on its own and the stricter answer stands (perm.RoleProfile.Also), so neither one's denials or mode are lost.
	also := func(name string, p perm.RoleProfile) {
		if have, ok := roles[name]; ok {
			have.Also = append(have.Also, p)
			roles[name] = have
		} else {
			roles[name] = p
		}
	}
	for name, p := range s.ext.profiles {
		also(name, p)
	}
	// A read-only definition is read-only in the engine, which understands shell syntax: a definition that has a profile of its
	// own keeps it and is held to the read-only one besides, so a profile can narrow a read-only definition, never make it write.
	for _, d := range s.ext.defs {
		if d.ReadOnly {
			also(d.Name, readOnlyRoleProfile())
		}
	}
	// Children's worktrees are part of the workspace, and the project's relative rules hold inside each of them; each child is
	// confined to its own (agents.go), and read-only children are held to plan mode by the engine.
	extra := []string{s.treesDir()}
	// A configuration entry for the read-only role can narrow it further, never make it write: both are judged and the
	// stricter answer stands.
	also(tree.ReadOnlyRole, readOnlyRoleProfile())
	ask := append(append(append([]string(nil), protectedConfigDirs...), linkedConfigDirs(o.Root, o.Home, o.TrustProject)...), s.cfg.Permissions.Ask...)
	var shipped []string
	if s.ext != nil {
		shipped = s.ext.shipped
	}
	e, err := perm.NewEngine(perm.Config{
		Mode: mode, Git: o.Git, Root: o.Root, Home: o.Home, StateDir: stateRoot(o.Home), StateWorkspace: stateWorkspace(o.Home, o.Root), RecordDirs: s.recordDirs(), ShippedDirs: shipped, Tmp: s.tmp, TreeParents: extra,
		Allow: append(append([]string(nil), s.cfg.Permissions.Allow...), o.Allow...), Ask: ask, Deny: s.cfg.Permissions.Deny,
		Roles: roles, Prompter: s.hookPrompter(o.Prompter), AskTimeout: o.AskTimeout, Audit: s.auditPermission, PublishCheck: s.publishCheck,
	})
	if err != nil {
		return fmt.Errorf("permissions: %w", err)
	}
	s.Perm = e
	if s.hooks != nil { // a PermissionRequest hook's condition is judged with the rules that made the engine ask
		s.hooks.AskRules, s.hooks.Home, s.hooks.TreeParents = e.AskRulesFor, o.Home, extra
	}
	return nil
}

// recordDirs is where the session keeps its record, when that is not under the state root the engine guards already: a resume
// takes the approvals recorded there for the person's, so the agents may not write it unasked.
func (s *Session) recordDirs() []string {
	if s.Dir == "" {
		return nil
	}
	if rel, err := filepath.Rel(stateRoot(s.opts.Home), s.Dir); err == nil && filepath.IsLocal(rel) {
		return nil
	}
	return []string{s.Dir}
}

// readOnlyRoleAllow lets read-only agents verify what they review and research
// what they plan (perm.ReadOnlyAllow: the project's
// tests and checks, the web). The session's own mode and rules still decide (the
// profile never grants more than the session does).
var readOnlyRoleAllow = perm.ReadOnlyAllow

// readOnlyRoleDeny are the tools a read-only agent is denied by name. Background jobs
// are session-wide, and the engine alone would answer "touches no files and no
// network: allow" to a reviewer's bash_output on the output of another agent's job.
// What a read-only agent runs it runs in the foreground and reads from the result.
var readOnlyRoleDeny = []string{"bash_output", "bash_kill"}

// buildShared assembles runtime guidance and the budgeted project survey and
// instruction files. Runtime guidance is frozen for the session.
func (s *Session) buildShared(ctx context.Context) error {
	segs := []kv.Segment{{Key: "runtime", Text: s.shell.RuntimeContext(), Vol: kv.VolFrozen}}
	est := core.NewBytesEstimator()
	if !s.opts.NoRecon && s.pluginOn(plugin.Recon) {
		// The machine's half of the survey: which build and test commands exist, so an agent knows before it writes a test whether it
		// can run it. Frozen like the runtime: an install during the session does not change the cached prefix.
		segs = append(segs, kv.Segment{Key: "toolchains", Text: s.shell.ToolchainContext(), Vol: kv.VolFrozen})
		rc, err := BuildRecon(ctx, ReconOptions{Root: s.opts.Root, BudgetTokens: s.opts.ReconBudget, Est: est})
		if err == nil {
			s.Recon = rc
			segs = append(segs, rc.Segments...)
		}
	}
	s.adoptEarlierProjectNotes() // before the notes are read: the notes kept under the path as typed show as the project's
	s.migrateLegacyAtStart()     // before the notes are read: moved notes show as the project's, and a marked old file is not read
	var srcs []memory.Source
	var err error
	if s.pluginOn(plugin.Instructions) {
		// The notes of ~/.sleipnir/MEMORY.md are the memory plugin's: --no-memory or the plugin off leaves them out.
		// The project's and the session's notes are kept by the harness outside the repository: they need no trust.
		srcs, err = memory.Load(memory.Opts{Root: s.opts.Root, Cwd: s.opts.Cwd, Home: s.opts.Home, NoNotes: s.opts.NoMemory || !s.pluginOn(plugin.MemoryTool),
			ProjectNotes: ProjectNotesPath(s.opts.Home, s.opts.Root), SessionNotes: SessionNotesPath(s.Dir), Untrusted: !s.opts.TrustProject})
	}
	if err != nil {
		// Unreadable instruction files are reported, never fatal.
		s.startNotice("instruction files: " + err.Error())
	}
	if !s.opts.TrustProject {
		kept := userScopeOnly(srcs)
		if skipped := skippedSources(srcs, kept); len(skipped) > 0 {
			s.startNotice(fmt.Sprintf("instruction files of this project were not loaded because the project is not trusted (%s); %s", strings.Join(skipped, ", "), trustHint("load")))
		}
		srcs = kept
	}
	s.Memory = srcs
	if txt := memory.Render(srcs); strings.TrimSpace(txt) != "" {
		budget := instructionTokenBudget(s.cfg.Cache.InstructionMaxTokens, s.Model.ContextTokens)
		fitted, cut := fitInstructions(srcs, budget, est)
		if len(cut) > 0 {
			s.startNotice(fmt.Sprintf("instruction files need about %d tokens; the limit is %d. Truncated or omitted: %s. Later, more specific files take precedence. Increase cache.instruction_max_tokens (SLEIPNIR_CACHE_INSTRUCTION_MAX_TOKENS) and restart, or shorten the files; /recon shows the loaded text", est.Tokens(txt), budget, strings.Join(cut, ", ")))
		}
		segs = append(segs, kv.Segment{Key: "instructions", Text: fitted, Vol: kv.VolEpoch})
	}
	if txt := s.ext.skillsSegment(); txt != "" {
		segs = append(segs, kv.Segment{Key: "skills", Text: txt, Vol: kv.VolEpoch})
	}
	if s.pluginOn(plugin.Research) {
		s.research = research.NewStore(s.opts.Root)
		s.researchFonts = webui.Fonts()
		// a research run's context page is a file of the project, which a repository can carry: it joins every agent's prompt
		// only when the project's files are trusted, as its instruction files do
		if seg, ok := s.researchShared(); ok {
			if s.opts.TrustProject {
				s.researchText = seg.Text
				segs = append(segs, seg)
			} else {
				s.startNotice("the project's research context was not loaded because the project is not trusted; " + trustHint("load"))
			}
		}
	}
	// The machine and the agents' share of it, so that an agent can choose a build, a test run or a model that fits: frozen for the
	// session; near the end of the layer, as its rounded free disk is what changes most often from one session to the next.
	segs = append(segs, kv.Segment{Key: "machine", Text: s.machine.Context(machine.Detect(s.opts.Root)), Vol: kv.VolFrozen})
	// What the session lets its agents delegate: fixed for the session, like the runtime.
	agents := s.agentPolicy().Context()
	if ref := s.modelRef; ref != "" {
		// Which model the person's agent runs on, so that it can answer when asked; a child's assignment names its own.
		agents = "The session started with the agent the person talks to on the model " + ref + ".\n\n" + agents
	}
	if defs := s.definitionsContext(); defs != "" && !s.agentPolicy().Off {
		agents += "\n\n" + defs
	}
	if f := s.frontierHelp(ctx); f.On() && s.pluginOn(plugin.Agents) {
		agents += "\n\n" + f.Context() // only while it is on: a session without it says nothing of it
	}
	segs = append(segs, kv.Segment{Key: "agents", Text: agents, Vol: kv.VolFrozen})
	if len(segs) > 0 {
		s.Shared = kv.NewLayer("shared", kv.KindShared, 1, segs)
	}
	return nil
}

// skippedSources lists (up to three) the paths in all that are not in kept.
func skippedSources(all, kept []memory.Source) []string {
	keep := map[string]bool{}
	for _, k := range kept {
		keep[k.Path] = true
	}
	var out []string
	n := 0
	for _, a := range all {
		if keep[a.Path] {
			continue
		}
		if n++; n <= 3 {
			out = append(out, a.Path)
		}
	}
	if n > 3 {
		out = append(out, fmt.Sprintf("and %d more", n-3))
	}
	return out
}

// userScopeOnly keeps the user's own instruction files when the project is not
// trusted: project files can carry prompt injection. The user file's imports
// are the user's too; the loader shows them with a "~/" path, and only ever
// reads them from the user's own directory.
func userScopeOnly(srcs []memory.Source) []memory.Source {
	var out []memory.Source
	for _, s := range srcs {
		if s.FromUser() {
			out = append(out, s)
		}
	}
	return out
}

// build registers tools and creates the agent and its tree.
func (s *Session) build(ctx context.Context) error {
	o := s.opts
	limits := tools.DefaultLimits()
	if t := s.cfg.Tools; t.MaxOutputChars > 0 {
		limits.MaxOutputChars = t.MaxOutputChars
	}
	if t := s.cfg.Tools; t.DefaultTimeoutSec > 0 {
		limits.DefaultTimeout = t.DefaultTimeout()
	}
	if t := s.cfg.Tools; t.MaxTimeoutSec > 0 {
		limits.MaxTimeout = t.MaxTimeout()
	}

	reg := tools.NewRegistry()
	archive := kv.NewArchive(s.Blobs)
	s.archive = archive
	plans := plan.NewStore()      // each agent's plan: the plan tool sets it, the hot tail shows it back (internal/plan)
	plans.OnChange(s.goalChanged) // a plan changed after a verdict: the verdict predates the new plan (goal.go)
	s.plans = plans
	if s.opts.Resume != "" {
		restorePlans(filepath.Join(s.Dir, "events.jsonl"), plans) // a resumed agent keeps the plan it had
	}
	// Each tool plugin registers its tools through the plugin kernel, in the set's order. A plugin that is off adds
	// nothing, for every agent alike: the tool list never depends on the project or the role (docs/CACHE-DESIGN.md).
	s.kernel = plugin.NewKernel(map[string]plugin.Activator{
		plugin.FS:    func(*plugin.Scope) error { fs.Register(reg); return nil },
		plugin.Shell: func(*plugin.Scope) error { shell.Register(reg, s.shell); return nil },
		plugin.Web: func(*plugin.Scope) error {
			if o.NoWeb {
				return nil
			}
			// ConfigFromEnv routes through HTTPS_PROXY when one is set (sandboxed and
			// corporate networks resolve names at the proxy) and enables web_search when
			// a search backend key is configured in the environment.
			wc := web.ConfigFromEnv()
			wc.AllowPrivate = s.cfg.Tools.WebAllowPrivate
			wc.AllowHosts = s.cfg.Tools.WebAllowHosts
			s.webReader = web.RegisterReader(reg, wc)
			return nil
		},
		plugin.Browser: func(*plugin.Scope) error { reg.Register(browsertool.New(s.newBrowser())); return nil },
		plugin.Research: func(*plugin.Scope) error {
			if s.research == nil {
				s.research = research.NewStore(o.Root)
			}
			var rd research.Reader
			if s.webReader != nil {
				rd = s.webReader
			}
			t := research.NewTool(s.research, rd)
			t.Fonts, t.OnBuild = s.researchFonts, s.researchBuilt
			reg.Register(t)
			return nil
		},
		plugin.Scan: func(*plugin.Scope) error {
			reg.Register(s.newScanTool())
			return nil
		},
		plugin.Pentest: func(*plugin.Scope) error {
			reg.Register(s.newPentestTool())
			return nil
		},
		plugin.Recall: func(*plugin.Scope) error {
			rt := recall.New(archive)
			rt.Past, rt.PastSearch = s.pastArchive, s.searchPast
			reg.Register(rt)
			return nil
		},
		// Registered whenever its plugin is on, whatever the project holds: the tool list must not depend on the project.
		plugin.SkillTool: func(*plugin.Scope) error { reg.Register(skilltool.New(s.Skills)); return nil },
		plugin.MemoryTool: func(*plugin.Scope) error {
			if o.NoMemory { // --no-memory keeps the tool in the list (the cache key) and has it refuse, but for a search of the code
				reg.Register(memtool.Off().WithSearch(&memtool.Searcher{Code: s.searchCode}))
				return nil
			}
			// A project's notes are kept under the state directory, keyed by its root: the agent's and the person's own, needing no
			// trust. The file an earlier version kept in the repository is the repository's text unless the project is trusted.
			files := memtool.Files{User: filepath.Join(o.Home, ".sleipnir", NotesFile), Project: ProjectNotesPath(o.Home, o.Root), Session: SessionNotesPath(s.Dir), State: s.notesState()}
			if o.TrustProject && o.Root != "" {
				if _, state, _ := memtool.LegacyNotes(s.legacyNotesPath()); state == "" { // a file moved or skipped is not read
					files.Legacy = s.legacyNotesPath()
				}
			}
			reg.Register(memtool.NewFiles(files).WithoutProject("it has no project").WithSearch(s.memorySearcher(archive)))
			return nil
		},
		plugin.PlanTool: func(*plugin.Scope) error { reg.Register(plantool.New(plans).WithCheck(s.planCheck)); return nil },
		plugin.Harness:  func(*plugin.Scope) error { reg.Register(harnessTool{s}); return nil },
		// MCP servers add their tools here, before the list is frozen: every agent of
		// the session then sends the same tools array, byte for byte.
		plugin.MCP: func(*plugin.Scope) error { s.startMCP(ctx, reg); return nil },
	})
	s.kernel.OnState = func(id, state, reason string) {
		if state == plugin.StateError {
			s.Log.Emit("", "plugin.state", map[string]any{"id": id, "state": state, "reason": reason})
			s.notice("", "plugin "+id+" could not start: "+reason)
		}
	}
	if err := s.kernel.Start(s.plugins); err != nil {
		return err
	}
	if s.mcpRefused != nil {
		return s.mcpRefused
	}

	constText := agent.Constitution(agent.ConstitutionOpts{})
	constLayer := kv.NewLayer("const", kv.KindConst, 1, []kv.Segment{{Text: constText, Vol: kv.VolFrozen}})

	planner := plannerFor(cacheSettings(s.cfg.Cache, o))
	kvPol := kv.DefaultPolicy()
	if c := s.cfg.Cache; c.MinLayerForBreakpoint > 0 {
		kvPol.MinLayerForBreakpoint = c.MinLayerForBreakpoint
	}
	if c := s.cfg.Cache; c.SharedTTL != "" {
		kvPol.SharedTTL = c.SharedTTLDuration() // 1h asks a provider with explicit breakpoints to keep the shared layers a long time
	}
	params := o.Params
	if params.MaxTokens == 0 {
		params.MaxTokens = defaultMaxTokens(s.Model)
	}
	shared := s.Shared

	files := tools.NewFileState()
	handles := tools.NewHandles()
	s.handles = handles
	est := core.NewBytesEstimator()

	if err := checkRoleModels(o.RoleModels); err != nil {
		return err
	}
	// Every agent of the session, children included, sends this tool list: the delegation tool is in it whether or not
	// the policy lets anyone delegate (a refusal says so).
	treeTool := &tree.Tool{}
	reg.Register(treeTool)
	// The specialised tools are held aside and load on demand through the tools catalog tool (internal/toolgroups),
	// the way MCP tools past their budget do (internal/mcp/deferred.go). A group the configuration turns off
	// (tools.groups.off) is never offered; a group it names (tools.groups.load) is loaded now, so the session starts
	// with the tools the person asked for in the list.
	held := toolgroups.Hold(reg)
	s.groupMu.Lock()
	s.groupsHeld = held
	s.groupsLoaded = map[string]bool{}
	s.groupLoading = map[string]chan struct{}{}
	s.groupMu.Unlock()
	pins := s.cfg.Tools.Groups
	for _, g := range pins.Off {
		// normalized the way Load normalizes, so an entry in another case or with padding still turns its group off
		delete(held, strings.ToLower(strings.TrimSpace(g)))
	}
	reg.Register(toolgroups.NewTool(held, s))
	specs, err := reg.Specs()
	if err != nil {
		return err
	}
	s.Registry, s.Specs = reg, specs
	// The groups the configuration names (tools.groups.load) are loaded now, so the session starts with the tools
	// the person asked for in the list. Each entry is normalized the way Load normalizes it (lower-cased and trimmed) and
	// loaded once: a repeated entry must not fail the start with "already loaded", and an entry written in another case
	// must still find its group.
	seen := map[string]bool{}
	for _, g := range s.cfg.Tools.Groups.Load {
		name := strings.ToLower(strings.TrimSpace(g))
		if _, ok := held[name]; ok && !seen[name] {
			seen[name] = true
			if _, err := s.Load(name); err != nil {
				return err
			}
		}
	}
	// A resumed session gets back the groups its earlier runs loaded, before any agent is built: the tools layer is the same
	// bytes as before the restart, so the restored conversation keeps its cached prefix and the tools it was calling.
	if s.opts.Resume != "" {
		for _, name := range loggedGroups(filepath.Join(s.Dir, "events.jsonl")) {
			if seen[name] {
				continue
			}
			seen[name] = true
			if _, ok := held[name]; !ok {
				s.notice("", fmt.Sprintf("resume: the tool group %s an earlier run loaded is not offered now (tools.groups.off, or its tools are unavailable), so the tool list differs from before", name))
				continue
			}
			if _, err := s.Load(name); err != nil {
				return err
			}
		}
	}
	s.budget = o.BudgetUSD
	images, err := s.imagePolicy(ctx, o)
	if err != nil {
		return err
	}
	// build makes one agent of the session: the main one, or a child the tree asks for (its own model, directory, role
	// text and sink; a child in a worktree of its own keeps no checkpoints, since the worktree is its undo).
	build := func(id, roleName string, roleL *kv.Layer, prov provider.Provider, model cost.Model, dir, root string, sink agent.Sink, isTree bool) (*agent.Agent, error) {
		if s.reviewer != nil {
			if sink == nil {
				sink = agent.NopSink{} // as agent.New would make it: the wrapper below is never nil, and it passes everything on
			}
			sink = recentSink{next: sink, r: &s.recent} // what the command reviewer reads of the agent's last turns
		}
		comp, compModel, err := s.buildCompactor(ctx, o)
		if err != nil {
			return nil, err
		}
		var health *agent.CompactorHealth
		if comp != nil {
			health = agent.NewCompactorHealth()
		}
		p := params
		ceiling := 0
		if o.Params.MaxTokens == 0 {
			p.MaxTokens = defaultMaxTokens(model)
			ceiling = maxTokensCeiling(model)
		}
		var guard tools.Guard = writeGuard{store: s.Ckpt, tree: s.Tree}
		var snap tools.Snapshotter = s.Ckpt
		if isTree {
			// A child in a worktree of its own keeps no checkpoints (the worktree is its undo); its writes still count for review.
			guard, snap = writeGuard{tree: s.Tree}, nil
		}
		budget := 0.0
		if id == RootAgent {
			budget = o.BudgetUSD
		}
		var before func(string) string
		if s.Tree != nil {
			before = s.Tree.BeforeAnswer
		}
		specs, gen := s.currentSpecs()
		ag, err := agent.New(agent.Config{
			ID: id, Role: roleName, Model: model, Provider: prov, Compactor: comp, CompactorModel: compModel, CompactorHealth: health,
			Images: images,
			Tools:  reg, ToolSpecs: specs, HeldGroup: s.HeldGroup,
			Const: constLayer, Shared: shared, RoleL: roleL,
			Params: p, MaxTokensCeiling: ceiling, Effort: &s.effort, Events: s.Log, Blobs: s.Blobs, Archive: archive, Files: files,
			Hot: func(id string) []core.Block {
				var out []core.Block
				if f := plan.Frame(plans.Get(id)); f != "" {
					out = append(out, core.Text(f))
				}
				if s.Tree != nil {
					if f := s.Tree.Live(id); f != "" {
						out = append(out, core.Text(f))
					}
				}
				if f := budgetFrame(s.Budget(), s.cost()); f != "" {
					out = append(out, core.Text(f))
				}
				return out
			},
			PlanOpen: plans.Open, VerifyHint: s.testCommand(), BeforeAnswer: before,
			Guard: guard, Snap: snap, Handles: handles, Perm: s.agentPerm(),
			Sink: sink, Workdir: dir, Root: root, Tmp: s.tmp, Limits: limits,
			Planner: planner, KVPolicy: kvPol, SessionID: s.ID, Est: est, Now: o.Now,
			BlockingCompaction: s.cfg.Cache.CompactionMode == "blocking",
			MaxSteps:           orDefault(o.MaxSteps, 200), ExtendSteps: !o.FixedSteps, BudgetUSD: budget, OverBudget: s.overBudget, CaptureTokens: o.CaptureTokens, TrainingLogs: o.TrainingLogs,
			Hooks: s.agentHooks(), OutagePatience: outagePatience(o.OutagePatience), WaitUnreachable: o.WaitUnreachable,
			Barrier: s.agentBarrier(),
		})
		if err != nil {
			return nil, err
		}
		// The agent is built with the session's list at its generation: record that, so a syncTools of an older list cannot
		// replace it (childAttached and syncToolsAll install monotonically on the generation an agent holds).
		s.setInstalledToolsGen(ag, gen)
		return ag, nil
	}
	if err := s.buildTree(ctx, build); err != nil {
		return err
	}
	treeTool.Tree = s.Tree
	mk := func() (*agent.Agent, error) {
		return build(RootAgent, agentRole, mainRoleLayer(), s.Provider, s.Model, o.Cwd, o.Root, o.Sink, false)
	}
	a, err := mk()
	if err != nil {
		return err
	}
	s.newSolo = mk
	s.Agent = a
	return nil
}

// currentSpecs returns the session's frozen tool list as it stands: the list the
// next agent is built with, and what a load changes. The generation is the
// publication that list belongs to: an agent built with it holds that
// generation until a syncTools publishes a newer one to it. The list and its
// generation are published together under s.mu (Load), so reading both there
// gives a pair that belongs together: a load cannot slip between the two reads.
func (s *Session) currentSpecs() ([]core.ToolSpec, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Specs, s.toolsGen
}

// installedToolsGen is the generation of the tool list an agent holds now: what
// syncTools published to it, or 0 when nothing was published to it (it was
// built with the session's list at its own generation, see currentSpecs).
func (s *Session) installedToolsGen(ag *agent.Agent) uint64 {
	s.toolsGenMu.Lock()
	defer s.toolsGenMu.Unlock()
	return s.agentToolGen[ag]
}

// setInstalledToolsGen records that syncTools published the list of generation
// gen to an agent.
func (s *Session) setInstalledToolsGen(ag *agent.Agent, gen uint64) {
	s.toolsGenMu.Lock()
	if s.agentToolGen == nil {
		s.agentToolGen = map[*agent.Agent]uint64{}
	}
	s.agentToolGen[ag] = gen
	s.toolsGenMu.Unlock()
}

// forgetAgent drops the generation an agent held from the map: the agent is replaced (a /model rebuild) or closed (a child
// that ended), and the session must not keep it reachable through the map with its conversation.
func (s *Session) forgetAgent(ag *agent.Agent) {
	if ag == nil {
		return
	}
	s.toolsGenMu.Lock()
	delete(s.agentToolGen, ag)
	s.toolsGenMu.Unlock()
}

// Loaded lists the on-demand tool groups already loaded into the list, sorted.
func (s *Session) Loaded() []string {
	s.groupMu.Lock()
	defer s.groupMu.Unlock()
	var out []string
	for g, on := range s.groupsLoaded {
		if on {
			out = append(out, g)
		}
	}
	sort.Strings(out)
	return out
}

// HeldGroup names the on-demand tool group that holds a tool, or "" when no group holds it (a default tool, or a name that is
// no tool at all). It answers the unknown-tool call of a tool the model names before its group loads (research is held by the
// deep group): the model is told the load to make instead of the call failing blind. A loaded group's tools are in the list, so
// the dispatcher never asks about them.
func (s *Session) HeldGroup(name string) string {
	s.groupMu.Lock()
	defer s.groupMu.Unlock()
	for g, members := range s.groupsHeld {
		for _, t := range members {
			if t.Spec().Name == name {
				return g
			}
		}
	}
	return ""
}

// ensureGroup loads a group when it is not loaded yet, and says nothing when it
// already is: the features that drive agents through a held tool (a scan, a
// research run, a pentest) call it before they start, so the agents that run
// the goal have the tool from their first request. It returns the Load error
// when the group cannot load (tools.groups.off names it, or it is not held):
// the caller must not start the run then, whose agents would work without the
// tool ensureGroup exists to give them. Two starters racing for the same group
// are not a failure: Load carries the outcome of the load under way to the
// second caller (it waits for it, then takes the group or tries the load itself),
// so a caller never returns success while the other is still registering the
// tools, and only a group that genuinely cannot load aborts a run.
func (s *Session) ensureGroup(name string) error {
	if slices.Contains(s.Loaded(), name) {
		return nil
	}
	if _, err := s.Load(name); err != nil {
		if slices.Contains(s.Loaded(), name) {
			// another caller loaded it while this one asked: the loaded mark is set only once the registration has
			// succeeded, so the group is there and its tools are in.
			return nil
		}
		s.notice("", err.Error())
		return err
	}
	return nil
}

// endGroupLoad finishes the load of name: it clears the in-progress mark and
// signals every waiter that the load's outcome is decided.
func (s *Session) endGroupLoad(name string, ch chan struct{}) {
	s.groupMu.Lock()
	if s.groupLoading != nil && s.groupLoading[name] == ch {
		delete(s.groupLoading, name)
	}
	s.groupMu.Unlock()
	close(ch)
}

// namesOf lists the tool names of a group's members, sorted.
func namesOf(members []tools.Tool) []string {
	names := make([]string, 0, len(members))
	for _, t := range members {
		names = append(names, t.Spec().Name)
	}
	sort.Strings(names)
	return names
}

// Load loads one on-demand tool group into the session's tool list and
// returns the tool names that loaded. It is the declared cache event: the group's
// tools are put back into the registry, the frozen list is re-freezed, and every
// agent of the session (the main one and the children, built or still to be
// built) is told the new list at its next turn boundary (agent.SyncTools). A
// group that is not held is refused with a reason the model can act on; a group
// that is already loaded says so in the same way. A load of the group under way
// is waited for: when it succeeded the caller finds the group loaded (the
// refusal means the group is there, its tools in), when it failed the caller's
// own load runs. The loaded mark is set only once the registration has
// succeeded, so no caller ever sees the group loaded while its tools are still
// going in.
func (s *Session) Load(name string) ([]string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return nil, errors.New("group is the name of a group listed in the tools tool's description")
	}
	for {
		s.groupMu.Lock()
		members, ok := s.groupsHeld[name]
		if !ok {
			s.groupMu.Unlock()
			return nil, fmt.Errorf("no tool group named %q; the tools tool lists the groups that load on demand", name)
		}
		if s.groupsLoaded[name] {
			s.groupMu.Unlock()
			return nil, fmt.Errorf("group %q is already loaded", name)
		}
		if ch, waiting := s.groupLoading[name]; waiting {
			// a load of this group is under way: wait for its outcome outside the lock, then take the group or load it
			s.groupMu.Unlock()
			<-ch
			continue
		}
		if s.groupLoading == nil {
			s.groupLoading = map[string]chan struct{}{}
		}
		loading := make(chan struct{})
		s.groupLoading[name] = loading
		s.groupMu.Unlock()
		return s.registerGroup(name, members, loading)
	}
}

// registerGroup does the work of Load for a group whose in-progress mark is set
// (loading, cleared and signalled when it ends): the members go into the registry,
// the frozen list is re-freezed and published with its generation, and the loaded
// mark is set only once the registration has succeeded — a failed load leaves the
// group unloaded, so the next caller's load runs and says why.
func (s *Session) registerGroup(name string, members []tools.Tool, loading chan struct{}) (names []string, err error) {
	defer s.endGroupLoad(name, loading)
	s.mu.Lock()
	reg := s.Registry
	for _, t := range members {
		reg.Register(t)
	}
	specs, err := reg.Specs()
	if err != nil {
		for _, t := range members {
			reg.Remove(t.Spec().Name)
		}
		s.mu.Unlock()
		return nil, err
	}
	// The list and its generation are published as one snapshot: the generation is
	// bumped inside the same s.mu section that sets s.Specs, so every reader
	// takes the pair under s.mu (currentSpecs, and childAttached through it) and
	// sees a list and a generation that belong together. A reader that took the
	// old list never sees the new generation with it. The loaded mark goes with
	// the publication: from here the group is loaded and its tools are in.
	s.Specs = specs
	s.toolsGen++
	gen := s.toolsGen
	s.groupMu.Lock()
	s.groupsLoaded[name] = true
	s.groupMu.Unlock()
	s.mu.Unlock()

	names = namesOf(members)
	if s.Log != nil {
		// the session's own record of the load, written whether or not an agent exists yet: what a resume reads back (loggedGroups)
		s.Log.Emit("", events.TypeLayerCommit, map[string]any{"scope": groupLoadScope, "reason": groupLoadReason + name, "group": name})
	}
	s.syncToolsAll(specs, gen, groupLoadReason+name)
	return names, nil
}

// groupLoadScope is the scope of the session's layer.commit for a loaded tool group; groupLoadReason heads the reason of that
// event and of the tools-sync commit each agent writes for the same load.
const (
	groupLoadScope  = "tools-group"
	groupLoadReason = "loaded tool group "
)

// loggedGroups lists the tool groups the session in a log loaded, in the order they first loaded, each once. It reads the
// session's tools-group commits and, for logs written before those existed, the agents' tools-sync commits of a group load.
func loggedGroups(path string) []string {
	var out []string
	seen := map[string]bool{}
	_ = events.ScanFilter(path, events.Types(events.TypeLayerCommit), func(e events.Event) error {
		if e.Type != events.TypeLayerCommit {
			return nil
		}
		var p struct {
			Scope  string `json:"scope"`
			Reason string `json:"reason"`
			Group  string `json:"group"`
		}
		if json.Unmarshal(e.Data, &p) != nil {
			return nil
		}
		name := ""
		switch p.Scope {
		case groupLoadScope:
			name = p.Group
		case "tools-sync":
			if rest, ok := strings.CutPrefix(p.Reason, groupLoadReason); ok {
				name = rest
			}
		}
		name = strings.ToLower(strings.TrimSpace(name))
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
		return nil
	})
	return out
}

// syncToolsAll tells every agent of the session the current tool list at its next
// turn boundary: a group loaded for all of them at once, so the universal list
// stays honest (AGENTS.md). Agents built after the load read the list when they
// are built (currentSpecs); this is for the ones that already exist. gen is the
// publication the list belongs to; an agent that already holds a newer list
// keeps it, so a load never rolls one back.
func (s *Session) syncToolsAll(specs []core.ToolSpec, gen uint64, reason string) {
	s.mu.Lock()
	main := s.Agent
	s.mu.Unlock()
	s.syncToolsTo(main, specs, gen, reason)
	if s.Tree != nil {
		for _, st := range s.Tree.Snapshot() {
			if st.State == tree.StateClosed {
				continue
			}
			if a := s.Tree.AgentOf(st.ID); a != nil {
				s.syncToolsTo(a, specs, gen, reason)
			}
		}
	}
}

// syncToolsTo installs the tool list of generation gen on an agent, unless the
// agent already holds a newer list: a list published while the agent was being
// built, or by a load that raced this install, must not be rolled back. The
// check, the install and the record of the generation happen under one
// toolsGenMu, so two concurrent loads of different groups cannot interleave:
// the older load can no longer pass the check just before the newer one records
// its generation, then install its older list over the newer one.
func (s *Session) syncToolsTo(ag *agent.Agent, specs []core.ToolSpec, gen uint64, reason string) {
	if ag == nil {
		return
	}
	s.toolsGenMu.Lock()
	defer s.toolsGenMu.Unlock()
	if g := s.agentToolGen[ag]; g >= gen {
		return
	}
	ag.SyncTools(specs, reason)
	if s.agentToolGen == nil {
		s.agentToolGen = map[*agent.Agent]uint64{}
	}
	s.agentToolGen[ag] = gen
}

// CompactorRole is the name under which models.roles and --role-model give the model that writes the
// compaction summaries. It is a service role (no agent has it).
const CompactorRole = "compactor"

// buildCompactor builds the model named for the compactor (--role-model compactor=M, else models.roles.compactor),
// or nothing when none is named, in which case every agent compacts on its own model and its own cache.
func (s *Session) buildCompactor(ctx context.Context, o Options) (provider.Provider, cost.Model, error) {
	ref := o.RoleModels[CompactorRole]
	if ref == "" {
		ref = s.cfg.Models.Roles[CompactorRole]
	}
	if ref == "" {
		return nil, cost.Model{}, nil
	}
	mr, err := ResolveModel(s.cfg, ref)
	if err != nil {
		return nil, cost.Model{}, fmt.Errorf("compactor model %s: %w", ref, err)
	}
	p, m, err := s.clientFor(mr)
	if err != nil {
		return nil, cost.Model{}, fmt.Errorf("compactor model %s: %w", ref, err)
	}
	return p, s.describe(ctx, p, m), nil
}

// VisionRole is the name under which models.roles and --role-model give the model that describes images: each image an
// agent's request no longer carries is replaced in its history by a description this model writes (agent.ImagePolicy). It
// is not an agent. Without one each agent's own model describes; with one, an agent on a model that cannot see still works
// from the pictures a person attaches and the screenshots its tools take.
const VisionRole = "vision"

// imagePolicy is the agents' agent.ImagePolicy: the cache section's attached_images and describe_images, and the vision
// role's model when one is named.
func (s *Session) imagePolicy(ctx context.Context, o Options) (agent.ImagePolicy, error) {
	pol := agent.ImagePolicy{Attached: s.cfg.Cache.AttachedImages}
	if d := s.cfg.Cache.DescribeImages; d != nil && !*d {
		pol.NoDescribe = true
	}
	ref := o.RoleModels[VisionRole]
	if ref == "" {
		ref = s.cfg.Models.Roles[VisionRole]
	}
	if ref == "" || pol.NoDescribe {
		return pol, nil
	}
	mr, err := ResolveModel(s.cfg, ref)
	if err != nil {
		return pol, fmt.Errorf("vision model %s: %w", ref, err)
	}
	p, m, err := s.clientFor(mr)
	if err != nil {
		return pol, fmt.Errorf("vision model %s: %w", ref, err)
	}
	pol.Describer, pol.DescriberModel = p, s.describe(ctx, p, m)
	return pol, nil
}

// JudgeRole is the name under which models.roles and --role-model give the model a standing goal is judged on. Like the
// compactor it is a service role: no agent has it. Without one the session's own model judges.
const JudgeRole = "judge"

// ServiceRole reports whether role names a model that serves the session rather than an agent (the compactor, the judge, the
// lesson memory's embedder and reranker, the fallback and the image describer): the roles --role-model and models.roles name.
func ServiceRole(role string) bool {
	switch role {
	case CompactorRole, JudgeRole, EmbedderRole, RerankerRole, FallbackRole, VisionRole:
		return true
	}
	return false
}

// buildJudge builds the model named for the judge (--role-model judge=M, else models.roles.judge), or nothing when none is named.
func (s *Session) buildJudge(ctx context.Context) error {
	ref := s.opts.RoleModels[JudgeRole]
	if ref == "" {
		ref = s.cfg.Models.Roles[JudgeRole]
	}
	if ref == "" {
		return nil
	}
	mr, err := ResolveModel(s.cfg, ref)
	if err != nil {
		return fmt.Errorf("judge model %s: %w", ref, err)
	}
	p, m, err := s.clientFor(mr)
	if err != nil {
		return fmt.Errorf("judge model %s: %w", ref, err)
	}
	s.judgeP, s.judgeModel, s.judgeRef = p, s.describe(ctx, p, m), mr.String()
	return nil
}

// serviceRoles are the service roles (ServiceRole), sorted.
var serviceRoles = []string{CompactorRole, EmbedderRole, FallbackRole, JudgeRole, RerankerRole, VisionRole}

// checkRoleModels refuses a role model override for a role the session does not have: it would never apply, and the person would
// believe a model was used that never was. (models.roles in the configuration is not checked this way: a file may name roles of
// other programs.)
func checkRoleModels(overrides map[string]string) error {
	var bad []string
	for role := range overrides {
		if !ServiceRole(role) {
			bad = append(bad, strconv.Quote(role))
		}
	}
	if len(bad) == 0 {
		return nil
	}
	sort.Strings(bad)
	return fmt.Errorf("--role-model: no role named %s in this session (its roles: %s)", strings.Join(bad, ", "), strings.Join(serviceRoles, ", "))
}

// DefaultOutagePatience is how long an agent waits out an endpoint that is down or overloaded when nothing says otherwise: an
// agent that gives up after forty seconds loses its turn's work, and the endpoints of a marketplace go down for minutes.
const DefaultOutagePatience = 5 * time.Minute

// outagePatience is Options.OutagePatience as the agents take it: zero stands for the default, negative for none.
func outagePatience(d time.Duration) time.Duration {
	switch {
	case d < 0:
		return 0
	case d == 0:
		return DefaultOutagePatience
	}
	return d
}

// orDefault uses a positive value or the supplied fallback.
func orDefault(v, d int) int {
	if v > 0 {
		return v
	}
	return d
}

// writeGuard routes post-write notifications to the checkpoint store so a rewind
// can tell an agent's last write from a human's later edit.
type writeGuard struct {
	store *checkpoint.Store
	// tree, when set, is told of every write, so that a review can be required of the agent that made it (tree.Tree.NoteWrite).
	tree *tree.Tree
}

// BeforeWrite permits the write; this guard records completed writes rather than authorizing them.
func (writeGuard) BeforeWrite(string, string) error { return nil }

// AfterWrite records a completed write in the checkpoint store (when there is one) and in the agent tree.
func (g writeGuard) AfterWrite(agent, path string) {
	if g.store != nil {
		g.store.After(agent, path)
	}
	if g.tree != nil {
		g.tree.NoteWrite(agent, path)
	}
}

// InterruptNote heads the first message after a turn the person interrupted: the conversation still ends with the work that was cut
// short, and a model reading it tends to carry that on instead of answering what the person says now.
const InterruptNote = "[The person interrupted your previous turn. Answer the message below first; go back to the interrupted work only if it asks you to.]\n\n"

// runTurn gives the session one model turn without starting a GitHub controller.
func (s *Session) runTurn(ctx context.Context, goal string) (*Result, error) {
	return s.runTurnWith(ctx, goal, "", false)
}

// runTurnWith is runTurn, or with onMail a turn on mail instead of the person's goal: a message from outside the session (RunMail)
// that the agent reads as mail, or ("" mail) what already waits in its inbox. The prompt hooks see the person's words only, so a turn
// on mail runs none.
func (s *Session) runTurnWith(ctx context.Context, goal, mail string, onMail bool) (*Result, error) {
	if strings.TrimSpace(goal) != "" {
		s.recent.setTask(goal) // what the command reviewer reads as the task
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("session is closed")
	}
	first := !s.started
	s.started = true
	s.turn++
	turn := s.turn
	after := s.interrupted
	resumed := s.resumedNote
	box := s.box // Close clears it under s.mu
	s.interrupted, s.resumedNote = false, ""
	s.running++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.running--
		s.mu.Unlock()
	}()
	defer s.flushCheckpoints()
	defer func() {
		if errors.Is(ctx.Err(), context.Canceled) {
			s.mu.Lock()
			s.interrupted = true
			s.mu.Unlock()
		}
	}()

	if !onMail {
		var err error
		goal, err = s.promptHook(ctx, first, goal)
		if err != nil {
			return nil, err
		}
	} else if first {
		// a session whose first turn is on mail (one another session started with a message) still starts: SessionStart runs,
		// and what it adds goes with the mail
		if c := s.sessionStartHook(ctx); c != "" && mail != "" {
			mail += "\n\n[context from your hooks]\n" + c
		}
	}
	if after {
		goal = InterruptNote + goal
	}
	if resumed != "" {
		goal = resumed + goal
	}

	if first {
		start := map[string]any{
			"version": Version, "model": s.Model.ID, "provider": s.Provider.Profile().Name, "dialect": s.Provider.Profile().Dialect,
			"root": s.opts.Root, "cwd": s.opts.Cwd, "renderer": kv.RendererVersion,
			"recon_tokens": reconTokens(s.Recon), "shared_hash": s.Shared.Hash().Short(), "git": s.Perm.GitMode(),
		}
		if len(s.opts.Meta) > 0 {
			start["meta"] = s.opts.Meta
		}
		start["models"] = s.modelRecords()
		if info := s.mcpInfo(); info != nil {
			start["mcp"] = info
		}
		if rec := s.trust.record(); rec != nil {
			start["trust"] = rec
		}
		if box != nil {
			start["sandbox"] = box.Spec.String() // a resume runs in one again
			if box.Spec.Network {
				start["sandbox_network"] = true
			}
		}
		if s.opts.Resume != "" {
			start["resumed"] = true
		}
		s.Log.Emit("", events.TypeSessionStart, start)
	}
	s.Ckpt.Begin(fmt.Sprintf("turn %d: %s", turn, oneLine(firstNonEmpty(goal, mail), 60)))

	if mail != "" {
		s.Agent.Send(mail)
	}
	res, err := s.Agent.Run(ctx, goal)
	return s.result(res, err)
}

// MailPrefix starts every message a host delivers from another session (RunMail, Send while a turn runs): the agent reads text
// that starts with it as mail, data from a peer and not the person's words (agent.Send).
const MailPrefix = "[mail from session "

// RunMail runs a turn of the agent the person talks to on a message from another session of the same program: the host frames it
// (it starts with MailPrefix) and the agent reads it as mail, never as the person's instructions. A turn on mail runs no prompt hook.
func (s *Session) RunMail(ctx context.Context, mail string) (*Result, error) {
	if !strings.HasPrefix(mail, MailPrefix) {
		return nil, errors.New("a message from another session starts with " + MailPrefix)
	}
	return s.runTurnWith(ctx, "", mail, true)
}

// PendingMail reports how many messages wait in the inbox of the agent the person talks to: mail that reached it as its run was
// ending, which no run reads until the next one (RunInbox).
func (s *Session) PendingMail() int {
	if a := s.Main(); a != nil {
		return a.PendingInbox()
	}
	return 0
}

// RunInbox runs a turn of the agent the person talks to on what waits in its inbox (PendingMail), as RunMail runs one on a message.
// With nothing waiting it runs nothing.
func (s *Session) RunInbox(ctx context.Context) (*Result, error) {
	if s.PendingMail() == 0 {
		return &Result{SessionID: s.ID, Dir: s.Dir}, nil
	}
	return s.runTurnWith(ctx, "", "", true)
}

// result persists permission decisions, attempts to flush the event log, and assembles the session
// result with the child agents' cost, the service roles' (memory search, lessons, a goal's judge) and what is left unfinished,
// preserving the supplied error: its CostUSD is what Cost says the session spent.
func (s *Session) result(res *agent.Result, err error) (*Result, error) {
	// Flush final turn events before returning so log readers can observe the
	// completed turn without waiting for the background flush interval.
	s.keepPermissions()
	if s.Log != nil {
		_ = s.Log.Flush()
	}
	out := &Result{SessionID: s.ID, Dir: s.Dir}
	if res != nil {
		out.Text, out.Steps, out.Usage, out.CostUSD, out.Stop, out.Compactions = res.Text, res.Steps, res.Usage, res.CostUSD, res.Stop, res.Compactions
	}
	s.mu.Lock()
	service := s.judgeUSD + s.reviewUSD // the memory's embeddings and reranks, lessons, a goal's judge and the command reviewer: the session's spend, and no agent's
	s.mu.Unlock()
	out.CostUSD += s.treeCost() + service
	out.Unfinished = s.unfinished()
	out.ListUSD, out.Plan = s.listCost()
	return out, err
}

// unfinished says how many child agents are still running or queued ("" when none are): Result.Unfinished.
func (s *Session) unfinished() string {
	if s.Tree == nil {
		return ""
	}
	switch n := s.Tree.Running(""); n {
	case 0:
		return ""
	case 1:
		return "1 child agent was still working"
	default:
		return fmt.Sprintf("%d child agents were still working", n)
	}
}

// reconTokens returns the reconnaissance token estimate or zero for absent reconnaissance.
func reconTokens(r *Recon) int {
	if r == nil {
		return 0
	}
	return r.Tokens
}

// oneLine collapses whitespace and clips by bytes before appending an ellipsis; it may split
// UTF-8.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		s = s[:n] + "…"
	}
	return s
}

// Compact folds the agent's thread now, at the user's request,
// with an optional word on what matters most. PreCompact and PostCompact hooks run
// around it (trigger "manual"); a PreCompact hook can refuse.
func (s *Session) Compact(ctx context.Context, focus string) (agent.CompactReport, error) {
	a := s.Agent
	if a == nil {
		return agent.CompactReport{Mode: "none"}, errors.New("nothing to compact yet: send a goal first")
	}
	if s.hookAdapter != nil {
		res := s.hookAdapter.fire(ctx, hooks.Event{Name: hooks.PreCompact, Agent: a.ID(), Extra: map[string]any{"trigger": "manual"}})
		if res.Blocked {
			return agent.CompactReport{Mode: "none"}, fmt.Errorf("blocked by a hook: %s", firstNonEmpty(res.Reason, "no reason given"))
		}
	}
	rep, err := a.CompactNow(ctx, focus)
	if err == nil && s.hookAdapter != nil {
		s.hookAdapter.fire(ctx, hooks.Event{Name: hooks.PostCompact, Agent: a.ID(), Extra: map[string]any{"trigger": "manual"}})
	}
	return rep, err
}

// Resumed reports whether this session continues an earlier one.
func (s *Session) Resumed() bool { return s.opts.Resume != "" }

// Options returns a copy of the options the session was built with (an in-process restart rebuilds a session from them);
// Sink, NewSink and Prompter are cleared in the copy, and its maps and slices are copies that the caller may change. ID, Dir
// and Resume are those the session was opened with: a resumed session has its directory in Dir.
func (s *Session) Options() Options {
	o := s.opts
	s.mu.Lock()
	o.AutoFix, o.AutoMerge = s.deliveryOptions.AutoFix, s.deliveryOptions.AutoMerge
	s.mu.Unlock()
	o.Sink, o.NewSink, o.Prompter = nil, nil, nil
	o.Allow = append([]string(nil), o.Allow...)
	o.ShellEnv = append([]string(nil), o.ShellEnv...)
	o.ShellWrap = append([]string(nil), o.ShellWrap...)
	if s.opts.ShellEnv == nil {
		o.ShellEnv = nil // nil inherits the process's environment; an empty copy would be an empty environment
	}
	if s.opts.ShellWrap == nil || s.opts.Sandbox.Enabled() {
		o.ShellWrap = nil // a sandbox's wrapper belongs to its container: a session rebuilt from these options starts its own
	}
	if o.RoleModels != nil {
		rm := make(map[string]string, len(o.RoleModels))
		for k, v := range o.RoleModels {
			rm[k] = v
		}
		o.RoleModels = rm
	}
	if o.MCPServers != nil {
		servers := make(map[string]json.RawMessage, len(o.MCPServers))
		for name, entry := range o.MCPServers {
			servers[name] = append(json.RawMessage(nil), entry...)
		}
		o.MCPServers = servers
	}
	if o.Meta != nil {
		meta := make(map[string]any, len(o.Meta))
		for k, v := range o.Meta {
			meta[k] = v
		}
		o.Meta = meta
	}
	if o.Agents != nil {
		pol := *o.Agents
		pol.Models = append([]tree.ModelRule(nil), pol.Models...)
		o.Agents = &pol
	}
	return o
}

// Main is the agent a person talks to.
func (s *Session) Main() *agent.Agent { return s.Agent }

// Send steers the running agent with a message at its next turn boundary.
func (s *Session) Send(text string) {
	if s.Agent != nil {
		s.Agent.Send(text)
	}
}

// Budget is the most the session may spend, in US dollars (0: no limit): --budget-usd.
func (s *Session) Budget() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.budget
}

// budgetFrame is the <live budget> block every agent's live view carries while the session has a budget: what share of it is spent,
// in steps of a tenth so the block changes about ten times in a run rather than on every request, and that the run stops when it
// is spent. A limit the model cannot see is one it cannot plan around: without this an agent learns of the budget only when its
// run ends mid-change. "" with no budget, or when what was spent is not a number.
func budgetFrame(budget, spent float64) string {
	if !(budget > 0) || math.IsNaN(spent) || math.IsInf(spent, 0) {
		return ""
	}
	tenths := int(math.Floor(min(max(spent/budget, 0), 1) * 10))
	return fmt.Sprintf("<live budget>\nThe session's budget is $%.2f, shared by every agent; about %d%% of it is spent. The run stops "+
		"when it is spent, so size the remaining work to fit and leave the tree in a state that builds.\n</live>", budget, tenths*10)
}

// overBudget reports whether the session's agents, the children included, have spent its budget.
func (s *Session) overBudget() bool {
	b := s.Budget()
	return b > 0 && !(s.cost() < b)
}

// End reasons the commands give a session (SetEndReason); the default is "other".
const (
	EndCompleted   = "completed"   // a run finished
	EndExit        = "exit"        // the person left a chat
	EndInterrupted = "interrupted" // Ctrl-C, SIGTERM or a hang-up (its terminal went away) ended it
	EndBudget      = "budget"      // the budget was spent
	EndError       = "error"       // the run failed
	EndFork        = "fork"        // a rewind or a fork copied the log up to a point (ForkLog): the copy's run ends there
)

// SetEndReason says why the session is ending, for the SessionEnd hooks (their
// matcher and their "reason" field) and the session.end event. Call it before Close;
// the last call wins, and without one the reason is "other".
func (s *Session) SetEndReason(reason string) {
	s.mu.Lock()
	s.endReason = reason
	s.mu.Unlock()
}

// Close stops agents, background jobs and the log. It is safe to call twice.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	started := s.started
	reason := s.endReason
	if reason == "" {
		reason = "other"
	}
	s.mu.Unlock()
	s.stopSheets()
	if s.Tree != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute+time.Duration(len(s.Tree.Snapshot()))*time.Second)
		if kept := s.Tree.Shutdown(ctx); len(kept) > 0 {
			s.recordKeptTrees(ctx, kept)
		}
		cancel()
	}
	if s.treeStop != nil {
		s.treeStop()
	}
	if s.Agent != nil {
		_ = s.Agent.Close() // waits for a compaction still running, and frees the agent's archive index
	}
	if s.shell != nil {
		s.shell.Shutdown()
	}
	s.git.stop()
	if s.browser != nil {
		s.browser.Close() // the browser, its pages and its profile
	}
	s.stopSandbox()
	if s.Tree != nil && s.ID != "" {
		// Children whose work was merged leave the session's worktree folder empty; one that still holds kept work stays.
		_ = os.Remove(s.treesDir())
	}
	s.closeMCP()
	if started && s.hookAdapter != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		s.hookAdapter.fire(ctx, hooks.Event{Name: hooks.SessionEnd, Agent: RootAgent, Extra: map[string]any{"reason": reason}})
		cancel()
	}
	if s.ckptLog != nil {
		s.ckptLog.close() // the checkpoints' last changes, before the log ends
	}
	if started {
		end := map[string]any{"cost_usd": s.cost(), "reason": reason}
		if list, plan := s.listCost(); plan {
			// What a subscription plan covered, at the API list price; cost_usd stays what was billed.
			end["list_usd"], end["plan"] = list, true
		}
		s.Log.Emit("", events.TypeSessionEnd, end)
	}
	err := s.Log.Close()
	if s.unlock != nil {
		s.unlock()
	}
	return err
}

// cost returns the agents' spending plus the separately tracked goal-judge cost.
func (s *Session) cost() float64 {
	s.mu.Lock()
	judge := s.judgeUSD + s.reviewUSD // what a standing goal's judge and the command reviewer have cost: the session's, not any agent's
	s.mu.Unlock()
	if s.Agent != nil {
		_, c := s.Agent.Usage()
		return c + judge + s.treeCost()
	}
	return judge
}

// listCost is cost's counterpart for the usage a subscription plan covered: its value at the API list price (cost.Model.ListUSD), which
// the interfaces show and no budget counts. plan reports whether the session's model is on a plan or any agent's, compactor's or the
// goal judge's request was accounted on a plan's model: a plan's model whose list price is not known adds nothing to list and is still
// a plan's (a child of a billed session that runs such a model, say).
func (s *Session) listCost() (list float64, plan bool) {
	s.mu.Lock()
	list, plan = s.judgeListUSD, s.judgePlan
	s.mu.Unlock()
	if s.Agent != nil {
		l, p := s.Agent.PlanUsage()
		list, plan = list+l, plan || p
	}
	return list, plan || s.Model.Plan
}

// cacheSettings are the configuration's cache settings with what the session's options say over them: --compact-at over
// compact_at_percent.
func cacheSettings(c config.Cache, o Options) config.Cache {
	if o.CompactAtPercent > 0 {
		c.CompactAtPercent = o.CompactAtPercent
	}
	return c
}

// CheckCompactAt refuses a compaction share that is not one: 0 (the configuration's) or a percentage from 10 to 90, as
// cache.compact_at_percent takes it.
func CheckCompactAt(percent int) error {
	if percent != 0 && (percent < 10 || percent > 90) {
		return fmt.Errorf("--compact-at must be from 10 to 90 (percent of each model's context window), or 0 for the configuration's, got %d", percent)
	}
	return nil
}

// CompactAtPercent is the share of each model's context window, in percent, at which the cache settings c start compaction:
// compact_at_percent, else 25. It is 0 when token limits set without compact_at_percent apply to every model instead (plannerFor).
func CompactAtPercent(c config.Cache) int {
	p := plannerFor(c)
	if p.CompactAt < 0 {
		return 0
	}
	return int(math.Round(p.CompactAt * 100))
}

// plannerFor is the compaction planner that the cache settings ask for. Compaction starts at a share of each model's window
// (compact_at_percent, 25 by default); token limits set without it keep applying to every model, as they did before the share
// existed, and apply to a model whose window is not known in any case. A soft limit that is set above the default hard one
// would never be reached, the hard limit forcing the compaction first, so the hard limit follows it up unless it was set too.
func plannerFor(c config.Cache) kv.Planner {
	p := kv.DefaultPlanner()
	if c.ThreadSoftLimitTokens > 0 {
		p.SoftThreadTokens = c.ThreadSoftLimitTokens
	}
	if c.CompactThresholdTokens > 0 {
		p.HardThreadTokens = c.CompactThresholdTokens
	} else if p.SoftThreadTokens > p.HardThreadTokens {
		p.HardThreadTokens = p.SoftThreadTokens
	}
	switch {
	case c.CompactAtPercent > 0:
		p.CompactAt = float64(c.CompactAtPercent) / 100
		p.MaxSoftTokens = -1 // a share the person chose holds on every window
	case c.ThreadSoftLimitTokens > 0 || c.CompactThresholdTokens > 0:
		p.CompactAt = -1
	}
	return p
}

// testCommand is the project's test command as the survey found it ("" when it found none): what an answer that follows an edit and no test run is
// sent back to run.
func (s *Session) testCommand() string {
	if s.Recon == nil {
		return ""
	}
	for _, c := range s.Recon.Commands {
		if strings.Contains(c, "test") {
			return c
		}
	}
	return ""
}

// maxTokensCeiling is the output limit an agent's requests are raised to once one of its responses was cut off at
// defaultMaxTokens (agent.Config.MaxTokensCeiling): the model's reported maximum, up to 64000 tokens and a quarter of its known
// window, so that the prompt and the limit still fit in it. A model whose maximum or window nothing reports is never raised:
// an endpoint can refuse a limit past what it serves.
func maxTokensCeiling(m cost.Model) int {
	if m.MaxOutput <= 0 || m.WindowGuessed || m.ContextTokens <= 0 {
		return 0
	}
	return min(m.MaxOutput, maxTokensCeilingCap, m.ContextTokens/4)
}

// maxTokensCeilingCap bounds maxTokensCeiling: past it one response takes many minutes on a slow endpoint, and a model that
// reasons that long without acting is better told to take a step (the agent's cut-off nudge).
const maxTokensCeilingCap = 64000

// defaultMaxTokens is the output limit of a request that names none: 16000, or the model's maximum if smaller. A model with a
// known window of 128k tokens or more gets 32000: a reasoning model can think for more than 16000 tokens before it writes a
// large file, and a response cut off at the limit with only reasoning in it is thrown away whole. A smaller or unknown window
// keeps 16000, so that the prompt and the limit still fit in it.
// A model whose maximum nothing reports (a catalogue entry with no max_completion_tokens) gets the limit itself.
func defaultMaxTokens(m cost.Model) int {
	limit := 16000
	if !m.WindowGuessed && m.ContextTokens >= 128_000 {
		limit = 32000
	}
	if m.MaxOutput <= 0 {
		return limit
	}
	return min(m.MaxOutput, limit)
}
