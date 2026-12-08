package main

// The routes of the session host: the stream, hello and snapshot, the tabs and what a tab does, and the open questions
// (docs/WEB-API.md). Every route is behind the envelope of internal/web (loopback, token or cookie, Origin, the custom header,
// JSON bodies within a cap); a route that raises privilege also asks for its confirmation here.

import (
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tree"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/seam"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// tabRoute registers a route of a tab: the id is checked and looked up (400 bad_request, 404 no_session) before fn runs.
func (h *webHostImpl) tabRoute(srv *web.Server, pattern string, opts web.RouteOpts, fn func(w http.ResponseWriter, r *http.Request, t *webTab)) {
	srv.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !tabIDRE.MatchString(id) {
			web.Error(w, http.StatusBadRequest, "bad_request", "bad session id")
			return
		}
		t := h.tab(id)
		if t == nil {
			web.Error(w, http.StatusNotFound, "no_session", "no such session")
			return
		}
		fn(w, withConfirmGate(srv, w, r), t) // a privilege the action raises is confirmed where it takes effect (web_authorize.go)
	}, opts)
}

// routes registers the host's routes on srv.
func (h *webHostImpl) routes(srv *web.Server) {
	// 4. The stream: one topic for every tab.
	srv.Handle("GET /api/stream", srv.Hub().ServeSSE(func(*http.Request) (string, bool) { return seam.Topic, true }), web.RouteOpts{})

	// 5. Boot.
	srv.HandleFunc("GET /api/hello", func(w http.ResponseWriter, r *http.Request) { ok(w, h.hello(r)) }, web.RouteOpts{})
	srv.HandleFunc("GET /api/snapshot", func(w http.ResponseWriter, r *http.Request) {
		after := h.hub.LastID(seam.Topic) // read before the snapshots: the stream from here misses nothing
		snaps := []tabSnapshot{}
		for _, t := range h.tabList() {
			if s, err := t.snapshot(r.Context()); err == nil {
				snaps = append(snaps, s)
			}
		}
		ok(w, map[string]any{"streamAfter": after, "active": h.Active(), "tabs": snaps})
	}, web.RouteOpts{WriteTimeout: snapshotWrite})

	// 6. Tabs.
	srv.HandleFunc("GET /api/sessions", func(w http.ResponseWriter, r *http.Request) { ok(w, map[string]any{"tabs": h.Tabs()}) }, web.RouteOpts{})
	srv.HandleFunc("GET /api/projects", func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{"projects": h.Projects(r.Context())})
	}, web.RouteOpts{})
	srv.HandleFunc("GET /api/fs/dirs", h.fsDirs, web.RouteOpts{})
	srv.HandleFunc("GET /api/sandbox", h.sandboxStatus, web.RouteOpts{})
	srv.HandleFunc("POST /api/sessions", h.newSession, web.RouteOpts{MaxBody: goalBodyMax})
	srv.HandleFunc("POST /api/sessions/resume", h.resume, web.RouteOpts{})
	h.pinRoutes(srv) // pinning a tab's session (web_pins.go)
	h.tabRoute(srv, "GET /api/sessions/{id}/snapshot", web.RouteOpts{WriteTimeout: snapshotWrite}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		snap, err := t.snapshot(r.Context())
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, snap)
	})
	h.tabRoute(srv, "GET /api/sessions/{id}/tools/{agent}/{tid}", web.RouteOpts{WriteTimeout: time.Minute}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		d, err := t.toolDetail(r.Context(), r.PathValue("agent"), r.PathValue("tid"))
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, d)
	})
	h.tabRoute(srv, "PATCH /api/sessions/{id}", web.RouteOpts{MaxBody: 4 << 10}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body struct {
			Name string `json:"name"`
		}
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		if err := t.Rename(r.Context(), body.Name); err != nil {
			writeErr(w, err)
			return
		}
		ok(w, map[string]any{"tab": t.Summary()})
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/stop", web.RouteOpts{NoBody: true}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		line, err := t.StopAll(r.Context())
		if err != nil {
			if we := (*wire.Error)(nil); errors.As(err, &we) && we.Code == "idle" {
				writeErr(w, werr(http.StatusConflict, "idle", "nothing was running"))
				return
			}
			writeErr(w, err)
			return
		}
		ok(w, map[string]any{"ok": true, "line": line})
	})
	h.tabRoute(srv, "DELETE /api/sessions/{id}", web.RouteOpts{NoBody: true, WriteTimeout: closeLimit + time.Minute}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		i, allowed := h.detachTab(t)
		switch {
		case !allowed:
			writeErr(w, werr(http.StatusConflict, "last", "the last session cannot be closed: start another first"))
			return
		case i < 0: // another close of it is under way
			ok(w, map[string]any{"ok": true})
			return
		}
		if err := t.unpinClosed(); err != nil { // a pinned tab the person closes does not come back
			h.reattachTab(t, i)
			writeErr(w, err)
			return
		}
		h.removeTab(t, "closed")
		ok(w, map[string]any{"ok": true})
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/restart", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.RestartRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		if err := t.Restart(r.Context(), body); err != nil {
			writeErr(w, err)
			return
		}
		_ = web.WriteJSON(w, http.StatusAccepted, map[string]any{"gen": t.Summary().Gen})
	})
	h.rewindRoute(srv)

	// 8. Chat.
	h.tabRoute(srv, "POST /api/sessions/{id}/messages", web.RouteOpts{MaxBody: maxMessage}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.MessageRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		key := idemKey("messages/"+t.id, body.ClientID)
		if !h.idemClaim(w, r, key) {
			return
		}
		defer h.idemDone(key, false, 0, nil)
		res, err := t.Send(r.Context(), body)
		if err != nil {
			writeErr(w, err)
			return
		}
		h.idemDone(key, true, http.StatusOK, res)
		ok(w, res)
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/command", web.RouteOpts{MaxBody: goalBodyMax}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.CommandRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		res, err := t.Command(r.Context(), body)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, res)
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/steer", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body struct {
			Text string `json:"text"`
		}
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		if err := t.Steer(r.Context(), body.Text); err != nil {
			writeErr(w, err)
			return
		}
		ok(w, okBody)
	})
	h.tabRoute(srv, "DELETE /api/sessions/{id}/queue/{qid}", web.RouteOpts{NoBody: true}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		qid := r.PathValue("qid")
		if !queuedIDRE.MatchString(qid) {
			web.Error(w, http.StatusBadRequest, "bad_request", "bad queued line id")
			return
		}
		res, err := t.DropQueued(qid)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, res)
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/queue/{qid}/now", web.RouteOpts{NoBody: true}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		qid := r.PathValue("qid")
		if !queuedIDRE.MatchString(qid) {
			web.Error(w, http.StatusBadRequest, "bad_request", "bad queued line id")
			return
		}
		res, err := t.SendQueuedNow(r.Context(), qid)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, res)
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/interrupt", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body struct {
			Target string `json:"target"`
		}
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		if err := t.Interrupt(r.Context(), body.Target); err != nil {
			writeErr(w, err)
			return
		}
		ok(w, okBody)
	})
	h.tabRoute(srv, "GET /api/sessions/{id}/slash", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		s, err := t.Slash(r.Context())
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, map[string]any{"slash": s})
	})

	// 9. Approvals.
	srv.HandleFunc("GET /api/questions", func(w http.ResponseWriter, r *http.Request) {
		ok(w, map[string]any{"questions": h.Questions()})
	}, web.RouteOpts{})
	srv.HandleFunc("POST /api/questions/{qid}/answer", func(w http.ResponseWriter, r *http.Request) {
		qid := r.PathValue("qid")
		if !qidRE.MatchString(qid) {
			web.Error(w, http.StatusBadRequest, "bad_request", "bad question id")
			return
		}
		var body wire.AnswerRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		tab := h.bridge.TabOf(qid)
		if body.Choice == 4 && tab != "" {
			if t := h.tab(tab); t != nil {
				t.noteTestsPreset()
			}
		}
		res, err := h.bridge.Answer(r.Context(), qid, body)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, res)
	}, web.RouteOpts{MaxBody: 16 << 10})

	// 10. Goal.
	h.tabRoute(srv, "POST /api/sessions/{id}/goal", web.RouteOpts{MaxBody: goalBodyMax}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.GoalRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		queued, err := t.goalRoute(r.Context(), body)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, map[string]any{"ok": true, "state": t.goalState(), "queued": queued})
	})

	// 10b. Research: the runs, starting one or exporting its wiki, and the wiki itself.
	h.tabRoute(srv, "GET /api/sessions/{id}/research", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		runs, plugin := []wire.ResearchRun{}, false
		if s := t.session(); s != nil && s.ResearchStore() != nil {
			runs, plugin = s.ResearchRuns(), true
		}
		ok(w, map[string]any{"runs": runs, "depths": session.ResearchDepths(), "on": plugin})
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/research", web.RouteOpts{MaxBody: goalBodyMax}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.ResearchRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		res, err := t.researchAction(r.Context(), body)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, res)
	})
	h.tabRoute(srv, "GET /research/{id}/{slug}/{file...}", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		t.serveResearch(w, r)
	})

	// 10c. Deep scan: the scans, one scan in full, starting one, a finding's issue and fix, and cloning a repository to scan.
	h.tabRoute(srv, "GET /api/sessions/{id}/scan", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		runs, plugin, box := []wire.ScanRun{}, false, false
		if s := t.session(); s != nil && s.ScanStore() != nil {
			runs, plugin, box = s.ScanRuns(), true, s.Sandbox() != nil
		}
		ok(w, map[string]any{"runs": runs, "depths": session.ScanDepths(), "on": plugin, "sandbox": box})
	})
	h.tabRoute(srv, "GET /api/sessions/{id}/scan/{slug}", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		s := t.session()
		if s == nil {
			writeErr(w, t.noSession())
			return
		}
		d, err := s.ScanDetail(r.PathValue("slug"))
		if err != nil {
			writeErr(w, werr(http.StatusNotFound, "no_scan", err.Error()))
			return
		}
		ok(w, d)
	})
	h.tabRoute(srv, "GET /api/sessions/{id}/scan/{slug}/compare", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		s := t.session()
		if s == nil {
			writeErr(w, t.noSession())
			return
		}
		c, err := s.ScanCompare(r.PathValue("slug"), r.URL.Query().Get("since"))
		if err != nil {
			writeErr(w, werr(http.StatusNotFound, "no_comparison", err.Error()))
			return
		}
		ok(w, c)
	})
	h.tabRoute(srv, "GET /api/sessions/{id}/scan/{slug}/export/{format}", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		t.scanExport(w, r)
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/scan", web.RouteOpts{MaxBody: goalBodyMax}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.ScanRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		res, err := t.scanAction(r.Context(), body)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, res)
	})
	// 10d. Penetration test: the runs, one run in full, starting one, and acting on one.
	h.tabRoute(srv, "GET /api/sessions/{id}/pentest", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		runs, plugin := []wire.PentestRun{}, false
		if s := t.session(); s != nil && s.PentestStore() != nil {
			runs, plugin = s.PentestRuns(), true
		}
		ok(w, map[string]any{"runs": runs, "depths": session.PentestDepths(), "on": plugin})
	})
	h.tabRoute(srv, "GET /api/sessions/{id}/pentest/{slug}", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		s := t.session()
		if s == nil {
			writeErr(w, t.noSession())
			return
		}
		d, err := s.PentestDetail(r.PathValue("slug"))
		if err != nil {
			writeErr(w, werr(http.StatusNotFound, "no_run", err.Error()))
			return
		}
		ok(w, d)
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/pentest", web.RouteOpts{MaxBody: goalBodyMax}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.PentestRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		res, err := t.pentestAction(r.Context(), body)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, res)
	})
	srv.HandleFunc("POST /api/scan/clone", h.scanClone, web.RouteOpts{WriteTimeout: 20 * time.Minute})
	srv.HandleFunc("GET /api/scan/clone/progress", h.scanCloneProgress, web.RouteOpts{})

	// 11. Session settings.
	h.tabRoute(srv, "POST /api/sessions/{id}/mode", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.ModeRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		if err := t.SetMode(r.Context(), body); err != nil {
			writeErr(w, err)
			return
		}
		ok(w, okBody)
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/model", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.ModelRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		restarted, err := t.setModel(r.Context(), body)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, map[string]any{"ok": true, "restarted": restarted})
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/effort", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.EffortRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		res, err := t.SetEffort(r.Context(), body)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, res)
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/budget", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.BudgetRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		paused, err := t.budgetRoute(r.Context(), body)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, map[string]any{"ok": true, "paused": paused})
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/compact", web.RouteOpts{WriteTimeout: 10 * time.Minute}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.CompactRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		from, to, err := t.CompactNow(r.Context(), body.Focus)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, map[string]int{"from": from, "to": to})
	})
	h.tabRoute(srv, "PATCH /api/sessions/{id}/launch", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.LaunchPatch
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		if err := t.StageLaunch(r.Context(), body); err != nil {
			writeErr(w, err)
			return
		}
		ok(w, okBody)
	})
	h.tabRoute(srv, "GET /api/sessions/{id}/rules", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		rules, err := t.Rules(r.Context())
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, map[string]any{"rules": rules})
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/rules", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.RuleRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		res, err := t.AddRule(r.Context(), body)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, res)
	})
	h.tabRoute(srv, "POST /api/sessions/{id}/rules/remove", web.RouteOpts{}, func(w http.ResponseWriter, r *http.Request, t *webTab) {
		var body wire.RuleRequest
		if !web.DecodeJSON(w, r, &body) {
			return
		}
		res, err := t.RemoveRule(r.Context(), body)
		if err != nil {
			writeErr(w, err)
			return
		}
		ok(w, res)
	})
}

