package wsvc

import (
	"bytes"
	"net/http"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/browser"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// registerBrowser adds the routes of the side panel's Browser tab: the state of the session's browser, a live picture of a
// tab, the person's own navigation, and pointing at a page.
func (s *service) registerBrowser(srv *web.Server) {
	srv.HandleFunc("GET /api/sessions/{id}/browser", s.handleBrowser, web.RouteOpts{})
	srv.HandleFunc("GET /api/sessions/{id}/browser/shot", s.handleBrowserShot, web.RouteOpts{WriteTimeout: 15 * time.Second})
	srv.HandleFunc("POST /api/sessions/{id}/browser/navigate", s.handleBrowserNavigate, web.RouteOpts{WriteTimeout: 60 * time.Second})
	srv.HandleFunc("POST /api/sessions/{id}/browser/point", s.handleBrowserPoint, web.RouteOpts{WriteTimeout: 30 * time.Second})
}

// browserOf resolves the request's tab to its session's browser; nil (with the answer written) when the session has none.
func (s *service) browserOf(w http.ResponseWriter, r *http.Request) (*browser.Manager, bool) {
	_, sess, ok := s.tabOf(w, r)
	if !ok {
		return nil, false
	}
	m := sess.Browser()
	if m == nil {
		fail(w, werr(http.StatusConflict, "browser_off", "the browser is off in this session (the Browser plugin)"))
		return nil, false
	}
	return m, true
}

// browserState is the manager's state as the page reads it.
func browserState(m *browser.Manager) wire.BrowserState {
	st := m.State()
	out := wire.BrowserState{Running: st.Running, Program: st.Program, Offline: st.Offline, Focus: st.Focus, Tabs: []wire.BrowserTab{}}
	if !st.ShotAt.IsZero() {
		out.ShotAt = st.ShotAt.UTC().Format(time.RFC3339Nano)
	}
	for _, t := range st.Tabs {
		bt := wire.BrowserTab{ID: t.ID, URL: t.URL, Title: t.Title, Owner: t.Owner, Agent: t.Agent, Action: t.Action,
			Width: t.Width, Height: t.Height, Mobile: t.Mobile}
		if !t.ActedAt.IsZero() {
			bt.ActedAt = t.ActedAt.UTC().Format(time.RFC3339Nano)
		}
		out.Tabs = append(out.Tabs, bt)
	}
	return out
}

// handleBrowser answers GET /api/sessions/{id}/browser with wire.BrowserState; a session whose browser plugin is off answers
// {off: true}.
func (s *service) handleBrowser(w http.ResponseWriter, r *http.Request) {
	_, sess, ok := s.tabOf(w, r)
	if !ok {
		return
	}
	m := sess.Browser()
	if m == nil {
		_ = web.WriteJSON(w, http.StatusOK, wire.BrowserState{Off: true, Tabs: []wire.BrowserTab{}})
		return
	}
	_ = web.WriteJSON(w, http.StatusOK, browserState(m))
}

// handleBrowserShot answers GET /api/sessions/{id}/browser/shot?tab=ID with a fresh JPEG of the tab (the focused one when
// none is named), taken at most five seconds after the request: the person's live view. 404 when no page is open.
func (s *service) handleBrowserShot(w http.ResponseWriter, r *http.Request) {
	m, ok := s.browserOf(w, r)
	if !ok {
		return
	}
	shot, err := m.Watch(r.Context(), r.URL.Query().Get("tab"))
	if err != nil {
		fail(w, werr(http.StatusNotFound, "no_page", err.Error()))
		return
	}
	h := w.Header()
	h.Set("Content-Type", shot.Type)
	h.Set("Content-Security-Policy", rawPolicy)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Browser-Tab", shot.Tab)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(shot.Data))
}

// handleBrowserNavigate answers POST /api/sessions/{id}/browser/navigate (wire.BrowserNavigate): the person opens a URL, goes
// back or forward, reloads, or shows another tab. It answers the browser's state.
func (s *service) handleBrowserNavigate(w http.ResponseWriter, r *http.Request) {
	m, ok := s.browserOf(w, r)
	if !ok {
		return
	}
	var body wire.BrowserNavigate
	if !web.DecodeJSON(w, r, &body) {
		return
	}
	var err error
	switch strings.TrimSpace(body.Action) {
	case "", "open":
		if strings.TrimSpace(body.URL) == "" {
			fail(w, werr(http.StatusBadRequest, "bad_request", "say which address to open"))
			return
		}
		_, err = m.PersonOpen(r.Context(), body.Tab, body.URL)
	case "back":
		_, err = m.PersonHistory(r.Context(), body.Tab, -1)
	case "forward":
		_, err = m.PersonHistory(r.Context(), body.Tab, 1)
	case "reload":
		_, err = m.PersonHistory(r.Context(), body.Tab, 0)
	case "focus":
		err = m.Focus(body.Tab)
	default:
		fail(w, werr(http.StatusBadRequest, "bad_request", "action is open, back, forward, reload or focus"))
		return
	}
	if err != nil {
		fail(w, werr(http.StatusUnprocessableEntity, "browser", err.Error()))
		return
	}
	_ = web.WriteJSON(w, http.StatusOK, browserState(m))
}

// handleBrowserPoint answers POST /api/sessions/{id}/browser/point (wire.BrowserPoint) with the message that carries what the
// person points at (wire.BrowserPointed); the crop of the picture is stored in the session's blobs and attached by its token.
func (s *service) handleBrowserPoint(w http.ResponseWriter, r *http.Request) {
	_, sess, ok := s.tabOf(w, r)
	if !ok {
		return
	}
	var body wire.BrowserPoint
	if !web.DecodeJSON(w, r, &body) {
		return
	}
	if len(body.Note) > 8000 {
		fail(w, werr(http.StatusBadRequest, "bad_request", "the note is longer than 8,000 characters"))
		return
	}
	text, err := sess.PointBrowser(r.Context(), body.Tab, browser.Area{X: body.X, Y: body.Y, W: body.W, H: body.H}, body.Note)
	if err != nil {
		fail(w, werr(http.StatusUnprocessableEntity, "browser", err.Error()))
		return
	}
	_ = web.WriteJSON(w, http.StatusOK, wire.BrowserPointed{Text: text})
}
