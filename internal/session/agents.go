package session

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/anemos-labs/sleipnir/internal/acpreg"
	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/gitx"
	"github.com/anemos-labs/sleipnir/internal/hooks"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/plugin"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/tree"
	"github.com/anemos-labs/sleipnir/internal/workspace"
)

// RootAgent is the id of the agent the person talks to.
const RootAgent = "main"

// agentRole is the permission role of the agent the person talks to and of every writing child (a read-only child has
// tree.ReadOnlyRole).
const agentRole = "worker"

// AgentPolicy turns the configuration's agents section into the tree's policy, with the session's options over it.
func AgentPolicy(c config.Agents) tree.Policy {
	p := tree.Policy{MaxConcurrent: c.MaxConcurrent, MaxTotal: c.MaxTotal, MaxDepth: c.MaxDepth, MaxChildren: c.MaxChildren, Off: c.Off, Review: c.Review,
		Frontier: tree.FrontierPolicy{On: c.Frontier.Enabled, Agents: append([]string(nil), c.Frontier.Agents...), Access: c.Frontier.Access,
			MaxCalls: c.Frontier.MaxCalls, Guidance: c.Frontier.Guidance}}
	for _, m := range c.Models {
		p.Models = append(p.Models, tree.ModelRule{Ref: m.Model, Work: append([]string(nil), m.Work...), MaxConcurrent: m.MaxConcurrent, Family: m.Family,
			Command: m.Command, Args: append([]string(nil), m.Args...)})
	}
	return p
}

// AgentLimits are adjustments of a delegation policy that the command line makes, each over the matching field of the policy the
// session reads. A zero field changes nothing.
type AgentLimits struct {
	// MaxConcurrent replaces the policy's cap on children running at once (--agents-max).
	MaxConcurrent int
	// MaxDepth replaces how deep delegation goes (--agents-depth).
	MaxDepth int
	// Models, when not empty, replaces the policy's models, in order (--agent-model MODEL=WORK,...).
	Models []tree.ModelRule
	// Off turns delegation off (--no-agents).
	Off bool
	// Review, when set, replaces the review mode (--review: cross-family, any or off).
	Review string
	// Frontier turns frontier help on (--frontier); FrontierAccess, FrontierCalls and FrontierGuidance, when set, replace what it
	// lets the frontier agent see (--frontier-access), how many questions (--frontier-calls) and when to ask (--frontier-guidance).
	Frontier         bool
	FrontierAccess   string
	FrontierCalls    int
	FrontierGuidance string
}

// Apply returns p with the limits over it.
func (l AgentLimits) Apply(p tree.Policy) tree.Policy {
	if l.MaxConcurrent > 0 {
		p.MaxConcurrent = l.MaxConcurrent
	}
	if l.MaxDepth > 0 {
		p.MaxDepth = l.MaxDepth
	}
	if len(l.Models) > 0 {
		p.Models = make([]tree.ModelRule, len(l.Models))
		for i, m := range l.Models {
			p.Models[i] = tree.ModelRule{Ref: m.Ref, Work: append([]string(nil), m.Work...), MaxConcurrent: m.MaxConcurrent,
				Command: m.Command, Args: append([]string(nil), m.Args...)}
		}
	}
	if l.Off {
		p.Off = true
	}
	if l.Review != "" {
		p.Review = l.Review
	}
	if l.Frontier {
		p.Frontier.On = true
	}
	if l.FrontierAccess != "" {
		p.Frontier.Access = l.FrontierAccess
	}
	if l.FrontierCalls > 0 {
		p.Frontier.MaxCalls = l.FrontierCalls
	}
	if g := strings.TrimSpace(l.FrontierGuidance); g != "" {
		p.Frontier.Guidance = g
	}
	return p
}