// newSession handles POST /api/sessions: the New session dialog.
func (h *webHostImpl) newSession(w http.ResponseWriter, r *http.Request) {
	var body newSessionRequest
	if !web.DecodeJSON(w, r, &body) {
		return
	}
	if utf8.RuneCountInString(strings.TrimSpace(body.GoalText)) > maxGoalLen {
		writeErr(w, werr(http.StatusBadRequest, "bad_goal", "the goal is longer than 32,000 characters"))
		return
	}
	key := idemKey("sessions", body.ClientID)
	if !h.idemClaim(w, r, key) {
		return
	}
	defer h.idemDone(key, false, 0, nil) // a request that did not create the tab is not the answer of its repeats
	h.mu.Lock()
	full := len(h.tabs) >= maxTabs
	h.mu.Unlock()
	if full {
		writeErr(w, werr(http.StatusConflict, "limit", "16 sessions are open: close one first"))
		return
	}
	if body.Cwd == "" || !filepath.IsAbs(body.Cwd) {
		writeErr(w, werr(http.StatusBadRequest, "bad_path", "the folder is an absolute path"))
		return
	}
	dir := filepath.Clean(body.Cwd)
	proj, listed := h.isProject(r.Context(), dir)
	if listed {
		dir = proj.Dir // the listed project's own spelling, the one the server named: the request's is not used past this point
	}
	plan, err := planDir(dir, !listed, body.CreateDir, body.CreateParents, body.GitInit)
	if err != nil {
		writeErr(w, err)
		return
	}
	body.Cwd = dir
	if body.Name != "" {
		if err := validName(strings.TrimSpace(body.Name)); err != nil {
			writeErr(w, err)
			return
		}
	}
	if e := strings.TrimSpace(body.Effort); e != "" {
		found := false
		for _, l := range effortLevels {
			found = found || l == e
		}
		if !found {
			writeErr(w, werr(http.StatusBadRequest, "bad_flags", "the effort is default, none, minimal, low, medium, high, xhigh or max"))
			return
		}
	}
	var agents *tree.Policy
	if body.Agents != nil {
		p := treePolicyOf(*body.Agents)
		if err := p.Validate(); err != nil {
			writeErr(w, werr(http.StatusBadRequest, "bad_agents", clip(err.Error(), 400)))
			return
		}
		agents = &p
	}
	args := argsFor(body.NewSessionRequest)
	args = append(args, h.d.Agents.Flags()...) // sleipnir web's own --agents-* flags, over the policy the page sends
	if body.Resume != "" {
		if !session.ValidID(body.Resume) {
			writeErr(w, werr(http.StatusNotFound, "no_session", "there is no such recorded session"))
			return
		}
		home, _ := os.UserHomeDir()
		resolved, err := session.ResolveResume(home, rootOf(dir), body.Resume)
		if err != nil {
			writeErr(w, werr(http.StatusConflict, "not_resumable", clip(err.Error(), 400)))
			return
		}
		if t := h.holder(body.Resume, nil); t != nil {
			web.ErrorDetail(w, http.StatusConflict, "hosted", "that session is open in a tab: switch to it", map[string]any{"tab": t.Summary()})
			return
		}
		if session.Locked(resolved) {
			writeErr(w, werr(http.StatusConflict, "locked", "another process is using that session"))
			return
		}
		args = append(args, "--resume", body.Resume)
	}
	f, err := parseChatFlags(args)
	if err != nil {
		writeErr(w, werr(http.StatusBadRequest, "bad_flags", clip(err.Error(), 400)))
		return
	}
	if body.Model != "" {
		if err := h.checkModel(body.Model); err != nil {
			writeErr(w, err)
			return
		}
	}
	if body.Model == "" && body.Resume == "" && h.base.Model == "" && h.base.Provider == nil && noModelFor(h.base.Config, dir, h.base.Home, body.TrustProject) {
		// the session would fail as it starts and leave a tab that can do nothing: say so before one opens
		writeErr(w, werr(http.StatusUnprocessableEntity, "model", "choose a model: none is configured (sleipnir login stores a provider's key, and the Model list names what it serves)"))
		return
	}
	// What the session raises above the server's own command line needs the person's confirmation (web_authorize.go); trusting the
	// project's files shows them first (409 trust_required with the challenge).
	p := raised(f, h.serverBaseline(), dir)
	p.NewDir, p.Create, p.Parents, p.Git = plan.unlisted && !plan.create, plan.create, plan.parents, plan.git
	if plan.create {
		p.Trust = "" // a folder that does not exist yet has no files to trust
	}
	note, trusted, okay := h.gateNewSession(w, withConfirmGate(h.srv, w, r), p)
	if !okay {
		return
	}
	if err := plan.apply(r.Context(), dir); err != nil {
		writeErr(w, err)
		return
	}
	t, err := h.addTab(strings.TrimSpace(body.Name), dir, h.base)
	if err != nil {
		writeErr(w, err)
		return
	}
	if agents != nil {
		t.mu.Lock()
		t.agents = agents
		t.mu.Unlock()
	}
	spec := startSpec{args: args, name: strings.TrimSpace(body.Name), goalText: body.GoalText, effort: strings.TrimSpace(body.Effort), note: note,
		trusted: trusted}
	h.track(func() { _ = t.startGen(spec) })
	res := map[string]any{"tab": t.Summary()}
	h.idemDone(key, true, http.StatusCreated, res)
	_ = web.WriteJSON(w, http.StatusCreated, res)
}

