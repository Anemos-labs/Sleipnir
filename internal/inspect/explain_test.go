package inspect

import (
	"strings"
	"testing"
)

// An anomaly in the agent pin (G2, internal key "role") is titled with the name the explanation and the legend use.
func TestAnomalyTitlesNameTheAgentPin(t *testing.T) {
	s := &Session{}
	for kind, want := range map[string]string{"drift": "Prefix drift in agent", "undeclared": "Layer agent changed without a declared rebase"} {
		out := s.explainLocked(&anomaly{Anomaly: Anomaly{Kind: kind, Diverged: "role", Changed: []string{"G2"}}})
		if out.Title != want || strings.Contains(out.Title, "role") {
			t.Errorf("%s: title %q, want %q", kind, out.Title, want)
		}
	}
}
