// Package agent runs one model-driven agent: render its layered prompt, call
// the provider, execute the tools it asks for, and keep its context healthy.
//
// The loop is deliberately boring. Everything interesting about cost lives in
// the layers it renders (package kv) and in the decisions it takes at turn
// boundaries: commit a ready compaction patch, start a new one, pick up a
// shared-layer epoch. Between boundaries a thread is strictly append-only,
// which is what keeps the provider's prefix cache hot.
package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// Priority orders requests when the governor must choose: lower runs first.
const (
	PrioInteractive = 0 // a human is waiting
	PrioWorker      = 1
	PrioBackground  = 2 // compactors, curators, keep-alives
)

// Release reports a request's outcome back to the limiter.
type Release func(u *core.Usage, err error)

// Limiter gates outbound requests (rate limits, concurrency, priorities).
type Limiter interface {
	Acquire(ctx context.Context, prio int) (Release, error)
}

// KeyedLimiter is a Limiter that keeps what each endpoint answers apart: key names the model and its endpoint
// (LimiterKey), so a model that is throttled waits on its own while requests to other models go on. The agent uses
// AcquireFor when its Limiter has it.
type KeyedLimiter interface {
	Limiter
	AcquireFor(ctx context.Context, key string, prio int) (Release, error)
}

// LimiterKey is the KeyedLimiter key of a request for model on prov: the endpoint's profile name and the model.
func LimiterKey(prov provider.Provider, model string) string {
	if prov == nil {
		return model
	}
	return prov.Profile().Name + "/" + model
}

// NopLimiter admits everything.
type NopLimiter struct{}

// Acquire implements Limiter.
func (NopLimiter) Acquire(context.Context, int) (Release, error) {
	return func(*core.Usage, error) {}, nil
}

// HotSource renders the always-fresh tail for an agent: its plan and its open
// child agents. It is called once per request in kv.HotInline mode and once
// per user turn otherwise, and must be cheap. Where the text lands (after the
// last cache marker, as a persisted notice, or as a turn-scoped system message)
// is decided per route, see kv.ResolveHot.
type HotSource func(agent string) []core.Block

// Sink receives live progress for UIs. All methods must be safe for concurrent
// use and must not block.
type Sink interface {
	Text(agent, delta string)
	Thinking(agent, delta string)
	ToolStart(agent string, call core.Block)
	ToolEnd(agent string, call core.Block, res *tools.Result, took time.Duration)
	Response(agent string, r *provider.Response, hitRatio float64)
	Notice(agent, level, msg string)
}

// SpendSink is a Sink that is told when a side request (a compaction) changed what the agent has spent, so that what watches a
// budget across agents sees it before the agent's next request rather than at the end of its turn.
type SpendSink interface {
	Spent(agent string)
}

// A Resetter is a Sink that can take back what it showed of a response that is being retried. When a request fails part-way
// through a stream and is sent again, the text of the failed attempt has already been given to the sink; a sink that can do
// something about it (end the line, drop the partial text, mark the start of the new attempt) implements this, and is called
// when the new attempt begins. One that does not gets the new attempt's text after the old one's, as it always has.
type Resetter interface {
	Reset(agent string)
}

// NopSink ignores everything.
type NopSink struct{}

// Text discards streamed model text when no output sink is needed.
func (NopSink) Text(string, string) {}

// Thinking discards streamed reasoning when no output sink is needed.
func (NopSink) Thinking(string, string) {}

// ToolStart discards tool-start notifications without affecting execution.
func (NopSink) ToolStart(string, core.Block) {}

// ToolEnd discards tool results and timing notifications without affecting execution.
func (NopSink) ToolEnd(string, core.Block, *tools.Result, time.Duration) {}

// Response discards response-completion and cache-hit notifications.
func (NopSink) Response(string, *provider.Response, float64) {}

// Notice discards diagnostics when no output sink is needed.
func (NopSink) Notice(string, string, string) {}

// ErrStepLimit means the current run exhausted its configured model-step allowance.
var ErrStepLimit = errors.New("step limit")