// resumeRequest is the body of POST /api/sessions/resume: wire.ResumeRequest and the page's idempotency key. Effort and Model
// are the settings the resumed session should run with; the handler reads the recorded ones from the session's sidecar and log
// when the request names none.
type resumeRequest struct {
	wire.ResumeRequest
	Effort   string `json:"effort,omitempty"`
	Model    string `json:"model,omitempty"`
	ClientID string `json:"clientId,omitempty"`
}

// holder is a tab other than except that holds the session named, or is about to (its session, the one it had before its restart,
// the one its restart resumes: sessionIDs), counting the tabs that are closing; nil when there is none.
func (h *webHostImpl) holder(sid string, except *webTab) *webTab {
	h.mu.Lock()
	tabs := append(append([]*webTab(nil), h.tabs...), slices.Collect(maps.Keys(h.closing))...)
	h.mu.Unlock()
	for _, t := range tabs {
		if t != except && slices.Contains(t.sessionIDs(), sid) {
			return t
		}
	}
	return nil
}

// resume handles POST /api/sessions/resume: a recorded session ("latest" of a project, or an id) continues in a new tab.
func (h *webHostImpl) resume(w http.ResponseWriter, r *http.Request) {
	var body resumeRequest
	if !web.DecodeJSON(w, r, &body) {
		return
	}
	key := idemKey("resume", body.ClientID)
	if !h.idemClaim(w, r, key) {
		return
	}
	defer h.idemDone(key, false, 0, nil)
	from := strings.TrimSpace(body.From)
	if from == "" {
		from = "latest"
	}
	if body.Name != "" {
		if err := validName(strings.TrimSpace(body.Name)); err != nil {
			writeErr(w, err)
			return
		}
	}
	cwd := h.d.Cwd
	if body.Cwd != "" {
		if !filepath.IsAbs(body.Cwd) {
			writeErr(w, werr(http.StatusForbidden, "not_a_project", "resume in one of the listed projects"))
			return
		}
		proj, ok := h.isProject(r.Context(), filepath.Clean(body.Cwd))
		if !ok {
			writeErr(w, werr(http.StatusForbidden, "not_a_project", "resume in one of the listed projects"))
			return
		}
		cwd = proj.Dir // the listed project's own spelling, not the request's
	}
	home, _ := os.UserHomeDir()
	which := "latest"
	if from != "latest" {
		if !session.ValidID(from) {
			writeErr(w, werr(http.StatusNotFound, "no_session", "there is no such recorded session"))
			return
		}
		if !fileExists(eventsPath(filepath.Join(session.SessionsDir(home), from))) {
			writeErr(w, werr(http.StatusNotFound, "no_session", "there is no such recorded session"))
			return
		}
		which = from // a session id: ValidID refused every other shape
	}
	dir, err := session.ResolveResume(home, rootOf(cwd), which)
	if err != nil {
		code, status := "not_resumable", http.StatusConflict
		if from == "latest" {
			code, status = "no_session", http.StatusNotFound
		}
		writeErr(w, werr(status, code, clip(err.Error(), 400)))
		return
	}
	sid := filepath.Base(dir)
	if t := h.holder(sid, nil); t != nil {
		web.ErrorDetail(w, http.StatusConflict, "hosted", "that session is open in a tab: switch to it", map[string]any{"tab": t.Summary()})
		return
	}
	if session.Locked(dir) {
		writeErr(w, werr(http.StatusConflict, "locked", "another process is using that session"))
		return
	}
	// The effort the session last ran with goes back into the request: a resume runs the session as it last ran, its reasoning
	// effort included (afterStart applies it once the session has started). The log's own record wins over a request that names
	// none: session.New restores it from the log for a resume, and the request's effort is the one the person chose.
	if effort, err := recordedEffort(dir); err == nil && effort != "" && body.Effort == "" {
		body.Effort = effort
	}
	// The model the session ran with goes back into the request too, when the request names none and the server can still
	// resolve it: a resume runs the session as it last ran, its model included, on the provider it ran on (the session.start
	// and the model.switch events carry both; a bare id alone would route to the default provider). A model that cannot be
	// served now is left to the server's default rather than breaking the start. The decision is made only against the
	// configuration of the folder being resumed (resumeModelUsable): a live tab in another folder must not decide it, for
	// that tab's own configuration would judge a reference this session never sees.
	if body.Model == "" {
		if sum := session.Summarize(eventsPath(dir)); sum.Model != "" {
			ref := sum.Model
			if sum.Provider != "" && !strings.Contains(ref, "/") {
				ref = sum.Provider + "/" + ref
			}
			if len(ref) <= 300 && h.resumeModelUsable(ref, dir) {
				body.Model = ref
			}
		}
	}
	if body.Cwd == "" {
		if sum := session.Summarize(eventsPath(dir)); sum.Cwd != "" {
			if fi, err := os.Stat(sum.Cwd); err == nil && fi.IsDir() {
				cwd = sum.Cwd
			} else {
				// the folder the session ran in is gone: it cannot be resumed as it was, and the page falls back to the New
				// session dialog, which lets the person pick a folder.
				writeErr(w, werr(http.StatusConflict, "not_resumable", "the folder the session ran in ("+sum.Cwd+") is gone: resume it in another folder from the New session dialog"))
				return
			}
		}
	}
	d := h.d
	d.Cwd = cwd
	if body.Model != "" {
		d.Model = body.Model
	}
	args := chatArgsOf(d, sid)
	f, err := parseChatFlags(args)
	if err != nil {
		writeErr(w, werr(http.StatusBadRequest, "bad_flags", clip(err.Error(), 400)))
		return
	}
	// The server's flags are the person's for --cwd: in another directory, trusting its files is raised as a new session raises it.
	note, trusted, okay := h.gateNewSession(w, withConfirmGate(h.srv, w, r), raised(f, h.serverBaseline(), cleanDir(cwd)))
	if !okay {
		return
	}
	t, err := h.addTab(strings.TrimSpace(body.Name), cwd, h.base)
	if err != nil {
		writeErr(w, err)
		return
	}
	spec := startSpec{args: args, name: strings.TrimSpace(body.Name), effort: body.Effort, note: note, trusted: trusted}
	h.track(func() { _ = t.startGen(spec) })
	res := map[string]any{"tab": t.Summary()}
	h.idemDone(key, true, http.StatusCreated, res)
	_ = web.WriteJSON(w, http.StatusCreated, res)
}