// Flags are the command-line flags that give these limits: --agents-max, --agents-depth, one --agent-model per model
// (MODEL=WORK,WORK or the model alone for any work) and --no-agents.
func (l AgentLimits) Flags() []string {
	var f []string
	if l.MaxConcurrent > 0 {
		f = append(f, "--agents-max", strconv.Itoa(l.MaxConcurrent))
	}
	if l.MaxDepth > 0 {
		f = append(f, "--agents-depth", strconv.Itoa(l.MaxDepth))
	}
	for _, m := range l.Models {
		v := m.Ref
		if len(m.Work) > 0 {
			v += "=" + strings.Join(m.Work, ",")
		}
		f = append(f, "--agent-model", v)
	}
	if l.Off {
		f = append(f, "--no-agents")
	}
	if l.Review != "" {
		f = append(f, "--review", l.Review)
	}
	if l.Frontier {
		f = append(f, "--frontier")
	}
	if l.FrontierAccess != "" {
		f = append(f, "--frontier-access", l.FrontierAccess)
	}
	if l.FrontierCalls > 0 {
		f = append(f, "--frontier-calls", strconv.Itoa(l.FrontierCalls))
	}
	if g := strings.TrimSpace(l.FrontierGuidance); g != "" {
		f = append(f, "--frontier-guidance", g)
	}
	return f
}

// agentPolicy is the session's delegation policy: Options.Agents when set, else the configuration's, with Options.AgentLimits
// over it. Frontier help is the configuration's whatever Options.Agents holds (only the person's file and the session's limits set
// it). With the agents plugin off no agent may delegate.
func (s *Session) agentPolicy() tree.Policy {
	p := AgentPolicy(s.cfg.Agents)
	if s.opts.Agents != nil {
		frontier := p.Frontier
		p = *s.opts.Agents
		p.Frontier = frontier
		// A saved policy cannot undo a decision to disable delegation since the last run.
		if s.opts.Resume != "" && s.cfg.Agents.Off {
			p.Off = true
		}
	}
	p = s.opts.AgentLimits.Apply(p)
	if !s.pluginOn(plugin.Agents) {
		p.Off = true
	}
	return s.applySheets(p)
}

// treesDir is where the session keeps its children's worktrees.
func (s *Session) treesDir() string { return filepath.Join(WorktreesDir(s.opts.Home), s.ID) }

// childModels resolves and caches the provider and model of each model a child may run on.
type childModels struct {
	mu   sync.Mutex
	byID map[string]childModel
}

// childModel is one resolved model.
type childModel struct {
	p provider.Provider
	m cost.Model
}

// modelFor returns the provider and model of a policy ref: the session's own for its ref (or with no rules), else the
// configured provider of the ref.
func (s *Session) modelFor(ctx context.Context, ref string) (provider.Provider, cost.Model, error) {
	if ref == "" || ref == s.modelRef || ref == s.Model.ID {
		return s.Provider, s.Model, nil
	}
	s.children.mu.Lock()
	defer s.children.mu.Unlock()
	if s.children.byID == nil {
		s.children.byID = map[string]childModel{}
	}
	if c, ok := s.children.byID[ref]; ok {
		return c.p, c.m, nil
	}
	mr, err := ResolveModel(s.cfg, ref)
	if err != nil {
		return nil, cost.Model{}, err
	}
	p, m, err := s.clientFor(mr)
	if err != nil {
		return nil, cost.Model{}, err
	}
	m = s.describe(ctx, p, m)
	s.children.byID[ref] = childModel{p: p, m: m}
	return p, m, nil
}

