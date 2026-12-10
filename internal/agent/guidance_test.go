package agent_test

import (
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/agent"
)

// The constitution teaches the habits whose absence made real runs fail: the user's names kept exactly, requirements checked before
// finishing, tests that actually ran (a missing runner set up in a project virtual environment, never system-wide), no weakened tests,
// and a report that shows its evidence. Every agent reads it.
func TestConstitutionTeachesSpecificationAndVerification(t *testing.T) {
	for range 1 {
		c := agent.Constitution(agent.ConstitutionOpts{})
		for _, want := range []string{
			"# The user's words are the specification",
			"exactly as the user wrote it",
			"check each one before you finish",
			"# Verify your work",
			"python3 -m venv .venv",
			".venv/bin/python -m pytest",
			"Never use sudo, pip install --user",
			"Never make a test pass by weakening it",
			"never describe tests as passing when they did not run",
			"# Examples",
			"# Finishing",
		} {
			if !strings.Contains(c, want) {
				t.Errorf("the constitution does not say %q", want)
			}
		}
	}
}

// A request to build something is a request for a product: the constitution makes production quality the default (complete,
// secure, designed, fast at scale, looked at), so nobody has to ask for it, while changes inside an existing project stay focused.
func TestConstitutionImpliesProductionQuality(t *testing.T) {
	for range 1 {
		c := agent.Constitution(agent.ConstitutionOpts{})
		for _, want := range []string{
			"# Build to ship",
			"Production quality is implied",
			"Secure by default",
			"professionally designed product",
			"Fast at realistic scale",
			"every screen of a user interface, at phone and desktop widths and in each theme",
			"Look at work with a visual result before you call it done",
			"vision: true",
			"its stack and conventions win",
			"keep it that",
		} {
			if !strings.Contains(c, want) {
				t.Errorf("the constitution does not say %q", want)
			}
		}
		if strings.Contains(c, "no more and no less") {
			t.Errorf("the constitution still caps a build at the literal request")
		}
	}
}