// recordedEffort reads the reasoning effort a recorded session last ran with from its sidecar (web.json): "" when it ran with
// none or the sidecar cannot be read. A resume carries it so the session runs back as it last ran.
func recordedEffort(dir string) (string, error) {
	m, err := session.LoadMeta(dir)
	if err != nil {
		return "", err
	}
	return m.Effort, nil
}

// serverBaseline is what the server's own command line grants a session: its mode (without --mode, the default mode of the person's
// configuration, which Settings › Defaults keeps behind a confirmation of its own), its allow rules, and trust in --cwd's files when
// --trust-project was given.
func (h *webHostImpl) serverBaseline() baseline {
	base := baselineOfFlags(chatFlags{mode: h.savedMode(), allow: h.d.Allow}, cleanDir(h.d.Cwd))
	base.trusted = h.d.TrustProject
	return base
}

// noModelFor reports whether a session in dir that names no model would have none, resolving it as session.New does: from cfg, the
// configuration the session is handed, when there is one; else from the configuration loaded for dir with home (the project's own
// counts only when it is trusted), SLEIPNIR_MODEL included. A configuration that does not load is not this refusal's to report.
func noModelFor(cfg *config.Config, dir, home string, trustProject bool) bool {
	if cfg == nil {
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		var err error
		if cfg, _, err = config.Load(config.LoadOpts{Cwd: dir, Home: home, UntrustedProject: !trustProject}); err != nil {
			return false
		}
	}
	_, err := session.ResolveModel(cfg, "")
	return errors.Is(err, session.ErrNoModel)
}

