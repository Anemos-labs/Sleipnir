package main

import (
	"os"
	"path/filepath"
	"strings"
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

// A rename that lands while a start reads its name owns the tab's name: the name the start read (from the tab or the sidecar)
// is older than it and is not written back over it. A name given when the session was made is the start's own and takes.
func TestARenameDuringAStartOwnsTheTabsName(t *testing.T) {
	// The fallback path reads the tab's name and writes it back: a rename in between wins.
	t1 := &webTab{name: "old name"}
	t1.adoptName("old name", "old name", false)
	if t1.name != "old name" {
		t.Errorf("adoptName wrote %q, want %q", t1.name, "old name")
	}
	t2 := &webTab{name: "renamed meanwhile"}
	t2.adoptName("old name", "old name", false)
	if t2.name != "renamed meanwhile" {
		t.Errorf("a rename during the start was undone: tab name = %q, want %q", t2.name, "renamed meanwhile")
	}
	// The resumed path reads the sidecar's name: same rule, the rename wins.
	t3 := &webTab{name: "renamed meanwhile"}
	t3.adoptName("kept name", "folder name", false)
	if t3.name != "renamed meanwhile" {
		t.Errorf("a rename during the start was undone: tab name = %q, want %q", t3.name, "renamed meanwhile")
	}
	// No rename meanwhile: the name the start read takes.
	t4 := &webTab{name: "folder name"}
	t4.adoptName("kept name", "folder name", false)
	if t4.name != "kept name" {
		t.Errorf("tab name = %q, want %q", t4.name, "kept name")
	}
	// A name given when the session was made takes even if the tab changed meanwhile.
	t5 := &webTab{name: "renamed meanwhile"}
	t5.adoptName("my session", "folder name", true)
	if t5.name != "my session" {
		t.Errorf("tab name = %q, want %q", t5.name, "my session")
	}
	// An invalid or empty name never takes.
	t6 := &webTab{name: "kept"}
	t6.adoptName("", "kept", true)
	t6.adoptName(strings.Repeat("x", maxNameLen+1), "kept", true)
	if t6.name != "kept" {
		t.Errorf("an invalid name took: tab name = %q", t6.name)
	}
}

// /rename typed in the page's composer renames the tab as the terminal's /rename names the session: the tab, its sidecar and the
// answer agree, a bad name is refused, and /rename alone says the name.
func TestRenameFromTheComposerRenamesTheTab(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("hi"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	path := "/api/sessions/" + tab.ID + "/command"
	var res wire.CommandResult
	r.json("POST", path, wire.CommandRequest{Line: "/rename  release notes "}, 200, &res)
	if !strings.Contains(res.Output, "release notes") {
		t.Errorf("the answer to /rename = %q, want it to name the new name", res.Output)
	}
	if got := r.h.tab(tab.ID).Summary().Name; got != "release notes" {
		t.Errorf("the tab is named %q, want %q", got, "release notes")
	}
	m, err := session.LoadMeta(r.h.tab(tab.ID).session().Dir)
	if err != nil || m.Name != "release notes" {
		t.Errorf("the sidecar's name = %q (%v), want %q", m.Name, err, "release notes")
	}
	r.json("POST", path, wire.CommandRequest{Line: "/rename"}, 200, &res)
	if !strings.Contains(res.Output, "release notes") {
		t.Errorf("/rename alone = %q, want it to say the name", res.Output)
	}
	r.json("POST", path, wire.CommandRequest{Line: "/rename " + strings.Repeat("x", maxSessionName+1)}, 200, &res)
	if got := r.h.tab(tab.ID).Summary().Name; got != "release notes" || !strings.Contains(res.Output, "1 to 60") {
		t.Errorf("a name past the limit: the tab is named %q and the answer is %q; want the old name kept and the rule said", got, res.Output)
	}
}

// A rename whose name cannot be saved in the session's sidecar is refused and changes nothing: the tab keeps its name, so the tab,
// /resume and the lists never disagree.
func TestARenameThatCannotBeSavedChangesNothing(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("hi"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	before := r.h.tab(tab.ID).Summary().Name
	dir := r.h.tab(tab.ID).session().Dir
	// the sidecar's place taken by a directory: the write fails whatever the permissions
	if err := os.Remove(filepath.Join(dir, "web.json")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "web.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	var res wire.CommandResult
	r.json("POST", "/api/sessions/"+tab.ID+"/command", wire.CommandRequest{Line: "/rename unsaved"}, 200, &res)
	if got := r.h.tab(tab.ID).Summary().Name; got != before {
		t.Errorf("the tab is named %q after a rename that was not saved, want %q kept", got, before)
	}
	if !strings.Contains(res.Output, "not saved") {
		t.Errorf("the answer = %q, want it to say the name was not saved", res.Output)
	}
}
