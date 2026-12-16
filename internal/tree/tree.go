package tree

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/acp"
	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/workspace"
)

// Context modes of a child (SpawnRequest.Context).
const (
	ContextFork  = "fork"
	ContextFresh = "fresh"
)

// Isolation modes of a child.
const (
	IsoAuto     = "auto"     // worktree for work that writes when there is a repository; read-only for plan, review, research
	IsoWorktree = "worktree" // a git worktree of its own, merged back into the parent's directory
	IsoShared   = "shared"   // the parent's directory
	IsoReadOnly = "readonly" // the parent's directory, read-only
)

// States of a node.
const (
	StateQueued    = "queued"    // waiting for a free slot under the caps
	StateRunning   = "running"   // a turn is running
	StateIdle      = "idle"      // its last turn ended; it may be sent another
	StateFailed    = "failed"    // its last turn failed; it may be sent another
	StateCancelled = "cancelled" // stopped by its parent; it may be sent another
	StateClosed    = "closed"    // suspended: it may be resumed, and does not count against the caps
)

// Event types the tree records.
const (
	EventSpawn    = "agent.spawn"    // a child was created
	EventState    = "agent.state"    // a child's state changed
	EventMerge    = "agent.merge"    // a child's changes were merged into its parent's directory
	EventWorktree = "agent.worktree" // a child's worktree was made
	EventAsk      = "agent.ask"      // a question to a frontier agent was spent (RestoreAsked counts them on resume)
)

// ChildSpec is what the session needs to build a Sleipnir child.
type ChildSpec struct {
	ID, Parent, Name, Work string
	Depth                  int
	// Rule is the policy rule the child runs under (its model).
	Rule ModelRule
	// Dir is where it works; Root is the project root its permissions are judged against (its tree, or the session's root).
	Dir, Root string
	// Tree is true when Dir is a worktree of its own.
	Tree     bool
	ReadOnly bool
	// Brief is what its parent said its job is, for its role layer.
	Brief string
	// Definition is the agent definition it was made from ("" for none): its permission profile applies to it.
	Definition string
	// Restore says the child is one a resumed session brought back: its conversation is restored from its newest snapshot.
	Restore bool
	// Fork says the child starts from a copy of its parent's context (notes, history and conversation), so that it knows what
	// its parent knew without being told; it is otherwise fresh.
	Fork bool
	// Call is the id of the parent's tool call that started it ("" when not known).
	// ForkFrom is the parent's conversation as it stood when it asked for the child (Deps.Snapshot), for a forked child: taken
	// then, not when the child is built, so that it holds neither the parent's results of that response's calls nor anything the
	// parent did while the child waited for a slot. Nil: the build takes the parent's conversation as it is.
	ForkFrom *agent.Snapshot
	Call     string
}

// Deps is what the tree needs from the session.
type Deps struct {
	Policy Policy
	// Frontier is what the agents may ask of frontier agents (the zero value: nothing; agent action ask is refused).
	Frontier Frontier
	// Root is the root agent's id; RootDir its working directory; RootModel the session's model.
	Root, RootDir, RootModel string
	// Build makes a Sleipnir child agent. sink is where its activity goes (it shows the child in the interfaces and streams
	// it to the parent over ACP).
	Build func(ctx context.Context, spec ChildSpec, sink agent.Sink) (*agent.Agent, error)
	// Trees makes worktrees; nil when the session has no repository.
	Trees *Trees
	// UI shows children's activity (nil: nowhere).
	UI agent.Sink
	// Events records the tree's events.
	Events events.Emitter
	// Perm decides what an external agent asks (nil: refuse).
	Perm perm.Requester
	// Slots, when set, says in a line how many request slots each allowed model has free right now ("" when unknown); the
	// live block of every agent's hot layer carries it, so that a parent spreads children over models with room.
	Slots func() string
	// ExternalEnv is the environment an external agent starts with.
	ExternalEnv func() []string
	// NoExternal, when set and not "", says why no external agent may start now (the session's commands run in a sandbox, and an
	// external agent would run on the host, outside it).
	NoExternal func() string
	// Spent is the session's spend so far in USD; Budget its cap now (0: none), which the person may change during the session.
	Spent, Budget func() float64
	// Definitions names the agent definitions there are (nil: none).
	Definitions func() []string
	// Notify tells an agent that is not waiting that its child finished (the session wakes it); the note holds while
	// ReportUnread(child) does.
	Notify func(parent, child, text string)
	// Now is the clock (tests pin it).
	Now func() time.Time
	// Definition looks up an agent definition by name (nil: none are loaded).
	Definition func(name string) (Definition, bool)
	// Snapshot gives the conversation of agent id as it stands, for a child forked from it (ChildSpec.ForkFrom). Nil: none.
	Snapshot func(id string) *agent.Snapshot
	// Assignment is the card of a child's first turn (its role, place in the tree and brief), which its notes keep through
	// compaction. Nil gives none.
	Assignment func(spec ChildSpec) string
	// OnStart runs before a child's first turn, on the turn's goroutine; the text it returns is added to the end of the first
	// prompt (a SubagentStart hook's additional context). Nil runs nothing.
	OnStart func(ctx context.Context, id, role, prompt string) string
	// Attached is told, with a child's id and the agent just built for it, when the child is attached and reachable through
	// AgentOf: the session gives it the tool list as it stands, so a tool group a load published while the child was being built
	// (and therefore read the old list) reaches it. Nil: nothing is told.
	Attached func(id string, ag *agent.Agent)
	// TurnEnded is told, with the child's id, when a child's turn has ended (well, failed or cancelled) and before its parent hears
	// of it: the session ends what the child's commands left running in the foreground (a server started with "server &"), so
	// a port it holds is free for the next command. Nil: nothing is told.
	TurnEnded func(id string)
	// Closed is told, with the child's id, when a child is closed (each child of it first): the session ends everything the
	// child's commands left running, its background jobs included, since nothing reads or stops them after that. Nil: nothing
	// is told.
	Closed func(id string)
	// Reserved are agent ids this session used before (a resumed session's earlier children): a new child never takes one,
	// so the log never holds two agents of one id and no worktree branch is reused.
	Reserved []string
}

// Definition is an agent definition a child can be made from (a .claude/agents or .sleipnir/agents file).
type Definition struct {
	Name, Description string
	// Instructions are the definition's body, the child's standing instructions.
	Instructions string
	// Model is the model the definition asks for ("" for none).
	Model    string
	ReadOnly bool
}

