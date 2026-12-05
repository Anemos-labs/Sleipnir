package main

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// startTeam starts a session in the project with the budget of the request and returns its tab.
func (r *webRig) startTeam(project string, budget *float64) string {
	r.t.Helper()
	var created struct{ Tab wire.TabSummary }
	r.json("POST", "/api/sessions", wire.NewSessionRequest{Cwd: project, Budget: budget}, 201, &created)
	r.ready(created.Tab.ID)
	return created.Tab.ID
}

// startBudget is the budget a session started with that of the request runs with (0: no limit).
func (r *webRig) startBudget(project string, budget *float64) float64 {
	r.t.Helper()
	return r.h.tab(r.startTeam(project, budget)).session().Budget()
}

// A session started in the page has no spending cap unless one is asked for, and the New session dialog starts at off. A budget in
// the request is the budget; 0 is off; a session that runs is told off, or a new budget, for the turns from then on.
func TestSessionsOfThePageHaveNoCapUnlessOneIsAsked(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	r.ready("")
	var hello helloBody
	r.json("GET", "/api/hello", nil, 200, &hello)
	if hello.Defaults == nil || hello.Defaults.Budget != nil {
		t.Errorf("the dialog starts with a budget: %+v", hello.Defaults)
	}
	if got := r.startBudget(project, nil); got != 0 {
		t.Errorf("a session started with no budget in the request has the cap %v", got)
	}
	zero, twenty := 0.0, 20.0
	if got := r.startBudget(project, &zero); got != 0 {
		t.Errorf("off: %v", got)
	}
	if got := r.startBudget(project, &twenty); got != 20 {
		t.Errorf("$20: %v", got)
	}
	tab := r.startTeam(project, &twenty)
	r.json("POST", "/api/sessions/"+tab+"/budget", wire.BudgetRequest{Off: true}, 200, nil)
	if got := r.h.tab(tab).session().Budget(); got != 0 {
		t.Errorf("off on a running session: %v", got)
	}
}
