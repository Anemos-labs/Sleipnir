package main

import (
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tree"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// agentFlagSet is the delegation policy's flags (--agents-max, --agents-depth, --agent-model, --no-agents, --review, and frontier help's
// --frontier, --frontier-access, --frontier-calls and --frontier-guidance), registered the same way on chat, run and web.
type agentFlagSet struct {
	max, depth *int
	models     *agentModelFlag
	off        *bool
	review     *string
	frontier   *bool
	fAccess    *string
	fCalls     *int
	fGuidance  *string
}

// Help texts of the delegation flags.
const (
	agentsMaxHelp   = "the most child agents running at once in the session (0: config agents.max_concurrent, else 64)"
	agentsDepthHelp = "how deep delegation goes: the main agent is depth 0 and an agent at this depth starts no child (0: config agents.max_depth, else 3)"
	agentModelHelp  = "MODEL=WORK[,WORK...], repeatable: a model child agents may run on and the kinds of work it may do (plan, code, test, review, research, docs, any; MODEL alone is any), in order of preference; given, these replace config agents.models"
	noAgentsHelp    = "delegation off: the agent tool refuses to start child agents"
	reviewHelp      = "the review an agent's changed code needs before it answers: cross-family (a child on a model of a family that wrote none of it), any, or off (empty: config agents.review, else cross-family)"
	frontierHelp    = "frontier help on for this session, whatever config agents.frontier.enabled says (a project's files cannot turn it on): the agents may ask an external frontier agent (Claude Code, Codex; config agents.frontier.agents) one question at a time, sparingly"
	fAccessHelp     = "what Sleipnir gives an asked frontier agent: question (the question alone: no project file, every tool request refused) or read (its read requests in the asking agent's directory, never a change) (empty: config agents.frontier.access, else question); the agent is a process with your own permissions that Sleipnir does not confine, and is told to keep to this"
	fCallsHelp      = "the most questions the session may ask frontier agents (0: config agents.frontier.max_calls, else 5)"
	fGuidanceHelp   = "when the agents should ask a frontier agent: a preset (stuck, architect, critic, knowledge) or your own words (empty: config agents.frontier.guidance, else stuck)"
)

// registerAgentFlags defines the delegation flags on fs.
func registerAgentFlags(fs *flag.FlagSet) *agentFlagSet {
	f := &agentFlagSet{models: &agentModelFlag{}}
	f.max = fs.Int("agents-max", 0, agentsMaxHelp)
	f.depth = fs.Int("agents-depth", 0, agentsDepthHelp)
	fs.Var(f.models, "agent-model", agentModelHelp)
	f.off = fs.Bool("no-agents", false, noAgentsHelp)
	f.review = fs.String("review", "", reviewHelp)
	f.frontier = fs.Bool("frontier", false, frontierHelp)
	f.fAccess = fs.String("frontier-access", "", fAccessHelp)
	f.fCalls = fs.Int("frontier-calls", 0, fCallsHelp)
	f.fGuidance = fs.String("frontier-guidance", "", fGuidanceHelp)
	return f
}

// limits reads the parsed flags as adjustments of the session's delegation policy.
func (f *agentFlagSet) limits() (session.AgentLimits, error) {
	if *f.max < 0 {
		return session.AgentLimits{}, errors.New("--agents-max must not be negative")
	}
	if *f.depth < 0 {
		return session.AgentLimits{}, errors.New("--agents-depth must not be negative")
	}
	switch *f.review {
	case "", tree.ReviewCrossFamily, tree.ReviewAny, tree.ReviewOff:
	default:
		return session.AgentLimits{}, fmt.Errorf("--review %q: want %s, %s or %s", *f.review, tree.ReviewCrossFamily, tree.ReviewAny, tree.ReviewOff)
	}
	switch *f.fAccess {
	case "", tree.AccessQuestion, tree.AccessRead:
	default:
		return session.AgentLimits{}, fmt.Errorf("--frontier-access %q: want %s or %s", *f.fAccess, tree.AccessQuestion, tree.AccessRead)
	}
	if *f.fCalls < 0 {
		return session.AgentLimits{}, errors.New("--frontier-calls must not be negative")
	}
	return session.AgentLimits{MaxConcurrent: *f.max, MaxDepth: *f.depth, Models: slices.Clone(f.models.rules), Off: *f.off, Review: *f.review,
		Frontier: *f.frontier, FrontierAccess: *f.fAccess, FrontierCalls: *f.fCalls, FrontierGuidance: *f.fGuidance}, nil
}

// agentModelFlag is --agent-model, repeatable, in the order given.
type agentModelFlag struct{ rules []tree.ModelRule }

// String renders the values as they were given.
func (a *agentModelFlag) String() string {
	if a == nil {
		return ""
	}
	return strings.Join(session.AgentLimits{Models: a.rules}.Flags(), " ")
}

// Set adds one model: MODEL=WORK[,WORK...] or MODEL alone (any work). An external agent ("acp:ID") is started as the public ACP
// registry says (its program on PATH, or npx or uvx); one with a command of its own is named in the configuration's agents.models.
func (a *agentModelFlag) Set(v string) error {
	ref, works, hasWork := strings.Cut(strings.TrimSpace(v), "=")
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return fmt.Errorf("want MODEL=WORK[,WORK...], got %q", v)
	}
	var work []string
	if hasWork {
		for _, w := range strings.Split(works, ",") {
			w = strings.ToLower(strings.TrimSpace(w))
			if w == "" {
				continue
			}
			if w != tree.WorkAny && !slices.Contains(tree.Kinds, w) {
				return fmt.Errorf("%s: unknown work %q; want %s or %s", ref, w, strings.Join(tree.Kinds, ", "), tree.WorkAny)
			}
			if !slices.Contains(work, w) {
				work = append(work, w)
			}
		}
		if len(work) == 0 {
			return fmt.Errorf("%s: no work after =; want MODEL=WORK[,WORK...] or the model alone for any work", ref)
		}
	}
	for _, r := range a.rules {
		if r.Ref == ref {
			return fmt.Errorf("%s is given more than once; name its kinds of work in one --agent-model", ref)
		}
	}
	a.rules = append(a.rules, tree.ModelRule{Ref: ref, Work: work})
	return nil
}