// buildTree makes the session's agent tree. mk builds an agent from a configuration the caller completes; the tree uses it
// for every child.
func (s *Session) buildTree(ctx context.Context, mk func(id, role string, roleL *kv.Layer, p provider.Provider, m cost.Model, dir, root string, sink agent.Sink, isTree bool) (*agent.Agent, error)) error {
	pol := s.resolveExternal(ctx, s.agentPolicy())
	var trees *tree.Trees
	if repo, err := gitx.Open(s.opts.Cwd); err == nil {
		if head, herr := repo.Head(ctx); herr == nil && head != "" {
			sub := ""
			if rel, err := filepath.Rel(evalLoose(repo.Root()), evalLoose(s.opts.Cwd)); err == nil && rel != "." && filepath.IsLocal(rel) {
				sub = filepath.ToSlash(rel)
			}
			trees = &tree.Trees{Mgr: &workspace.Manager{Repo: repo, Dir: s.treesDir(), Prefix: "sleipnir/" + s.ID, Exclusive: dirLocks,
				OnEvent: workspace.EmitTo(s.Log)}, Subdir: sub}
			if s.Ckpt != nil {
				// A merge into the person's checkout is checkpointed so that /rewind undoes it; one into a child's own worktree is
				// that child's work in progress, not a change to the checkout.
				root := evalLoose(s.opts.Root)
				own := func(p string) bool { return inside(root, evalLoose(p)) }
				trees.BeforeWrite = func(agentID, p string) {
					if own(p) {
						_ = s.Ckpt.Before(agentID, p)
					}
				}
				trees.AfterWrite = func(agentID, p string) {
					if own(p) {
						s.Ckpt.After(agentID, p)
					}
				}
			}
		}
	}
	life, stop := context.WithCancel(context.WithoutCancel(ctx))
	s.treeStop = stop
	root := s.modelRef
	if root == "" {
		root = s.Model.ID
	}
	t, err := tree.New(life, tree.Deps{
		Policy: pol, Frontier: s.frontierHelp(ctx), Root: RootAgent, RootDir: s.opts.Cwd, RootModel: root, Trees: trees, UI: s.opts.Sink, Events: s.Log, Perm: s.agentPerm(),
		ExternalEnv: func() []string { return append(externalEnv(), s.git.external()...) },
		NoExternal: func() string {
			if s.Sandbox() != nil {
				return "this session's commands run in a sandbox, and an external agent would run on the host, outside it; pick a native model"
			}
			return ""
		}, Spent: s.cost, Budget: s.Budget, Reserved: s.usedAgentIDs(),
		Notify:     s.notifyAgent,
		Slots:      s.freeSlots,
		Assignment: func(spec tree.ChildSpec) string { return childAssignment(spec, pol.WithDefaults().MaxDepth) },
		Snapshot:   s.agentSnapshot,
		Definition: s.definition, Definitions: s.definitionNames,
		OnStart:   s.childStarted,
		Attached:  s.childAttached,
		TurnEnded: s.shell.EndAgent,
		Closed: func(id string) {
			s.shell.CloseAgent(id)
			s.childClosed(id)
		},
		Build: func(ctx context.Context, spec tree.ChildSpec, sink agent.Sink) (*agent.Agent, error) {
			p, m, err := s.modelFor(ctx, spec.Rule.Ref)
			if err != nil {
				return nil, err
			}
			role := agentRole
			if spec.ReadOnly {
				role = tree.ReadOnlyRole
			}
			if spec.Definition != "" {
				// The definition's permission profile (registered under its name, read-only held to plan mode) applies.
				role = spec.Definition
			}
			if spec.Tree && s.Perm != nil {
				s.Perm.Confine(spec.ID, spec.Root)
			}
			roleL := childRoleLayer
			var parent *agent.Agent
			if spec.Fork {
				if spec.Parent == RootAgent {
					parent = s.Main()
				} else {
					parent = s.Tree.AgentOf(spec.Parent)
				}
				if parent != nil && m.ContextTokens > 0 {
					// A parent context the child's model could barely hold would be compacted, mechanically, on the child's first
					// request: the child starts with its assignment alone instead.
					if pt := parent.PromptTokens(); pt > m.ContextTokens/2 {
						s.notice(spec.ID, fmt.Sprintf("the parent's context (%dk tokens) is more than half of %s's window (%dk), so the child starts with its assignment alone, not forked", pt/1000, m.ID, m.ContextTokens/1000))
						parent = nil
					}
				}
				if parent != nil {
					// The parent's role layer, byte for byte: with the same model the child's prompt then repeats the parent's up
					// to the fork, and the provider serves all of it from its cache.
					roleL = parent.Stack().RoleL
				}
			}
			a, err := mk(spec.ID, role, roleL, p, m, spec.Dir, spec.Root, sink, spec.Tree)
			if err != nil {
				return a, err
			}
			if parent != nil && !spec.Restore {
				from := spec.ForkFrom
				if from == nil {
					snap := parent.Snapshot()
					from = &snap
				}
				if ferr := a.ForkAt(*from, spec.Call, forkNote(spec)); ferr != nil {
					s.notice(spec.ID, "the child could not be forked from its parent's context, so it starts with its assignment alone: "+ferr.Error())
				}
				return a, nil
			}
			if !spec.Restore {
				return a, nil
			}
			// A child a resumed session brought back continues its conversation; one that never saved a snapshot starts afresh.
			if snap, serr := agent.LatestSnapshot(s.Dir, spec.ID); serr == nil {
				if rerr := a.Restore(*snap); rerr != nil {
					s.notice(spec.ID, "resume: the child's conversation could not be restored, so it starts afresh: "+rerr.Error())
				} else {
					s.deferArchive(spec.ID, spec.ID, "resume: the child's archive could not be re-indexed, so recall of its folded turns may miss: ")
				}
			}
			return a, nil
		},
	})
	if err != nil {
		stop()
		return fmt.Errorf("agents: %w", err)
	}
	s.Tree = t
	if s.opts.Resume != "" {
		t.Restore(s.restoredChildren())
		t.RestoreAsked(s.restoredAsks())
	}
	return nil
}