// Node is one child agent.
type Node struct {
	ID, Parent, Name, Work, Model string
	Depth                         int
	Isolation                     string
	Dir                           string
	External                      bool
	AutoMerge                     bool
	// Definition is the agent definition the child was made from ("" for none).
	Definition string
	// Fork says the child was started from its parent's context.
	Fork bool

	rule     ModelRule
	wt       *workspace.Tree
	base     string
	client   *acp.Client
	session  string
	closeIO  func()
	ag       *agent.Agent
	native   *nativeAgent // a Sleipnir child's side of the connection: its running turn
	proc     *acp.Process
	connErr  error
	ready    chan struct{}
	connOnce sync.Once
	brief    string
	note     string // what its parent is told about it as it starts
	saw      int    // a reviewer: the writes of its parent's that were there when its turn started
	// restored is a child brought back by a resumed session; told is set once its first turn after that was told so.
	restored, told bool
	dropped        bool               // its parent cancelled it: its work is not merged at the end
	keep           bool               // its tree outlives the session: it holds work that was never merged
	stopConnect    context.CancelFunc // ends a connection still being made: its worktree, its process, its handshake
	closing        bool               // a close came: a connection that starts afterwards stops at once
	discarded      bool               // a discard came: the child cannot be resumed
	suspended      bool               // closed but resumable; a later send restores it
	call           string             // the parent's tool call that started it
	forkFrom       *agent.Snapshot    // the parent's conversation when it asked for the child, until the child is built
	nudged         int                // the turn in which it was told that it had changed nothing
	waiting        int                // waits for its children that this agent's turn is in: its slot is free meanwhile
	pending        []string           // prompts waiting for a slot
	state          string
	turns          int
	report         string
	stop           string
	err            string
	unread         bool
	cost           float64
	costBase       float64           // an external child's cost before its current connection, which reports its own from zero
	text           strings.Builder   // the current message (since the last tool call)
	last           string            // the last line of activity, for status
	toolNames      map[string]string // an external agent's tool calls by id: the name each started under, for its end
	merge          *MergeResult
	wrote          map[string][]string // a tree's files (relative to the repository's root) and the agents whose work each is, the last writer last
	waiters        []chan struct{}
	cancel         context.CancelFunc
	created        time.Time
	finished       time.Time
}

// Status is what a parent sees of a child.
type Status struct {
	ID        string       `json:"id"`
	Name      string       `json:"name,omitempty"`
	Work      string       `json:"work"`
	Model     string       `json:"model"`
	State     string       `json:"state"`
	Isolation string       `json:"isolation"`
	Dir       string       `json:"dir,omitempty"`
	Turns     int          `json:"turns"`
	Stop      string       `json:"stop,omitempty"`
	Error     string       `json:"error,omitempty"`
	Report    string       `json:"report,omitempty"`
	Last      string       `json:"last,omitempty"`
	CostUSD   float64      `json:"cost_usd,omitempty"`
	Merge     *MergeResult `json:"merge,omitempty"`
	Children  int          `json:"children,omitempty"`
}

// Tree is the session's agents below the root.
type Tree struct {
	d   Deps
	pol Policy

	mu      sync.Mutex
	nodes   map[string]*Node
	order   []string
	queue   []string            // nodes with a turn waiting for a slot, in order
	changed map[string]*changes // per agent, the code changed since its last accepted review (review.go)
	used    map[string]bool
	running map[string]int
	asked   int            // questions put to frontier agents (frontier.go)
	askedBy map[string]int // per frontier agent
	closed  bool
	turning sync.WaitGroup // the turns that run
	ctx     context.Context
	stopAll context.CancelFunc
}

