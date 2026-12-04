package main

import (
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/session"
)

// /agents stop takes exactly one id (or all), and a session with no child agents says so; anything else after /agents is answered
// with the usage. (The stop itself is the tree's Cancel, tested in internal/tree.)
func TestAgentsStopSlashRefusesWhatItCannotStop(t *testing.T) {
	var b strings.Builder
	agentsSlash(&b, &session.Session{}, []string{"stop", "code-1"})
	if !strings.Contains(b.String(), "no child agents") {
		t.Fatalf("no tree: %q", b.String())
	}
	for _, args := range [][]string{{"stop"}, {"kill", "code-1"}, {"stop", "code-1", "code-2"}} {
		b.Reset()
		agentsSlash(&b, &session.Session{}, args)
		if !strings.HasPrefix(b.String(), "usage: /agents") {
			t.Fatalf("%q: %q", args, b.String())
		}
	}
}
