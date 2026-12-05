package main

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// The first research, scan or pentest of a tab is what its summary says it runs (every page and browser reads it from there), and a
// new chat in the tab says nothing again.
func TestTheRunOfATabIsInItsSummary(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	if tab.Run != "" {
		t.Fatalf("a chat runs %q", tab.Run)
	}
	ht := r.h.tab(tab.ID)
	ht.markRun("scan")
	ht.markRun("research") // the first one stands
	var hello helloBody
	r.json("GET", "/api/hello", nil, 200, &hello)
	if len(hello.Tabs) != 1 || hello.Tabs[0].Run != "scan" {
		t.Fatalf("hello does not say what the tab runs: %+v", hello.Tabs)
	}
	gen := ht.Summary().Gen
	r.json("POST", "/api/sessions/"+tab.ID+"/restart", wire.RestartRequest{Kind: "new", Fresh: true}, 202, nil)
	r.waitForSID(tab.ID, gen+1)
	if got := ht.Summary().Run; got != "" {
		t.Errorf("a new chat still says %q", got)
	}
}

// A run started from the page shows what the person asked, not the goal the harness writes for it, and marks its session.
func TestARunStartedFromThePageShowsWhatThePersonAsked(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("on it"))
	base.Config.Plugins.Profile = "full"
	base.NoWeb = false
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	r.json("POST", "/api/sessions/"+tab.ID+"/research", wire.ResearchRequest{Action: "start", Question: "which queue fits us best?", Depth: "quick"}, 200, nil)
	r.waitEv(tab.ID, "say", map[string]any{"who": "you", "text": "which queue fits us best?"})
	if got := r.h.tab(tab.ID).Summary().Run; got != "research" {
		t.Errorf("the session is marked %q", got)
	}
}
