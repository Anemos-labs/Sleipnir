package settings

import (
	"net/http"
	"os/exec"
	"slices"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/tree"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// registerFrontier adds the routes of the frontier help card of Settings › Agents: what the user's configuration saves (off by
// default), the presets of when to ask, and the agents that can be asked here.
func (s *service) registerFrontier() {
	s.srv.HandleFunc("GET /api/frontier", s.handleFrontier, web.RouteOpts{})
	s.srv.HandleFunc("POST /api/frontier", s.handleFrontierSave, web.RouteOpts{MaxBody: 32 << 10})
}

// frontierNames are the names of the agents frontier help knows by default.
var frontierNames = map[string]string{"claude-acp": "Claude Code", "codex-acp": "Codex"}

// frontierView is frontier help as the user's configuration saves it.
func (s *service) frontierView() (wire.FrontierView, error) {
	cfg, _, err := s.savedLoad(nil)
	if err != nil {
		return wire.FrontierView{}, err
	}
	f := cfg.Agents.Frontier
	v := wire.FrontierView{Saved: wire.AgentFrontier{Enabled: f.Enabled, Agents: slices.Clone(f.Agents), Access: f.Access, MaxCalls: f.MaxCalls, Guidance: f.Guidance},
		File: s.display(config.UserConfigPath(s.o.Home))}
	for _, p := range tree.FrontierPresets {
		v.Presets = append(v.Presets, wire.FrontierPreset{ID: p.ID, Name: p.Name, Text: p.Text})
	}
	for _, d := range tree.DefaultFrontierAgents {
		_, err := exec.LookPath(d[1])
		v.Agents = append(v.Agents, wire.FrontierAgent{ID: d[0], Name: frontierNames[d[0]], Program: d[1], Installed: err == nil})
	}
	return v, nil
}

// handleFrontier is GET /api/frontier.
func (s *service) handleFrontier(w http.ResponseWriter, r *http.Request) {
	v, err := s.frontierView()
	if err != nil {
		reply(w, nil, fail(http.StatusUnprocessableEntity, "config_invalid", "the configuration does not load: see `sleipnir config`"))
		return
	}
	reply(w, v, nil)
}

// handleFrontierSave is POST /api/frontier: keep frontier help as given in the user's configuration (agents.frontier), every key, an
// empty one removed. An access other than question or read, a negative number of questions or an agent id that is not a word is
// refused.
func (s *service) handleFrontierSave(w http.ResponseWriter, r *http.Request) {
	var req wire.AgentFrontier
	if !web.DecodeJSON(w, r, &req) {
		return
	}
	access := strings.ToLower(strings.TrimSpace(req.Access))
	if access != "" && access != tree.AccessQuestion && access != tree.AccessRead || req.MaxCalls < 0 || req.MaxCalls > 1000 {
		reply(w, nil, fail(http.StatusBadRequest, "bad_request", "the access is question or read, and the questions a whole number from 0 (the default, 5) to 1000"))
		return
	}
	var agents []any
	for _, a := range req.Agents {
		a = strings.TrimSpace(a)
		if a == "" || strings.ContainsAny(a, " \t\r\n/\\") || len(a) > 64 {
			reply(w, nil, fail(http.StatusBadRequest, "bad_request", "an agent is an ACP registry id, such as claude-acp"))
			return
		}
		agents = append(agents, a)
	}
	patch := map[string]any{"enabled": nil, "agents": nil, "access": nil, "max_calls": nil, "guidance": nil}
	if req.Enabled {
		patch["enabled"] = true
	}
	if len(agents) > 0 {
		patch["agents"] = agents
	}
	if access != "" {
		patch["access"] = access
	}
	if req.MaxCalls > 0 {
		patch["max_calls"] = req.MaxCalls
	}
	if g := strings.TrimSpace(req.Guidance); g != "" {
		if len(g) > 4000 {
			reply(w, nil, fail(http.StatusBadRequest, "bad_request", "the guidance is at most 4000 characters"))
			return
		}
		patch["guidance"] = g
	}
	path := config.UserConfigPath(s.o.Home)
	if err := config.Save(path, map[string]any{"agents": map[string]any{"frontier": patch}}); err != nil {
		web.Logf(r, "frontier help not saved")
		reply(w, nil, fail(http.StatusUnprocessableEntity, "rejected", "your configuration file could not be changed (it does not load: see `sleipnir config`)"))
		return
	}
	web.Logf(r, "frontier help saved")
	v, err := s.frontierView()
	if err != nil {
		reply(w, nil, fail(http.StatusUnprocessableEntity, "rejected", "saved, but the configuration no longer loads: see `sleipnir config`"))
		return
	}
	reply(w, wire.FrontierSaved{OK: true, View: v}, nil)
}
