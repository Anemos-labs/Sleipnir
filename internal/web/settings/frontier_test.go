package settings

import (
	"net/http"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// The frontier help card: off until saved on, the presets and the agents it knows, and a save that writes agents.frontier to the
// user's file (an empty value removed) and refuses what it does not know.
func TestFrontierHelpIsShownAndSaved(t *testing.T) {
	e := memEnv(t)
	var v wire.FrontierView
	e.ok(http.MethodGet, "/api/frontier", nil, nil, &v)
	if v.Saved.Enabled || len(v.Presets) != 4 || v.Presets[0].ID != "stuck" || len(v.Agents) != 2 || v.Agents[0].ID != "claude-acp" || v.File == "" {
		t.Fatalf("view = %+v", v)
	}
	var r wire.FrontierSaved
	e.ok(http.MethodPost, "/api/frontier", wire.AgentFrontier{Enabled: true, Agents: []string{"claude-acp"}, Access: "Read", MaxCalls: 3, Guidance: "architect"}, nil, &r)
	if !r.OK || !r.View.Saved.Enabled || r.View.Saved.Access != "read" || r.View.Saved.MaxCalls != 3 || r.View.Saved.Guidance != "architect" {
		t.Fatalf("saved = %+v", r)
	}
	cfg, _, _ := config.Load(config.LoadOpts{Home: e.home, Cwd: e.home, UntrustedProject: true})
	if f := cfg.Agents.Frontier; !f.Enabled || len(f.Agents) != 1 || f.Access != "read" {
		t.Errorf("the configuration holds %+v", f)
	}
	e.ok(http.MethodPost, "/api/frontier", wire.AgentFrontier{}, nil, &r)
	if cfg, _, _ = config.Load(config.LoadOpts{Home: e.home, Cwd: e.home, UntrustedProject: true}); cfg.Agents.Frontier.Enabled || cfg.Agents.Frontier.Access != "" {
		t.Errorf("turned off, the keys are gone: %+v", cfg.Agents.Frontier)
	}
	for _, bad := range []wire.AgentFrontier{{Access: "everything"}, {MaxCalls: -1}, {Agents: []string{"../x"}}} {
		if rec := e.do(http.MethodPost, "/api/frontier", bad, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%+v: %d", bad, rec.Code)
		}
	}
}