// serviceRoles are the roles --role-model names, in the order the help lists them.
var serviceRoles = []string{session.CompactorRole, session.JudgeRole, session.FallbackRole, session.EmbedderRole, session.RerankerRole, session.VisionRole}

// roleModelFlag is --role-model role=model, repeatable: the model of one of the session's service roles, each at most once.
type roleModelFlag struct{ models map[string]string }

// String renders the values in the order of the roles.
func (r *roleModelFlag) String() string {
	if r == nil {
		return ""
	}
	var parts []string
	for _, role := range serviceRoles {
		if m, ok := r.models[role]; ok {
			parts = append(parts, role+"="+m)
		}
	}
	return strings.Join(parts, " ")
}

// Set adds one role=model.
func (r *roleModelFlag) Set(v string) error {
	role, model, ok := strings.Cut(strings.TrimSpace(v), "=")
	role, model = strings.TrimSpace(role), strings.TrimSpace(model)
	if !ok || role == "" || model == "" {
		return fmt.Errorf("want role=model, got %q", v)
	}
	if !session.ServiceRole(role) {
		return fmt.Errorf("%q is not a service role: want %s (the models child agents run on are --agent-model)", role, strings.Join(serviceRoles, ", "))
	}
	if _, dup := r.models[role]; dup {
		return fmt.Errorf("%s is given more than once", role)
	}
	if r.models == nil {
		r.models = map[string]string{}
	}
	r.models[role] = model
	return nil
}

// values is a copy of the models by role; nil when none was given.
func (r *roleModelFlag) values() map[string]string {
	if r == nil || len(r.models) == 0 {
		return nil
	}
	out := make(map[string]string, len(r.models))
	for k, v := range r.models {
		out[k] = v
	}
	return out
}

// roleModelHelp is the help of --role-model.
const roleModelHelp = "role=model, repeatable: the model a service role runs on (compactor=… writes compactions, judge=… judges a standing goal, fallback=… takes the requests of a model whose endpoint has been out for a minute, embedder=… adds search by meaning to the lesson memory, reranker=… orders what it finds, vision=… describes the images a request no longer carries)"

// treePolicyOf is a delegation policy of the page (wire.AgentPolicy) as the tree takes it.
func treePolicyOf(p wire.AgentPolicy) tree.Policy {
	t := tree.Policy{MaxConcurrent: p.MaxConcurrent, MaxTotal: p.MaxTotal, MaxDepth: p.MaxDepth, MaxChildren: p.MaxChildren, Off: p.Off,
		Review: p.Review}
	for _, m := range p.Models {
		t.Models = append(t.Models, tree.ModelRule{Ref: strings.TrimSpace(m.Model), Work: slices.Clone(m.Work), MaxConcurrent: m.MaxConcurrent,
			Family: strings.TrimSpace(m.Family), Command: m.Command, Args: slices.Clone(m.Args)})
	}
	return t
}

// wirePolicyOf is a delegation policy as the page shows it; Models is never nil.
func wirePolicyOf(t tree.Policy) wire.AgentPolicy {
	p := wire.AgentPolicy{Models: []wire.AgentModel{}, MaxConcurrent: t.MaxConcurrent, MaxTotal: t.MaxTotal, MaxDepth: t.MaxDepth,
		MaxChildren: t.MaxChildren, Off: t.Off, Review: t.Review}
	for _, m := range t.Models {
		p.Models = append(p.Models, wire.AgentModel{Model: m.Ref, Work: slices.Clone(m.Work), MaxConcurrent: m.MaxConcurrent,
			Family: m.Family, Command: m.Command, Args: slices.Clone(m.Args)})
	}
	return p
}

// policyLine says a delegation policy in one line: off, or its models and caps (zero caps as the defaults they stand for).
func policyLine(p tree.Policy) string {
	if p.Off {
		return "off"
	}
	d := p.WithDefaults()
	return fmt.Sprintf("%s; at most %d at once, %d in all, %d deep, %d open per agent", p.Summary(), d.MaxConcurrent, d.MaxTotal, d.MaxDepth, d.MaxChildren)
}
