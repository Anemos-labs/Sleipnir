package session

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/tree"
)

func TestResumePolicyHonorsConfiguredOff(t *testing.T) {
	cfg := config.Defaults()
	s := &Session{cfg: cfg, opts: Options{Resume: "latest", Agents: &tree.Policy{MaxDepth: 2}}}
	if s.agentPolicy().Off {
		t.Fatal("delegation unexpectedly disabled in the control case")
	}
	cfg.Agents.Off = true
	if !s.agentPolicy().Off {
		t.Fatal("saved delegation policy overrode configured off")
	}
}
