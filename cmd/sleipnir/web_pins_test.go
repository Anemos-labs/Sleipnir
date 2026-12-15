package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// waitTabs waits until the rig's server hosts n started tabs and returns them in strip order.
func (r *webRig) waitTabs(n int) []wire.TabSummary {
	r.t.Helper()
	deadline := time.Now().Add(webGuard)
	for time.Now().Before(deadline) {
		var body struct{ Tabs []wire.TabSummary }
		r.json("GET", "/api/sessions", nil, 200, &body)
		started := 0
		for _, tb := range body.Tabs {
			if tb.SID != "" {
				started++
			}
		}
		if len(body.Tabs) == n && started == n {
			return body.Tabs
		}
		time.Sleep(20 * time.Millisecond)
	}
	r.t.Fatalf("the server did not host %d started tabs:\n%s", n, r.dump())
	return nil
}

// A session pinned from the page is opened again, in a tab of its own and under its name, when the next server starts; unpinning
// it, or closing its tab, keeps it from coming back.
func TestAPinnedSessionReopensWhenTheServerStarts(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	path := "/api/sessions/" + tab.ID
	r.json("POST", path+"/messages", wire.MessageRequest{Text: "one"}, 200, nil)
	r.waitEv(tab.ID, "final", nil)
	r.json("PATCH", path, map[string]string{"name": "shop"}, 200, nil)

	var pinned struct{ Tab wire.TabSummary }
	r.json("PUT", path+"/pin", map[string]bool{"pinned": true}, 200, &pinned)
	if !pinned.Tab.Pinned {
		t.Fatalf("the pin route answered %+v", pinned.Tab)
	}
	r.waitFor("the tab frame that says it is pinned", func(f frame) bool {
		var d wire.TabFrame
		return f.event == "tab" && json.Unmarshal(f.data, &d) == nil && d.Op == "update" && d.Tab.ID == tab.ID && d.Tab.Pinned
	})
	pins, err := session.LoadPins("")
	if err != nil || len(pins) != 1 || pins[0].ID != tab.SID || pins[0].Name != "shop" || pins[0].Cwd != project {
		t.Fatalf("pins = %+v, %v", pins, err)
	}

	r.stop()
	r2 := newWebRig(t, soloDefaults(project), base)
	tabs := r2.waitTabs(2)
	var back wire.TabSummary
	for _, tb := range tabs {
		if tb.SID == tab.SID {
			back = tb
		}
	}
	if back.ID == "" || !back.Pinned || back.Name != "shop" {
		t.Fatalf("the pinned session did not come back pinned and named: %+v", tabs)
	}
	for _, tb := range tabs {
		if tb.ID != back.ID && tb.Order <= back.Order {
			t.Fatalf("the fresh tab (order %d) is listed before the pinned session (order %d)", tb.Order, back.Order)
		}
	}
	if list := r2.h.Tabs(); len(list) != 2 || list[0].ID != back.ID {
		t.Fatalf("the server's list of tabs is not in strip order: %+v", list)
	}
	if s := r2.h.tab(back.ID).session(); s == nil || !s.Resumed() {
		t.Fatal("the reopened tab did not resume the pinned session")
	}

	// closing the pinned tab unpins it: the next server opens only its first tab
	r2.json("DELETE", "/api/sessions/"+back.ID, nil, 200, nil)
	if session.Pinned("", tab.SID) {
		t.Fatal("closing the pinned tab left it pinned")
	}
	r2.stop()
	r3 := newWebRig(t, soloDefaults(project), base)
	r3.ready("")
	time.Sleep(200 * time.Millisecond) // a reopen would have added its tab by now
	if tabs := r3.waitTabs(1); tabs[0].SID == tab.SID {
		t.Fatalf("an unpinned session came back: %+v", tabs)
	}
}

