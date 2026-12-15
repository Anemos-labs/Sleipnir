package main

// Pinned sessions of `sleipnir web`: a person pins a tab's session (PUT /api/sessions/{id}/pin) and the server opens it again, in a
// tab of its own, each time it starts (internal/session/pins.go keeps the list). A pinned session reopens the way the Resume dialog
// resumes it: with the server's own flags. What the person confirmed for the tab when they pinned it is all a reopen may use: trust
// in a folder other than the server's is left for the person to confirm from the page, and the session is not reopened by itself.

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// pinRequest is the body of PUT /api/sessions/{id}/pin.
type pinRequest struct {
	Pinned bool `json:"pinned"`
}

// pinRoutes adds the pin route of a tab.
func (h *webHostImpl) pinRoutes(srv *web.Server) {
	h.tabRoute(srv, "PUT /api/sessions/{id}/pin", web.RouteOpts{MaxBody: 1 << 10}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body pinRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		if err := t.SetPinned(r.Context(), body.Pinned); err != nil {
			writeErr(w, err)
			return
		}
		ok(w, map[string]any{"tab": t.Summary()})
	})
}

// pinHome is the home directory whose state directory holds the pin list.
func pinHome() string {
	home, _ := os.UserHomeDir()
	return home
}

// pinOfLocked is the pin of the tab's session as it runs now: its id, its name and its folder. Under t.mu.
func (t *webTab) pinOfLocked(s *session.Session) session.Pin {
	return session.Pin{ID: s.ID, Name: t.name, Cwd: t.cwdLocked(), At: time.Now().UTC()}
}

// SetPinned pins the tab's session (on) or unpins it. The tab's session must have started; the change is announced to the pages.
func (t *webTab) SetPinned(ctx context.Context, on bool) error {
	s := t.readySession(ctx)
	if s == nil {
		return werr(http.StatusConflict, "not_ready", "the session has not started")
	}
	t.pinMu.Lock()
	defer t.pinMu.Unlock()
	home := pinHome()
	t.mu.Lock()
	p := t.pinOfLocked(s)
	t.mu.Unlock()
	if on {
		if err := session.SetPin(home, p); err != nil {
			return werr(http.StatusConflict, "pin", clip(err.Error(), 300))
		}
	} else if _, err := session.Unpin(home, s.ID); err != nil {
		return werr(http.StatusInternalServerError, "pin", clip(err.Error(), 300))
	}
	t.mu.Lock()
	t.pinned, t.pinnedSID = on, s.ID
	sum := t.summaryLocked()
	t.mu.Unlock()
	if on {
		webAction(s, "pin", "reopened when the server starts")
	} else {
		webAction(s, "unpin", "")
	}
	t.h.Publish(wire.Frame{Type: "tab", Data: wire.TabFrame{Op: "update", Tab: sum}, Critical: true})
	return nil
}

// notePinned reads whether the session that has just started in the tab is pinned. A tab that was pinned and continues in another
// session (a restart that starts a new one) moves its pin to it, so that the pin follows the tab.
func (t *webTab) notePinned(s *session.Session) {
	t.pinMu.Lock()
	defer t.pinMu.Unlock()
	home := pinHome()
	t.mu.Lock()
	was, prev := t.pinned, t.pinnedSID
	p := t.pinOfLocked(s)
	t.mu.Unlock()
	pinned := session.Pinned(home, s.ID)
	if !pinned && was && prev != "" && prev != s.ID && session.Pinned(home, prev) {
		if err := session.RepinSession(home, prev, p); err == nil {
			pinned = true
		} else {
			t.sys("◇", "the pin of this session could not move to its new session: "+clip(err.Error(), 200))
		}
	}
	t.mu.Lock()
	t.pinned, t.pinnedSID = pinned, s.ID
	t.mu.Unlock()
}

// renamePin keeps a pinned session's name current in the pin list.
func (t *webTab) renamePin(s *session.Session) {
	t.pinMu.Lock()
	defer t.pinMu.Unlock()
	t.mu.Lock()
	pinned := t.pinned
	p := t.pinOfLocked(s)
	t.mu.Unlock()
	if pinned {
		_ = session.SetPin(pinHome(), p)
	}
}