// Config assembles an agent. Fields marked shared point at session-wide
// services; the rest are per agent.
type Config struct {
	// SnapshotEachStep saves resumable context before each model request, after
	// all results from the preceding tool batch have been appended. This also
	// protects the first run of a session that has never returned an answer.
	SnapshotEachStep bool
	// Barrier, when set, is held shared from the start of each tool batch until
	// its results are in the thread, and the agent keeps an in-memory recoverable
	// snapshot taken at that point (Recoverable). A savepoint that holds it
	// exclusively therefore sees the work tree and every agent's recoverable
	// snapshot at one consistent moment: no tool is half way.
	Barrier Barrier
	ID      string
	Role    string
	Model   cost.Model

	Provider provider.Provider
	// Compactor, when set, writes the compaction patches in place of Provider (a cheaper model
	// for the summaries). It pays full price for the thread it reads, since it shares no cache with
	// the agent, so it is used only while the thread fits CompactorModel's window; past that the
	// agent's own model compacts.
	Compactor      provider.Provider
	CompactorModel cost.Model
	// CompactorHealth, shared by every agent of the session, records how the compactor's patches fared; while most of its
	// recent ones failed, each agent compacts on its own model (CompactorHealth). Nil trusts the compactor always.
	CompactorHealth *CompactorHealth
	Tools           *tools.Registry
	// ToolSpecs is the frozen, sorted tool list every agent in the session sends.
	ToolSpecs []core.ToolSpec
	// HeldGroup names the on-demand tool group that holds a tool not in the list, or "" when the tool belongs to no held group
	// or none is set. A tool the model names that the session holds aside (research is held by the deep group) is answered with the
	// load that brings it in, so the refusal costs the model no step.
	HeldGroup func(tool string) string

	// Layers. Const/Shared/Role are shared values; Notes and Spine start empty.
	Const  *kv.Layer
	Shared *kv.Layer
	RoleL  *kv.Layer
	Notes  *kv.Layer

	Params core.Params
	// MaxTokensCeiling is the most output a request may ask for once a response has been cut off at Params.MaxTokens: the
	// agent's later requests ask for it instead (a reasoning model that needed more than the limit on one hard step needs it on
	// the next). 0, or no more than Params.MaxTokens, never raises the limit.
	MaxTokensCeiling int
	// Effort is an optional session-wide preference read once per request.
	Effort *provider.EffortSetting
	Hot    HotSource
	// VerifyHint is the project's test command ("go test ./...", from the survey): with it, an answer given after code was changed and before any
	// test ran is sent back once to run it. Empty: no such check.
	VerifyHint string
	// PlanOpen counts unfinished steps for the bounded completion check (nil: no plan tool).
	PlanOpen func(agent string) int
	// GoalContinues reports whether the host handles incomplete turns through a standing goal.
	GoalContinues func(agent string) bool
	// DoneSteps are the steps of the agent's plan that are done (nil: there is no plan tool); a step that becomes done in a tool
	// batch, its work checked, can label an otherwise due compaction (stepfold.go).
	DoneSteps func(agent string) []string
	// BeforeAnswer, when set, is asked before a run ends with an answer; a non-empty note sends the agent back to work with it
	// (a bounded number of times in a run). The agent tree uses it for children still working or reports not yet read.
	BeforeAnswer func(agent string) string
	// ExtendSteps makes MaxSteps the length of a window of a run instead of its ceiling: a window in which the agent made
	// progress (new edits) is followed by another, and one without by a few steps to wrap up, after which the run ends with
	// ErrStepLimit (see steps.go). Off, the run ends after MaxSteps requests, which is what a rollout with a step budget needs.
	ExtendSteps bool
	// WrapUp is the last sentence of the note that tells an agent its run is about to end at the step limit: what to do
	// with the steps that are left. Empty is "give your answer: what is done, what is left, and how to continue".
	WrapUp string
	// HotMode requests a hot-tail mechanism. The zero value (kv.HotInline) lets
	// the harness choose for the route: persist-on-change on models that enforce
	// preserved thinking, turn-scoped where the provider supports it, inline
	// otherwise (kv.ResolveHot).
	HotMode kv.HotMode
	// HotMinRequests is the fewest requests between two persisted hot notices
	// (kv.HotPersist only; default 3). A view that changes on almost every step (a busy
	// tree of child agents, the free request slots) would otherwise add a notice each
	// time; each notice stays in the thread until compaction folds it.
	HotMinRequests int
	// HotKey maps the hot blocks to the string whose change makes a new persisted
	// notice necessary. The default hashes the text.
	HotKey func([]core.Block) string

	// Session services (shared).
	Events  events.Emitter
	Blobs   events.Blobs
	Archive *kv.Archive
	Files   *tools.FileState
	Guard   tools.Guard
	Snap    tools.Snapshotter
	Handles *tools.Handles
	Perm    perm.Requester
	Limiter Limiter
	Sink    Sink
	// Images says how many images a request carries and who describes the ones it does not (images.go).
	Images ImagePolicy
	// Hooks runs user-configured commands around tool calls and before the agent
	// stops (nil: none).
	Hooks Hooks

	Workdir string
	Root    string
	// Tmp is the session's scratch directory, the $TMPDIR its commands get; the file tools expand a leading $TMPDIR to it.
	Tmp    string
	Limits tools.Limits

	// Cache engine tuning.
	Planner     kv.Planner
	ApplyPolicy kv.ApplyPolicy
	KVPolicy    kv.Policy
	// SessionID and AffinityShards shape the provider routing key.
	SessionID      string
	AffinityShards int
	// CaptureTokens asks the endpoint for token ids and logprobs on every call
	// (RL rollouts against a self-hosted policy). Ignored by endpoints that
	// cannot provide them.
	CaptureTokens bool
	// TrainingLogs keeps what a trajectory export reads: each request's prompt manifest blobs, each response's completion
	// blob, the stable layer texts, and every snapshot. Off (the default), the manifest is still logged (its hashes) but its
	// blobs are not stored, and a new snapshot replaces the agent's previous one in the blob store, unless savepoints keep
	// recoverable snapshots (Barrier).
	TrainingLogs bool
	// NoCompaction disables automatic compaction.
	NoCompaction bool
	// BlockingCompaction finishes automatic model compaction before this agent's
	// next request. Other agents remain independent. False keeps background overlap.
	BlockingCompaction bool

	Est core.Estimator
	Now func() time.Time

	MaxSteps  int     // per Run, or per window of a Run with ExtendSteps; default 200
	BudgetUSD float64 // 0: unlimited
	// OverBudget reports that the session's money is spent, by all of its agents together: this one then ends its run as it does at its
	// own budget. Nil: only BudgetUSD counts.
	OverBudget func() bool
	// SharedBudget reports the session's budget and what all of its agents have spent, for the meter (meter.go). Nil, or a zero
	// limit: the meter shows this agent's own BudgetUSD and spending.
	SharedBudget func() (limit, spent float64)
	Priority     int

	// OutagePatience is how long the agent keeps repeating a request that fails because the endpoint is down or overloaded
	// (an HTTP status of 500 or more, or 429; provider.OutageAnswered), counted from the request's first failure. Every
	// failure gets six attempts; this is what lets such a failure get more. The endpoint answered, so it is there and the
	// request is not wrong: waiting is what a person would do, and an agent that gives up after forty seconds takes its work
	// with it. Zero (the default) is the six attempts only. A failure with no status (nothing answered: a refused or reset
	// connection, no response in time; provider.OutageUnanswered) gets it only with WaitUnreachable or once the endpoint has
	// answered the agent (it exists: Agent.reached), so a misspelt URL fails as fast as ever.
	OutagePatience time.Duration
	// WaitUnreachable makes a failure in which nothing answered an outage too, waited out under OutagePatience: for an
	// endpoint known to exist, such as the gateway a rollout runner has been using, whose outages are timeouts and refused
	// connections as often as 502s. It also keeps repeating a request the endpoint swallowed twice (provider.MaxSilentAttempts)
	// for as long as the patience lasts.
	WaitUnreachable bool

	// MaxToolCallsPerTurn is how many of the tool calls in one model turn are run
	// (default DefaultMaxToolCalls). The rest are answered with an error that tells
	// the model to issue fewer, so every call has its result and the thread stays valid
	// but one turn cannot fan out into hundreds of executions. Negative: no cap.
	MaxToolCallsPerTurn int
	// MaxTurnResultChars is how much result text one turn's tool calls may put into
	// the next request (default DefaultMaxTurnResultChars). Results are kept whole, in
	// call order, while they fit; the rest are cut to a short excerpt (a few hundred to
	// 1,500 characters, so nothing vanishes and the total stays within about 1.5 times
	// this), and the full text is stored behind a recall handle named in the result.
	// Negative: no cap.
	MaxTurnResultChars int

	// ToolTimeout bounds one tool call (default DefaultToolTimeout). Its context ends
	// when the time is up; a tool that honours it returns, and the model is told the call
	// ran too long. It is a backstop for a tool that would otherwise hold the agent for
	// ever (a third-party server, a hung mount), well above what the built-in tools
	// allow themselves (the shell tool at most 10 minutes, the agent tool's wait the same).
	// Negative: no deadline.
	ToolTimeout time.Duration
}

// The per-turn tool budgets (S24) unless the Config says otherwise. The call cap is
// generous on purpose: an agent that starts and briefs a child for each of 50 parts of
// a job asks for about a hundred calls in one turn, and refusing those would break the
// fan-out the agent tree exists for. What it stops is a runaway turn of hundreds of executions.
// Bytes are what fill the context, so the result budget is the tighter one: 120,000
// characters is about 30,000 tokens, half of what one turn may add before the planner's
// hard limit.
const (
	DefaultMaxToolCalls       = 128
	DefaultMaxTurnResultChars = 120_000
	// DefaultToolTimeout is the longest one tool call may take (Config.ToolTimeout).
	DefaultToolTimeout = 30 * time.Minute
)

// ErrClosed is returned by Run after Close.
var ErrClosed = errors.New("agent closed")

// CloseGrace bounds how long Close waits for a compaction job that ignores its
// cancelled context (a provider that does not honour it). Tests shrink it.
var CloseGrace = 5 * time.Second

// Result summarises one Run.
type Result struct {
	Text        string
	Steps       int
	Usage       core.Usage
	CostUSD     float64
	Stop        core.StopReason
	Compactions int
	// ListUSD is the API list-price value of the usage a subscription plan covered (Agent.ListUSD); CostUSD does not include it.
	ListUSD float64
}

// Budget is the agent's dollar budget (0: none), and SetBudget changes it for the runs that follow: the chat's /budget. A value that is
// not a number, or negative, is refused for the reason New refuses it.
func (a *Agent) Budget() float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.BudgetUSD
}

// SetBudget sets the budget; 0 removes it.
func (a *Agent) SetBudget(usd float64) error {
	if math.IsNaN(usd) || math.IsInf(usd, 0) || usd < 0 {
		return fmt.Errorf("the budget must be zero (none) or a positive amount, got %v", usd)
	}
	a.mu.Lock()
	a.cfg.BudgetUSD = usd
	a.mu.Unlock()
	return nil
}

// spentOut reports whether the agent's budget, or the one it shares with the session's other agents, is spent.
func (a *Agent) spentOut() bool {
	if b := a.Budget(); b > 0 {
		// Written so that a cost that is not a number stops the run instead of slipping under the limit (a comparison with NaN is false
		// either way).
		if _, c := a.Usage(); !(c < b) {
			return true
		}
	}
	return a.cfg.OverBudget != nil && a.cfg.OverBudget()
}

// ErrBudget is returned when an agent exhausts its dollar budget.
var ErrBudget = errors.New("agent budget exhausted")

// ErrOutputLimit is returned when the model's responses were cut off by the output limit (max_tokens) more than
// maxCutoffRounds times in a row, each time with no tool call: nothing it wrote was an answer, and the run says so instead of
// handing on the last cut-off text as if it were one.
var ErrOutputLimit = errors.New("the response was cut off by the output limit")

