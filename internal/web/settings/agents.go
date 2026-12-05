package settings

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/tree"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// The Agents page: the delegation policy (the configuration's agents section) that says which models child agents may run on, for
// which kinds of work, and the caps of the agent tree. GET /api/agents reads it as a new session of the tab's project would, with
// where each part comes from; POST /api/agents keeps a policy in the user's own configuration. A policy that adds or changes the
// command of an external agent (an "acp:" model, which the harness starts as a program) needs a confirmation of the scope the refusal
// names, as installing a plugin's need does: it runs a program on this machine.

// The bounds of a policy the page sends.
const (
	maxAgentModels = 64   // model rules
	maxAgentArgs   = 64   // arguments of one external agent
	maxAgentText   = 4096 // one command, argument or model reference, in bytes
	maxAgentCap    = 1 << 20
	agentsMaxBody  = 256 << 10
)

// agentKeys are the configuration keys of the agents section, in the order the page lists their sources.
var agentKeys = []string{"agents.models", "agents.max_concurrent", "agents.max_total", "agents.max_depth", "agents.max_children", "agents.off", "agents.review"}

// registerAgents adds the Agents page's routes.
func (s *service) registerAgents() {
	s.srv.HandleFunc("GET /api/agents", s.handleAgents, web.RouteOpts{})
	s.srv.HandleFunc("GET /api/agents/registry", s.handleRegistry, web.RouteOpts{})
	s.srv.HandleFunc("POST /api/agents", s.handleAgentsSave, web.RouteOpts{MaxBody: agentsMaxBody})
}

// agentsTab is the tab a request of the Agents page is about: the one named by tab=, else the active one; nil when there is none (the
// page then reads the server's own directory). A tab= that names no live tab is an error.
func (s *service) agentsTab(r *http.Request) (*tabCtx, error) {
	id := r.URL.Query().Get("tab")
	if id == "" && s.host != nil {
		id = s.host.Active()
	}
	if id == "" {
		return nil, nil
	}
	tc, err := s.tabByID(id)
	if err != nil && r.URL.Query().Get("tab") == "" {
		return nil, nil // the active tab went away: read the server's directory
	}
	return tc, err
}

// handleAgents is GET /api/agents: the delegation policy every new session reads (the user's configuration and the environment,
// whatever session is open), the open session's running policy, what the open session's project changes of it, the defaults and the
// sources.
func (s *service) handleAgents(w http.ResponseWriter, r *http.Request) {
	tc, err := s.agentsTab(r)
	if err != nil {
		reply(w, nil, err)
		return
	}
	cfg, rep, err := s.savedLoad(nil)
	if err != nil {
		reply(w, nil, fail(http.StatusUnprocessableEntity, "config_invalid", "the configuration does not load (see `sleipnir config`): "+cleanError(err)))
		return
	}
	def := tree.Policy{}.WithDefaults()
	v := wire.AgentsView{
		Saved:    policyOfConfig(cfg.Agents),
		Defaults: wire.AgentPolicy{Models: []wire.AgentModel{}, MaxConcurrent: def.MaxConcurrent, MaxTotal: def.MaxTotal, MaxDepth: def.MaxDepth, MaxChildren: def.MaxChildren},
		Kinds:    append([]string(nil), tree.Kinds...),
		File:     s.display(config.UserConfigPath(s.o.Home)),
		Sources:  map[string]string{},
		Note:     s.commentsNote(),
	}
	if tc != nil && tc.sess != nil && tc.sess.Tree != nil {
		p := policyOfTree(tc.sess.Tree.Policy())
		v.Session = &p
	}
	for _, k := range agentKeys {
		if src := sourceOf(rep, k); src != "" {
			if !strings.HasPrefix(src, "env:") {
				src = s.display(src)
			}
			v.Sources[k] = src
		}
	}
	trep := rep
	if tc != nil {
		if _, r2, err := s.savedLoad(tc); err == nil {
			trep = r2
		}
		for _, k := range agentKeys {
			if src := sourceOf(trep, k); src != "" && src != sourceOf(rep, k) && !strings.HasPrefix(src, "env:") {
				if v.Project == nil {
					v.Project = map[string]string{}
				}
				v.Project[k] = s.display(src)
			}
		}
	}
	if trep != nil && tc != nil && !tc.trusted {
		for _, is := range trep.ProjectRisks {
			if strings.HasPrefix(is.Path, "agents.") && !slices.Contains(v.Ignored, is.Path) {
				v.Ignored = append(v.Ignored, is.Path)
			}
		}
	}
	reply(w, v, nil)
}

