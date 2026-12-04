package settings

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// The registry's agents are listed with how each would start here: its program on PATH, or why it cannot start.
func TestTheRegistrySaysHowEachAgentWouldStartHere(t *testing.T) {
	e := newEnv(t, nil)
	cache := filepath.Join(filepath.Dir(session.SessionsDir(e.home)), "cache")
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "npx"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	doc := `{"agents":[{"id":"a","name":"A","distribution":{"npx":{"package":"a@1","args":["acp"]}}},{"id":"b","name":"B","distribution":{"uvx":{"package":"b"}}}]}`
	if err := os.WriteFile(filepath.Join(cache, "acp-registry.json"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	var v wire.AgentRegistry
	e.ok("GET", "/api/agents/registry", nil, nil, &v)
	if len(v.Agents) != 2 || v.Agents[0].How != "npx" || v.Agents[0].Command != "npx -y a@1 acp" || v.Agents[1].How != "no" || v.Agents[1].Why == "" {
		t.Errorf("the registry: %+v", v.Agents)
	}
}