// Agent is one agent. Run is not reentrant; Send may be called from anywhere.
type Agent struct {
	cfg Config
	est core.Estimator
	// reached is set once the agent's endpoint has answered it. From then on the endpoint is known to exist, and a failure in which
	// nothing answered (a dropped connection, a gateway that timed out) is an outage waited out under OutagePatience, as with
	// WaitUnreachable: a flaky gateway that drops connections for a minute must not cost an agent its work. Before any answer a
	// misspelt URL still fails fast.
	reached atomic.Bool
	// raisedMaxTokens is the output limit the agent's own requests ask for after a response was cut off (raiseOutputLimit); 0
	// keeps Params.MaxTokens.
	raisedMaxTokens atomic.Int64

	mu     sync.Mutex
	stack  kv.Stack
	thread *kv.Thread
	guard  kv.Guard
	epoch  uint64 // rebase counter fed to the guard (thread epoch is added to it)
	inbox  []inboxMsg
	reqN   int
	forkN  int
	forked bool // the conversation came from another agent's (Fork)
	// pendingRequests distinguishes unaccounted responses from counters already
	// reserved when a concurrent snapshot captures an in-flight request.
	pendingRequests map[string]bool
	// man is the manifest state the next main request's prompt is delta-encoded
	// against (see core.BuildManifest).
	man     core.ManifestState
	usage   core.Usage
	costUSD float64
	// listUSD is the API list-price value of usage a subscription plan covered (cost.Model.Plan): shown, never budgeted. planUsed says
	// such usage was accounted at all: a plan's model whose list price is not known adds nothing to listUSD and is still a plan's.
	listUSD  float64
	planUsed bool

	// Cache state (see warm.go).
	lastStart         time.Time
	mainReqs          int     // completed main-thread requests
	promptTokens      int     // the input of the latest answered main request: how full the context is
	reportsCache      bool    // the provider has reported cache reads or writes at least once
	lastMiss          bool    // the previous request read far less than the guard expected
	lastReadRatio     float64 // cache reads as a share of the previous request's input; -1 when the usage was unavailable or estimated
	lastEstAll        int     // estimated and reported size of the previous main prompt,
	lastTotalIn       int     // for scaling the guard's estimates to provider tokens
	lastReqEpoch      uint64
	lastReqLen        int    // thread length at the previous main request
	renderEffort      string // effort of the previous rendered request, including failed attempts
	hasRenderedEffort bool
	rollRef           core.BlockRef
	rollEpoch         uint64
	rollValid         bool
	anomStreak        int
	// truncBytes, truncIn and truncated: the last prompt's size in bytes and in the tokens the server reported, and whether a server that cuts
	// the prompt off has been noticed (noteTruncation); truncWindow and truncPrior: the window that was guessed then and the one it replaced;
	// truncWithdrawn: a later prompt was read whole past that window, so the guess was wrong and is not made again.
	truncBytes, truncIn     int
	truncPeak               int // largest prompt the server has reported reading, including before compaction
	truncated               bool
	truncWindow, truncPrior int
	truncWithdrawn          bool
	rep                     repeatGuard       // the run's failed calls (see repeat.go); used by run only
	loops                   answerRepeatGuard // the run's repeated answers (see repeats.go); used by run only
	tests                   testGuard         // a failing test run followed by edits to tests only (see testguard.go); used by run only
	steps                   stepFolds         // plan steps done in this agent's runs, folded once checked (see stepfold.go); under mu
	win                     stepWindow        // the run's step windows (see steps.go); used by run only
	runStart                time.Time         // when the current Run began, for the meter's elapsed time; set by run only

	// Hot tail persistence (kv.HotPersist).
	deferredHot []core.Block // run loop only: turn-scoped view awaiting a compaction receipt
	hotFP       string       // fingerprint of the newest persisted notice ("" when none)
	hotAge      int          // main requests since it was written
	// enforcing is set once the route has rejected a replayed thinking block: it
	// binds signatures whatever the model table says, so the hot view must stop
	// rewriting earlier bytes (see caps).
	enforcing atomic.Bool

	stepInRun   int
	stepEnd     int  // the step at which the current window of the run ends
	stepFinal   bool // the run ends at stepEnd: no window can follow (stepsLeftLocked)
	lastMaskReq int
	lastSnap    core.Hash     // the blob of the newest snapshot written
	lastSnapAt  time.Time     // when it was written or restored (midTurnSnapshotDue)
	recoverable *Snapshot     // the newest snapshot taken at a tool-batch boundary (Config.Barrier)
	pending     *pendingBatch // a batch that cannot write, running (Config.Barrier; see Recoverable)

	comp compactionState
	imgs imageState // images attached, described and retired (images.go)

	// life is the agent's lifetime: compaction jobs run on it, and Close ends it.
	// jobs counts the jobs in flight so that Close (and the tree's Shutdown) can wait
	// for them instead of leaving them to write into a closed log.
	life       context.Context
	lifeCancel context.CancelFunc
	jobs       sync.WaitGroup
	closed     bool
}

// inboxMsg is one queued message. Steering typed by a human is preserved through
// compaction as an instruction; mail from other agents is data and is not. person
// marks what the person typed (Steer), as opposed to a harness note that is kept
// like steering (Send without the mail prefix).
type inboxMsg struct {
	text   string
	steer  bool
	person bool
	still  func() bool // SendIf: whether the message still holds when it is taken; nil for one that always does
}

// New builds an agent with an empty thread.
func New(cfg Config) (*Agent, error) {
	if cfg.Provider == nil || cfg.Tools == nil {
		return nil, errors.New("agent: provider and tools are required")
	}
	if b := cfg.BudgetUSD; math.IsNaN(b) || math.IsInf(b, 0) || b < 0 {
		// A budget that cannot be compared (NaN) or that reads as "none" (negative) would
		// switch the breaker off without a word.
		return nil, fmt.Errorf("agent: the budget must be zero (none) or a positive amount, got %v", b)
	}
	if cfg.Est == nil {
		cfg.Est = core.NewBytesEstimator()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Events == nil {
		cfg.Events = events.Discard{}
	}
	if cfg.Limiter == nil {
		cfg.Limiter = NopLimiter{}
	}
	if cfg.Sink == nil {
		cfg.Sink = NopSink{}
	}
	if cfg.Perm == nil {
		cfg.Perm = perm.DenyAll{} // fail closed: see perm.DenyAll
	}
	if cfg.Guard == nil {
		cfg.Guard = tools.NoGuard{}
	}
	if cfg.Files == nil {
		cfg.Files = tools.NewFileState()
	}
	if cfg.Handles == nil {
		cfg.Handles = tools.NewHandles()
	}
	if cfg.Archive == nil {
		if cfg.Blobs == nil {
			cfg.Blobs = events.NewMemBlobs()
		}
		cfg.Archive = kv.NewArchive(cfg.Blobs)
	}
	if cfg.Blobs == nil {
		cfg.Blobs = events.NewMemBlobs()
	}
	if cfg.MaxSteps == 0 {
		cfg.MaxSteps = 200
	}
	if cfg.Limits == (tools.Limits{}) {
		cfg.Limits = tools.DefaultLimits()
	}
	cfg.ApplyPolicy = cfg.ApplyPolicy.WithDefaults()
	if cfg.KVPolicy == (kv.Policy{}) {
		cfg.KVPolicy = kv.DefaultPolicy()
	}
	if cfg.AffinityShards == 0 {
		cfg.AffinityShards = 1
	}
	if cfg.Params.MaxTokens == 0 {
		cfg.Params.MaxTokens = 8192
	}
	if cfg.HotMinRequests == 0 {
		cfg.HotMinRequests = 3
	}
	if cfg.HotKey == nil {
		cfg.HotKey = defaultHotKey
	}
	if cfg.MaxToolCallsPerTurn == 0 {
		cfg.MaxToolCallsPerTurn = DefaultMaxToolCalls
	}
	if cfg.MaxTurnResultChars == 0 {
		cfg.MaxTurnResultChars = DefaultMaxTurnResultChars
	}
	if cfg.ToolTimeout == 0 {
		cfg.ToolTimeout = DefaultToolTimeout
	}
	th := kv.NewThread()
	th.SetClock(cfg.Now)
	a := &Agent{cfg: cfg, est: cfg.Est, thread: th, lastMaskReq: -1 << 20, stepEnd: cfg.MaxSteps, stepFinal: !cfg.ExtendSteps}
	a.life, a.lifeCancel = context.WithCancel(context.Background())
	a.stack = kv.Stack{
		Agent: cfg.ID, Role: cfg.Role, Model: cfg.Model.ID,
		Tools: cfg.ToolSpecs,
		Const: cfg.Const, Shared: cfg.Shared, RoleL: cfg.RoleL, Notes: cfg.Notes,
	}
	return a, nil
}

// ID returns the agent id.
func (a *Agent) ID() string { return a.cfg.ID }

// ModelID returns the immutable model identifier requested by this agent.
func (a *Agent) ModelID() string { return a.cfg.Model.ID }

// mailPrefix starts every message delivered from another agent or session
// (session.MailPrefix). Anything else sent to an agent comes from the human
// driving it.
const mailPrefix = "[mail"

// Send queues text for the next turn boundary: steering from a human, a
// delivered mailbox message, a harness notice. It never blocks the loop. Text
// that carries the "[mail" prefix is mail from another agent (data, not
// instructions); anything else is human steering and survives compaction
// verbatim in the instructions notes. Use Steer to say so explicitly.
func (a *Agent) Send(text string) {
	a.enqueue(inboxMsg{text: text, steer: !strings.HasPrefix(text, mailPrefix)})
}

// SendIf is Send for a message that may stop being true before the agent reads it: still is asked when the message is taken
// for the next turn or tool results, and a message it says no longer holds is dropped unread: a notice that a child's report
// waits unread is dropped when the agent has read it meanwhile. still is called without the agent's lock held, so it may read
// anything but the agent itself.
func (a *Agent) SendIf(text string, still func() bool) {
	a.enqueue(inboxMsg{text: text, steer: !strings.HasPrefix(text, mailPrefix), still: still})
}

// Steer queues human steering: text typed by the person driving this agent. It
// rides with the next tool results (or as its own turn) behind kv.PersonFrame,
// which tells the model whose words they are and that they come first, and, unlike
// mail, is copied into the instructions notes when its turn is compacted.
func (a *Agent) Steer(text string) { a.enqueue(inboxMsg{text: text, steer: true, person: true}) }

// enqueue appends an inbox message under the agent lock.
func (a *Agent) enqueue(m inboxMsg) {
	a.mu.Lock()
	a.inbox = append(a.inbox, m)
	a.mu.Unlock()
}

// Usage returns cumulative usage and cost.
func (a *Agent) Usage() (core.Usage, float64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.usage, a.costUSD
}

// PromptTokens is the input of the agent's latest answered main request, cached or not: the size of its context now, as the provider
// counted it. Zero before the first answer.
func (a *Agent) PromptTokens() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.promptTokens
}