// sourceOf is the source of a configuration key, or of the first leaf under it (a list's elements are recorded by index).
func sourceOf(rep *config.Report, key string) string {
	if rep == nil {
		return ""
	}
	if src, ok := rep.Origins[key]; ok {
		return src
	}
	best := ""
	for k := range rep.Origins {
		if strings.HasPrefix(k, key+".") && (best == "" || k < best) {
			best = k
		}
	}
	return rep.Origins[best]
}

// handleAgentsSave is POST /api/agents: keep a delegation policy in the user's configuration (the whole agents section of that file is
// replaced). It applies to sessions started afterwards; a running session keeps the policy it started with. Over names a project file
// that still changes what a new session reads.
func (s *service) handleAgentsSave(w http.ResponseWriter, r *http.Request) {
	var req wire.AgentsSave
	if !web.DecodeJSON(w, r, &req) {
		return
	}
	p := req.Policy
	if err := checkPolicy(p); err != nil {
		reply(w, nil, err)
		return
	}
	if changed := s.newCommands(p); len(changed) > 0 && !s.confirmNeed(w, r, agentsScope(p), changed) {
		return
	}
	note := s.commentsNote()
	path := config.UserConfigPath(s.o.Home)
	if err := config.Save(path, map[string]any{"agents": configPatch(p)}); err != nil {
		web.Logf(r, "agents policy not saved")
		reply(w, nil, fail(http.StatusUnprocessableEntity, "rejected", "your configuration file could not be changed (it does not load: see `sleipnir config`)"))
		return
	}
	web.Logf(r, "agents policy saved")
	if s.commentsNote() != "" {
		note = "" // nothing was written: the comments are still there
	}
	out := wire.AgentsSaved{OK: true, File: s.display(path), Saved: p, Note: note}
	var tc *tabCtx
	if s.host != nil && s.host.Active() != "" {
		tc, _ = s.tabByID(s.host.Active())
	}
	if cfg, rep, err := s.savedLoad(tc); err == nil {
		out.Saved = policyOfConfig(cfg.Agents)
		for _, k := range agentKeys {
			if src := sourceOf(rep, k); src != "" && rep.LayerKind(src) != "user" && rep.LayerKind(src) != "" {
				out.Over = "saved, but " + s.display(src) + " sets " + k + ", and it wins over your file: change or remove it there"
				break
			}
		}
	}
	if out.Saved.Models == nil {
		out.Saved.Models = []wire.AgentModel{}
	}
	reply(w, out, nil)
}

