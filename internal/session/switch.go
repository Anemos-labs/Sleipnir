package session

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/perm"
)

// SwitchModel moves the agent the person talks to to another model between turns, keeping its thread, notes, spine and bill.
// The agent is built again on the new provider and the snapshot of the old one is restored into it (the path a resume takes), so
// the next request is a declared rebase: the new model has none of the old one's prompt cache. Child agents keep the models they
// were started on; children started afterwards on the session's model run on the new one.
func (s *Session) SwitchModel(ctx context.Context, ref string) (string, error) {
	if s.newSolo == nil {
		return "", errors.New("/model: the session has no agent yet")
	}
	mr, err := ResolveModel(s.cfg, ref)
	if err != nil {
		return "", err
	}
	p, m, err := s.clientFor(mr)
	if err != nil {
		return "", err
	}
	m = s.describe(ctx, p, m)
	oldProv, oldModel, old := s.Provider, s.Model, s.Agent
	snap := old.Snapshot()
	s.Provider, s.Model = p, m
	fresh, err := s.newSolo()
	if err == nil {
		err = fresh.Restore(snap)
	}
	if err != nil {
		s.Provider, s.Model = oldProv, oldModel
		if fresh != nil {
			_ = fresh.Close()
		}
		return "", fmt.Errorf("/model: staying on %s: %w", oldModel.ID, err)
	}
	_ = old.Close()    // waits for a compaction still running, and frees the old agent's archive index
	s.forgetAgent(old) // the replaced agent is gone: the session must not keep it reachable through the tool-generation map
	if _, aerr := agent.RebuildArchive(s.Dir, fresh.ID(), s.archive); aerr != nil {
		s.notice("", "/model: the archive could not be re-indexed, so recall of folded turns may miss: "+aerr.Error())
	}
	// The replacement takes the session's tool list as it stands, at its generation: published under s.mu before the sync,
	// so a load that published a newer list while the switch ran reaches the replacement through syncToolsAll instead of
	// only the old agent, and the two can never cross (the generation an agent holds is monotonic).
	s.mu.Lock()
	s.Agent, s.modelRef = fresh, mr.String()
	specs, gen := s.Specs, s.toolsGen
	s.mu.Unlock()
	s.syncToolsAll(specs, gen, "/model: the agent changed")
	if s.Tree != nil {
		s.Tree.SetRootModel(s.modelRef)
	}
	s.Log.Emit("", events.TypeModelSwitch, map[string]any{"from": oldModel.ID, "to": m.ID, "provider": mr.Provider})
	return mr.String(), nil
}

// CheckModel resolves a model reference as --model and /model do, and changes nothing: the reference as the session names it, or why it
// cannot be used (an unknown provider, no key for it). A command that restarts the chat checks first, so that a typo does not end it.
func (s *Session) CheckModel(ref string) (string, error) {
	mr, err := ResolveModel(s.cfg, ref)
	if err != nil {
		return "", err
	}
	p, ok := lookupProvider(s.cfg, mr.Provider)
	switch {
	case !ok:
		return "", fmt.Errorf("unknown provider %q (known: %s)", mr.Provider, strings.Join(providerNames(s.cfg), ", "))
	case p.Auth == config.AuthChatGPTPlan && !ProviderReady(p):
		return "", fmt.Errorf("provider %q is not signed in: /login %s", mr.Provider, mr.Provider)
	case p.APIKeyEnv != "" && p.APIKey() == "":
		return "", fmt.Errorf("provider %q has no key: /login %s, or set %s", mr.Provider, mr.Provider, p.APIKeyEnv)
	}
	return mr.String(), nil
}

// SetBudget changes the dollar budget of the agent the person talks to for the turns that follow (0 removes it): the chat's /budget.
func (s *Session) SetBudget(usd float64) error {
	if s.Agent == nil {
		return errors.New("/budget: the session has no agent yet")
	}
	if err := s.Agent.SetBudget(usd); err != nil {
		return err
	}
	s.mu.Lock()
	s.budget = usd
	s.mu.Unlock()
	return nil
}

// AllowForSession adds an allow rule for the rest of the session, in the form --allow takes: Bash(go test:*), Edit(src/**), WebFetch(docs.example.com).
func (s *Session) AllowForSession(rule string) error {
	r, err := perm.ParseRule(perm.Allow, rule)
	if err != nil {
		return err
	}
	s.Perm.AddRule(perm.ScopeSession, r)
	return nil
}

// Cost is what the session has spent, in dollars.
func (s *Session) Cost() float64 { return s.cost() }

