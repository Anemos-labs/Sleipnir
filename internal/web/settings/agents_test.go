package settings

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/tree"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// The Agents page reads the delegation policy a new session starts with, the defaults a zero cap stands for and the kinds of work; a
// policy saved there replaces the agents section of the user's file and is what the page and the configuration read next.
func TestAgentsPolicyIsReadAndSaved(t *testing.T) {
	e := newEnv(t, nil)
	var v wire.AgentsView
	e.ok("GET", "/api/agents", nil, nil, &v)
	if len(v.Saved.Models) != 0 || v.Saved.MaxDepth != 0 || v.Defaults.MaxDepth != tree.DefaultMaxDepth || v.Defaults.MaxConcurrent != tree.DefaultMaxConcurrent ||
		!slices.Equal(v.Kinds, tree.Kinds) || v.File != "~/.sleipnir/config.json" || v.Session != nil {
		t.Fatalf("nothing saved yet: %+v", v)
	}
	p := wire.AgentPolicy{Models: []wire.AgentModel{{Model: "acme/big", Work: []string{"plan", "review"}}, {Model: "acme/small", MaxConcurrent: 4}},
		MaxConcurrent: 8, MaxDepth: 2}
	var r wire.AgentsSaved
	e.ok("POST", "/api/agents", wire.AgentsSave{Policy: p}, nil, &r)
	if !r.OK || r.Over != "" || len(r.Saved.Models) != 2 || r.Saved.MaxConcurrent != 8 || r.Saved.MaxDepth != 2 {
		t.Fatalf("saved: %+v", r)
	}
	cfg, _, err := config.Load(config.LoadOpts{Home: e.home, Cwd: e.home, UntrustedProject: true})
	if err != nil || len(cfg.Agents.Models) != 2 || cfg.Agents.Models[0].Model != "acme/big" || !slices.Equal(cfg.Agents.Models[0].Work, []string{"plan", "review"}) ||
		cfg.Agents.Models[1].MaxConcurrent != 4 || cfg.Agents.MaxConcurrent != 8 || cfg.Agents.MaxDepth != 2 {
		t.Fatalf("the file holds %+v (%v)", cfg.Agents, err)
	}
	v = wire.AgentsView{}
	e.ok("GET", "/api/agents", nil, nil, &v)
	if len(v.Saved.Models) != 2 || v.Sources["agents.models"] != "~/.sleipnir/config.json" || v.Sources["agents.max_depth"] != "~/.sleipnir/config.json" {
		t.Fatalf("read back: %+v", v)
	}

	// a smaller policy replaces the section: what it leaves out is gone
	e.ok("POST", "/api/agents", wire.AgentsSave{Policy: wire.AgentPolicy{Off: true}}, nil, &r)
	cfg, _, _ = config.Load(config.LoadOpts{Home: e.home, Cwd: e.home, UntrustedProject: true})
	if len(cfg.Agents.Models) != 0 || cfg.Agents.MaxConcurrent != 0 || cfg.Agents.MaxDepth != 0 || !cfg.Agents.Off {
		t.Fatalf("after the second save: %+v", cfg.Agents)
	}
}

// A policy the harness would not start with is refused, with nothing written.
func TestAgentsPolicyIsChecked(t *testing.T) {
	e := newEnv(t, nil)
	for _, p := range []wire.AgentPolicy{
		{Models: []wire.AgentModel{{Model: "no-provider"}}},
		{Models: []wire.AgentModel{{Model: "acme/big", Work: []string{"juggling"}}}},
		{Models: []wire.AgentModel{{Model: "acme/big", Command: "sh"}}},
		{Models: []wire.AgentModel{{Model: "acp:<b>", Command: "x"}}},
		{MaxDepth: -1},
		{Models: []wire.AgentModel{{Model: "acme/big", MaxConcurrent: -2}}},
		{Review: "sometimes"},
		{Models: []wire.AgentModel{{Model: "acme/big", Family: "<b>"}}},
	} {
		if rec := e.do("POST", "/api/agents", wire.AgentsSave{Policy: p}, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%+v: %d %s", p, rec.Code, rec.Body.String())
		}
	}
	if _, err := os.Stat(config.UserConfigPath(e.home)); err == nil {
		t.Error("a refused policy wrote the configuration")
	}
}