// checkPolicy refuses a policy the harness would not start with, or one too large to be a person's: the tree's own rules (known kinds
// of work, an external agent's command when it has one), model references of the right shape, a command only for an external agent, and bounds.
func checkPolicy(p wire.AgentPolicy) error {
	bad := func(msg string) error { return fail(http.StatusBadRequest, "bad_request", msg) }
	if len(p.Models) > maxAgentModels {
		return bad("at most " + strconv.Itoa(maxAgentModels) + " models")
	}
	for _, c := range []int{p.MaxConcurrent, p.MaxTotal, p.MaxDepth, p.MaxChildren} {
		if c < 0 || c > maxAgentCap {
			return bad("a cap is a number from 0 (the default) to " + strconv.Itoa(maxAgentCap))
		}
	}
	for i, m := range p.Models {
		at := "models[" + strconv.Itoa(i) + "]"
		ref := strings.TrimSpace(m.Model)
		external := strings.HasPrefix(ref, tree.ExternalPrefix)
		switch {
		case !external:
			if _, _, ok := config.SplitModelRef(ref); !ok || len(ref) > maxAgentText || strings.ContainsAny(ref, " \t\n\x00") {
				return bad(at + ": a model is named provider/model (see the catalogue), or acp:NAME for an external agent")
			}
			if m.Command != "" || len(m.Args) > 0 {
				return bad(at + ": only an external agent (acp:NAME) has a command")
			}
		case len(ref) == len(tree.ExternalPrefix) || len(ref) > 64 || !nameRe.MatchString(ref[len(tree.ExternalPrefix):]):
			return bad(at + ": an external agent is named acp: and letters, digits, dots, dashes or underscores")
		}
		if len(m.Args) > maxAgentArgs {
			return bad(at + ": at most " + strconv.Itoa(maxAgentArgs) + " arguments")
		}
		for _, a := range append([]string{m.Command}, m.Args...) {
			if len(a) > maxAgentText || strings.ContainsRune(a, 0) {
				return bad(at + ": a command or an argument is too long or holds a NUL")
			}
		}
		if len(m.Family) > 64 || (m.Family != "" && !nameRe.MatchString(strings.TrimSpace(m.Family))) {
			return bad(at + ": a family is a short name: letters, digits, dots, dashes or underscores")
		}
		if m.MaxConcurrent < 0 || m.MaxConcurrent > maxAgentCap {
			return bad(at + ": max concurrent is a number from 0 (only the tree's cap) to " + strconv.Itoa(maxAgentCap))
		}
	}
	if err := treePolicy(p).Validate(); err != nil {
		return bad(err.Error())
	}
	return nil
}

// newCommands lists the external agents of p whose command line is not what the user's own configuration file holds now: what a save
// would let the harness start that it would not start before, one line each.
func (s *service) newCommands(p wire.AgentPolicy) []string {
	have := map[string]bool{}
	if layers, _, err := config.LoadLayers(config.LoadOpts{Home: s.o.Home, Cwd: s.o.Home, UntrustedProject: true}); err == nil {
		for _, l := range layers {
			if l.Kind != "user" {
				continue
			}
			var a struct {
				Agents config.Agents `json:"agents"`
			}
			if b, err := json.Marshal(l.Values); err == nil && json.Unmarshal(b, &a) == nil {
				for _, m := range a.Agents.Models {
					have[commandLine(m.Model, m.Command, m.Args)] = true
				}
			}
		}
	}
	var out []string
	for _, m := range p.Models {
		if !strings.HasPrefix(strings.TrimSpace(m.Model), tree.ExternalPrefix) {
			continue
		}
		if cl := commandLine(strings.TrimSpace(m.Model), m.Command, m.Args); !have[cl] {
			if m.Command == "" {
				out = append(out, strings.TrimSpace(m.Model)+" runs the agent the ACP registry names (its program on PATH, or npx or uvx)")
			} else {
				out = append(out, strings.TrimSpace(m.Model)+" runs "+shownWords(append([]string{m.Command}, m.Args...)))
			}
		}
	}
	return out
}

// commandLine is an external agent's identity for comparing two policies: its name, its command and its arguments.
func commandLine(model, command string, args []string) string {
	return model + "\x00" + command + "\x00" + strings.Join(args, "\x00")
}

// agentsScope is the confirmation scope of saving exactly the external agents of p: their names, commands and arguments.
func agentsScope(p wire.AgentPolicy) string {
	m := map[string]string{}
	for i, a := range p.Models {
		if strings.HasPrefix(strings.TrimSpace(a.Model), tree.ExternalPrefix) {
			m[strconv.Itoa(i)] = commandLine(strings.TrimSpace(a.Model), a.Command, a.Args)
		}
	}
	return "agents.external:" + d16(m)
}

