package main

import (
	"path/filepath"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tree"
)

// webPolicy keeps only model selection and limits. External commands and
// frontier access must come from the current configuration, never metadata.
func webPolicy(p *tree.Policy) *tree.Policy {
	if p == nil {
		return nil
	}
	q := treePolicyOf(wirePolicyOf(*p))
	for _, m := range q.Models {
		if m.External() || m.Command != "" || len(m.Args) != 0 {
			return nil
		}
	}
	if q.Validate() != nil {
		return nil
	}
	return &q
}

// recordLaunch runs at startup and under sessMu for a model or budget change.
func (t *webTab) recordLaunch(s *session.Session) {
	o := s.Options()
	if err := session.UpdateMeta(s.Dir, func(m *session.Meta) {
		m.Launch = &session.WebLaunch{
			Cwd: s.Cwd(), Model: s.ModelRef(), Mode: string(s.Perm.Mode()),
			Budget: s.Budget(), CompactAt: o.CompactAtPercent, Sandbox: o.Sandbox,
			NoMemory: o.NoMemory, NoMCP: o.NoMCP, Roles: o.RoleModels, Agents: webPolicy(o.Agents),
			MaxConcurrent: o.AgentLimits.MaxConcurrent, MaxDepth: o.AgentLimits.MaxDepth, NoAgents: o.AgentLimits.Off,
		}
	}); err != nil {
		t.sys("⚠", "could not save session settings: "+clip(err.Error(), 200))
	}
}

// recordedLaunch reads the sidecar once. Only older recordings need a log
// summary to recover the working folder and provider-qualified model.
func recordedLaunch(dir string) session.Meta {
	m, _ := session.LoadMeta(dir)
	if m.Launch != nil && filepath.IsAbs(m.Launch.Cwd) {
		return m
	}
	sum := session.Summarize(eventsPath(dir))
	ref := sum.Model
	if ref != "" && sum.Provider != "" && !strings.HasPrefix(ref, sum.Provider+"/") {
		ref = sum.Provider + "/" + ref
	}
	m.Launch = &session.WebLaunch{Cwd: sum.Cwd, Model: ref, Mode: sum.Mode, Budget: -1, CompactAt: -1}
	return m
}

// resumeDefaults overlays session preferences without granting authority or
// changing the defaults shared by other tabs. A tighter server budget wins.
func (h *webHostImpl) resumeDefaults(l *session.WebLaunch, cwd string) webDefaults {
	d := h.d
	d.Cwd = cwd
	usable := func(ref string) bool { return ref != "" && len(ref) <= 300 && h.resumeModelUsable(ref, cwd) }
	if usable(l.Model) {
		d.Model = l.Model
	}
	if l.Mode == "plan" || l.Mode == "default" && d.Mode != "" && d.Mode != "plan" {
		d.Mode = l.Mode
	}
	if l.Budget > 0 && (d.BudgetUSD == 0 || l.Budget < d.BudgetUSD) {
		d.BudgetUSD = l.Budget
	}
	if session.CheckCompactAt(l.CompactAt) == nil {
		d.CompactAtPercent = l.CompactAt
	}
	d.NoMemory = d.NoMemory || l.NoMemory
	d.NoMCP = d.NoMCP || l.NoMCP
	if len(l.Roles) > 0 {
		roles := make(map[string]string)
		for k, v := range d.RoleModels {
			roles[k] = v
		}
		for k, v := range l.Roles {
			if session.ServiceRole(k) && usable(v) {
				roles[k] = v
			}
		}
		d.RoleModels = roles
	}
	if d.Agents.MaxConcurrent == 0 {
		d.Agents.MaxConcurrent = l.MaxConcurrent
	}
	if d.Agents.MaxDepth == 0 {
		d.Agents.MaxDepth = l.MaxDepth
	}
	d.Agents.Off = d.Agents.Off || l.NoAgents
	return d
}

// resumeArgs routes sandbox options through the same parser as a new chat.
func resumeArgs(d webDefaults, sid string, l *session.WebLaunch) []string {
	args := chatArgsOf(d, sid)
	if l.Sandbox.Enabled() {
		args = append(args, "--sandbox", l.Sandbox.String())
		if l.Sandbox.Network {
			args = append(args, "--sandbox-network")
		}
	}
	return args
}