// An external agent is a program the harness starts: a policy that adds one, or changes its command, needs the person's confirmation
// of exactly that command; saving it again unchanged does not.
func TestAnExternalAgentNeedsAConfirmation(t *testing.T) {
	e := newEnv(t, nil)
	p := wire.AgentPolicy{Models: []wire.AgentModel{{Model: "acme/big"}, {Model: "acp:other", Work: []string{"review"}, Command: "other-acp", Args: []string{"--stdio"}}}}
	rec := e.do("POST", "/api/agents", wire.AgentsSave{Policy: p}, nil)
	if rec.Code != http.StatusPreconditionRequired || !strings.Contains(rec.Body.String(), "other-acp --stdio") {
		t.Fatalf("without a confirmation: %d %s", rec.Code, rec.Body.String())
	}
	scope := rec.Header().Get("X-Confirm-Scope")
	if scope != agentsScope(p) {
		t.Fatalf("scope %q", scope)
	}
	var r wire.AgentsSaved
	e.ok("POST", "/api/agents", wire.AgentsSave{Policy: p}, map[string]string{"X-Confirm": e.confirm(scope)}, &r)
	if len(r.Saved.Models) != 2 || r.Saved.Models[1].Command != "other-acp" {
		t.Fatalf("saved: %+v", r)
	}
	e.ok("POST", "/api/agents", wire.AgentsSave{Policy: p}, nil, &r) // the same command again
	p.Models[1].Args = []string{"--stdio", "--yolo"}
	if rec := e.do("POST", "/api/agents", wire.AgentsSave{Policy: p}, nil); rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("a changed command: %d %s", rec.Code, rec.Body.String())
	}
}

// A project file's agents settings that need trust are listed as ignored while the project is not trusted.
func TestAgentsOfAnUntrustedProjectAreNamed(t *testing.T) {
	e := newEnv(t, func(home, repo string) {
		if err := os.MkdirAll(filepath.Join(repo, ".sleipnir"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, config.ProjectConfigPath(repo), `{"agents": {"models": [{"model": "acme/pricey"}], "max_depth": 1}}`)
	})
	var v wire.AgentsView
	e.ok("GET", "/api/agents", nil, nil, &v)
	if len(v.Saved.Models) != 0 || v.Saved.MaxDepth != 1 || !slices.Contains(v.Ignored, "agents.models") {
		t.Fatalf("an untrusted project's policy: %+v", v)
	}
}

// The review mode and each model's family go to the file and come back: a cross-family review compares the families, and a policy
// without them removes them from the file.
func TestAgentsReviewAndFamilyRoundTrip(t *testing.T) {
	e := newEnv(t, nil)
	p := wire.AgentPolicy{Models: []wire.AgentModel{{Model: "acme/big", Family: "acme"}, {Model: "other/small"}}, Review: tree.ReviewAny}
	var r wire.AgentsSaved
	e.ok("POST", "/api/agents", wire.AgentsSave{Policy: p}, nil, &r)
	if r.Saved.Review != tree.ReviewAny || len(r.Saved.Models) != 2 || r.Saved.Models[0].Family != "acme" || r.Saved.Models[1].Family != "" {
		t.Fatalf("saved: %+v", r.Saved)
	}
	cfg, _, err := config.Load(config.LoadOpts{Home: e.home, Cwd: e.home, UntrustedProject: true})
	if err != nil || cfg.Agents.Review != tree.ReviewAny || cfg.Agents.Models[0].Family != "acme" {
		t.Fatalf("the file holds %+v (%v)", cfg.Agents, err)
	}
	var v wire.AgentsView
	e.ok("GET", "/api/agents", nil, nil, &v)
	if v.Saved.Review != tree.ReviewAny || v.Saved.Models[0].Family != "acme" || v.Sources["agents.review"] != "~/.sleipnir/config.json" {
		t.Fatalf("read back: %+v", v)
	}
	e.ok("POST", "/api/agents", wire.AgentsSave{Policy: wire.AgentPolicy{Models: []wire.AgentModel{{Model: "acme/big"}}}}, nil, &r)
	cfg, _, _ = config.Load(config.LoadOpts{Home: e.home, Cwd: e.home, UntrustedProject: true})
	if cfg.Agents.Review != "" || cfg.Agents.Models[0].Family != "" {
		t.Fatalf("after a save without them: %+v", cfg.Agents)
	}
}
