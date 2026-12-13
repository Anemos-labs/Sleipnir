package main

import (
	"os"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tree"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// A recorded session resumes in a new tab with the settings it ran with: its folder (cwd), its reasoning effort (the sidecar the
// session wrote) and its conversation. The resume needs no New session dialog: the recorded row's Resume goes straight through.
func TestWebHostResumeRerunsTheRecordedSession(t *testing.T) {
	project := webWorld(t)
	m, base := newWebModel(t, sayScript("ok"))
	d := soloDefaults(project)
	d.Model = "mock-1"
	r := newWebRig(t, d, base)
	tab := r.ready("")
	// the session runs with an effort and a message, then closes: it is recorded with both
	r.json("POST", "/api/sessions/"+tab.ID+"/effort", wire.EffortRequest{Level: "high"}, 200, nil)
	r.json("POST", "/api/sessions/"+tab.ID+"/budget", wire.BudgetRequest{USD: 3}, 200, nil)
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "remember this"}, 200, nil)
	r.waitEv(tab.ID, "final", nil)
	sid := r.h.tab(tab.ID).session().ID
	dir := r.h.tab(tab.ID).session().Dir
	if md, err := session.LoadMeta(dir); err != nil || md.Effort != "high" {
		t.Fatalf("the effort was not recorded in the sidecar: %+v %v", md, err)
	}
	// a second tab must be open before the first can be closed (the last tab cannot be closed)
	var created struct{ Tab wire.TabSummary }
	r.json("POST", "/api/sessions", newSessionRequest{NewSessionRequest: wire.NewSessionRequest{Cwd: project}, ClientID: "c2"}, 201, &created)
	r.ready(created.Tab.ID)
	r.json("DELETE", "/api/sessions/"+tab.ID, nil, 200, nil)
	r.waitFor("tab remove", func(f frame) bool { return f.event == "tab" && strings.Contains(string(f.data), `"op":"remove"`) })

	var resumed struct{ Tab wire.TabSummary }
	r.json("POST", "/api/sessions/resume", wire.ResumeRequest{From: sid}, 201, &resumed)
	got := r.ready(resumed.Tab.ID)
	if got.SID != sid {
		t.Errorf("the resumed tab has sid %s, want %s", got.SID, sid)
	}
	if got.Cwd != project {
		t.Errorf("the resumed tab works in %s, want %s", got.Cwd, project)
	}
	s := r.h.tab(resumed.Tab.ID).session()
	if s == nil {
		t.Fatal("the resumed tab has no session")
	}
	if want, _ := s.Effort(); want != "high" {
		t.Errorf("the resumed session runs with effort %q, want high", want)
	}
	if s.Budget() != 3 {
		t.Errorf("resumed budget = %g, want 3", s.Budget())
	}
	if s.Model.ID != "mock-1" {
		t.Errorf("the resumed session runs on model %q, want mock-1", s.Model.ID)
	}
	if got := r.h.tab(resumed.Tab.ID).Summary(); got.Cwd != project {
		t.Errorf("the resumed summary cwd = %s", got.Cwd)
	}
	_ = m
}

func TestResumeKeepsServerRestrictions(t *testing.T) {
	h := &webHostImpl{d: webDefaults{BudgetUSD: 2, NoMemory: true, NoMCP: true}}
	for _, mode := range []string{"default", "yolo", "bypass", "accept-edits"} {
		d := h.resumeDefaults(&session.WebLaunch{Mode: mode, Budget: 5}, t.TempDir())
		if d.Mode != "" || d.BudgetUSD != 2 || !d.NoMemory || !d.NoMCP {
			t.Errorf("saved mode %s overrode configuration or limits: %+v", mode, d)
		}
	}
	if webPolicy(&tree.Policy{Models: []tree.ModelRule{{Ref: " acp:local "}}}) != nil {
		t.Fatal("metadata restored an external agent")
	}
}

// A recorded session whose folder is gone cannot be resumed: the route says not_resumable, and the page falls back to the New
// session dialog (which is what the screen offers for a session that cannot be resumed).
func TestWebHostResumeMissingFolderFallsBack(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "one"}, 200, nil)
	r.waitEv(tab.ID, "final", nil)
	sid := r.h.tab(tab.ID).session().ID
	dir := r.h.tab(tab.ID).session().Dir
	var created struct{ Tab wire.TabSummary }
	r.json("POST", "/api/sessions", newSessionRequest{NewSessionRequest: wire.NewSessionRequest{Cwd: project}, ClientID: "c2"}, 201, &created)
	r.ready(created.Tab.ID)
	r.json("DELETE", "/api/sessions/"+tab.ID, nil, 200, nil)
	r.waitFor("tab remove", func(f frame) bool { return f.event == "tab" && strings.Contains(string(f.data), `"op":"remove"`) })
	// the folder the session ran in is gone
	if err := os.RemoveAll(project); err != nil {
		t.Fatal(err)
	}
	code, body := r.do("POST", "/api/sessions/resume", wire.ResumeRequest{From: sid})
	if code != 409 || !strings.Contains(string(body), "not_resumable") {
		t.Errorf("resuming a session whose folder is gone = %d %s, want 409 not_resumable", code, body)
	}
	_ = dir
}