// ListUSD returns the cumulative API list-price value of the agent's usage that a subscription plan covered (its model's and its
// compactor's, when they are on a plan; see cost.Model.Plan). It is what the interfaces show for that usage; budgets read Usage's
// cost, which does not include it.
func (a *Agent) ListUSD() float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.listUSD
}

// PlanUsage returns ListUSD and whether any of the agent's requests, main or side, was accounted on a subscription plan's model: used
// is true for a plan's model whose list price is not known, whose list value is then zero.
func (a *Agent) PlanUsage() (list float64, used bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.listUSD, a.planUsed
}

// Thread exposes the live thread (read-only use: snapshots).
func (a *Agent) Thread() *kv.Thread { return a.thread }

// Stack returns a consistent snapshot of the prompt state.
func (a *Agent) Stack() kv.Stack {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.stack
	s.Thread = a.thread.Snapshot()
	return s
}

// applyPolicy is the configured apply policy with the provider's capabilities.
func (a *Agent) applyPolicy() kv.ApplyPolicy {
	pol := a.cfg.ApplyPolicy
	pol.Caps = a.caps(a.cfg.Provider.Profile())
	if pol.KeepTarget == 0 {
		// Half of the soft limit for this model: a compaction leaves the working material of the task in view, and the thread
		// has room to grow before the next one.
		window := a.cfg.Model.ContextTokens
		if a.cfg.Model.WindowGuessed {
			window = 0 // a placeholder sizes nothing: the token limits apply (kv.State.WindowGuessed)
		}
		pol.KeepTarget = a.cfg.Planner.LimitsFor(window).Soft / 2
	}
	return pol
}

// caps derives the renderer's view of the route: the provider's profile plus
// the hot-tail mechanism this model needs.
func (a *Agent) caps(prof provider.Profile) kv.Caps {
	c := prof.KVCaps()
	// A route that has once rejected a replayed thinking block (a gateway, an
	// unflagged model) binds signatures like a preserved-thinking model does, so
	// it is treated as one from then on rather than rejected on every request.
	c.HotMode = kv.ResolveHot(a.cfg.HotMode, c, a.cfg.Model.PreservedThinking || a.enforcing.Load())
	return c
}

// stripTurn removes thinking from a turn when the policy says a rebase voids it.
func (a *Agent) stripTurn(t core.Turn) core.Turn {
	if !a.cfg.ApplyPolicy.StripThinking {
		return t
	}
	out, _ := kv.StripThinkingTurn(t)
	return out
}

// SyncShared installs new shared or role layers at a turn boundary. It is a
// declared rebase: everything after the shared layers is re-prefilled once, and
// thinking blocks bound to the old prefix are voided, so they are stripped from
// the thread in the same critical section that swaps the layers. A request that
// snapshots the stack therefore sees either the old layers with the old thinking
// or the new layers without it, never a mix; a response that was already in
// flight is stripped when it is appended (see pushResponse).
func (a *Agent) SyncShared(shared, role *kv.Layer, reason string) {
	a.mu.Lock()
	changed := false
	if shared != nil && shared.Hash() != a.stack.Shared.Hash() {
		a.stack.Shared, changed = shared, true
	}
	if role != nil && role.Hash() != a.stack.RoleL.Hash() {
		a.stack.RoleL, changed = role, true
	}
	stripped := false
	if changed {
		a.epoch++
		if a.cfg.Provider.Profile().ReplayThinking && a.cfg.ApplyPolicy.StripThinking {
			stripped = a.thread.Rewrite(func(t core.Turn) (core.Turn, bool) { return kv.StripThinkingTurn(t) })
		}
	}
	sharedHash, roleHash := a.stack.Shared.Hash().Short(), a.stack.RoleL.Hash().Short()
	a.mu.Unlock()
	if changed {
		a.emit(events.TypeLayerCommit, map[string]any{
			"scope": "shared-sync", "reason": reason, "shared": sharedHash, "role": roleHash, "thinking_stripped": stripped,
		})
	}
}

// SyncTools installs a new tool list at a turn boundary. It is a declared rebase
// like SyncShared: the tools layer sits in front of every block of the prompt,
// so a changed list re-prices the whole prefix for the agent's next request and
// the epoch bump legitimises the shorter prefix the cache guard sees. The list
// is the same for every agent of the session, before and after a load: a group
// loads for all of them at once (the session calls this on each agent).
func (a *Agent) SyncTools(specs []core.ToolSpec, reason string) {
	a.mu.Lock()
	a.stack.Tools = specs
	a.epoch++
	a.mu.Unlock()
	a.emit(events.TypeLayerCommit, map[string]any{
		"scope": "tools-sync", "reason": reason, "tools": len(specs),
	})
}

// push appends a turn to the thread and records it in the archive and log.
func (a *Agent) push(t core.Turn) core.Turn {
	t = a.thread.Append(t)
	_ = a.cfg.Archive.Put(a.cfg.ID, t)
	a.emit(events.TypeTurnAppend, t)
	a.noteImages(t)
	return t
}

// pushResponse appends the model's turn. epoch is the rebase counter the request
// was rendered at: if a declared rebase (a shared-layer epoch on another
// goroutine) landed while the request was in flight, the response's thinking is
// bound to a prefix that no longer exists and is stripped before it enters the
// thread. The check and the append share a.mu with SyncShared, so the turn is
// either stripped here or by that strip, never left stale.
func (a *Agent) pushResponse(resp *provider.Response, epoch uint64) core.Turn {
	t := withUsage(resp)
	a.mu.Lock()
	if a.epoch+a.thread.Snapshot().Epoch != epoch {
		t = a.stripTurn(t)
	}
	t = a.thread.Append(t)
	a.mu.Unlock()
	_ = a.cfg.Archive.Put(a.cfg.ID, t)
	a.emit(events.TypeTurnAppend, t)
	return t
}

// emit writes an agent event and reports logging failures to the sink as warnings.
func (a *Agent) emit(typ string, data any) {
	if _, err := a.cfg.Events.Emit(a.cfg.ID, typ, data); err != nil {
		a.cfg.Sink.Notice(a.cfg.ID, "warn", fmt.Sprintf("event log write failed: %v", err))
	}
}