// unpinClosed removes the pin of a tab the person closes: closing a pinned tab is how a person says it should not come back. An error
// (the list could not be written) is returned so that the close stops before the tab goes, rather than leave a pin that reopens it.
func (t *webTab) unpinClosed() error {
	t.pinMu.Lock()
	defer t.pinMu.Unlock()
	t.mu.Lock()
	pinned, sid := t.pinned, t.pinnedSID
	t.mu.Unlock()
	if pinned && sid != "" {
		if _, err := session.Unpin(pinHome(), sid); err != nil {
			return werr(http.StatusInternalServerError, "pin", "the session could not be unpinned, so it was not closed: "+clip(err.Error(), 300))
		}
		t.mu.Lock()
		t.pinned = false
		t.mu.Unlock()
	}
	return nil
}

// reopenPinned opens the pinned sessions, in pin order, each in a tab of its own; it runs once, when the server starts. A pinned
// session that cannot reopen by itself is named on the server's terminal with the reason, and stays pinned (the Resume dialog lists
// it as pinned) unless it is no longer recorded.
func (h *webHostImpl) reopenPinned(restored map[string]bool) {
	home := pinHome()
	pins, err := session.LoadPins(home)
	if err != nil {
		h.logf("the pinned sessions could not be read: %s", clip(err.Error(), 300))
		return
	}
	for i, p := range pins {
		if h.ctx.Err() != nil {
			return
		}
		// the pinned sessions are listed first, in the order they were pinned, ahead of the fresh tab the server started with
		if restored[p.ID] {
			continue
		}
		if why := h.reopenRecorded(home, p, i-len(pins), "reopened because this session is pinned", false); why != "" {
			// Only pin recovery owns cleanup. A read error is not evidence of deletion.
			if _, err := os.Stat(eventsPath(filepath.Join(session.SessionsDir(home), p.ID))); os.IsNotExist(err) {
				if removed, err := session.Unpin(home, p.ID); err != nil {
					why = "could not remove the missing session's pin: " + clip(err.Error(), 300)
				} else if removed {
					why = "it is no longer recorded, so it was unpinned"
				}
			}
			label := p.ID
			if n := strings.TrimSpace(p.Name); n != "" && validName(n) == nil {
				label = n + " (" + p.ID + ")"
			}
			h.logf("pinned session %s was not reopened: %s", label, why)
		}
	}
}

// reopenRecorded opens one saved session in a new tab and starts it; it returns why it did not ("" when it did, or when a tab holds the
// session already).
func (h *webHostImpl) reopenRecorded(home string, p session.Pin, order int, note string, active bool) string {
	dir := filepath.Join(session.SessionsDir(home), p.ID)
	if !fileExists(eventsPath(dir)) {
		return "its recording is unavailable"
	}
	if h.holder(p.ID, nil) != nil {
		return ""
	}
	if session.Locked(dir) {
		return "another process is using it"
	}
	cwd := h.d.Cwd
	meta := recordedLaunch(dir)
	if saved := meta.Launch.Cwd; saved != "" {
		if fi, err := os.Stat(saved); err == nil && fi.IsDir() {
			cwd = saved
		} else {
			return "its folder is unavailable: resume it in another folder from the New session dialog"
		}
	}
	if _, err := session.ResolveResume(home, rootOf(cwd), p.ID); err != nil {
		return clip(err.Error(), 300)
	}
	d := h.resumeDefaults(meta.Launch, cwd)
	if d.TrustProject && cleanDir(cwd) != cleanDir(h.d.Cwd) {
		// --trust-project is for the server's folder: in another one the session goes by what the person remembered trusting
		d.TrustProject = false
	}
	args := resumeArgs(d, p.ID, meta.Launch)
	f, err := parseChatFlags(args)
	if err != nil {
		return clip(err.Error(), 300)
	}
	pv := raised(f, h.serverBaseline(), cleanDir(cwd))
	if reasons := pv.reasons(); len(reasons) > 0 {
		return "it needs your confirmation (" + clip(strings.Join(reasons, "; "), 300) + "): resume it from the page"
	}
	// Update handoffs carry only IDs. Reuse the same recording for the name and launch settings.
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = strings.TrimSpace(meta.Name)
	}
	if validName(name) != nil {
		name = ""
	}
	t, err := h.addTabAt(name, cwd, h.base, &order)
	if err != nil {
		return clip(err.Error(), 300)
	}
	t.mu.Lock()
	t.agents = webPolicy(meta.Launch.Agents)
	t.mu.Unlock()
	if active {
		h.mu.Lock()
		h.active = t.id
		h.mu.Unlock()
	}
	h.track(func() {
		if err := t.startGen(startSpec{args: args, effort: meta.Effort, note: note}); err != nil && h.ctx.Err() == nil {
			h.logf("session %s did not start: %s", p.ID, clip(err.Error(), 300))
		}
	})
	return ""
}