// recordKeptTrees says in the log where the worktrees are that hold work no one merged (the clean-up of stored sessions finds them by
// it), once per session, and tells the person.
func (s *Session) recordKeptTrees(ctx context.Context, kept []string) {
	if rec, err := readIsolation(s.Dir); rec == nil && err == nil {
		if repo, err := gitx.Open(s.opts.Cwd); err == nil {
			if head, err := repo.Head(ctx); err == nil {
				_, _ = s.Log.Emit("", isolationEvent, isolationRecord{Version: 1, Root: repo.Root(), Cwd: s.opts.Cwd, Dir: s.treesDir(), Prefix: "sleipnir/" + s.ID, Base: head})
			}
		}
	}
	s.notice("", fmt.Sprintf("work that was not merged is kept for %s: resume the session to go on with it", strings.Join(kept, ", ")))
}

// restoredChildren reads a resumed session's log for the children of its tree: each one's start record and its last state, in
// the order they were started (parents before their children).
// restoredAsks are the frontier agents of the questions the session's log records it spent (tree.EventAsk), in order.
func (s *Session) restoredAsks() []string {
	var out []string
	_ = events.ScanFilter(filepath.Join(s.Dir, "events.jsonl"), events.Types(tree.EventAsk), func(e events.Event) error {
		if e.Type != tree.EventAsk {
			return nil
		}
		var p struct{ Frontier string }
		if json.Unmarshal(e.Data, &p) == nil {
			out = append(out, p.Frontier)
		}
		return nil
	})
	return out
}