// Run feeds input, which a person typed, to the agent and loops until it produces a
// final answer with no tool calls, is cancelled, or hits a limit. Compaction pins the
// input into the agent's notes as the user's own words.
func (a *Agent) Run(ctx context.Context, input string) (*Result, error) {
	var blocks []core.Block
	if input != "" {
		text, imgs := a.attachImages(input)
		blocks = append([]core.Block{core.Text(text)}, imgs...)
	}
	return a.run(ctx, core.OriginUser, blocks)
}

// RunTask is Run for work the harness hands to the agent, not something a person
// typed: a child agent's turn on the prompt and the task card its parent gave it.
// brief is what the model reads first. assignment, when it is not empty, is the task itself; it is
// shown to the model after the brief, and when the turn is folded away the
// "assignment" section of the agent's notes takes it over, so the notes keep
// describing the task the agent has now. Neither text is ever pinned as the user's
// instructions (core.OriginTask, kv.Task). With both empty the run continues from the
// thread as it stands.
func (a *Agent) RunTask(ctx context.Context, brief, assignment string) (*Result, error) {
	var blocks []core.Block
	if brief != "" {
		blocks = append(blocks, core.Text(brief))
	}
	if assignment != "" {
		blocks = append(blocks, kv.Task(assignment))
	}
	return a.run(ctx, core.OriginTask, blocks)
}