// checkModel says whether a model can be used, as CheckModel of a live session says it (422 model); with no live session it is
// left to the start, which says why in the tab.
func (h *webHostImpl) checkModel(ref string) error {
	if len(ref) > 300 {
		return werr(http.StatusUnprocessableEntity, "model", "the model name is too long")
	}
	if h.fixture != nil {
		return nil // the fixture runs every session on its own mock provider, whatever model is named
	}
	for _, t := range h.tabList() {
		if s := t.session(); s != nil {
			if _, err := s.CheckModel(ref); err != nil {
				return werr(http.StatusUnprocessableEntity, "model", clip(err.Error(), 400))
			}
			return nil
		}
	}
	return nil
}

// resumeModelUsable says whether a recorded model reference can be handed to a start that has no live session to ask: the
// fixture serves everything, and a reference naming a provider is usable when that provider can serve — it needs no key (a
// local server such as ollama), is a ChatGPT plan with a sign-in on this machine (ProviderReady: a start on a plan provider
// without one fails with ErrNotConnected), or has its key set. The check runs against the
// configuration loaded for the folder the session resumes in (as noModelFor does), so a session that names its provider's key
// variable under a name of its own keeps it, exactly as CheckModel of a live session keeps it. A reference naming no provider,
// or one the configuration does not know, is left out: the default provider decides, as before.
func (h *webHostImpl) resumeModelUsable(ref, dir string) bool {
	if h.fixture != nil {
		return true
	}
	i := strings.IndexByte(ref, '/')
	if i <= 0 {
		return true
	}
	p, ok := session.LookupProvider(h.resumeConfig(dir), ref[:i])
	if ok && p.Auth == config.AuthChatGPTPlan {
		return session.ProviderReady(p)
	}
	return !ok || p.APIKeyEnv == "" || p.APIKey() != ""
}

