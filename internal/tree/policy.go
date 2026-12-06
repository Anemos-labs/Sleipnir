// Package tree runs a session's agents as a tree: any agent may delegate work to child agents it starts itself, and each
// child may do the same, within caps the person sets when the session starts. There is no fixed team: the person says which
// models may do which kind of work (Policy), and the agents decide how many children they need, what each one does and
// which allowed model it runs on.
//
// A parent talks to each child over the Agent Client Protocol (internal/acp): it starts a session, prompts it, reads its
// streamed updates, answers its permission questions and cancels it. A Sleipnir child is served in-process over a pipe;
// an external ACP agent (a model rule whose ref starts with "acp:") runs as a subprocess. Both look the same to the parent.
//
// A child that writes gets a git worktree of its own, made from its parent's current files (uncommitted edits included).
// The parent merges a finished child's changes into its own directory with a three-way merge of each changed file;
// a file that both changed differently is reported as a conflict and nothing is written. There are no file locks.
package tree

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Work kinds a model may be allowed to do. They describe the job, not a fixed role: an agent names one when it starts a
// child, and the policy decides which models may take it.
const (
	WorkPlan     = "plan"     // design, decomposition, specifications
	WorkCode     = "code"     // writing and changing code
	WorkTest     = "test"     // writing and running tests
	WorkReview   = "review"   // reading changes and reporting problems
	WorkResearch = "research" // reading code, documentation and the web, and reporting
	WorkDocs     = "docs"     // documentation
	WorkAny      = "any"      // every kind
)

// Kinds lists the work kinds in a fixed order.
var Kinds = []string{WorkPlan, WorkCode, WorkTest, WorkReview, WorkResearch, WorkDocs}

// ExternalPrefix starts the ref of a model rule that names an external ACP agent rather than a model ("acp:claude").
const ExternalPrefix = "acp:"

// ModelRule allows one model (or external agent) to do some kinds of work.
type ModelRule struct {
	// Ref is a model reference as --model takes it, or ExternalPrefix and the name of an external agent.
	Ref string `json:"model"`
	// Work lists the kinds it may do; empty or "any" is every kind.
	Work []string `json:"work,omitempty"`
	// MaxConcurrent bounds the agents on this model running at once (0: only the tree's cap).
	MaxConcurrent int `json:"max_concurrent,omitempty"`
	// Family is who made the model ("deepseek", "qwen", "anthropic"), which a cross-family review compares; empty infers it from
	// Ref (FamilyOf).
	Family string `json:"family,omitempty"`
	// Note is a short description of the model for the agents that choose it (price, window, what it takes, benchmark results),
	// filled in by the session from its provider at the start; Blind says the provider reports it takes no images. Neither is
	// configuration.
	Note  string `json:"-"`
	Blind bool   `json:"-"`
	// Command and Args start an external agent (ExternalPrefix refs only).
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
}

// External reports whether the rule names an external ACP agent.
func (r ModelRule) External() bool { return strings.HasPrefix(r.Ref, ExternalPrefix) }

// Allows reports whether the rule allows a kind of work.
func (r ModelRule) Allows(work string) bool {
	if len(r.Work) == 0 {
		return true
	}
	return slices.Contains(r.Work, WorkAny) || slices.Contains(r.Work, work)
}

// Policy is what the person allows the agents of a session.
type Policy struct {
	// Models lists the models agents may start children on, in order of preference for each kind of work. Empty: children
	// run on the session's model, for every kind.
	Models []ModelRule `json:"models,omitempty"`
	// MaxConcurrent bounds the agents running at once in the whole tree, the root excluded.
	MaxConcurrent int `json:"max_concurrent,omitempty"`
	// MaxTotal bounds the agents created over the session.
	MaxTotal int `json:"max_total,omitempty"`
	// MaxDepth bounds how deep the tree grows: the root is at depth 0, its children at 1. A child at MaxDepth may not
	// start children of its own.
	MaxDepth int `json:"max_depth,omitempty"`
	// MaxChildren bounds the children one agent has open at once.
	MaxChildren int `json:"max_children,omitempty"`
	// Off turns delegation off: the agent tool refuses to start children.
	Off bool `json:"off,omitempty"`
	// Review says which review an agent's changed code needs before the agent answers: ReviewCrossFamily (the default, empty),
	// ReviewAny or ReviewOff.
	Review string `json:"review,omitempty"`
	// Frontier says whether and how the agents may ask external frontier agents a question (frontier.go); off by default.
	Frontier FrontierPolicy `json:"frontier,omitzero"`
}

// FrontierPolicy is frontier help as the person sets it: on or off, which external agents (ACP registry ids, "claude-acp", or the
// installed ones of DefaultFrontierAgents when empty), what they may see, how many questions and when to ask. The session resolves
// it into a Frontier (Deps.Frontier).
type FrontierPolicy struct {
	On       bool     `json:"enabled,omitempty"`
	Agents   []string `json:"agents,omitempty"`
	Access   string   `json:"access,omitempty"`
	MaxCalls int      `json:"max_calls,omitempty"`
	Guidance string   `json:"guidance,omitempty"`
}

// DefaultFrontierAgents are the external agents frontier help asks when the person names none, each with the program that must be
// installed (and signed in) for it to count: Claude Code and Codex.
var DefaultFrontierAgents = [][2]string{{"claude-acp", "claude"}, {"codex-acp", "codex"}}

// Defaults for unset caps.
const (
	DefaultMaxConcurrent = 64
	DefaultMaxTotal      = 1000
	DefaultMaxDepth      = 3
	DefaultMaxChildren   = 32
)

