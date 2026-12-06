package session

import (
	"slices"
	"strings"
	"testing"
)

// An external agent is a program of someone else's: it starts with the person's environment, its own logins included, but with
// none of Sleipnir's own secrets (its keys and tokens).
func TestAnExternalAgentGetsNoneOfSleipnirsSecrets(t *testing.T) {
	env := externalEnvFrom([]string{
		"SLEIPNIR_INSPECT_TOKEN=a",
		"SLEIPNIR_SESSION_TOKEN=b",
		"SLEIPNIR_HEIMDALL_KEY=c",
		"SLEIPNIR_DB_PASSWORD=d",
		"SLEIPNIR_MODEL=x/y",
		"OTHER_AGENT_LOGIN=e",
		"PATH=/usr/bin",
	})
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "SLEIPNIR_") && name != "SLEIPNIR_MODEL" {
			t.Errorf("%s reached the external agent", name)
		}
	}
	for _, want := range []string{"SLEIPNIR_MODEL=x/y", "OTHER_AGENT_LOGIN=e", "PATH=/usr/bin"} {
		if !slices.Contains(env, want) {
			t.Errorf("%s was taken away", want)
		}
	}
}