// run is the loop behind Run and RunTask: it adds the input turn, if there is one, with
// the origin that says who it speaks for.
func (a *Agent) run(ctx context.Context, origin core.Origin, input []core.Block) (*Result, error) {
	res := &Result{}
	if a.life.Err() != nil {
		return res, ErrClosed
	}
	defer a.saveSnapshot()     // however Run ends: a resumed session continues from here
	defer a.flushDeferredHot() // cancellation or step exhaustion can skip the receipt
	// Interrupting this run interrupts the compaction job that is in flight (it is
	// working for a run that will not continue), while a run that ends normally leaves
	// its job to finish: an interactive agent's Run returns after every answer.
	stop := context.AfterFunc(ctx, a.cancelCompaction)
	defer stop()
	vetoes := 0       // Stop hooks that sent the agent back to work in this run
	mailRounds := 0   // times a finished answer was reopened because mail arrived meanwhile
	cutoffs := 0      // responses in a row that the output limit cut off
	repeats := 0      // responses in a row stopped because they wrote the same call over and over
	planNudges := 0   // times a finished answer was sent back because the plan still had open steps
	verifyNudges := 0 // times a finished answer was sent back because code was changed and no test ran since
	leakNudges := 0   // times an answer was sent back because it held the markup of a tool call and no call
	answerNudges := 0 // times an answer was sent back by BeforeAnswer
	loopNudges := 0   // times an answer was sent back because the model said the same thing over and over
	a.runStart = a.cfg.Now()
	a.beginImageRun()
	if len(input) > 0 {
		a.pushUser(origin, input)
		a.emit(events.TypeUserInput, inputEvent(origin, input))
	}
	a.noteRecoverable()
	if a.cfg.SnapshotEachStep {
		if err := a.writeSnapshot(true); err != nil {
			return res, fmt.Errorf("save recovery snapshot: %w", err)
		}
	}
	a.rep.reset()
	a.loops.reset()
	a.tests.reset(a.cfg.VerifyHint)
	phase := "between" // what a cancellation interrupted, for agent.cancel
	defer func() {
		if err := ctx.Err(); err != nil {
			cause := "canceled"
			// A deadline that pauses (a rollout's wall clock, which stops during outages) ends the context by cancelling it, with a
			// cause that says it was a deadline.
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
				cause = "deadline"
			}
			a.emit(events.TypeAgentCancel, map[string]any{"phase": phase, "cause": cause, "steps": res.Steps})
		}
	}()
	a.win.reset()
	a.mu.Lock()
	a.comp.requested, a.comp.usedRequest = false, false
	a.mu.Unlock()
	limit := a.cfg.MaxSteps // the step at which the current window ends (steps.go)
	for step := 0; step < limit || a.nextWindow(step, &limit); step++ {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if a.life.Err() != nil {
			return res, ErrClosed
		}
		if a.spentOut() {
			return res, ErrBudget
		}
		a.mu.Lock()
		a.stepInRun, a.stepEnd, a.stepFinal = step, limit, a.win.grace || !a.cfg.ExtendSteps
		a.mu.Unlock()
		a.boundary(ctx)
		// A blocking compaction can outlive the cancellation or closure of this run.
		// Do not send a new foreground request after it returns in either case.
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if a.life.Err() != nil {
			return res, ErrClosed
		}
		// Compaction is charged to this agent and can consume the remaining budget.
		if a.spentOut() {
			return res, ErrBudget
		}
		a.drainInbox(step == 0 && len(input) == 0)
		if a.cfg.SnapshotEachStep {
			if err := a.writeSnapshot(true); err != nil {
				return res, fmt.Errorf("save recovery snapshot: %w", err)
			}
		} else if (step > 0 || a.noSnapshot()) && a.midTurnSnapshotDue() {
			// A turn that is killed (kill -9, a crash, the machine going down) saves nothing when it ends; a snapshot here, with
			// the last tool batch's results in the thread, lets the session be resumed from the work done so far. The log is
			// flushed with it, before the request: a kill while the model answers must find it on disk. A failure costs a resume.
			if err := a.writeSnapshot(true); err != nil {
				a.cfg.Sink.Notice(a.cfg.ID, "warn", "snapshot: "+err.Error())
			}
			if step == 0 { // the one before a fresh agent's first request holds no work: the first tool batch is still saved after it
				a.mu.Lock()
				a.lastSnapAt = time.Time{}
				a.mu.Unlock()
			}
		}

		a.retireImages(ctx)
		phase = "model"
		resp, epoch, err := a.request(ctx)
		if errors.Is(err, ErrRepeatedCalls) && repeats < maxRepeatRounds {
			// The generation was stopped while it wrote the same call over and over: nothing of it is kept, and the model is
			// told why, so that the next response is not the same loop.
			repeats++
			a.cfg.Sink.Notice(a.cfg.ID, "warn", fmt.Sprintf("the response repeated the same tool call and was stopped: asking the model again (%d of %d)", repeats, maxRepeatRounds))
			a.pushUser(core.OriginSystem, a.wrapUp([]core.Block{core.Text(repeatedCallsText(repeatedTool(err)))}, limit-step-1))
			continue
		}
		if err != nil {
			return res, err
		}
		repeats = 0
		phase = "between"
		res.Steps++
		res.Usage = res.Usage.Add(resp.Usage)
		res.Stop = resp.Stop
		turn := a.pushResponse(resp, epoch)
		calls := turn.ToolCalls()
		// The looped-answer guard (repeats.go) reads the text of every response, with or without calls: a model that says the
		// same thing over and over between its calls is going in circles even while it works.
		a.loops.observe(kv.AnswerText(turn))
		hit := a.outputLimit() // the limit this response was cut off at, before it is raised
		if resp.Stop == core.StopMaxTokens {
			a.raiseOutputLimit()
		}
		if len(calls) == 0 && resp.Stop == core.StopMaxTokens {
			// A response that ended at the output limit, with no call to run, is not an answer: the model was cut off, and what
			// it wrote is the start of something. Taking it for the end of the run recorded a degenerate 16,000-token
			// generation as the answer, and "done". It is asked to carry on, a bounded number of times in a row; then the run
			// says what happened. (A call cut off in the middle has its own answer: the arguments are marked invalid.)
			res.Text = kv.AnswerText(turn)
			cutoffs++
			if cutoffs > maxCutoffRounds {
				return res, fmt.Errorf("%w: %d tokens, %d responses in a row", ErrOutputLimit, hit, cutoffs)
			}
			a.cfg.Sink.Notice(a.cfg.ID, "warn", fmt.Sprintf("the response reached the output limit (%d tokens): asking the model to carry on (%d of %d)",
				hit, cutoffs, maxCutoffRounds))
			nudge := cutoffNudge
			if strings.TrimSpace(res.Text) == "" {
				// All of it was reasoning: asked to continue, the model reasons again from the top and is cut off again, five
				// minutes a round on a slow endpoint. It is told to act on what it has thought.
				nudge = thinkingCutoffNudge
			}
			a.pushUser(core.OriginSystem, a.wrapUp([]core.Block{core.Text(nudge)}, limit-step-1))
			continue
		}
		cutoffs = 0
		if len(calls) == 0 {
			res.Text = kv.AnswerText(turn) // what the model said, not its reasoning
			// On the run's last step a note that sends the answer back has no step left to be answered in: the run would end with
			// ErrStepLimit instead of the answer it has. The harness's notes are skipped there; a Stop hook still has its say.
			more := step+1 < limit || a.cfg.ExtendSteps && !a.win.grace
			// The model said the same thing over and over (repeats.go): it is told so and sent on, bounded per run, never stopped.
			// It waits until the other checks have had their say (a Stop hook, mail, children, the plan, the tests): a loop is only
			// a loop when nothing else is wrong with the answer. A check that sends the answer back resets the streak, so the loop
			// guard never fires over a note the harness has just given.
			loopDue := more && a.loops.streak >= answerRepeatNudge && loopNudges < maxAnswerRepeatNudges
			// A call written as text is not an answer (leak.go): the model is told what it wrote, and the work goes on.
			// Reasoning is not an answer, but markup in it says the model meant to call a tool (the gateway cut the call out of
			// the stream, or the model wrote it as plain text): with no answer to take and no call to run, the run would end on
			// nothing. It is told so and asked to make the call, bounded per run like the answer leak, never ended on it.
			if m := leakedCall(res.Text); more && m != "" && leakNudges < maxLeakNudges {
				leakNudges++
				note := fmt.Sprintf("[harness] Your last message was not an answer: it held part of your chat format (%s) where a tool call should be, and no tool ran. Make the call again, one call, with its arguments as JSON, or give your answer in plain words.", m)
				a.emit(events.TypeAgentStuck, map[string]any{"phase": "leak", "note": note})
				a.loops.resetStreak()
				a.pushUser(core.OriginSystem, a.wrapUp([]core.Block{core.Text(note)}, limit-step-1))
				continue
			}
			if m := leakedCall(kv.ReasoningText(turn)); more && m != "" && strings.TrimSpace(res.Text) == "" && leakNudges < maxLeakNudges {
				leakNudges++
				note := fmt.Sprintf("[harness] Your last response held part of your chat format (%s) in its reasoning, and no tool call came with it. Reasoning is not a call: make the call again, one call, with its arguments as JSON, or give your answer in plain words.", m)
				a.emit(events.TypeAgentStuck, map[string]any{"phase": "leak", "note": note})
				a.loops.resetStreak()
				a.pushUser(core.OriginSystem, a.wrapUp([]core.Block{core.Text(note)}, limit-step-1))
				continue
			}
			// Mail or steering that arrived while this answer was being produced would
			// be stranded: the run is ending and nothing else reads the inbox. Read it
			// now. The thread ends with an assistant turn, so the next step turns it
			// into the user turn it should have been. Bounded, so a peer that keeps
			// writing cannot keep a finished agent working for ever; whatever is left
			// stays in the inbox for the caller to see (PendingInbox).
			if more && a.PendingInbox() > 0 && mailRounds < maxMailRounds {
				mailRounds++
				a.loops.resetStreak()
				continue
			}
			// A Stop hook may send the agent back to work (run the tests, fix the
			// lint) a bounded number of times.
			if h := a.cfg.Hooks; h != nil && vetoes < maxStopVetoes {
				if o := h.BeforeStop(ctx, a.cfg.ID, a.cfg.Role, res.Text, vetoes > 0); o.Veto {
					vetoes++
					// A nudge from the harness, not something the user typed: it must
					// not be pinned into the instructions notes as the user's word.
					a.loops.resetStreak()
					a.pushUser(core.OriginSystem, a.wrapUp([]core.Block{core.Text("[stop hook] " + o.Reason)}, limit-step-1))
					continue
				}
			}
			// Children still working, or reports not read: the answer would leave work behind.
			if f := a.cfg.BeforeAnswer; more && f != nil && answerNudges < maxAnswerNudges {
				if note := f(a.cfg.ID); note != "" {
					answerNudges++
					a.emit(events.TypeAgentStuck, map[string]any{"phase": "children", "note": note})
					a.loops.resetStreak()
					a.pushUser(core.OriginSystem, a.wrapUp([]core.Block{core.Text(note)}, limit-step-1))
					continue
				}
			}
			// Never certify an unfinished plan. Allow a blocker report after the first recovery prompt.
			canRetryPlan := more && planNudges < maxPlanNudges
			if open := a.planOpen(); open > 0 && (canRetryPlan || a.cfg.GoalContinues == nil || !a.cfg.GoalContinues(a.cfg.ID)) {
				answer := strings.TrimSpace(res.Text)
				blocked := planNudges > 0 && strings.HasPrefix(answer, "Blocked:") && strings.TrimSpace(answer[len("Blocked:"):]) != ""
				if !more || blocked || planNudges >= maxPlanNudges {
					err := fmt.Errorf("%w: incomplete plan (%d open steps)", ErrStuck, open)
					a.emit(events.TypeAgentStuck, map[string]any{"phase": "stop", "error": err.Error()})
					return res, err
				}
				planNudges++
				note := fmt.Sprintf("[harness] Your plan still has %d open step(s). Take the next concrete action now. If an approach failed, diagnose it and try a different safe approach. Finish independent work. Keep open steps; mark only verified work done. Respect the user's latest instructions and permissions. If you cannot proceed, start with 'Blocked:' and state what you tried, the obstacle and what remains.", open)
				a.emit(events.TypeAgentStuck, map[string]any{"phase": "plan", "note": note})
				a.loops.resetStreak()
				a.pushUser(core.OriginSystem, a.wrapUp([]core.Block{core.Text(note)}, limit-step-1))
				continue
			}
			// Code changed, no test run since: the answer would claim a result nobody looked at. Once, with the project's own command.
			if more && a.cfg.VerifyHint != "" && a.tests.unverified() && verifyNudges < maxVerifyNudges {
				verifyNudges++
				note := fmt.Sprintf("[harness] You changed code and have not run the tests since. Run `%s` and fix what fails, or say plainly why you cannot, before you give your answer.", a.cfg.VerifyHint)
				if len(a.tests.pending) > 0 {
					note = "[harness] Check the background tests with bash_output before answering: " + strings.Join(a.tests.pending, ", ") + ". Wait for the exit status and fix failures, or explain what remains unverified."
				}
				a.emit(events.TypeAgentStuck, map[string]any{"phase": "verify", "note": note})
				a.loops.resetStreak()
				a.pushUser(core.OriginSystem, a.wrapUp([]core.Block{core.Text(note)}, limit-step-1))
				continue
			}
			// Nothing else is wrong with the answer, and it is the same one the model has said again and again (repeats.go):
			// it is told so and sent on, bounded per run, never stopped for looping.
			if loopDue {
				loopNudges++
				note := answerRepeatNote(a.loops.streak)
				a.loops.resetStreak()
				a.emit(events.TypeAgentStuck, map[string]any{"phase": "loop", "note": note})
				a.cfg.Sink.Notice(a.cfg.ID, "warn", "the response repeated the same answer: nudging the model to try another approach")
				a.pushUser(core.OriginSystem, a.wrapUp([]core.Block{core.Text(note)}, limit-step-1))
				continue
			}
			u, c := a.Usage()
			_, res.CostUSD = u, c
			res.ListUSD = a.ListUSD()
			res.Compactions = a.comp.count
			return res, nil
		}
		phase = "tools"
		stuck := a.toolBatch(ctx, calls, step+1, limit-step-1)
		phase = "between"
		if stuck != nil {
			// The results are in the thread, so it stays valid; the run ends here.
			a.emit(events.TypeAgentStuck, map[string]any{"phase": "stop", "error": stuck.Error()})
			return res, stuck
		}
	}
	return res, fmt.Errorf("agent %s: %w %d reached", a.cfg.ID, ErrStepLimit, limit)
}