// WithDefaults fills unset caps.
func (p Policy) WithDefaults() Policy {
	if p.MaxConcurrent <= 0 {
		p.MaxConcurrent = DefaultMaxConcurrent
	}
	if p.MaxTotal <= 0 {
		p.MaxTotal = DefaultMaxTotal
	}
	if p.MaxDepth <= 0 {
		p.MaxDepth = DefaultMaxDepth
	}
	if p.MaxChildren <= 0 {
		p.MaxChildren = DefaultMaxChildren
	}
	return p
}

// Validate checks the policy's rules: known work kinds, a command for each external agent.
func (p Policy) Validate() error {
	switch strings.ToLower(strings.TrimSpace(p.Review)) {
	case "", ReviewCrossFamily, ReviewAny, ReviewOff:
	default:
		return fmt.Errorf("agents.review %q: want %s, %s or %s", p.Review, ReviewCrossFamily, ReviewAny, ReviewOff)
	}
	switch strings.ToLower(strings.TrimSpace(p.Frontier.Access)) {
	case "", AccessQuestion, AccessRead:
	default:
		return fmt.Errorf("agents.frontier.access %q: want %s or %s", p.Frontier.Access, AccessQuestion, AccessRead)
	}
	if p.Frontier.MaxCalls < 0 {
		return errors.New("agents.frontier.max_calls is negative")
	}
	for i, r := range p.Models {
		if strings.TrimSpace(r.Ref) == "" {
			return fmt.Errorf("agents.models[%d]: no model", i)
		}
		for _, w := range r.Work {
			if w != WorkAny && !slices.Contains(Kinds, w) {
				return fmt.Errorf("agents.models[%d] (%s): unknown work %q; want %s or %s", i, r.Ref, w, strings.Join(Kinds, ", "), WorkAny)
			}
		}
		if r.MaxConcurrent < 0 {
			return fmt.Errorf("agents.models[%d] (%s): max_concurrent is negative", i, r.Ref)
		}
	}
	return nil
}

// Allowed lists the rules that allow a kind of work, in preference order.
func (p Policy) Allowed(work string) []ModelRule {
	var out []ModelRule
	for _, r := range p.Models {
		if r.Allows(work) {
			out = append(out, r)
		}
	}
	return out
}

// PickSeeing is Pick for a child whose work needs images (screenshots, a UI, figures): a model its provider reports blind is
// refused when named and passed over otherwise.
func (p Policy) PickSeeing(work, model, fallback string) (ModelRule, error) {
	var seeing []ModelRule
	for _, r := range p.Models {
		if !r.Blind {
			seeing = append(seeing, r)
		}
	}
	if len(p.Models) > 0 && len(seeing) < len(p.Models) {
		for _, r := range p.Models {
			if r.Ref == model && r.Blind {
				return ModelRule{}, fmt.Errorf("%s cannot see images, and this work needs them; models that can: %s", model, refs(seeing))
			}
		}
		if len(seeing) == 0 {
			return ModelRule{}, errors.New("no model allowed in this session can see images: describe what the child must look at in words, or do this part yourself")
		}
		q := p
		q.Models = seeing
		return q.Pick(work, model, fallback)
	}
	return p.Pick(work, model, fallback)
}

// Pick chooses the rule for a child: the named model when the policy allows it for the work, else the first rule that
// allows the work. With no rules, the session's model (fallback) does everything. The error says what is allowed.
func (p Policy) Pick(work, model, fallback string) (ModelRule, error) {
	if noPreference[strings.ToLower(strings.TrimSpace(model))] {
		model = "" // "inherit" and its kin, as other harnesses spell "the policy's choice": not a model's name
	}
	if len(p.Models) == 0 {
		if model != "" && model != fallback {
			return ModelRule{}, fmt.Errorf("this session runs every agent on %s and allows no other model: leave model out (or name %s) and spawn again", fallback, fallback)
		}
		return ModelRule{Ref: fallback}, nil
	}
	allowed := p.Allowed(work)
	if len(allowed) == 0 {
		return ModelRule{}, fmt.Errorf("no model is allowed to do %s work in this session; the models allowed are: %s", work, p.Summary())
	}
	if model == "" {
		return allowed[0], nil
	}
	for _, r := range allowed {
		if r.Ref == model {
			return r, nil
		}
	}
	for _, r := range p.Models {
		if r.Ref == model {
			return ModelRule{}, fmt.Errorf("%s is not allowed to do %s work; for %s use one of: %s", model, work, work, refs(allowed))
		}
	}
	return ModelRule{}, fmt.Errorf("%s is not one of this session's models; for %s use one of: %s", model, work, refs(allowed))
}

// Summary is one line per model saying its family and what it may do, for the prompt and for refusals.
func (p Policy) Summary() string {
	if len(p.Models) == 0 {
		return "the session's model, for every kind of work"
	}
	parts := make([]string, 0, len(p.Models))
	for _, r := range p.Models {
		w := "any work"
		if len(r.Work) > 0 && !slices.Contains(r.Work, WorkAny) {
			w = strings.Join(r.Work, ", ")
		}
		parts = append(parts, r.Ref+" (family "+r.family()+"; "+w+")")
	}
	return strings.Join(parts, "; ")
}

// refs joins the refs of some rules.
func refs(rs []ModelRule) string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Ref
	}
	return strings.Join(out, ", ")
}

// noted reports whether any rule carries a note or a blind mark, so the prompt lists the models one per line.
func (p Policy) noted() bool {
	for _, r := range p.Models {
		if r.Note != "" || r.Blind {
			return true
		}
	}
	return false
}

// noPreference are the words a spawn may give as its model that name no model: they leave the choice to the policy, as an
// empty model does (other harnesses spell "the parent's model" so, and a model trained on them writes it).
var noPreference = map[string]bool{"inherit": true, "default": true, "same": true, "parent": true, "session": true, "auto": true, "any": true}