// leastUsed is the model a child whose spawn names none starts on: of the models allowed for work (that can see, when vision is set),
// the one the fewest of the session's open agents run on, the first in the person's order on a tie. An external agent is chosen only when
// it is all there is. "" leaves the choice to Pick.
func (t *Tree) leastUsed(work string, vision bool) string {
	var cands []ModelRule
	for _, r := range t.pol.Allowed(work) {
		if !r.External() && !(vision && r.Blind) {
			cands = append(cands, r)
		}
	}
	if len(cands) == 0 {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	count := map[string]int{}
	for _, n := range t.nodes {
		if n.state != StateClosed { // a closed child runs on nothing any more
			count[n.Model]++
		}
	}
	best := cands[0]
	for _, r := range cands[1:] {
		if count[r.Ref] < count[best.Ref] {
			best = r
		}
	}
	return best.Ref
}

// New makes the tree. ctx bounds every child's life.
func New(ctx context.Context, d Deps) (*Tree, error) {
	if err := d.Policy.Validate(); err != nil {
		return nil, err
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Events == nil {
		d.Events = events.Discard{}
	}
	if d.Root == "" {
		d.Root = "main"
	}
	ctx, cancel := context.WithCancel(ctx)
	used := map[string]bool{}
	for _, id := range d.Reserved {
		used[id] = true
	}
	return &Tree{d: d, pol: d.Policy.WithDefaults(), nodes: map[string]*Node{}, running: map[string]int{}, used: used, ctx: ctx, stopAll: cancel}, nil
}

// broke reports whether the session's budget is spent. It must be called without the lock: the spend counts the tree's own.
func (t *Tree) broke() bool {
	if t.d.Budget == nil || t.d.Spent == nil {
		return false
	}
	b := t.d.Budget()
	return b > 0 && t.d.Spent() >= b
}

// Policy is the tree's policy with its defaults.
func (t *Tree) Policy() Policy { return t.pol }

// SpawnRequest is what an agent asks for when it starts a child.
type SpawnRequest struct {
	Name, Work, Model, Brief, Prompt, Isolation string
	// Call is the id of the tool call that asks for the child: a forked child knows that one call as its own start.
	Call string
	// Context is ContextFork (the child starts from its parent's context), ContextFresh (from its assignment alone), or empty
	// for the default: fresh for review work, so that a reviewer judges the work and not the author's reasoning, fork otherwise.
	Context string
	// Definition names an agent definition (Deps.Definition) the child is made from: its instructions come before the brief,
	// its model is used when the policy allows it for the work and no model was named, and a read-only definition makes a
	// read-only child.
	Definition string
	// ManualMerge leaves a worktree child's changes for the parent to merge; by default they are merged when a turn ends well.
	ManualMerge bool
	// Vision says the work needs looking at images (screenshots, a UI, figures): the child runs on a model that can see them.
	Vision bool
}

var slugRE = regexp.MustCompile(`[^a-z0-9]+`)

// plainChild are the names other harnesses have for an agent without a definition.
var plainChild = map[string]bool{"general-purpose": true, "general": true, "default": true, "agent": true, "worker": true, "none": true, "null": true, "inherit": true}

// Spawn starts a child of caller with a first prompt. The child starts at once when the caps allow, or waits in the queue.
func (t *Tree) Spawn(caller string, r SpawnRequest) (*Node, error) {
	if t.pol.Off {
		return nil, errors.New("delegation is off in this session: do the work yourself")
	}
	var def Definition
	if name := strings.TrimSpace(r.Definition); name != "" {
		d, ok := Definition{}, false
		if t.d.Definition != nil {
			d, ok = t.d.Definition(name)
		}
		if !ok {
			var names []string
			if t.d.Definitions != nil {
				names = t.d.Definitions()
			}
			word := strings.ToLower(name)
			kind := slices.Contains(Kinds, word)
			if len(names) > 0 && !kind && !plainChild[word] {
				return nil, fmt.Errorf("no agent definition %q in this session (there are: %s); leave definition out for a plain child", name, strings.Join(names, ", "))
			}
			// There is none to mean: a kind of work, another harness's name for a plain child, or whatever filled the field.
			if kind && strings.TrimSpace(r.Work) == "" {
				r.Work = word
			}
			r.Definition = ""
		}
		def = d
		if strings.TrimSpace(r.Name) == "" {
			r.Name = d.Name
		}
		if d.ReadOnly {
			if iso := strings.ToLower(strings.TrimSpace(r.Isolation)); iso != "" && iso != IsoAuto && iso != IsoReadOnly {
				return nil, fmt.Errorf("the definition %s is read-only, so its agents are read-only", d.Name)
			}
			r.Isolation = IsoReadOnly
		}
		r.Brief = strings.TrimSpace(d.Instructions + "\n\n" + r.Brief)
	}
	work := strings.ToLower(strings.TrimSpace(r.Work))
	if work == "" {
		work = WorkCode
	}
	if !slices.Contains(Kinds, work) {
		return nil, fmt.Errorf("unknown work %q: use one of %s", r.Work, strings.Join(Kinds, ", "))
	}
	if strings.TrimSpace(r.Prompt) == "" {
		return nil, errors.New("a child needs a prompt: what to do, what done looks like, and what to report")
	}
	model := strings.TrimSpace(r.Model)
	if model == "" && def.Model != "" {
		if _, err := t.pol.Pick(work, def.Model, t.rootModel()); err == nil {
			model = def.Model
		}
	}
	note := ""
	if work == WorkReview {
		t.mu.Lock()
		best := t.reviewerLocked(caller, r.Vision)
		if model == "" || noPreference[strings.ToLower(model)] {
			model = best
		} else if best != "" && t.countsNotLocked(caller, model) {
			note = "It is of a family that wrote the code, so its review does not count as the one required; " + best + " would."
		}
		t.mu.Unlock()
	}
	if model == "" || noPreference[strings.ToLower(model)] {
		model = t.leastUsed(work, r.Vision) // spread the children over the allowed models rather than start each on the first
	}
	pick := t.pol.Pick
	if r.Vision {
		pick = t.pol.PickSeeing
	}
	rule, err := pick(work, model, t.rootModel())
	if err != nil {
		return nil, err
	}
	if t.broke() {
		return nil, fmt.Errorf("the session's budget of $%.2f is spent: no new agents; finish with what you have", t.d.Budget())
	}
	fork := work != WorkReview
	switch strings.ToLower(strings.TrimSpace(r.Context)) {
	case ContextFork:
		fork = true
	case ContextFresh:
		fork = false
	case "":
	default:
		return nil, fmt.Errorf("unknown context %q: use fork or fresh", r.Context)
	}
	if rule.External() {
		fork = false // an external agent has a conversation of its own
	}
	// The parent's conversation now, while this call is its newest step: the child starts there, at the call that started it.
	var from *agent.Snapshot
	if fork && t.d.Snapshot != nil {
		from = t.d.Snapshot(caller)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, errors.New("the session is ending")
	}
	depth, parentDir, parentReadOnly, err := t.callerLocked(caller)
	if err != nil {
		return nil, err
	}
	if depth+1 > t.pol.MaxDepth {
		return nil, fmt.Errorf("you are at depth %d and this session allows agents to depth %d: do this work yourself", depth, t.pol.MaxDepth)
	}
	if err := t.openLimitsLocked(caller); err != nil {
		return nil, err
	}
	iso, err := t.isolation(r.Isolation, work, parentReadOnly)
	if err != nil {
		return nil, err
	}
	if a := strings.ToLower(strings.TrimSpace(r.Isolation)); (a == "" || a == IsoAuto) && work == WorkReview && iso == IsoReadOnly && !parentReadOnly &&
		t.d.Trees != nil && t.changed[caller] != nil {
		iso = IsoWorktree // a copy of the changed work, to run and to try things in (Node.scratch)
	}
	n := &Node{ID: t.newIDLocked(r.Name, work), Parent: caller, call: r.Call, Name: oneLine(r.Name, 60), Work: work, Model: rule.Ref, Depth: depth + 1,
		Isolation: iso, Dir: parentDir, External: rule.External(), AutoMerge: !r.ManualMerge, Definition: def.Name, Fork: fork, forkFrom: from, rule: rule, state: StateQueued,
		ready: make(chan struct{}), created: t.d.Now()}
	t.nodes[n.ID] = n
	t.order = append(t.order, n.ID)
	t.emitLocked(EventSpawn, n.ID, map[string]any{"parent": caller, "name": n.Name, "work": work, "model": rule.Ref, "depth": n.Depth,
		"isolation": iso, "manual_merge": r.ManualMerge, "external": n.External, "definition": n.Definition, "fork": fork, "brief": clipText(r.Brief, maxBriefRecord), "prompt": oneLine(r.Prompt, 600)})
	n.brief, n.note = r.Brief, note
	n.startConnect(t)
	n.pending = append(n.pending, r.Prompt)
	t.queue = append(t.queue, n.ID)
	t.scheduleLocked()
	return n, nil
}

// callerLocked returns the depth, directory and read-only state of an agent that may delegate.
func (t *Tree) callerLocked(caller string) (int, string, bool, error) {
	if caller == t.d.Root || caller == "" {
		return 0, t.d.RootDir, false, nil
	}
	n := t.nodes[caller]
	if n == nil {
		return 0, "", false, fmt.Errorf("agent %s is not part of this session's tree", caller)
	}
	return n.Depth, n.Dir, n.Isolation == IsoReadOnly, nil
}

// isolation resolves the isolation a child gets.
func (t *Tree) isolation(asked, work string, parentReadOnly bool) (string, error) {
	asked = strings.ToLower(strings.TrimSpace(asked))
	if parentReadOnly {
		if asked != "" && asked != IsoAuto && asked != IsoReadOnly {
			return "", errors.New("you are read-only, so your children are read-only too")
		}
		return IsoReadOnly, nil
	}
	switch asked {
	case "", IsoAuto:
		switch work {
		case WorkPlan, WorkReview, WorkResearch:
			return IsoReadOnly, nil
		}
		if t.d.Trees != nil {
			return IsoWorktree, nil
		}
		return IsoShared, nil
	case IsoWorktree:
		if t.d.Trees == nil {
			return "", errors.New("this session's directory is not a git repository, so there are no worktrees: use isolation shared or readonly")
		}
		return IsoWorktree, nil
	case IsoShared, IsoReadOnly:
		return asked, nil
	}
	return "", fmt.Errorf("unknown isolation %q: use auto, worktree, shared or readonly", asked)
}

// newIDLocked makes a unique id from a name or the work kind.
func (t *Tree) newIDLocked(name, work string) string {
	stem := strings.Trim(slugRE.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(stem) > 24 {
		stem = strings.Trim(stem[:24], "-")
	}
	if stem == "" || stem == t.d.Root {
		stem = work
	}
	for i := 1; ; i++ {
		id := stem + "-" + strconv.Itoa(i)
		if _, live := t.nodes[id]; !live && !t.used[id] && workspace.ValidateAgentID(id) == nil {
			return id
		}
	}
}

// Send gives an idle (or failed, or cancelled) child another turn. With sync, a worktree child's tree is first brought up
// to its parent's current files; the files that conflicted are named in the prompt.
func (t *Tree) Send(ctx context.Context, caller, id, prompt string, sync bool) (*Node, error) {
	if strings.TrimSpace(prompt) == "" {
		return nil, errors.New("send needs a prompt")
	}
	if t.broke() { // before the lock: the spend is read through the tree's own snapshot
		return nil, fmt.Errorf("the session's budget of $%.2f is spent: no more turns; finish with what you have", t.d.Budget())
	}
	t.mu.Lock()
	n, err := t.childLocked(caller, id)
	if err != nil {
		t.mu.Unlock()
		return nil, err
	}
	switch n.state {
	case StateRunning, StateQueued:
		t.mu.Unlock()
		return nil, fmt.Errorf("%s is %s; wait for it (action wait) or cancel it before sending another prompt", id, n.state)
	}
	if n.discarded {
		t.mu.Unlock()
		return nil, fmt.Errorf("%s was discarded; start a new agent", id)
	}
	wasClosed := n.state == StateClosed
	if wasClosed {
		if err := t.openLimitsLocked(caller); err != nil {
			t.mu.Unlock()
			return nil, fmt.Errorf("cannot resume %s: %w", id, err)
		}
	}
	n.state = StateQueued
	if wasClosed {
		n.discarded, n.closing = false, false
	}
	t.mu.Unlock()
	t.reclaim(ctx, n)
	if (sync || n.scratch()) && n.wt != nil { // a reviewer looks at the work as it is now
		parentDir := t.dirOf(caller)
		base, conflicts, err := t.d.Trees.Rebase(ctx, n.wt, n.base, parentDir)
		if err != nil {
			if wasClosed {
				t.mu.Lock()
				n.closing = true
				t.mu.Unlock()
				t.setState(n, StateClosed, nil)
			} else {
				t.setState(n, StateIdle, nil)
			}
			return nil, fmt.Errorf("could not bring %s up to date: %w", id, err)
		}
		_ = n.wt.SetBase(ctx, base)
		t.mu.Lock()
		n.base = base
		t.mu.Unlock()
		if len(conflicts) > 0 {
			prompt = "[harness] Your tree was brought up to date with your parent's files. These files conflicted with your parent's changes: a text file holds conflict markers (<<<<<<< / >>>>>>>), any other keeps your version: " +
				strings.Join(conflicts, ", ") + ". Resolve them first.\n\n" + prompt
		} else {
			prompt = "[harness] Your tree was brought up to date with your parent's files.\n\n" + prompt
		}
	}
	prompt = sendFrame(n, caller) + prompt
	t.mu.Lock()
	if (n.restored || wasClosed) && !n.told {
		n.told = true
		note := "[harness] Your conversation is as it was"
		if n.restored {
			note = "[harness] This session was resumed. Your conversation is as it was"
		}
		if n.Isolation == IsoWorktree {
			note += "; your worktree may have been made again from your parent's current files, so check that your earlier changes are there before you rely on them"
		}
		prompt = note + ".\n\n" + prompt
	}
	if wasClosed {
		t.mu.Unlock()
		t.reopen(n)
		t.mu.Lock()
	}
	n.startConnect(t)
	n.pending = append(n.pending, prompt)
	t.queue = append(t.queue, n.ID)
	t.emitLocked(EventState, n.ID, map[string]any{"state": StateQueued})
	t.scheduleLocked()
	t.mu.Unlock()
	return n, nil
}

// sendFrame heads a later prompt to a child: it names the child and who writes to it. A forked child's conversation holds its
// parent's turns, the person's messages among them, and a later prompt with no frame reads like one more message from the person:
// the child would take its parent's place. The frame restates who the child is on every turn after its first.
func sendFrame(n *Node, caller string) string {
	from := "your parent " + caller
	if caller != n.Parent {
		from = caller + ", an agent above your parent in the tree"
	}
	return fmt.Sprintf("[harness] A message to you, child agent %s, from %s (not from the person):\n\n", n.ID, from)
}

// childLocked returns a child of caller (any descendant for the root).
func (t *Tree) childLocked(caller, id string) (*Node, error) {
	n := t.nodes[id]
	if n == nil {
		return nil, fmt.Errorf("no agent %s; your children are: %s", id, t.childNamesLocked(caller))
	}
	if n.Parent != caller {
		return nil, fmt.Errorf("%s is not your child; your children are: %s", id, t.childNamesLocked(caller))
	}
	return n, nil
}

// childNamesLocked lists caller's open children.
func (t *Tree) childNamesLocked(caller string) string {
	var ids []string
	for _, id := range t.order {
		if n := t.nodes[id]; n.Parent == caller && n.state != StateClosed {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return "none"
	}
	return strings.Join(ids, ", ")
}

// dirOf returns an agent's working directory.
func (t *Tree) dirOf(id string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n := t.nodes[id]; n != nil {
		return n.Dir
	}
	return t.d.RootDir
}

// scheduleLocked starts queued turns while the caps allow.
func (t *Tree) scheduleLocked() {
	if t.closed {
		return
	}
	busy := 0
	for _, v := range t.running {
		busy += v
	}
	var rest []string
	for _, id := range t.queue {
		n := t.nodes[id]
		if n == nil || len(n.pending) == 0 || n.state == StateClosed {
			continue
		}
		if n.state == StateRunning || busy >= t.pol.MaxConcurrent || (n.rule.MaxConcurrent > 0 && t.running[n.Model] >= n.rule.MaxConcurrent) {
			rest = append(rest, id)
			continue
		}
		prompt := n.pending[0]
		n.pending = n.pending[1:]
		n.state = StateRunning
		n.turns++
		n.text.Reset()
		n.stop, n.err, n.dropped = "", "", false
		if c := t.changed[n.Parent]; c != nil && n.Work == WorkReview {
			n.saw = c.writes
		}
		t.running[n.Model]++
		busy++
		ctx, cancel := context.WithCancel(t.ctx)
		n.cancel = cancel
		t.emitLocked(EventState, n.ID, map[string]any{"state": StateRunning, "turn": n.turns})
		t.turning.Add(1)
		turn := n.turns
		go func() {
			defer t.turning.Done()
			defer cancel() // this turn's own context: by the time it ends, n.cancel may already be the next turn's
			t.turn(ctx, n, prompt, turn)
		}()
		if len(n.pending) > 0 {
			rest = append(rest, id)
		}
	}
	t.queue = rest
}

// turn runs one prompt on a child and records how it ended.
func (t *Tree) turn(ctx context.Context, n *Node, prompt string, turn int) {
	// a message the child's last turn left unfinished (a cancel, a request that failed for good) sends neither its end nor a reset:
	// the display is told to drop it before this turn's words, on the same channel, so they are not glued to it
	if r, ok := t.d.UI.(agent.Resetter); ok {
		r.Reset(n.ID)
	}
	var res acp.PromptResponse
	var err error
	select {
	case <-n.ready:
		err = n.connErr // written before ready was closed
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err == nil && ctx.Err() == nil {
		// cancelled while it connected: the cancel could not reach a connection that was not made, so the prompt is not sent
		t.mu.Lock()
		dropped := n.dropped
		t.mu.Unlock()
		if dropped {
			err = context.Canceled
		}
	}
	if err == nil && ctx.Err() == nil {
		if t.d.OnStart != nil && n.turns == 1 {
			if extra := strings.TrimSpace(t.d.OnStart(ctx, n.ID, n.role(), prompt)); extra != "" {
				prompt += "\n\n" + extra
			}
		}
		res, err = n.client.Prompt(ctx, n.session, prompt)
	}
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	t.mu.Lock()
	report := strings.TrimSpace(n.text.String())
	if r, ok := res.Meta["sleipnir/report"].(string); ok && strings.TrimSpace(r) != "" {
		report = strings.TrimSpace(r)
	}
	if c, ok := res.Meta["sleipnir/cost"].(float64); ok && c > n.cost {
		n.cost = c
	}
	n.report, n.stop = report, res.StopReason
	state := StateIdle
	switch {
	case errors.Is(err, context.Canceled) || res.StopReason == acp.StopCancelled:
		state, n.stop = StateCancelled, acp.StopCancelled
	case err != nil:
		state, n.err = StateFailed, err.Error()
	default:
		if e, ok := res.Meta["sleipnir/error"].(string); ok && e != "" {
			state, n.err = StateFailed, e
		}
	}
	closed := n.state == StateClosed // its parent closed it while the turn ran: what it wrote is not merged
	t.mu.Unlock()
	// A turn the budget ended has no one left to send it back: what it wrote goes where one agent's own would already be.
	if !closed && !n.discarded && n.AutoMerge && n.wt != nil && !n.scratch() && (state == StateIdle || state == StateFailed && t.broke()) {
		_, _ = t.mergeNode(context.WithoutCancel(ctx), n)
	}
	if t.d.TurnEnded != nil {
		t.d.TurnEnded(n.ID)
	}
	t.mu.Lock()
	t.running[n.Model]--
	if n.state == StateClosed || n.turns != turn {
		// Closed while the turn ran, or a replacement turn was queued: the child's state belongs to the closed
		// state or the replacement, and its slot is free. Whoever waited on this turn is let go.
		waiters := n.waiters
		n.waiters = nil
		t.scheduleLocked()
		t.mu.Unlock()
		for _, w := range waiters {
			close(w)
		}
		return
	}
	n.state = state
	n.unread = true
	n.finished = t.d.Now()
	data := map[string]any{"state": state, "turn": n.turns, "stop": n.stop, "report": oneLine(n.report, 2000), "cost_usd": n.cost}
	if n.err != "" {
		data["error"] = oneLine(n.err, 500)
	}
	t.emitLocked(EventState, n.ID, data)
	waiters := n.waiters
	n.waiters = nil
	parent, child := n.Parent, n.ID
	notify := len(waiters) == 0 && t.d.Notify != nil
	summary := ""
	if notify {
		summary = t.reportLineLocked(n)
	}
	t.scheduleLocked()
	t.mu.Unlock()
	for _, w := range waiters {
		close(w)
	}
	if notify {
		t.d.Notify(parent, child, summary)
	}
}

// role is the permission role a child runs under: its definition's, read-only, or a worker's.
func (n *Node) role() string {
	switch {
	case n.Definition != "":
		return n.Definition
	case n.Isolation == IsoReadOnly:
		return ReadOnlyRole
	}
	return "worker"
}

// mergeNode merges a worktree child's changes into its parent's directory and records the outcome.
func (t *Tree) mergeNode(ctx context.Context, n *Node) (*MergeResult, error) {
	parentDir := t.dirOf(n.Parent)
	t.mu.Lock()
	wrote := maps.Clone(n.wrote)
	t.mu.Unlock()
	// A file nobody was seen writing (a shell command's, an external agent's) is the child's own work.
	by := func(rel string) []string {
		if a := wrote[rel]; len(a) > 0 {
			return a
		}
		return []string{n.ID}
	}
	res, err := t.d.Trees.Merge(ctx, n.wt, n.base, parentDir, by)
	var baseErr error
	if err == nil && len(res.Conflicts) == 0 && res.Head != "" && res.Head != n.base {
		baseErr = n.wt.SetBase(ctx, res.Head) // for a later run that takes the tree back
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err == nil && len(res.Conflicts) == 0 {
		into := t.treeOfLocked(n.Parent) // nil for the person's checkout, which the checkpoint store keeps the authors of
		for _, rel := range res.Applied {
			delete(n.wrote, rel)
			if into != nil {
				for _, a := range by(rel) {
					into.wrote = noteAuthor(into.wrote, rel, a)
				}
			}
		}
	}
	if err != nil {
		n.merge = &MergeResult{}
		t.emitLocked(EventMerge, n.ID, map[string]any{"error": err.Error()})
		n.report += "\n\n[harness] Merging this agent's changes into its parent's directory failed: " + err.Error()
		return nil, err
	}
	n.merge = res
	if len(res.Conflicts) == 0 && res.Head != "" {
		n.base = res.Head // later merges bring only what changed since
	}
	data := map[string]any{"applied": res.Applied, "conflicts": res.Conflicts, "into": n.Parent}
	if baseErr != nil {
		// this run goes on from the new base; a resumed session would measure the child's changes from the older one
		data["base_error"] = "the merged state was not recorded for a resumed session: " + baseErr.Error()
	}
	t.emitLocked(EventMerge, n.ID, data)
	if len(res.Applied) > 0 && len(res.Conflicts) == 0 {
		t.noteMergeLocked(n, len(res.Applied))
	}
	return res, nil
}

// Merge merges a worktree child's changes into the caller's directory now.
func (t *Tree) Merge(ctx context.Context, caller, id string) (*MergeResult, error) {
	t.mu.Lock()
	n, err := t.childLocked(caller, id)
	t.mu.Unlock()
	if err != nil {
		return nil, err
	}
	t.reclaim(ctx, n)
	t.mu.Lock()
	if n.wt == nil && n.restored && n.Isolation == IsoWorktree {
		err = fmt.Errorf("%s has no worktree since the session was resumed: there is nothing to merge", id)
	}
	if err == nil && n.wt == nil {
		err = fmt.Errorf("%s works in your directory (isolation %s): its changes are already there", id, n.Isolation)
	}
	if err == nil && n.scratch() {
		err = fmt.Errorf("%s reviewed a copy, which is never merged: make the changes it reports yourself", id)
	}
	if err == nil && (n.state == StateRunning || n.state == StateQueued) {
		err = fmt.Errorf("%s is still working; wait for it first", id)
	}
	t.mu.Unlock()
	if err != nil {
		return nil, err
	}
	res, err := t.mergeNode(ctx, n)
	if err != nil {
		return nil, fmt.Errorf("the merge failed: %w", err)
	}
	return res, nil
}

// Wait blocks until the named children (or all of caller's running and queued children) have finished their turns, or
// with any, until one has. It returns their statuses (reports included) and marks the reports read.
func (t *Tree) Wait(ctx context.Context, caller string, ids []string, any bool) ([]Status, error) {
	t.mu.Lock()
	var targets []*Node
	if len(ids) == 0 {
		for _, id := range t.order {
			n := t.nodes[id]
			if n.Parent == caller && (n.state == StateRunning || n.state == StateQueued || n.unread) {
				targets = append(targets, n)
			}
		}
	} else {
		for _, id := range ids {
			n, err := t.childLocked(caller, id)
			if err != nil {
				t.mu.Unlock()
				return nil, err
			}
			targets = append(targets, n)
		}
	}
	if len(targets) == 0 {
		t.mu.Unlock()
		return nil, nil
	}
	var chans []chan struct{}
	ready := 0
	for _, n := range targets {
		if n.state == StateRunning || n.state == StateQueued {
			ch := make(chan struct{})
			n.waiters = append(n.waiters, ch)
			chans = append(chans, ch)
		} else {
			ready++
		}
	}
	// An agent that waits for its children does no work: its slot is theirs meanwhile. Kept, it would keep them queued for good once
	// the parents that wait are as many as the cap.
	parent := t.nodes[caller]
	blocks := parent != nil && len(chans) > 0 && !(any && ready > 0)
	if blocks {
		if parent.waiting++; parent.waiting == 1 {
			t.running[parent.Model]--
			t.scheduleLocked()
		}
	}
	t.mu.Unlock()
	if !(any && ready > 0) {
		if any {
			agg := make(chan struct{}, len(chans))
			for _, ch := range chans {
				go func(ch chan struct{}) {
					select {
					case <-ch:
						agg <- struct{}{}
					case <-ctx.Done():
					}
				}(ch)
			}
			if len(chans) > 0 {
				select {
				case <-agg:
				case <-ctx.Done():
				}
			}
		} else {
			for _, ch := range chans {
				select {
				case <-ch:
				case <-ctx.Done():
				}
			}
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	// A wait that ended before a child did (its timeout, the caller's turn interrupted) is no longer waiting: the child's end is
	// announced to its parent as if nobody had waited.
	for _, n := range targets {
		n.waiters = slices.DeleteFunc(n.waiters, func(w chan struct{}) bool { return slices.Contains(chans, w) })
	}
	if blocks {
		if parent.waiting--; parent.waiting == 0 {
			t.running[parent.Model]++ // over the cap for a moment, when a child took the slot and still works: the parent is not held up
		}
	}
	out := make([]Status, 0, len(targets))
	for _, n := range targets {
		st := t.statusLocked(n)
		if n.state != StateRunning && n.state != StateQueued {
			n.unread = false
		} else {
			st.Report = ""
		}
		out = append(out, st)
	}
	return out, ctx.Err()
}

// Cancel stops a child's turn and everything below it.
func (t *Tree) Cancel(caller, id string) error {
	t.mu.Lock()
	n, err := t.childLocked(caller, id)
	if err != nil {
		t.mu.Unlock()
		return err
	}
	t.cancelLocked(n)
	t.mu.Unlock()
	return nil
}

// cancelLocked cancels a node's turn and its descendants'.
func (t *Tree) cancelLocked(n *Node) {
	for _, id := range t.order {
		if c := t.nodes[id]; c.Parent == n.ID {
			t.cancelLocked(c)
		}
	}
	n.pending, n.dropped = nil, true
	if n.state == StateQueued {
		n.state = StateCancelled
		n.unread = true
		t.emitLocked(EventState, n.ID, map[string]any{"state": StateCancelled})
		for _, w := range n.waiters {
			close(w)
		}
		n.waiters = nil
		return
	}
	if n.state == StateRunning {
		// the connection is read once it is made (ready is closed after connect writes it); one still being made is stopped by
		// the close itself, and its turn by the cancel below
		ready := false
		select {
		case <-n.ready:
			ready = true
		default:
		}
		if ready && n.client != nil {
			_ = n.client.Cancel(n.session)
		}
		cancel := n.cancel
		go func() {
			// The child gets a moment to stop cleanly before its turn's context ends.
			time.Sleep(3 * time.Second)
			if cancel != nil {
				cancel()
			}
		}()
	}
}

// Close suspends a child: its turn is cancelled, its connection closed and its worktree kept. It frees its slot and open
// child count and leaves the live roster, and send resumes it with its conversation. Its children are closed with it.
// discard removes it permanently: a worktree with changes that were never merged is refused unless discard is set.
func (t *Tree) Close(ctx context.Context, caller, id string, discard bool) error {
	t.mu.Lock()
	n, err := t.childLocked(caller, id)
	if err != nil {
		t.mu.Unlock()
		return err
	}
	if n.state == StateClosed && (!discard || n.discarded) {
		t.mu.Unlock()
		return nil
	}
	if discard {
		subtree := t.subtreeLocked(n)
		t.mu.Unlock()
		for _, m := range subtree {
			if m.scratch() || m.Isolation != IsoWorktree {
				continue
			}
			t.reclaim(ctx, m)
			changed, err := t.unmergedFiles(ctx, m)
			whose := m.ID
			if m != n {
				whose = m.ID + ", a child below " + id + ","
			}
			if err != nil {
				return fmt.Errorf("could not tell whether %s has changes that were never merged: %w; merge them (action merge) before discarding %s", whose, err, id)
			}
			if len(changed) > 0 {
				return fmt.Errorf("%s has changes that were never merged (%s); merge them (action merge) before discarding %s", whose, strings.Join(first(changed, 8), ", "), id)
			}
		}
		t.mu.Lock()
	}
	for _, cid := range t.order {
		if c := t.nodes[cid]; c.Parent == id && (c.state != StateClosed || discard && !c.discarded) {
			t.mu.Unlock()
			_ = t.Close(ctx, id, cid, discard)
			t.mu.Lock()
		}
	}
	wasOpen := n.state != StateClosed
	if discard {
		n.discarded = true
	}
	t.cancelLocked(n)
	if wasOpen || discard {
		n.state = StateClosed
		t.emitLocked(EventState, n.ID, map[string]any{"state": StateClosed, "discarded": discard})
	}
	t.mu.Unlock()
	t.disconnect(ctx, n)
	if discard {
		t.release(ctx, n)
	} else if n.ag != nil {
		t.mu.Lock()
		n.suspended = true
		t.mu.Unlock()
	}
	if t.d.Closed != nil {
		t.d.Closed(n.ID)
	}
	return nil
}

// reopen prepares a closed child for another turn. The rebuilt agent restores its conversation from the newest persisted
// snapshot (ChildSpec.Restore).
func (t *Tree) reopen(n *Node) {
	t.mu.Lock()
	suspended := n.suspended
	n.suspended = false
	n.connErr = nil
	n.connOnce = sync.Once{}
	n.ready = make(chan struct{})
	n.ag, n.native, n.client, n.proc, n.closeIO = nil, nil, nil, nil, nil
	t.mu.Unlock()
	if suspended {
		n.restored = true
	}
}

// openLimitsLocked checks that caller may open another child and the session may have another open child.
func (t *Tree) openLimitsLocked(caller string) error {
	open := 0
	for _, n := range t.nodes {
		if n.Parent == caller && n.state != StateClosed {
			open++
		}
	}
	if open >= t.pol.MaxChildren {
		return fmt.Errorf("you have %d open children, the most one agent may have: close finished ones (action close) before starting more", open)
	}
	if open := t.openCountLocked(); open >= t.pol.MaxTotal {
		return fmt.Errorf("this session has %d agents open, its limit: close finished ones (action close) or do the rest with the agents you have (action send)", open)
	}
	return nil
}

// openCountLocked counts the children that are not closed, the number that counts against MaxTotal.
func (t *Tree) openCountLocked() int {
	c := 0
	for _, n := range t.nodes {
		if n.state != StateClosed {
			c++
		}
	}
	return c
}

// subtreeLocked lists n and every agent below it that is not closed, deepest first.
func (t *Tree) subtreeLocked(n *Node) []*Node {
	var out []*Node
	for _, id := range t.order {
		if c := t.nodes[id]; c.Parent == n.ID && (c.state != StateClosed || c.wt != nil && !c.discarded) {
			out = append(out, t.subtreeLocked(c)...)
		}
	}
	return append(out, n)
}

// release removes a node's worktree after its connection is closed.
func (t *Tree) release(ctx context.Context, n *Node) {
	if n.wt != nil {
		_ = n.wt.Remove(context.WithoutCancel(ctx), true)
	}
}

// disconnect closes a node's connection and ends its agent; its tree stays.
func (t *Tree) disconnect(ctx context.Context, n *Node) {
	// A child that never started to connect (a restored one nobody sent work) has nothing to wait for; this also keeps it from
	// connecting afterwards.
	n.connOnce.Do(func() { close(n.ready) })
	t.mu.Lock()
	stop := n.stopConnect
	n.closing = true
	t.mu.Unlock()
	if stop != nil {
		stop() // a handshake still waiting for its answer
	}
	<-n.readyOrClosed()
	if n.native != nil {
		n.native.stop(ctx, NativeStopGrace) // its turn ends before its pipe and its agent are closed, and before the session's files go
	}
	if n.closeIO != nil {
		n.closeIO()
	}
	if n.proc != nil {
		_ = n.proc.Close(5 * time.Second)
	}
	if n.ag != nil {
		_ = n.ag.Close()
	}
}

// readyOrClosed is closed once the node's connection is set up (or failed to be).
func (n *Node) readyOrClosed() <-chan struct{} { return n.ready }

// Status lists the caller's children (all agents for the root when all is set).
func (t *Tree) Status(caller string, ids []string, all bool) []Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []Status
	for _, id := range t.order {
		n := t.nodes[id]
		if len(ids) > 0 && !slices.Contains(ids, id) {
			continue
		}
		if !(all && caller == t.d.Root) && n.Parent != caller {
			continue
		}
		st := t.statusLocked(n)
		if n.state == StateRunning || n.state == StateQueued {
			st.Report = ""
		}
		out = append(out, st)
	}
	return out
}

// statusLocked describes a node.
func (t *Tree) statusLocked(n *Node) Status {
	kids := 0
	for _, id := range t.order {
		if c := t.nodes[id]; c.Parent == n.ID && c.state != StateClosed {
			kids++
		}
	}
	return Status{ID: n.ID, Name: n.Name, Work: n.Work, Model: n.Model, State: n.state, Isolation: n.Isolation, Dir: n.Dir,
		Turns: n.turns, Stop: n.stop, Error: n.err, Report: n.report, Last: n.last, CostUSD: n.cost, Merge: n.merge, Children: kids}
}

// reportLineLocked is the note an agent gets when a child finished while it was not waiting.
func (t *Tree) reportLineLocked(n *Node) string {
	what := "finished"
	switch n.state {
	case StateFailed:
		what = "failed: " + oneLine(n.err, 200)
	case StateCancelled:
		what = "was cancelled"
	}
	return fmt.Sprintf("[harness] Your child agent %s %s. Read its report with agent action wait (id %s).", n.ID, what, n.ID)
}

// SetRootModel changes the session's model (the person's /model): the model children start on when the policy names none, and
// the root agent's family. Children already started keep theirs.
func (t *Tree) SetRootModel(ref string) {
	t.mu.Lock()
	t.d.RootModel = ref
	t.mu.Unlock()
}

// rootModel is the session's model now.
func (t *Tree) rootModel() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.d.RootModel
}

// ReportUnread reports whether child id has ended a turn whose report its parent has not read.
func (t *Tree) ReportUnread(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.nodes[id]
	return n != nil && n.unread && n.state != StateRunning && n.state != StateQueued
}

// Busy reports whether agent id is at work or waits for its turn to be.
func (t *Tree) Busy(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.nodes[id]
	return n != nil && (n.state == StateRunning || n.state == StateQueued)
}

// Running counts the agents with a turn running or queued, below an agent (all of them for "").
func (t *Tree) Running(under string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := 0
	for _, n := range t.nodes {
		if (n.state == StateRunning || n.state == StateQueued) && (under == "" || t.isBelowLocked(n, under)) {
			c++
		}
	}
	return c
}

// Unread counts the finished turns of caller's children whose reports caller has not read.
func (t *Tree) Unread(caller string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := 0
	for _, n := range t.nodes {
		if n.Parent == caller && n.unread && n.state != StateRunning && n.state != StateQueued {
			c++
		}
	}
	return c
}

// isBelowLocked reports whether n is below agent id.
func (t *Tree) isBelowLocked(n *Node, id string) bool {
	if id == t.d.Root {
		return true
	}
	for p := n.Parent; p != "" && p != t.d.Root; {
		if p == id {
			return true
		}
		pn := t.nodes[p]
		if pn == nil {
			return false
		}
		p = pn.Parent
	}
	return false
}

// BeforeAnswer is the note an agent gets when it would end its turn with children still working or reports unread; ""
// when there is nothing to say.
func (t *Tree) BeforeAnswer(id string) string {
	broke := t.broke()
	idle := t.changedNothing(id)
	t.mu.Lock()
	defer t.mu.Unlock()
	var running, unread []string
	for _, cid := range t.order {
		n := t.nodes[cid]
		if n.Parent != id {
			continue
		}
		switch {
		case n.state == StateRunning || n.state == StateQueued:
			running = append(running, cid)
		case n.unread:
			unread = append(unread, cid)
		}
	}
	if len(running) == 0 && len(unread) == 0 {
		if n := t.nodes[id]; idle && !broke && n != nil && n.nudged != n.turns {
			n.nudged = n.turns
			return "[harness] Before you answer: your part is to write files, and you have changed none. An answer ends your turn, so do the work now; if your part needs no change, say why in your answer."
		}
		return t.reviewNoteLocked(id, broke)
	}
	var b strings.Builder
	b.WriteString("[harness] Before you answer: ")
	if len(running) > 0 {
		fmt.Fprintf(&b, "%d of your child agents %s still working (%s). Wait for %s (agent action wait) and use %s, or cancel the ones you no longer need. ",
			len(running), plural(len(running), "is", "are"), strings.Join(first(running, 10), ", "), plural(len(running), "it", "them"),
			plural(len(running), "its report", "their reports"))
	}
	if len(unread) > 0 {
		fmt.Fprintf(&b, "%d finished child %s you have not read (%s): read %s with agent action wait.", len(unread),
			plural(len(unread), "agent has a report", "agents have reports"), strings.Join(first(unread, 10), ", "), plural(len(unread), "it", "them"))
	}
	return strings.TrimSpace(b.String())
}

// changedNothing reports whether id is a child whose part is to write files, working in a tree of its own, that has changed none.
func (t *Tree) changedNothing(id string) bool {
	t.mu.Lock()
	n := t.nodes[id]
	t.mu.Unlock()
	if n == nil || n.wt == nil || n.restored || n.turns > 1 || n.Work != WorkCode && n.Work != WorkDocs {
		return false
	}
	changed, err := n.wt.Changed(t.ctx)
	return err == nil && len(changed) == 0
}

// reclaim gives a restored child back the tree that the stopped run left for it, so that it can be merged, brought up to date or
// closed before the child's next turn.
func (t *Tree) reclaim(ctx context.Context, n *Node) {
	t.mu.Lock()
	need := n.restored && n.wt == nil && n.Isolation == IsoWorktree && t.d.Trees != nil
	t.mu.Unlock()
	if !need {
		return
	}
	wt, dir, err := t.d.Trees.Adopt(ctx, n.ID)
	if err != nil || wt == nil {
		return
	}
	t.mu.Lock()
	if n.wt == nil {
		n.wt, n.base, n.Dir = wt, wt.Base, dir
	}
	t.mu.Unlock()
}

// Shutdown cancels every turn and releases every child. Work that was never merged is not lost with the session: when the budget
// ended it, the work is merged into the parents, deepest first; what cannot be merged, and what any other end interrupts, stays in the
// child's tree, which a resumed session's child takes back. It returns the children whose trees it kept.
func (t *Tree) Shutdown(ctx context.Context) (kept []string) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	t.mu.Unlock()
	broke := t.broke()
	t.mu.Lock()
	nodes := make([]*Node, 0, len(t.nodes))
	for _, id := range t.order {
		n := t.nodes[id]
		if n.state != StateClosed || !n.discarded && (n.wt != nil || n.restored && n.Isolation == IsoWorktree) {
			nodes = append(nodes, n)
		}
	}
	t.mu.Unlock()
	t.stopAll()
	var wg sync.WaitGroup
	for _, n := range nodes {
		wg.Add(1)
		go func(n *Node) {
			defer wg.Done()
			t.disconnect(ctx, n)
		}(n)
	}
	wg.Wait()
	turned := make(chan struct{})
	go func() { t.turning.Wait(); close(turned) }()
	select {
	case <-turned:
	case <-ctx.Done():
	}
	slots := make(chan struct{}, shutdownWorkers)
	// A restored child that had no turn since the resume has not taken its tree back yet: take it now, so that it is removed when its
	// work was merged and kept when it was not, rather than left behind either way.
	for _, n := range nodes {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			t.reclaim(context.WithoutCancel(ctx), n)
		}()
	}
	wg.Wait()
	deepest := 0
	for _, n := range nodes {
		deepest = max(deepest, n.Depth)
	}
	for depth := deepest; depth > 0; depth-- { // a child's work reaches its parent's tree before that is merged
		for _, n := range nodes {
			if n.Depth != depth || n.wt == nil || n.scratch() {
				continue
			}
			wg.Add(1)
			slots <- struct{}{}
			go func() {
				defer func() { <-slots; wg.Done() }()
				changed, err := t.unmergedFiles(ctx, n)
				if err == nil && len(changed) == 0 {
					return
				}
				if broke && n.AutoMerge && !n.dropped {
					if res, err := t.mergeNode(ctx, n); err == nil && len(res.Conflicts) == 0 {
						return
					}
				}
				n.keep = true
				t.emit(EventWorktree, n.ID, map[string]any{"dir": n.Dir, "base": n.base, "kept": true})
			}()
		}
		wg.Wait()
	}
	for _, n := range nodes {
		if n.wt == nil {
			continue
		}
		if n.keep {
			kept = append(kept, n.ID)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if n.keep {
				_ = n.wt.Release(context.WithoutCancel(ctx))
			} else {
				_ = n.wt.Remove(context.WithoutCancel(ctx), true)
			}
		}()
	}
	wg.Wait()
	return kept
}

// shutdownWorkers is how many children's trees are compared and merged at once when the session ends.
const shutdownWorkers = 16

// unmergedFiles lists the files of a child's tree that its parent does not have.
func (t *Tree) unmergedFiles(ctx context.Context, n *Node) ([]string, error) {
	t.mu.Lock()
	wt, base := n.wt, n.base
	t.mu.Unlock()
	if wt == nil {
		return nil, nil
	}
	return t.d.Trees.Changed(ctx, wt, base)
}

// Snapshot lists every node, for the interfaces.
func (t *Tree) Snapshot() []Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Status, 0, len(t.order))
	for _, id := range t.order {
		out = append(out, t.statusLocked(t.nodes[id]))
	}
	return out
}

// ParentOf returns an agent's parent ("" for the root or an unknown id).
func (t *Tree) ParentOf(id string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n := t.nodes[id]; n != nil {
		return n.Parent
	}
	return ""
}

// emitLocked records a tree event.
func (t *Tree) emitLocked(typ, id string, data map[string]any) {
	data["id"] = id
	_, _ = t.d.Events.Emit(id, typ, data)
}

// setState changes a node's state.
func (t *Tree) setState(n *Node, state string, data map[string]any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n.state = state
	if data == nil {
		data = map[string]any{}
	}
	data["state"] = state
	t.emitLocked(EventState, n.ID, data)
}

// maxBriefRecord bounds the brief an agent.spawn event keeps: whole, so that a resumed session gives a restored child the
// role text it had.
const maxBriefRecord = 16000

// clipText clips text to n runes, keeping its lines.
func clipText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// startConnect prepares the node's connection once, in the background.
func (n *Node) startConnect(t *Tree) {
	n.connOnce.Do(func() { go t.connect(n, n.brief) })
}

// Restored is a child agent a resumed session brings back from its log.
type Restored struct {
	ID, Parent, Name, Work, Model, Isolation, Definition, Brief string
	Depth, Turns                                                int
	// State is its last state; one that was queued or running when the session stopped comes back cancelled.
	State, Stop, Report, Error string
	// ManualMerge says its parent merges its work itself.
	ManualMerge bool
	CostUSD     float64
	Discarded   bool
}

// Restore brings back the children a resumed session's log records, idle (or failed, or cancelled) with their reports. A
// restored child connects on its next turn: a Sleipnir child's conversation is restored from its snapshot (ChildSpec.Restore),
// and a worktree child gets a new worktree made from its parent's current files. Children are restored in the order given,
// parents before their children.
func (t *Tree) Restore(rs []Restored) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, r := range rs {
		if r.ID == "" || t.nodes[r.ID] != nil {
			continue
		}
		if r.Parent != t.d.Root && t.nodes[r.Parent] == nil {
			continue // its parent was not restored: it goes with it
		}
		rule := ModelRule{Ref: r.Model}
		for _, m := range t.pol.Models {
			if m.Ref == r.Model {
				rule = m
				break
			}
		}
		state := r.State
		if state == StateQueued || state == StateRunning || state == "" {
			state = StateCancelled
		}
		iso := r.Isolation
		if iso == IsoWorktree && t.d.Trees == nil {
			iso = IsoShared
		}
		parentDir := t.d.RootDir
		if p := t.nodes[r.Parent]; p != nil {
			parentDir = p.Dir
		}
		n := &Node{ID: r.ID, Parent: r.Parent, Name: r.Name, Work: r.Work, Model: r.Model, Depth: r.Depth, Isolation: iso,
			Dir: parentDir, External: rule.External(), AutoMerge: !r.ManualMerge, Definition: r.Definition, rule: rule, state: state,
			ready: make(chan struct{}), brief: r.Brief, restored: true, discarded: r.Discarded, turns: r.Turns, stop: r.Stop, report: r.Report, err: r.Error,
			cost: r.CostUSD, created: t.d.Now()}
		t.nodes[n.ID] = n
		t.order = append(t.order, n.ID)
		t.used[n.ID] = true
		data := map[string]any{"state": state, "restored": true}
		if r.Discarded {
			data["discarded"] = true
		}
		t.emitLocked(EventState, n.ID, data)
	}
}

// oneLine flattens and clips text for events.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// first returns at most n items.
func first(s []string, n int) []string {
	if len(s) > n {
		return append(append([]string(nil), s[:n]...), "…")
	}
	return s
}

// AgentOf returns a Sleipnir child's agent (nil for an external agent, or one not built yet).
func (t *Tree) AgentOf(id string) *agent.Agent {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n := t.nodes[id]; n != nil {
		return n.ag
	}
	return nil
}

// quiet reports whether an idle child can be summarized without hiding an unread report or outstanding merge.
func (n *Node) quiet() bool {
	return n.state == StateIdle && !n.unread && n.err == "" &&
		(n.merge == nil || (n.merge.Head != "" && len(n.merge.Conflicts) == 0)) &&
		(n.Isolation != IsoWorktree || n.scratch() || n.AutoMerge)
}

// Live shows open children and available slots in the prompt tail. Large groups
// of quiet children share one line; Status still lists each child individually.
func (t *Tree) Live(id string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	const maxQuietRows = 5
	quiet := 0
	for _, cid := range t.order {
		if n := t.nodes[cid]; n.Parent == id && n.quiet() {
			quiet++
		}
	}
	var b strings.Builder
	for _, cid := range t.order {
		n := t.nodes[cid]
		if n.Parent != id || n.state == StateClosed || (quiet > maxQuietRows && n.quiet()) {
			continue
		}
		state := n.state
		if n.unread && state != StateRunning && state != StateQueued {
			state += ", report unread"
		}
		fmt.Fprintf(&b, "- %s (%s, %s): %s\n", n.ID, n.Work, n.Model, state)
	}
	if quiet > maxQuietRows {
		fmt.Fprintf(&b, "%d idle agents with reports read. Use agent action status for the full list.\n", quiet)
	}
	var slots string
	if t.d.Slots != nil {
		slots = t.d.Slots()
	}
	switch {
	case b.Len() == 0 && slots == "":
		return ""
	case b.Len() == 0:
		return "<live agents>\nFree request slots now: " + slots + "\n</live>"
	case slots == "":
		return "<live agents>\nYour child agents:\n" + b.String() + "</live>"
	}
	return "<live agents>\nYour child agents:\n" + b.String() + "Free request slots now: " + slots + "\n</live>"
}