// toolBatch runs one batch of calls and appends their results (and any mail and
// guard notes) to the thread, holding Config.Barrier shared for the whole of it
// when the batch may write (batchWrites), and notes the recoverable snapshot
// before releasing it. stuck is the repeat guard's verdict that the run must
// end. left is how many requests the run has after this step, for a wrap-up note
// the batch's results carry (wrapUp).
func (a *Agent) toolBatch(ctx context.Context, calls []core.Block, step, left int) (stuck error) {
	if b := a.cfg.Barrier; b != nil {
		if a.batchWrites(calls) {
			b.RLock()
			defer b.RUnlock()
		} else {
			// A savepoint does not wait for it (a wait for child agents can last hours): it
			// records the batch as interrupted where it has got to.
			a.beginPending(calls)
		}
	}
	doneBefore := a.doneSteps()
	results, exitFailed, unchanged, jobs := a.runTools(ctx, calls)
	blocks := results
	if extra := a.takeInbox(); len(extra) > 0 {
		blocks = append(blocks, extra...)
	}
	note, stuck := a.rep.observeAll(a.cfg.ID, calls, results, exitFailed, unchanged)
	guard := "repeat"
	resolved := make([]core.Block, len(calls))
	for i, call := range calls {
		resolved[i] = a.shownCall(call)
	}
	if tn := a.tests.observe(resolved, results, exitFailed, jobs); tn != "" && note == "" {
		note, guard = tn, "tests"
	}
	if note != "" && stuck == nil {
		blocks = append(blocks, core.Text(note))
		a.emit(events.TypeAgentStuck, map[string]any{"phase": "nudge", "guard": guard, "note": note})
	}
	a.win.observe(calls, results)
	a.noteDoneSteps(doneBefore)
	if stuck == nil {
		blocks = a.wrapUp(blocks, left)
		withMeter(blocks, a.meter(step, step+left))
	}
	a.pushUser(core.OriginTool, blocks)
	a.noteRecoverable()
	return stuck
}

// inputEvent is the payload of the user.input event for an input turn: what the model
// reads (text), and, for a task the harness handed over, who it speaks for (origin) and
// the assignment it carries. A person's input keeps the plain {"text": …} shape.
func inputEvent(origin core.Origin, blocks []core.Block) map[string]any {
	var text, card, imgs []string
	for _, b := range blocks {
		switch {
		case kv.IsTask(b):
			card = append(card, b.Text)
		case b.Kind == core.BlockText:
			text = append(text, b.Text)
		case b.Kind == core.BlockImage:
			imgs = append(imgs, b.MediaRef)
		}
	}
	m := map[string]any{"text": strings.Join(text, "\n")}
	if len(imgs) > 0 {
		m["images"] = imgs // the blobs of the pictures the person attached, in the order the text numbers them
	}
	if origin != core.OriginUser {
		m["origin"] = string(origin)
	}
	if len(card) > 0 {
		m["assignment"] = strings.Join(card, "\n")
	}
	return m
}

// maxVerifyNudges is how many times one Run sends a finished answer back to run the tests.
const maxVerifyNudges = 1

// maxPlanNudges is how many times one Run sends a finished answer back for the open steps of its plan.
const maxPlanNudges = 3

// maxAnswerNudges is how many times one Run sends a finished answer back because BeforeAnswer had something to say: children
// still working, reports unread, a required review not done. Each is one step the agent can take, so a few rounds cover them.
const maxAnswerNudges = 6

// planOpen is how many steps of the agent's plan are open (0 with no plan, or when the session has no plan tool).
func (a *Agent) planOpen() int {
	if a.cfg.PlanOpen == nil {
		return 0
	}
	return a.cfg.PlanOpen(a.cfg.ID)
}

// maxMailRounds is how many times one Run reopens a finished answer to read mail that
// arrived while it was being written.
const maxMailRounds = 4

// maxCutoffRounds is how many times in a row one Run asks the model to carry on after a response that the output limit cut off.
// A model that is cut off again and again is not going to finish by being asked, and every round is a full-length generation.
const maxCutoffRounds = 2

// cutoffNudge is what the model reads after such a response. It cannot see its own token count, so the harness says what
// happened; "do it with a tool call" is the way out of the commonest cause, a long description of what it is about to do.
const cutoffNudge = "[harness] Your last response was cut off at the output limit before it was complete. Continue from where it stopped. " +
	"If you were about to run a command or change a file, do it now with a tool call instead of writing it out."

// outputLimit is the output limit the agent's own requests ask for: Params.MaxTokens, or the raised one once a response was cut off.
func (a *Agent) outputLimit() int {
	if n := int(a.raisedMaxTokens.Load()); n > a.cfg.Params.MaxTokens {
		return n
	}
	return a.cfg.Params.MaxTokens
}

// requestOutputLimit is outputLimit for the next main request: a raised limit is lowered to the room the prompt about to be sent
// leaves in a known window (the larger of the provider's count of the latest prompt and the estimate of this one, less a
// twentieth of the window for the estimate's error), so that the prompt and the limit still fit in it; never under
// Params.MaxTokens.
func (a *Agent) requestOutputLimit() int {
	base, limit := a.cfg.Params.MaxTokens, a.outputLimit()
	w := a.cfg.Model.ContextTokens
	if limit <= base || w <= 0 {
		return limit
	}
	a.mu.Lock()
	in := max(a.promptTokens, a.plannerStateLocked().PromptTokens)
	a.mu.Unlock()
	return max(base, min(limit, w-in-w/20))
}

// raiseOutputLimit raises the output limit of the agent's later requests to MaxTokensCeiling after a response was cut off at
// the limit, and reports whether it did (false when it already had, or the ceiling is no higher). A reasoning model that thought
// past the limit on a hard step was cut off with nothing to show for it, and asked to carry on at the same limit it reasons again
// from the top and is cut off again; a call cut off in the middle (a large file written in one go) is marked invalid and written
// again just as long. The raise lasts the agent's life: the step after a hard one is usually as hard.
func (a *Agent) raiseOutputLimit() bool {
	ceiling := a.cfg.MaxTokensCeiling
	if ceiling <= a.outputLimit() {
		return false
	}
	a.raisedMaxTokens.Store(int64(ceiling))
	a.cfg.Sink.Notice(a.cfg.ID, "info", fmt.Sprintf("a response was cut off at the output limit: this agent's requests now ask for up to %d tokens", ceiling))
	return true
}

// maxRepeatRounds is how many responses in a row one Run stops for repeating a call; one more ends the run with ErrRepeatedCalls.
const maxRepeatRounds = 2

// repeatedCallsNudge is what the model reads after a response that was stopped for repeating one call.
const repeatedCallsNudge = "[harness] Your last response was stopped: it wrote the same tool call again and again in one response, and none of it ran. " +
	"Make each call once. Take the next step with one or a few distinct calls, then read their results before you go on."

// repeatedCallsText is repeatedCallsNudge naming the tool whose call repeated (when known), and saying that distinct calls in one
// response are not what was stopped: an agent told to batch independent calls read the bare nudge as at odds with that.
func repeatedCallsText(tool string) string {
	if tool == "" || len(tool) > 40 || strings.IndexFunc(tool, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.')
	}) >= 0 {
		return repeatedCallsNudge // the name is the model's own text: only a plain tool name is repeated back
	}
	return "[harness] Your last response was stopped: it wrote the same " + tool + " call (same arguments) again and again in one response, and none of it ran. " +
		"Make each call once: several different calls in one response are fine. Take the next step with one or a few distinct calls, then read their results before you go on."
}

// thinkingCutoffNudge replaces cutoffNudge when the cut-off response held only reasoning: no answer text and no call. Reasoning
// that planned the whole task at once does not finish by being continued; one step taken does.
const thinkingCutoffNudge = "[harness] Your last response was cut off at the output limit while you were still reasoning: it held no answer and no tool call. " +
	"Do not plan the whole task again. Take the next step now with one tool call (read one file, write one file or run one command), " +
	"and keep your reasoning before it short; plan the rest as you go."

// Close ends the agent's background work: it cancels the compaction job in flight,
// waits for it (up to CloseGrace, so a provider that ignores its context cannot wedge
// a shutdown) and releases the agent's index in the archive. It is safe to call more
// than once and from any goroutine; Run returns ErrClosed afterwards. The agent tree
// calls it when a child is closed.
func (a *Agent) Close() error {
	a.mu.Lock()
	first := !a.closed
	a.closed = true
	a.mu.Unlock()
	a.lifeCancel()
	done := make(chan struct{})
	go func() {
		a.jobs.Wait()
		close(done)
	}()
	var err error
	t := time.NewTimer(CloseGrace)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		err = fmt.Errorf("agent %s: a compaction job did not stop within %s", a.cfg.ID, CloseGrace)
	}
	if first {
		a.cfg.Archive.Release(a.cfg.ID)
	}
	return err
}