// policyOfConfig is the configuration's agents section as the page shows it.
func policyOfConfig(c config.Agents) wire.AgentPolicy {
	p := wire.AgentPolicy{Models: []wire.AgentModel{}, MaxConcurrent: c.MaxConcurrent, MaxTotal: c.MaxTotal, MaxDepth: c.MaxDepth,
		MaxChildren: c.MaxChildren, Off: c.Off, Review: c.Review}
	for _, m := range c.Models {
		p.Models = append(p.Models, wire.AgentModel{Model: m.Model, Work: slices.Clone(m.Work), MaxConcurrent: m.MaxConcurrent,
			Family: m.Family, Command: m.Command, Args: slices.Clone(m.Args)})
	}
	return p
}

// policyOfTree is a running session's policy as the page shows it (its caps filled with the defaults).
func policyOfTree(t tree.Policy) wire.AgentPolicy {
	p := wire.AgentPolicy{Models: []wire.AgentModel{}, MaxConcurrent: t.MaxConcurrent, MaxTotal: t.MaxTotal, MaxDepth: t.MaxDepth,
		MaxChildren: t.MaxChildren, Off: t.Off, Review: t.Review}
	for _, m := range t.Models {
		p.Models = append(p.Models, wire.AgentModel{Model: m.Ref, Work: slices.Clone(m.Work), MaxConcurrent: m.MaxConcurrent,
			Family: m.Family, Command: m.Command, Args: slices.Clone(m.Args)})
	}
	return p
}

// treePolicy is a policy of the page as the tree takes it.
func treePolicy(p wire.AgentPolicy) tree.Policy {
	t := tree.Policy{MaxConcurrent: p.MaxConcurrent, MaxTotal: p.MaxTotal, MaxDepth: p.MaxDepth, MaxChildren: p.MaxChildren, Off: p.Off,
		Review: p.Review}
	for _, m := range p.Models {
		t.Models = append(t.Models, tree.ModelRule{Ref: strings.TrimSpace(m.Model), Work: slices.Clone(m.Work), MaxConcurrent: m.MaxConcurrent,
			Family: strings.TrimSpace(m.Family), Command: m.Command, Args: slices.Clone(m.Args)})
	}
	return t
}

// configPatch is the agents section a policy writes into the user's file: every key, a zero or empty value removed (null), so the
// section is the policy and nothing of the one before it.
func configPatch(p wire.AgentPolicy) map[string]any {
	orNil := func(n int) any {
		if n == 0 {
			return nil
		}
		return n
	}
	models := make([]any, 0, len(p.Models))
	for _, m := range p.Models {
		e := map[string]any{"model": strings.TrimSpace(m.Model)}
		if len(m.Work) > 0 {
			e["work"] = slices.Clone(m.Work)
		}
		if m.MaxConcurrent > 0 {
			e["max_concurrent"] = m.MaxConcurrent
		}
		if f := strings.TrimSpace(m.Family); f != "" {
			e["family"] = f
		}
		if m.Command != "" {
			e["command"] = m.Command
		}
		if len(m.Args) > 0 {
			e["args"] = slices.Clone(m.Args)
		}
		models = append(models, e)
	}
	out := map[string]any{"models": models, "max_concurrent": orNil(p.MaxConcurrent), "max_total": orNil(p.MaxTotal),
		"max_depth": orNil(p.MaxDepth), "max_children": orNil(p.MaxChildren), "off": nil, "review": nil}
	if len(models) == 0 {
		out["models"] = nil
	}
	if p.Off {
		out["off"] = true
	}
	if r := strings.TrimSpace(p.Review); r != "" {
		out["review"] = r
	}
	return out
}
