package session

import (
	"slices"
	"strings"
	"testing"
)

// An external agent is a program of someone else's: it starts with the person's environment, its own logins included, but with
// none of Sleipnir's own secrets (its keys and tokens).
func TestAnExternalAgentGetsNoneOfSleipnirsSecrets(t *testing.T) {
	t.Setenv("SLEIPNIR_INSPECT_TOKEN", "a")
	t.Setenv("SLEIPNIR_SESSION_TOKEN", "b")
	t.Setenv("SLEIPNIR_HEIMDALL_KEY", "c")
	t.Setenv("SLEIPNIR_DB_PASSWORD", "d")
	t.Setenv("SLEIPNIR_MODEL", "x/y")
	t.Setenv("OTHER_AGENT_LOGIN", "e")
	env := externalEnv()
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "SLEIPNIR_") && name != "SLEIPNIR_MODEL" {
			t.Errorf("%s reached the external agent", name)
		}
	}
	for _, want := range []string{"SLEIPNIR_MODEL=x/y", "OTHER_AGENT_LOGIN=e"} {
		if !slices.Contains(env, want) {
			t.Errorf("%s was taken away", want)
		}
	}
}
