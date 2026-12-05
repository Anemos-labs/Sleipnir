package config

import (
	"strings"
	"testing"
)

// The swarm section of an earlier version loads with a warning that names it, and nothing else of the file is lost: a file
// written for an earlier version keeps working with the agent tree.
func TestAnOldSwarmSectionLoadsWithAWarning(t *testing.T) {
	p := newProj(t)
	p.user(`{"models": {"default": "a/b"}, "swarm": {"max_workers": 8, "budget_usd": 25, "isolation": "worktree"}}`)
	cfg, rep, err := p.load()
	if err != nil {
		t.Fatalf("an old swarm section is refused: %v", err)
	}
	if cfg.Models.Default != "a/b" {
		t.Errorf("the rest of the file was lost: %+v", cfg.Models)
	}
	found := false
	for _, w := range rep.Warnings {
		found = found || strings.Contains(w.Error(), `unknown key "swarm"`)
	}
	if !found {
		t.Errorf("no warning names the swarm section: %+v", rep.Warnings)
	}
	if _, kept := cfg.Extra["swarm"]; !kept {
		t.Errorf("the section is not kept for a later save: %v", cfg.Extra)
	}
}