// resumeConfig is the configuration a session in dir loads as it starts (config.Load with dir, the server's home and the trust
// the server's flags grant), or the one the server already holds. It is what a resume judges the recorded model against: the
// same configuration the start would build the provider from.
func (h *webHostImpl) resumeConfig(dir string) *config.Config {
	if h.base.Config != nil {
		return h.base.Config
	}
	home := h.base.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	cfg, _, err := config.Load(config.LoadOpts{Cwd: dir, Home: home, UntrustedProject: !(h.d.TrustProject || h.base.TrustProject)})
	if err != nil {
		return nil
	}
	return cfg
}

// noteTestsPreset records that the rules the tests preset adds come from it (the fourth answer of a question).
func (t *webTab) noteTestsPreset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, r := range config.ExpandAllow([]string{config.TestsPreset}) {
		if pr, err := perm.ParseRule(perm.Allow, r); err == nil {
			if _, seen := t.origins["allow "+pr.String()]; !seen {
				t.origins["allow "+pr.String()] = "the tests preset"
			}
		}
	}
}

// savedMode is the permission mode a new session of the page starts in: sleipnir web's --mode, else permissions.mode of the
// configuration (a project's own only once trusted, as config.Load reads it), else "".
func (h *webHostImpl) savedMode() string {
	if h.d.Mode != "" {
		return h.d.Mode
	}
	cfg, _, err := config.Load(config.LoadOpts{Cwd: h.d.Cwd, UntrustedProject: true})
	if err != nil || cfg == nil {
		return ""
	}
	return cfg.Permissions.Mode
}