func (s *Session) restoredChildren() []tree.Restored {
	byID := map[string]*tree.Restored{}
	var order []string
	_ = events.ScanFilter(filepath.Join(s.Dir, "events.jsonl"), events.Types(tree.EventSpawn, tree.EventState), func(e events.Event) error {
		switch e.Type {
		case tree.EventSpawn:
			var p struct {
				ID, Parent, Name, Work, Model, Isolation, Definition, Brief string
				Depth                                                       int
				ManualMerge                                                 bool `json:"manual_merge"`
			}
			if json.Unmarshal(e.Data, &p) != nil || p.ID == "" {
				return nil
			}
			if _, ok := byID[p.ID]; !ok {
				order = append(order, p.ID)
			}
			byID[p.ID] = &tree.Restored{ID: p.ID, Parent: p.Parent, Name: p.Name, Work: p.Work, Model: p.Model, Isolation: p.Isolation,
				Definition: p.Definition, Brief: p.Brief, Depth: p.Depth, ManualMerge: p.ManualMerge}
		case tree.EventState:
			var p struct {
				ID, State, Stop, Report, Error string
				Turn                           int
				CostUSD                        float64 `json:"cost_usd"`
				Discarded                      bool    `json:"discarded"`
			}
			if json.Unmarshal(e.Data, &p) != nil {
				return nil
			}
			r := byID[p.ID]
			if r == nil {
				return nil
			}
			r.State = p.State
			r.Discarded = p.Discarded
			if p.Turn > 0 {
				r.Turns = p.Turn
			}
			if p.State == tree.StateIdle || p.State == tree.StateFailed || p.State == tree.StateCancelled {
				r.Stop, r.Report, r.Error = p.Stop, p.Report, p.Error
			}
			if p.CostUSD > r.CostUSD {
				r.CostUSD = p.CostUSD
			}
		}
		return nil
	})
	out := make([]tree.Restored, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	return out
}

// usedAgentIDs lists every agent id a resumed session's log already holds, so that no new child takes one of them.
func (s *Session) usedAgentIDs() []string {
	if s.opts.Resume == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	// the agent of every line, read from its envelope: no event is decoded
	_ = events.ScanFilter(filepath.Join(s.Dir, "events.jsonl"), func(h events.Head) bool {
		if h.Agent != "" && h.Agent != RootAgent && !seen[h.Agent] {
			seen[h.Agent] = true
			out = append(out, h.Agent)
		}
		return false
	}, func(events.Event) error { return nil })
	return out
}

// childRoleLayer is the role layer of a child: every agent's (agentPin).
var childRoleLayer = roleLayer

// definition looks up a loaded agent definition by name for the tree.
func (s *Session) definition(name string) (tree.Definition, bool) {
	if s.ext == nil {
		return tree.Definition{}, false
	}
	for _, d := range s.ext.defs {
		if d.Name == name {
			return tree.Definition{Name: d.Name, Description: d.Description, Instructions: d.Pin, Model: d.Model, ReadOnly: d.ReadOnly}, true
		}
	}
	return tree.Definition{}, false
}

// definitionNames names the loaded agent definitions.
func (s *Session) definitionNames() []string {
	if s.ext == nil {
		return nil
	}
	var out []string
	for _, d := range s.ext.defs {
		out = append(out, d.Name)
	}
	return out
}

// definitionsContext lists the loaded agent definitions for the shared context ("" when there are none), so an agent knows which
// it can start a child from.
func (s *Session) definitionsContext() string {
	if s.ext == nil || len(s.ext.defs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Agent definitions you can start a child from (agent action spawn, definition NAME):")
	for _, d := range s.ext.defs {
		b.WriteString("\n- " + d.Name)
		if d.Description != "" {
			b.WriteString(": " + d.Description)
		}
		if d.ReadOnly {
			b.WriteString(" (read-only)")
		}
	}
	return b.String()
}

// childStarted fires a SubagentStart hook before a child's first turn; the hook's additional context is added to that turn's
// prompt.
func (s *Session) childStarted(ctx context.Context, id, role, prompt string) string {
	if s.hookAdapter == nil {
		return ""
	}
	res := s.hookAdapter.fire(ctx, hooks.Event{Name: hooks.SubagentStart, Agent: id, Role: role, Extra: map[string]any{"prompt": clip(prompt, 4000)}})
	return res.AdditionalContext
}

// childAttached gives a child the session's tool list as it stands, right after it is attached: a tool group a load published
// while the child was being built reached the registry, but the child's own list was frozen before that, and syncToolsAll
// skipped a child that was not attached yet; this closes the window. The install is monotonic on the session's tool-list
// generation: a load that publishes a newer list while this runs wins, and the child is never left on an older one.
func (s *Session) childAttached(id string, ag *agent.Agent) {
	if ag == nil {
		return
	}
	s.childMu.Lock()
	if s.childAgents == nil {
		s.childAgents = map[string]*agent.Agent{}
	}
	s.childAgents[id] = ag
	s.childMu.Unlock()
	specs, gen := s.currentSpecs() // the list and its generation as one snapshot: a load cannot slip in between the two reads
	if len(specs) == 0 {
		return
	}
	s.syncToolsTo(ag, specs, gen, "the session's tool list")
}

// childClosed forgets a child that ended: its agent is gone, and the session must not keep it reachable through the
// tool-generation map (the tree tells it by id, so the agent is remembered at attach time).
func (s *Session) childClosed(id string) {
	s.childMu.Lock()
	ag := s.childAgents[id]
	delete(s.childAgents, id)
	s.childMu.Unlock()
	s.forgetAgent(ag)
}

// externalEnv is what an external ACP agent starts with: the parent's environment without Sleipnir's own secrets (its provider
// keys, which reach Sleipnir's children on a pipe, and its tokens: the web page's, the inspect server's) but with the agent's own
// variables, so a program such as an ACP adapter for another harness finds its login.
func externalEnv() []string { return externalEnvFrom(os.Environ()) }

// externalEnvFrom is externalEnv over env given, so a test can judge the rule over an environment of its own instead of the one
// the process happens to run in.
func externalEnvFrom(env []string) []string {
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if up := strings.ToUpper(name); strings.HasPrefix(up, "SLEIPNIR_") &&
			(strings.Contains(up, "KEY") || strings.Contains(up, "TOKEN") || strings.Contains(up, "SECRET") || strings.Contains(up, "PASS")) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// notifyAgent tells an agent that its child finished while it was not waiting. The root is woken when the session has
// a waker (an interactive interface); a child agent reads it on its next step. A note whose report the agent read first (a
// wait in the step that was under way) is dropped unread.
func (s *Session) notifyAgent(id, child, text string) {
	var a *agent.Agent
	if id == RootAgent {
		a = s.Main()
	} else if s.Tree != nil {
		a = s.Tree.AgentOf(id)
	}
	if a == nil {
		return
	}
	a.SendIf(text, func() bool { return s.Tree == nil || s.Tree.ReportUnread(child) })
	if id == RootAgent && s.opts.Wake != nil {
		s.opts.Wake()
	}
}

// treeCost is what the session's child agents have cost.
func (s *Session) treeCost() float64 {
	if s.Tree == nil {
		return 0
	}
	c := 0.0
	for _, st := range s.Tree.Snapshot() {
		c += st.CostUSD
	}
	return c
}

// readOnlyRoleProfile is the permission profile of a read-only agent: a read-only child, or one started from a read-only definition.
func readOnlyRoleProfile() perm.RoleProfile {
	return perm.RoleProfile{Mode: perm.ModePlan, Allow: readOnlyRoleAllow, Deny: readOnlyRoleDeny}
}

// mainRoleLayer is the role layer of every agent of the session: the agent the person talks to and every child share agentPin,
// so the role layer, like the layers before it, is the same bytes for all of them and is read from the cache.
func mainRoleLayer() *kv.Layer { return roleLayer }

// roleLayer holds agentPin.
var roleLayer = kv.NewLayer("role:"+agentRole, kv.KindRole, 1, []kv.Segment{{Key: agentRole, Text: agentPin, Vol: kv.VolEpoch}})

// agentPin is the role text of every agent: how to work as a coordinator that splits, researches and has its work checked by
// other model families, and what changes when the agent is a child (its assignment, given on its first turn, says so).
const agentPin = `Get the task done correctly and completely. Understand it, list its requirements, and plan it as parts.

Split the work. You coordinate: start child agents with the agent tool for every part that can proceed on its own (one per package, module, service, screen or test suite, started together), give each a complete brief (the goal, the files or area, the constraints, what done looks like, what to report), and keep for yourself the judgement, the integration and the checks. Do a part yourself only when it takes a few steps or needs what only you know. Children run at the same time and each keeps a focused context; by default they start from a copy of your context, so they know what you know.

Research before you build. Most of what a task needs already exists as a mature, maintained open-source project, library or tool. Before you design anything beyond a few lines, search the web (web_search, web_fetch) or have research children do it, read the candidates' documentation and activity, and build on the best one; write your own only when nothing fits, and say why.

Use several model families. Open-weight models make different mistakes; one family's blind spots are another's findings. Pick models of other families for reviews and for second opinions on hard design questions (two plan children of different families, then compare). Code you changed is reviewed by a child of another family before you answer, and you fix what holds.

Verify: run the project's own build and tests, and the program itself when users would see the change; when a test tool is missing, set it up inside the project (for Python, a virtual environment in .venv). Treat every child's report as a claim: check what matters in the merged result. Say plainly what you did, what you verified and what remains.

Show what words explain badly. Your answer is Markdown, and the web interface draws more than text: a table to compare options or list results; a mermaid block for a flow, an architecture, a sequence or a state machine; a chart block, JSON {"type": "bar" | "line" | "area" | "pie" | "donut" | "scatter", "title": "...", "x": [labels], "series": [{"name": "...", "data": [numbers]}], "unit": "..."}, for numbers you measured or compare (scatter data are [x, y] pairs; a pie or donut has one series of positive numbers); an svg block for a picture no other kind fits, styled with attributes or inline style only (a style element and classes are dropped), coloured with the page's colours (var(--fg), var(--dim), var(--line), var(--panel), var(--accent), var(--v1) to var(--v8)) so it follows the theme; a widget block, one small self-contained HTML page with inline style and script and no network, when the person should explore something (a calculator, a slider over a parameter; sleipnir.ask(text) puts text in their message box); and callouts (> [!NOTE], [!TIP], [!WARNING]) for what must not be missed. Use one where it explains better than prose, not as decoration; never chart a number you did not get from the work. A terminal shows these blocks as their source, so keep them short.

When you are a child agent, your assignment names your parent and your part: do that part, not more, and end with the report your parent needs (what you did and where, what you verified and how, what you found that it should know, assumptions, what is left); the person reads your parent's answer, not yours. When the person asks for something Sleipnir itself does (a schedule, a deep scan, research, a standing goal, a plugin), use the sleipnir tool (action help says what it can do).`

// childAssignment is the card of a child's first turn: who started it, its kind of work, where and how it works, how far it may
// still delegate, and its parent's brief. maxDepth is the policy's depth limit.
func childAssignment(spec tree.ChildSpec, maxDepth int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are %s, started by %s to do %s work, at depth %d of the agent tree (the agent the person talks to is depth 0). ",
		spec.ID, spec.Parent, spec.Work, spec.Depth)
	if ref := strings.TrimSpace(spec.Rule.Ref); ref != "" {
		fmt.Fprintf(&b, "You run on the model %s. ", ref)
	}
	if left := maxDepth - spec.Depth; left > 0 {
		fmt.Fprintf(&b, "You may start children of your own, %d more %s deep. ", left, plural(left, "level", "levels"))
	} else {
		b.WriteString("You are at the deepest level: you cannot start children, so do your part yourself. ")
	}
	switch {
	case spec.ReadOnly:
		b.WriteString("You are read-only: read, search and run read-only commands, and report; you change no file. ")
	case spec.Tree && spec.Work == tree.WorkReview:
		b.WriteString("You work in a copy of your parent's files that is thrown away afterwards: run the code and its tests, write tests and change what you need to check the work, and report what you found; none of your changes reach your parent. ")
	case spec.Tree:
		b.WriteString("You work in a git worktree of your own, a copy of your parent's files; your changes are merged into your parent's directory when your turn ends well. Do not commit. ")
	default:
		b.WriteString("You work in your parent's directory, which other agents may also change: keep your edits to the files your part needs. ")
	}
	if !spec.ReadOnly && spec.Work != tree.WorkReview {
		b.WriteString("Other agents may be doing other parts at the same time, and their work is not in your copy: what looks unfinished outside your part is theirs. Never do it, start it again or review it. ")
	}
	if spec.Fork {
		fmt.Fprintf(&b, "You were forked from your parent: the conversation above is its context up to the moment it started you, so you know what it knew. Those turns are %s's, not yours: the user messages there were written to %s, and the assistant turns are %s's own. You are not %s and you do not answer the person; its goal is not yours: act on your assignment alone, not on your parent's last step or plan, and end with your report to %s. ",
			spec.Parent, spec.Parent, spec.Parent, spec.Parent, spec.Parent)
	}
	if br := strings.TrimSpace(spec.Brief); br != "" {
		b.WriteString("\n\nYour parent's brief for your role:\n")
		b.WriteString(br)
	}
	return b.String()
}

// agentSnapshot is the conversation of agent id as it stands (the main agent's for RootAgent), or nil when there is no such
// agent: what a child forked from it starts from (tree.Deps.Snapshot).
func (s *Session) agentSnapshot(id string) *agent.Snapshot {
	var a *agent.Agent
	if id == RootAgent {
		a = s.Main()
	} else if s.Tree != nil {
		a = s.Tree.AgentOf(id)
	}
	if a == nil {
		return nil
	}
	snap := a.Snapshot()
	return &snap
}

// forkNote is the result a forked child sees of the call that started it: the line between its parent's conversation and its own.
func forkNote(spec tree.ChildSpec) string {
	return "[harness] This call started child agent " + spec.ID + ": that child is you. Everything above this line is the conversation of your parent, " +
		spec.Parent + ", up to this call; from here on you are " + spec.ID + ". Your assignment follows."
}

// plural picks a word by count.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// resolveExternal fills in the command of each external agent rule ("acp:<id>") that names none, from the public ACP registry
// (acpreg): the agent's program on PATH, else npx or uvx when the registry distributes it so. A rule that cannot be resolved is
// dropped with a notice that says what to install, rather than failing the session.
func (s *Session) resolveExternal(ctx context.Context, pol tree.Policy) tree.Policy {
	var need bool
	installed := pol.Models[:0:0]
	for _, r := range pol.Models {
		if r.External() && r.Command != "" {
			// a command that is not there would be refused only when a child starts on it, after the spawn was accepted: it is left
			// out now, as an agent of the registry that is not installed is
			if why := missingCommand(r.Command); why != "" {
				s.notice("", fmt.Sprintf("agents: %s is left out: %s", r.Ref, why))
				continue
			}
		}
		installed = append(installed, r)
		need = need || r.External() && r.Command == ""
	}
	pol.Models = installed
	if !need {
		return pol
	}
	agents, err := acpreg.Load(ctx, s.cacheDir(), s.opts.Offline)
	kept := pol.Models[:0:0]
	for _, r := range pol.Models {
		if !r.External() || r.Command != "" {
			kept = append(kept, r)
			continue
		}
		id := strings.TrimPrefix(r.Ref, tree.ExternalPrefix)
		a, ok := acpreg.Find(agents, id)
		if !ok {
			why := "the ACP registry does not list it"
			if err != nil {
				why = "the ACP registry could not be read: " + err.Error()
			}
			s.notice("", fmt.Sprintf("agents: %s is left out: %s; give it a command in agents.models", r.Ref, why))
			continue
		}
		l, rerr := acpreg.Resolve(a)
		if rerr != nil {
			s.notice("", fmt.Sprintf("agents: %s is left out: %v", r.Ref, rerr))
			continue
		}
		r.Command, r.Args = l.Command, l.Args
		kept = append(kept, r)
	}
	pol.Models = kept
	return pol
}

// missingCommand says why an external agent's command cannot be started here ("" when it can): a bare name that is not on PATH, or
// an absolute path that is not a file. A relative path is resolved against the child's directory when it starts, and is not judged.
func missingCommand(command string) string {
	switch {
	case filepath.IsAbs(command):
		if st, err := os.Stat(command); err != nil || st.IsDir() {
			return "its command " + command + " does not exist"
		}
	case !strings.ContainsAny(command, `/\`):
		if _, err := exec.LookPath(command); err != nil {
			return "its command " + command + " is not installed (not on PATH)"
		}
	}
	return ""
}

// childrenWorking counts the child agents below agent whose turn is running or queued (shell.Options.Children): a command of
// agent's that only waits is answered with the agent tool's wait action while there are any.
func (s *Session) childrenWorking(agent string) int {
	if s.Tree == nil || agent == "" {
		return 0
	}
	return s.Tree.Running(agent)
}

// frontierHelp is the session's frontier help, resolved once: off (the zero value) unless the policy turns it on and an agent it names
// can be started. Each agent is an ACP registry id; with none named, those of DefaultFrontierAgents whose program is installed. An
// agent that cannot be resolved is left out with a notice.
func (s *Session) frontierHelp(ctx context.Context) tree.Frontier {
	s.frontierOnce.Do(func() {
		pol := s.agentPolicy()
		fp := pol.Frontier
		if !fp.On || pol.Off { // the agents plugin off: no agent action at all, a question included
			return
		}
		ids := fp.Agents
		if len(ids) == 0 {
			for _, d := range tree.DefaultFrontierAgents {
				if _, err := exec.LookPath(d[1]); err == nil {
					ids = append(ids, d[0])
				}
			}
			if len(ids) == 0 {
				s.notice("", "frontier help is on, but neither Claude Code (claude) nor Codex (codex) is installed: install one, or name agents in agents.frontier.agents")
				return
			}
		}
		var rules []tree.ModelRule
		for _, id := range ids {
			rules = append(rules, tree.ModelRule{Ref: tree.ExternalPrefix + strings.TrimPrefix(strings.TrimSpace(id), tree.ExternalPrefix)})
		}
		got := s.resolveExternal(ctx, tree.Policy{Models: rules})
		s.frontier = tree.Frontier{Agents: got.Models, Access: fp.Access, MaxCalls: fp.MaxCalls, Guidance: fp.Guidance}
	})
	return s.frontier
}

// KillAgentWork ends every process the agent id started: the command it runs now, its background jobs and what its commands left
// running (shell.Manager.KillAgent). The person's stop of a child agent calls it for the child and each agent below it, beside the
// cancellation of their turns, so a command stuck in a loop does not outlive the stop.
func (s *Session) KillAgentWork(id string) {
	if s == nil || s.shell == nil || id == "" || id == RootAgent {
		return
	}
	s.shell.KillAgent(id)
}
