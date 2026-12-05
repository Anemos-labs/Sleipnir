package main

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// The first goal of the New session dialog is shown as the person's own words, not as a /goal command they never typed, and the
// goal is set all the same; a research depth before it is not part of what is shown.
func TestTheFirstGoalIsShownAsThePersonsMessage(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("on it"))
	r := newWebRig(t, soloDefaults(project), base)
	r.ready("")
	var created struct{ Tab wire.TabSummary }
	r.json("POST", "/api/sessions", wire.NewSessionRequest{Cwd: project, GoalText: "add pagination to the orders endpoint"}, 201, &created)
	r.ready(created.Tab.ID)
	r.waitEv(created.Tab.ID, "say", map[string]any{"who": "you", "text": "add pagination to the orders endpoint"})
	r.waitEv(created.Tab.ID, "goal", nil)
	for in, want := range map[string]string{"--research=quick build a shop": "build a shop", "plain words": "plain words", "--research=deep": "--research=deep"} {
		if got := firstGoalShown(in); got != want {
			t.Errorf("firstGoalShown(%q) = %q, want %q", in, got, want)
		}
	}
}