// withUsage returns a response turn with a copied usage record and fills its model from the
// response when absent.
func withUsage(r *provider.Response) core.Turn {
	t := r.Turn
	u := r.Usage
	t.Usage = &u
	if t.Model == "" {
		t.Model = r.Model
	}
	return t
}

// drainInbox appends queued messages at an assistant boundary. An empty-input
// run also drains before its first request: a failed request may have left a user
// turn last. Existing turns remain unchanged. Within a run, mail behind a user
// turn waits for tool results to preserve turn-scoped system-message placement.
func (a *Agent) drainInbox(resuming bool) {
	if !resuming {
		snap := a.thread.Snapshot()
		last := len(snap.Turns) - 1
		for last >= 0 && snap.Turns[last].Role == core.RoleSystem {
			last--
		}
		if last >= 0 && snap.Turns[last].Role == core.RoleUser {
			return
		}
	}
	if blocks := a.takeInbox(); len(blocks) > 0 {
		origin := core.OriginMail
		steerOnly := true
		for _, b := range blocks {
			if !kv.IsSteer(b) && b.Kind != core.BlockImage { // the pictures a person attached to their steer are theirs too
				steerOnly = false
			}
		}
		if steerOnly {
			origin = core.OriginUser
		}
		a.pushUser(origin, blocks)
	}
}

// takeInbox returns the queued messages as blocks: at most one steering block,
// one mail block and one block of the person's words (kv.Person) per
// drain. Every block is a position for the provider's cache lookback (20
// positions), so a burst of mail must not become a burst of blocks; steering keeps
// its own block because it is preserved differently. The person's words come last,
// nearest the model's next step.
func (a *Agent) takeInbox() []core.Block {
	a.mu.Lock()
	taken := a.inbox
	a.inbox = nil
	a.mu.Unlock()
	kept := taken[:0:0]
	for _, m := range taken {
		if m.still == nil || m.still() { // outside the lock: still reads the harness's state
			kept = append(kept, m)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(kept) == 0 {
		return nil
	}
	var steer, mail, person []string
	for _, m := range kept {
		switch {
		case m.person:
			person = append(person, m.text)
		case m.steer:
			steer = append(steer, m.text)
		default:
			mail = append(mail, m.text)
		}
	}
	var blocks []core.Block
	if len(steer) > 0 {
		text, imgs := a.attachImages(strings.Join(steer, "\n\n"))
		blocks = append(blocks, kv.Steer(text))
		blocks = append(blocks, imgs...)
	}
	if len(mail) > 0 {
		blocks = append(blocks, core.Text(strings.Join(mail, "\n")))
	}
	if len(person) > 0 {
		blocks = append(blocks, kv.Person(strings.Join(person, "\n\n")))
	}
	return blocks
}

// PendingInbox reports how many queued messages await the next turn boundary. A message whose still says it no longer
// holds is not counted: takeInbox would drop it unread, and a caller that asks whether anything waits to read (the wake of
// a finished child, the inbox turn) must not act on a note the agent has already answered.
func (a *Agent) PendingInbox() int {
	a.mu.Lock()
	taken := a.inbox
	a.mu.Unlock()
	n := 0
	for _, m := range taken {
		if m.still == nil || m.still() { // outside the lock: still reads the harness's state
			n++
		}
	}
	return n
}

// PendingPerson reports whether something the person typed (Steer) awaits the next turn boundary.
func (a *Agent) PendingPerson() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, m := range a.inbox {
		if m.person {
			return true
		}
	}
	return false
}

// ---- hot tail delivery -----------------------------------------------------------

// defaultHotKey hashes the blocks' text, preserving block boundaries with NUL separators.
func defaultHotKey(blocks []core.Block) string {
	var sb strings.Builder
	for _, b := range blocks {
		sb.WriteString(b.Text)
		sb.WriteByte(0)
	}
	return string(core.HashString(sb.String()))
}

// pushUser appends a user turn and delivers the hot tail with it where the route
// persists it: as a frozen notice block in the same turn (HotPersist, only when
// it changed and not more often than HotMinRequests), or as a turn-scoped system
// message right behind it (HotTurnScoped). Nothing here rewrites earlier bytes.
// A persisted view that has become empty is followed by liveNothing, so that the
// newest notice never shows what is no longer there.
func (a *Agent) pushUser(origin core.Origin, blocks []core.Block) core.Turn {
	mode := a.caps(a.cfg.Provider.Profile()).HotMode
	var hot []core.Block
	if a.cfg.Hot != nil && mode != kv.HotInline {
		for _, h := range a.hotBlocks() {
			if strings.TrimSpace(h.Text) != "" {
				hot = append(hot, core.Text(h.Text))
			}
		}
	}
	if mode == kv.HotPersist && len(hot) == 0 && a.cfg.Hot != nil {
		a.mu.Lock()
		shown := a.hotFP != ""
		a.mu.Unlock()
		if shown {
			hot = []core.Block{core.Text(liveNothing)}
		}
	}
	if mode == kv.HotPersist && len(hot) > 0 {
		fp := a.cfg.HotKey(hot)
		a.mu.Lock()
		due := a.hotFP == "" || (fp != a.hotFP && a.hotAge >= a.cfg.HotMinRequests)
		if due {
			a.hotFP, a.hotAge = fp, 0
		}
		a.mu.Unlock()
		if due {
			for _, h := range hot {
				blocks = append(blocks, kv.Notice(h.Text))
			}
		}
	}
	t := a.push(core.Turn{Role: core.RoleUser, Origin: origin, Blocks: blocks})
	if mode == kv.HotTurnScoped && len(hot) > 0 {
		// A receipt extends the same user message. A scoped system message
		// between two user turns would lose its clear_at on the wire.
		if origin == core.OriginTool {
			a.mu.Lock()
			pending := a.comp.requested
			a.mu.Unlock()
			if pending {
				a.deferredHot = hot
				return t
			}
		}
		a.push(core.Turn{Role: core.RoleSystem, Origin: core.OriginSystem, Blocks: hot})
	}
	return t
}

// flushDeferredHot finishes the pending tool batch before the next request or snapshot.
func (a *Agent) flushDeferredHot() {
	if hot := a.deferredHot; len(hot) != 0 {
		a.deferredHot = nil
		a.push(core.Turn{Role: core.RoleSystem, Origin: core.OriginSystem, Blocks: hot})
	}
}

// liveNothing is the persisted view of an agent with nothing to show (no plan, no open child agents) after a view that showed
// something: the conversation's newest <live> block is the current one, and a forked child would otherwise read its parent's.
const liveNothing = "<live>\nNothing open: no plan and no child agents.\n</live>"

// hotBlocks asks the HotSource for the live view (the plan, the child agents) and guards it: whatever the source
// did to sanitise the text of other agents, the view the model receives is one
// <live> frame with one opening and one closing tag, so nothing that got into its
// interior can close it or open another structural frame. A well-formed view comes
// back byte for byte as it was produced.
func (a *Agent) hotBlocks() []core.Block {
	if a.cfg.Hot == nil {
		return nil
	}
	in := a.cfg.Hot(a.cfg.ID)
	out := make([]core.Block, len(in))
	for i, b := range in {
		if b.Kind == core.BlockText {
			b.Text = kv.GuardFrame(b.Text, "live")
		}
		out[i] = b
	}
	return out
}

// resyncHotLocked re-derives which hot notice the thread ends with after a
// rebase rewrote it (compaction keeps only the newest notice, and folds it away
// when the retained region has none). Callers hold a.mu.
func (a *Agent) resyncHotLocked() {
	turns := a.thread.Snapshot().Turns
	for i := len(turns) - 1; i >= 0; i-- {
		var notices []core.Block
		for _, b := range turns[i].Blocks {
			if kv.IsNotice(b) {
				notices = append(notices, b)
			}
		}
		if len(notices) > 0 {
			a.hotFP = a.cfg.HotKey(notices)
			return
		}
	}
	a.hotFP = ""
}