func TestPinnedSessionKeepsItsSettingsAcrossServerRestart(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	d := soloDefaults(project)
	d.BudgetUSD, d.CompactAtPercent, d.NoMemory = 2, 40, true
	r := newWebRig(t, d, base)
	tab := r.ready("")
	path := "/api/sessions/" + tab.ID
	r.json("POST", path+"/messages", wire.MessageRequest{Text: "one"}, 200, nil)
	r.waitEv(tab.ID, "final", nil)
	r.json("PUT", path+"/pin", map[string]bool{"pinned": true}, 200, nil)
	r.json("POST", path+"/budget", wire.BudgetRequest{USD: 5}, 200, nil)
	r.json("POST", path+"/mode", wire.ModeRequest{Mode: "plan"}, 200, nil)
	r.stop()

	fresh := soloDefaults(project)
	fresh.BudgetUSD, fresh.CompactAtPercent = 8, 60
	r2 := newWebRig(t, fresh, base)
	tabs := r2.waitTabs(2)
	if tabs[0].SID != tab.SID || !tabs[0].Pinned || tabs[1].Pinned || tabs[1].SID == tab.SID {
		t.Fatalf("want the pinned session followed by a fresh tab, got %+v", tabs)
	}
	check := func(tab wire.TabSummary, budget float64, compact int, noMemory bool, mode string) {
		t.Helper()
		s := r2.h.tab(tab.ID).session()
		o := s.Options()
		if got := r2.mode(tab.ID); s.Budget() != budget || o.CompactAtPercent != compact || o.NoMemory != noMemory || got != mode {
			t.Errorf("pinned=%t: budget, compact-at, no-memory, mode = %g, %d, %t, %s; want %g, %d, %t, %s",
				tab.Pinned, s.Budget(), o.CompactAtPercent, o.NoMemory, got, budget, compact, noMemory, mode)
		}
	}
	check(tabs[0], 5, 40, true, "plan")
	check(tabs[1], 8, 60, false, "accept-edits")
}

func missingRecordingID() string {
	return time.Unix(0, 0).UTC().Format("20060102-150405") + "-abcdef"
}

func TestWebUpgradeMissingRecordingLeavesPinCleanupToPinRecovery(t *testing.T) {
	webWorld(t)
	id := missingRecordingID()
	if err := session.SetPin("", session.Pin{ID: id}); err != nil {
		t.Fatal(err)
	}
	h := webHostImpl{logf: t.Logf, ctx: t.Context()}
	if opened := h.restoreUpgrade(&upgradeTabs{IDs: []string{id}}); len(opened) != 0 {
		t.Fatalf("restored missing session: %v", opened)
	}
	if !session.Pinned("", id) {
		t.Fatal("upgrade changed saved pins")
	}
	h.reopenPinned(nil)
	if session.Pinned("", id) {
		t.Fatal("ordinary pin recovery did not remove the missing session")
	}
}

func TestPinRecoveryKeepsUnavailableRecording(t *testing.T) {
	webWorld(t)
	id := missingRecordingID()
	// An unexpected directory at the log path is not a missing recording.
	if err := os.MkdirAll(eventsPath(filepath.Join(session.SessionsDir(pinHome()), id)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := session.SetPin("", session.Pin{ID: id}); err != nil {
		t.Fatal(err)
	}
	h := webHostImpl{logf: t.Logf, ctx: t.Context()}
	h.reopenPinned(nil)
	if !session.Pinned("", id) {
		t.Fatal("dropped a pin without confirming deletion")
	}
}

// A pin of a session that is no longer recorded is dropped when the server starts; the pins of recorded sessions stay.
func TestAPinOfASessionNoLongerRecordedIsDropped(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	r := newWebRig(t, soloDefaults(project), base)
	tab := r.ready("")
	r.json("POST", "/api/sessions/"+tab.ID+"/messages", wire.MessageRequest{Text: "one"}, 200, nil)
	r.waitEv(tab.ID, "final", nil)
	r.stop()
	gone := "20200101-000000-abcdef"
	for _, p := range []session.Pin{{ID: tab.SID}, {ID: gone}} {
		if err := session.SetPin("", p); err != nil {
			t.Fatal(err)
		}
	}
	r2 := newWebRig(t, soloDefaults(project), base)
	r2.ready("")
	deadline := time.Now().Add(webGuard)
	for session.Pinned("", gone) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if session.Pinned("", gone) {
		t.Fatal("the pin of a session that is not recorded was kept")
	}
	if !session.Pinned("", tab.SID) {
		t.Fatal("the pin of a recorded session was dropped")
	}
}

// The server's first tab and every pin fit the tabs a server hosts, so that no pin is refused at start for want of a tab.
func TestEveryPinFitsBesideTheFirstTab(t *testing.T) {
	if session.MaxPins+1 > maxTabs {
		t.Fatalf("MaxPins %d and the first tab exceed the %d tabs a server hosts", session.MaxPins, maxTabs)
	}
}
