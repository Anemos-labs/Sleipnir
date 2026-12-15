package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/update"
)

// webUpgrade identifies a release server across an atomic executable replacement.
type webUpgrade struct {
	exe, version, path string
	original           os.FileInfo
}

// newWebUpgrade scopes the handoff to one installation, listen address and workspace.
func newWebUpgrade(exe, version, addr, cwd string) *webUpgrade {
	if !releaseBuild(version) {
		return nil
	}
	fi, err := os.Stat(exe)
	if err != nil {
		return nil
	}
	key := d16([]string{exe, addr, cwd})
	return &webUpgrade{exe, version, filepath.Join(session.StateRoot(""), "web-upgrade-"+key+".json"), fi}
}

// upgradeTabs contains references only. The recorded session supplies its launch settings.
type upgradeTabs struct {
	Version string
	At      time.Time
	IDs     []string
	Active  string // session ID, not the server-local tab ID
}

// saveUpgrade records the open strip at shutdown only if the installation changed.
func (h *webHostImpl) saveUpgrade() error {
	u := h.d.upgrade
	if u == nil {
		return nil
	}
	fi, err := os.Stat(u.exe)
	if err != nil || os.SameFile(fi, u.original) {
		return nil
	}
	state := upgradeTabs{Version: u.version, At: time.Now().UTC()}
	active := h.Active()
	for _, t := range h.Tabs() {
		tab := h.tab(t.ID)
		if tab == nil || !session.ValidID(t.SID) {
			continue
		}
		// A new tab has no snapshot until its first turn. A resumed tab
		// already has one even if no one sent another message this run.
		s := tab.session()
		if s == nil || s.ID != t.SID || (!s.Resumed() && s.Turn() == 0) {
			continue
		}
		state.IDs = append(state.IDs, t.SID)
		if t.ID == active {
			state.Active = t.SID
		}
	}
	if len(state.IDs) == 0 {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(u.path), ".web-upgrade-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(state)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), u.path)
}

// takeUpgrade consumes a recent handoff once. Explicit resume takes precedence.
func (h *webHostImpl) takeUpgrade() *upgradeTabs {
	u := h.d.upgrade
	if u == nil {
		return nil
	}
	claim := u.path + "." + h.boot
	if err := os.Rename(u.path, claim); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			h.logf("could not claim update tabs: %v", err)
		}
		return nil
	}
	defer os.Remove(claim)
	if h.d.Resume != "" {
		return nil
	}
	fi, err := os.Lstat(claim)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4096 {
		h.logf("invalid update tab file")
		return nil
	}
	b, err := os.ReadFile(claim)
	var tabs upgradeTabs
	if err != nil || json.Unmarshal(b, &tabs) != nil || len(tabs.IDs) > maxTabs {
		h.logf("could not read update tabs")
		return nil
	}
	if age := time.Since(tabs.At); age < 0 || age > 30*time.Minute || !update.Newer(tabs.Version, u.version) {
		return nil
	}
	return &tabs
}

// restoreUpgrade uses the same confirmation checks as pinned tabs, without changing pins.
func (h *webHostImpl) restoreUpgrade(tabs *upgradeTabs) map[string]bool {
	if tabs == nil {
		return nil
	}
	ids := tabs.IDs
	home := pinHome()
	seen := map[string]bool{}
	opened := map[string]bool{}
	for i, id := range ids {
		if !session.ValidID(id) || seen[id] {
			continue
		}
		seen[id] = true
		if why := h.reopenRecorded(home, session.Pin{ID: id}, i-len(ids)-maxTabs, "reopened after a release update", id == tabs.Active); why != "" {
			h.logf("session %s was not reopened after the update: %s", id, why)
		} else {
			opened[id] = true
		}
	}
	return opened
}
