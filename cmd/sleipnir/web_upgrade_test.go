package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

func TestWebUpgradeSeparatesEphemeralListeners(t *testing.T) {
	oldHost, oldVersion := webHost, version
	defer func() { webHost, version = oldHost, oldVersion }()
	version = "1.21.0"
	args := []string{"--addr", "127.0.0.1:0", "--cwd", t.TempDir()}
	stop := errors.New("stop before serving")
	var first string
	webHost = func(ctx context.Context, d webDefaults, _ func(string, ...any)) (func(*web.Server), func(), func(), error) {
		if d.upgrade == nil {
			t.Fatal("missing release handoff")
		}
		if first == "" {
			first = d.upgrade.path
			// Bind the second port while the first listener is still open.
			return nil, nil, nil, cmdWeb(ctx, args)
		}
		if first == d.upgrade.path {
			t.Fatal("two listeners share the same tab handoff")
		}
		return nil, nil, nil, stop
	}
	if err := cmdWeb(t.Context(), args); err != stop {
		t.Fatalf("web startup: %v", err)
	}
}

func TestWebUpgradeRejectsUnrelatedHandoffs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tabs.json")
	for _, tc := range []struct {
		name, version, resume string
		age                   time.Duration
	}{
		{"explicit resume", "1.21.0", "latest", 0},
		{"same release", "1.20.0", "", 0},
		{"downgrade", "1.19.0", "", 0},
		{"stale", "1.21.0", "", time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(upgradeTabs{Version: "1.20.0", At: time.Now().Add(-tc.age), IDs: []string{missingRecordingID()}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			h := webHostImpl{boot: "test", logf: t.Logf, d: webDefaults{Resume: tc.resume, upgrade: &webUpgrade{version: tc.version, path: path}}}
			if got := h.takeUpgrade(); got != nil {
				t.Fatalf("unexpected resume: %v", got)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("handoff not consumed: %v", err)
			}
		})
	}
}

func TestWebUpgradeReopensUnpinnedTabOnce(t *testing.T) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	d := soloDefaults(project)
	exe := filepath.Join(t.TempDir(), "sleipnir")
	if err := os.WriteFile(exe, []byte("old"), 0700); err != nil {
		t.Fatal(err)
	}
	d.upgrade = newWebUpgrade(exe, "1.20.0", "localhost:8888", project)
	r := newWebRig(t, d, base)
	tab := r.ready("")
	path := "/api/sessions/" + tab.ID
	r.json("POST", path+"/messages", wire.MessageRequest{Text: "remember this"}, 200, nil)
	r.waitEv(tab.ID, "final", nil)
	r.json("PATCH", path, map[string]string{"name": "shop"}, 200, nil)
	if err := os.Rename(exe, exe+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("new"), 0700); err != nil {
		t.Fatal(err)
	}
	r.stop()
	d.upgrade = newWebUpgrade(exe, "1.21.0", "localhost:8888", project)
	next := newWebRig(t, d, base)
	back := next.ready("")
	if back.SID != tab.SID || back.Name != "shop" || back.Pinned || !next.h.tab(back.ID).session().Resumed() {
		t.Fatalf("got %+v, want unpinned resumed %s", back, tab.SID)
	}
	next.stop()
	if again := newWebRig(t, d, base).ready(""); again.SID == tab.SID {
		t.Fatal("ordinary restart replayed the handoff")
	}
}

func TestWebUpgradeKeepsDefaultTabBehindPin(t *testing.T) {
	t.Run("saved", func(t *testing.T) { checkUpgradeDefault(t, true) })
	t.Run("unused", func(t *testing.T) { checkUpgradeDefault(t, false) })
}

func checkUpgradeDefault(t *testing.T, saved bool) {
	project := webWorld(t)
	_, base := newWebModel(t, sayScript("ok"))
	d := soloDefaults(project)
	seed := newWebRig(t, d, base)
	pin := seed.ready("")
	seed.json("POST", "/api/sessions/"+pin.ID+"/messages", wire.MessageRequest{Text: "pinned"}, 200, nil)
	seed.waitEv(pin.ID, "final", nil)
	seed.json("PUT", "/api/sessions/"+pin.ID+"/pin", map[string]bool{"pinned": true}, 200, nil)
	seed.stop()
	exe := filepath.Join(t.TempDir(), "sleipnir")
	if err := os.WriteFile(exe, []byte("old"), 0700); err != nil {
		t.Fatal(err)
	}
	d.upgrade = newWebUpgrade(exe, "1.20.0", "localhost:8888", project)
	r := newWebRig(t, d, base)
	before := r.waitTabs(2)
	if saved {
		r.json("POST", "/api/sessions/"+before[1].ID+"/messages", wire.MessageRequest{Text: "main"}, 200, nil)
		r.waitEv(before[1].ID, "final", nil)
	}
	if before[0].SID != pin.SID || r.h.Active() != before[1].ID {
		t.Fatalf("unexpected initial tabs: %+v", before)
	}
	if err := os.Rename(exe, exe+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("new"), 0700); err != nil {
		t.Fatal(err)
	}
	r.stop()
	data, err := os.ReadFile(d.upgrade.path)
	if err != nil {
		t.Fatal(err)
	}
	var handoff upgradeTabs
	if err := json.Unmarshal(data, &handoff); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(handoff.IDs, pin.SID) || slices.Contains(handoff.IDs, before[1].SID) != saved {
		t.Fatalf("handoff should include the resumed pin and only a used default (saved=%t): %+v", saved, handoff)
	}
	d.upgrade = newWebUpgrade(exe, "1.21.0", "localhost:8888", project)
	next := newWebRig(t, d, base)
	if tabs := next.h.Tabs(); len(tabs) != 2 {
		t.Fatalf("expected pinned and default tabs, got %+v", tabs)
	}
	after := next.waitTabs(2)
	if (after[1].SID == before[1].SID) != saved || after[1].Pinned {
		t.Fatalf("default tab (saved=%t): before %+v, after %+v", saved, before[1], after[1])
	}
	if after[0].SID != pin.SID || !after[0].Pinned || next.h.Active() != after[1].ID {
		t.Fatalf("active %q, want %q with pin first: %+v", next.h.Active(), after[1].ID, after)
	}
}