// Cwd is the directory the session works in.
func (s *Session) Cwd() string { return s.opts.Cwd }

// Home is the home directory the session reads and writes the user's own files under (~/.sleipnir).
func (s *Session) Home() string { return s.opts.Home }

// ModelRef is the provider/model the session runs on, as --model takes it ("" when the provider was handed in as a value).
func (s *Session) ModelRef() string { return s.modelRef }

// RoleModel is one line of the table of who runs on which model.
type RoleModel struct {
	Role  string // "default" or a service role (ServiceRole)
	Model string // provider/model, or what stands in when none is named
	From  string // where it came from: "--role-model", "models.roles", "the session's model", "no compactor model is set"
}

// RoleModels says which model each role runs on: the session's own, then the compactor, the judge, the fallback, the image describer and
// the lesson memory's models (a flag beats models.roles).
func (s *Session) RoleModels() []RoleModel {
	def := s.modelRef
	if def == "" {
		def = s.Model.ID
	}
	out := []RoleModel{{"default", def, "the session's model"}}
	comp := RoleModel{CompactorRole, "", ""}
	switch {
	case s.opts.RoleModels[CompactorRole] != "":
		comp.Model, comp.From = s.opts.RoleModels[CompactorRole], "--role-model"
	case s.cfg.Models.Roles[CompactorRole] != "":
		comp.Model, comp.From = s.cfg.Models.Roles[CompactorRole], "models.roles"
	default:
		comp.Model, comp.From = "(each agent's own)", "no compactor model is set"
	}
	judge := RoleModel{JudgeRole, def, "the session's model"}
	switch {
	case s.opts.RoleModels[JudgeRole] != "":
		judge.Model, judge.From = s.opts.RoleModels[JudgeRole], "--role-model"
	case s.cfg.Models.Roles[JudgeRole] != "":
		judge.Model, judge.From = s.cfg.Models.Roles[JudgeRole], "models.roles"
	}
	out = append(out, comp, judge)
	if ref := s.roleRef(FallbackRole); ref != "" {
		from := "models.roles"
		if s.opts.RoleModels[FallbackRole] != "" {
			from = "--role-model"
		}
		out = append(out, RoleModel{FallbackRole, ref, from})
	}
	if ref := s.roleRef(VisionRole); ref != "" {
		from := "models.roles"
		if s.opts.RoleModels[VisionRole] != "" {
			from = "--role-model"
		}
		out = append(out, RoleModel{VisionRole, ref, from})
	}
	for _, role := range []string{EmbedderRole, RerankerRole} {
		if ref := s.roleRef(role); ref != "" {
			from := "models.roles"
			if s.opts.RoleModels[role] != "" {
				from = "--role-model"
			}
			if s.opts.NoMemory {
				from += "; unused, the session has no global memory"
			}
			out = append(out, RoleModel{role, ref, from})
		}
	}
	return out
}

// StartFlags are the `sleipnir chat` flags that reproduce this session's shape (the sandbox, tool servers, memory, trust, the git mode, the budget as it is now,
// the compaction share, the service roles named by flags, the delegation limits named by flags), for a restart that changes one thing and keeps the rest.
func (s *Session) StartFlags() []string {
	o := s.opts
	var f []string
	if o.NoMCP {
		f = append(f, "--no-mcp")
	}
	if o.NoMemory {
		f = append(f, "--no-memory")
	}
	if o.Sandbox.Enabled() {
		f = append(f, "--sandbox", o.Sandbox.String())
		if o.Sandbox.Network {
			f = append(f, "--sandbox-network")
		}
	}
	if o.TrustProject && (s.trust == nil || s.trust.How == trustFlag || s.trust.How == trustConfirmed) {
		// trust that was asked for or remembered covers the files as they were: the next start resolves it again rather than
		// trusting whatever they hold by then
		f = append(f, "--trust-project")
	}
	if s.Perm != nil {
		f = append(f, "--git", s.Perm.GitMode())
	}
	if b := s.Budget(); b > 0 {
		f = append(f, "--budget-usd", strconv.FormatFloat(b, 'f', -1, 64))
	}
	if o.CompactAtPercent > 0 {
		f = append(f, "--compact-at", strconv.Itoa(o.CompactAtPercent))
	}
	roles := make([]string, 0, len(o.RoleModels))
	for role := range o.RoleModels {
		roles = append(roles, role)
	}
	sort.Strings(roles)
	for _, role := range roles {
		f = append(f, "--role-model", role+"="+o.RoleModels[role])
	}
	return append(f, o.AgentLimits.Flags()...)
}
