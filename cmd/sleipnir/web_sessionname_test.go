package main

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// A session started from the page without a name of its own keeps the tab's name (the folder it works in) in its sidecar, so that
// every list that reads the recording — the sidebar's Recent, the Sessions view, the resume dialog, sleipnir sessions — shows what
// the live tab shows, not the session's id, which reads as a random date.
func TestTheSessionKeepsTheTabsNameInItsSidecar(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("hi"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	s := r.h.tab(tab.ID).session()
	if s == nil {
		t.Fatal("the tab has no session")
	}
	m, err := session.LoadMeta(s.Dir)
	if err != nil {
		t.Fatalf("the sidecar of %s: %v", s.Dir, err)
	}
	if m.Name != tab.Name {
		t.Errorf("web.json name = %q, want the tab's name %q (the folder the session works in, not its id %s)", m.Name, tab.Name, s.ID)
	}
}

// A name given when the session is made is kept as it is, not replaced by the folder's.
func TestAGivenNameIsKeptInItsSidecar(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("hi"))
	r := newWebRig(t, soloDefaults(project), base)
	r.ready("")
	var created struct{ Tab wire.TabSummary }
	r.json("POST", "/api/sessions", wire.NewSessionRequest{Cwd: project, Name: "my session"}, 201, &created)
	got := r.ready(created.Tab.ID)
	s := r.h.tab(got.ID).session()
	if s == nil {
		t.Fatal("the tab has no session")
	}
	m, err := session.LoadMeta(s.Dir)
	if err != nil {
		t.Fatalf("the sidecar of %s: %v", s.Dir, err)
	}
	if m.Name != "my session" {
		t.Errorf("web.json name = %q, want %q", m.Name, "my session")
	}
	if got.Name != "my session" {
		t.Errorf("the tab is named %q, want %q", got.Name, "my session")
	}
}
