package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// navTimeout bounds the wait for a page to load; a page still loading then is reported as such, not as a failure. A server
// that sends no answer at all in that time fails the open. A variable for the tests.
var navTimeout = 15 * time.Second

// Viewport sizes the tools and the interfaces name.
var (
	Desktop = Viewport{Width: 1280, Height: 800}
	Tablet  = Viewport{Width: 768, Height: 1024, Mobile: true}
	Phone   = Viewport{Width: 390, Height: 844, Mobile: true}
)

// Viewport is a tab's window size in CSS pixels; Mobile emulates a touch phone (the meta viewport, touch events).
type Viewport struct {
	Width, Height int
	Mobile        bool
}

// Gate decides whether a tab may load a top-level page: nil allows it, an error refuses it and says why.
type Gate func(ctx context.Context, rawURL string) error

// Tab is one page of the session's browser, owned by the agent that opened it.
type Tab struct {
	m       *Manager
	conn    *Conn
	id      string
	target  string
	session string
	owner   string

	act sync.Mutex // one action at a time

	mu       sync.Mutex
	url      string
	title    string
	status   int
	agent    string
	action   string
	actedAt  time.Time
	view     Viewport
	allowed  map[string]bool // origins this tab may load at the top level
	ask      Gate
	asking   int               // permission questions of the gate waiting for the person's answer
	loader   string            // the loader id of the main frame's document (Page.frameNavigated)
	commits  uint64            // main-frame documents committed so far; each Page.frameNavigated is the next
	commitOf map[string]uint64 // the commit number of each recent loader id
	loaded   uint64            // the commit number of the document whose load event came last
	entries  []entry
	nextSeq  uint64
	seenSeq  uint64 // the console action has shown entries up to here
	toldSeq  uint64 // action results have counted errors up to here
	requests map[string]string

	loads signal // the main frame finished loading
	navs  signal // the main frame started loading a new document
	stops signal // the main frame stopped loading (also when nothing was committed: a download, a 204, a fragment)
}

// entry is a line of the tab's console: a console message, a page error, a failed request, a dialog, a refusal of the gate.
type entry struct {
	Seq   uint64
	Kind  string // console, error, request, dialog, blocked, tab
	Level string
	Text  string
	At    time.Time
}

// maxEntries is how many console lines a tab keeps.
const maxEntries = 300

// newTab returns a tab that is not prepared yet.
func newTab(m *Manager, conn *Conn, id, target, session, owner string) *Tab {
	return &Tab{m: m, conn: conn, id: id, target: target, session: session, owner: owner, agent: owner, view: Desktop,
		url: "about:blank", allowed: map[string]bool{}, requests: map[string]string{}}
}

// ID is the tab's id ("t3").
func (t *Tab) ID() string { return t.id }

// call is a protocol call on the tab's own session, answered within callTimeout whatever deadline ctx carries (a tool call's
// is half an hour): a page whose script keeps its renderer busy answers nothing, and the action fails with a way out.
func (t *Tab) call(ctx context.Context, method string, params, out any) error {
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	err := t.conn.Call(cctx, t.session, method, params, out)
	if err != nil && cctx.Err() != nil && ctx.Err() == nil {
		return fmt.Errorf("%s: the page did not answer in %s (a script of the page may keep it busy): reload it, which stops the script, or open another page", method, callTimeout)
	}
	return err
}

// setup turns on the domains the tab is watched through, the request gate, its viewport and the attachment of the frames and
// workers it starts, then lets a paused page run.
func (t *Tab) setup(ctx context.Context, waiting bool) error {
	steps := []struct {
		method string
		params any
	}{
		{"Page.enable", nil}, {"Runtime.enable", nil}, {"Network.enable", nil}, {"Log.enable", nil}, {"DOM.enable", nil},
		{"Fetch.enable", map[string]any{"patterns": []map[string]any{{"urlPattern": "*", "requestStage": "Request"}}}},
		{"Page.setInterceptFileChooserDialog", map[string]any{"enabled": true}},
		{"Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}},
	}
	for _, s := range steps {
		if err := t.call(ctx, s.method, s.params, nil); err != nil && s.method != "Page.setInterceptFileChooserDialog" {
			return err
		}
	}
	if err := t.applyView(ctx, Desktop); err != nil {
		return err
	}
	if waiting {
		return t.call(ctx, "Runtime.runIfWaitingForDebugger", nil, nil)
	}
	return nil
}

// setupChild gates the requests of a frame or worker the tab started in a process of its own, and lets it run.
func (t *Tab) setupChild(session string, waiting bool) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	_ = t.conn.Call(ctx, session, "Fetch.enable", map[string]any{"patterns": []map[string]any{{"urlPattern": "*", "requestStage": "Request"}}}, nil)
	_ = t.conn.Call(ctx, session, "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}, nil)
	if waiting {
		_ = t.conn.Call(ctx, session, "Runtime.runIfWaitingForDebugger", nil, nil)
	}
}

// SetGate sets the function that decides a top-level page the tab has not loaded before (a link clicked, a redirect).
func (t *Tab) SetGate(g Gate) {
	t.mu.Lock()
	t.ask = g
	t.mu.Unlock()
}

// gateFunc is the tab's gate.
func (t *Tab) gateFunc() Gate {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ask
}

// Allow lets the tab load pages of rawURL's origin at the top level without asking its gate.
func (t *Tab) Allow(rawURL string) {
	if o := originOf(rawURL); o != "" {
		t.mu.Lock()
		t.allowed[o] = true
		t.mu.Unlock()
	}
}

// begin takes the tab for an action of agent and records it; end must be called.
func (t *Tab) begin(agent, action string) {
	t.act.Lock()
	t.mu.Lock()
	t.agent, t.action, t.actedAt = agent, action, time.Now()
	t.mu.Unlock()
	t.m.Use(agent, t)
}

// end releases the tab after an action.
func (t *Tab) end() { t.act.Unlock() }

// Info describes the tab.
func (t *Tab) Info() TabInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	return TabInfo{ID: t.id, URL: t.url, Title: t.title, Owner: t.owner, Agent: t.agent, Action: t.action, ActedAt: t.actedAt,
		Width: t.view.Width, Height: t.view.Height, Mobile: t.view.Mobile}
}

// setInfo records the URL and title the browser reports for the tab.
func (t *Tab) setInfo(url, title string) {
	t.mu.Lock()
	if url != "" {
		t.url = url
	}
	t.title = title
	t.mu.Unlock()
}

// log adds a line to the tab's console.
func (t *Tab) log(e entry) {
	t.mu.Lock()
	t.nextSeq++
	e.Seq, e.At = t.nextSeq, time.Now()
	t.entries = append(t.entries, e)
	if len(t.entries) > maxEntries {
		t.entries = t.entries[len(t.entries)-maxEntries:]
	}
	t.mu.Unlock()
}

// event handles a protocol event of the tab (main) or of a frame or worker inside it.
func (t *Tab) event(ev Event, main bool) {
	switch ev.Method {
	case "Fetch.requestPaused":
		go t.paused(ev.Session, ev.Params, !main)
		return
	case "Runtime.consoleAPICalled":
		var p struct {
			Type string `json:"type"`
			Args []struct {
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
		}
		if json.Unmarshal(ev.Params, &p) == nil {
			parts := make([]string, 0, len(p.Args))
			for _, a := range p.Args {
				if s, ok := a.Value.(string); ok {
					parts = append(parts, s)
				} else if a.Value != nil {
					b, _ := json.Marshal(a.Value)
					parts = append(parts, string(b))
				} else {
					parts = append(parts, a.Description)
				}
			}
			lvl := p.Type
			if lvl == "warning" {
				lvl = "warn"
			}
			t.log(entry{Kind: "console", Level: lvl, Text: clip(strings.Join(parts, " "), 2000)})
		}
	case "Runtime.exceptionThrown":
		var p struct {
			Details struct {
				Text      string `json:"text"`
				URL       string `json:"url"`
				Line      int    `json:"lineNumber"`
				Exception struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if json.Unmarshal(ev.Params, &p) == nil {
			d := p.Details
			text := d.Exception.Description
			if text == "" {
				text = d.Text
			}
			if d.URL != "" {
				text += " (" + d.URL + ":" + strconv.Itoa(d.Line+1) + ")"
			}
			t.log(entry{Kind: "error", Level: "error", Text: clip(text, 2000)})
		}
	case "Log.entryAdded":
		var p struct {
			Entry struct {
				Level, Text, URL, Source string
			} `json:"entry"`
		}
		if json.Unmarshal(ev.Params, &p) == nil && (p.Entry.Level == "error" || p.Entry.Level == "warning") {
			text := p.Entry.Text
			if p.Entry.URL != "" && !strings.Contains(text, p.Entry.URL) {
				text += " (" + p.Entry.URL + ")"
			}
			lvl := p.Entry.Level
			if lvl == "warning" {
				lvl = "warn"
			}
			t.log(entry{Kind: "console", Level: lvl, Text: clip(text, 2000)})
		}
	case "Network.requestWillBeSent":
		var p struct {
			RequestID string `json:"requestId"`
			Request   struct {
				URL string `json:"url"`
			} `json:"request"`
		}
		if json.Unmarshal(ev.Params, &p) == nil {
			t.mu.Lock()
			if len(t.requests) > 2000 {
				t.requests = map[string]string{}
			}
			t.requests[p.RequestID] = p.Request.URL
			t.mu.Unlock()
		}
	case "Network.responseReceived":
		var p struct {
			Type     string `json:"type"`
			FrameID  string `json:"frameId"`
			Response struct {
				URL        string `json:"url"`
				Status     int    `json:"status"`
				StatusText string `json:"statusText"`
			} `json:"response"`
		}
		if json.Unmarshal(ev.Params, &p) == nil {
			if main && p.Type == "Document" && p.FrameID == t.target {
				t.mu.Lock()
				t.status = p.Response.Status
				t.mu.Unlock()
			}
			if p.Response.Status >= 400 {
				t.log(entry{Kind: "request", Level: "error", Text: fmt.Sprintf("HTTP %d %s: %s", p.Response.Status, p.Response.StatusText, clip(p.Response.URL, 300))})
			}
		}
	case "Network.loadingFailed":
		var p struct {
			RequestID string `json:"requestId"`
			ErrorText string `json:"errorText"`
			Canceled  bool   `json:"canceled"`
			Blocked   string `json:"blockedReason"`
		}
		if json.Unmarshal(ev.Params, &p) == nil && !p.Canceled {
			t.mu.Lock()
			u := t.requests[p.RequestID]
			t.mu.Unlock()
			why := p.ErrorText
			if p.Blocked != "" {
				why += " (" + p.Blocked + ")"
			}
			if why != "net::ERR_BLOCKED_BY_CLIENT" { // the gate's own refusals are logged by the gate, with the reason
				t.log(entry{Kind: "request", Level: "error", Text: "failed: " + why + ": " + clip(u, 300)})
			}
		}
	case "Page.frameNavigated":
		var p struct {
			Frame struct {
				ID       string `json:"id"`
				ParentID string `json:"parentId"`
				URL      string `json:"url"`
				LoaderID string `json:"loaderId"`
			} `json:"frame"`
			Type string `json:"type"`
		}
		if main && json.Unmarshal(ev.Params, &p) == nil && p.Frame.ParentID == "" {
			t.mu.Lock()
			t.url, t.loader = p.Frame.URL, p.Frame.LoaderID
			t.noteCommitLocked(p.Frame.LoaderID)
			restored := p.Type == "BackForwardCacheRestore"
			if restored {
				t.loaded = t.commits
			}
			t.mu.Unlock()
			if restored { // a page from the back-forward cache fires no load event
				t.loads.bump()
			}
		}
	case "Page.frameStartedLoading":
		var p struct {
			FrameID string `json:"frameId"`
		}
		if main && json.Unmarshal(ev.Params, &p) == nil && p.FrameID == t.target {
			t.navs.bump()
		}
	case "Page.frameStoppedLoading":
		var p struct {
			FrameID string `json:"frameId"`
		}
		if main && json.Unmarshal(ev.Params, &p) == nil && p.FrameID == t.target {
			t.stops.bump()
		}
	case "Page.loadEventFired":
		if main {
			t.mu.Lock()
			t.loaded = t.commits // events come in order: the load is the document committed last
			t.mu.Unlock()
			t.loads.bump()
		}
	case "Page.javascriptDialogOpening":
		var p struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		}
		if main && json.Unmarshal(ev.Params, &p) == nil {
			// a dialog blocks the page until it is answered: alerts and leaving the page are accepted, questions declined
			accept := p.Type == "alert" || p.Type == "beforeunload"
			t.log(entry{Kind: "dialog", Level: "info", Text: fmt.Sprintf("%s: %s (%s)", p.Type, clip(p.Message, 500), map[bool]string{true: "accepted", false: "dismissed"}[accept])})
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = t.call(ctx, "Page.handleJavaScriptDialog", map[string]any{"accept": accept}, nil)
			}()
		}
	case "Page.fileChooserOpened":
		t.log(entry{Kind: "dialog", Level: "info", Text: "the page asked for a file to upload; the browser tool cannot choose files"})
	}
}

// signal counts occurrences of something and lets callers wait for the next one.
type signal struct {
	mu sync.Mutex
	n  uint64
	ch chan struct{}
}

// bump counts one occurrence and wakes the waiters.
func (s *signal) bump() {
	s.mu.Lock()
	s.n++
	if s.ch != nil {
		close(s.ch)
		s.ch = nil
	}
	s.mu.Unlock()
}

// seq is the count so far.
func (s *signal) seq() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

// wait reports whether the count passes after within d.
func (s *signal) wait(ctx context.Context, after uint64, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		s.mu.Lock()
		if s.n > after {
			s.mu.Unlock()
			return true
		}
		if s.ch == nil {
			s.ch = make(chan struct{})
		}
		ch := s.ch
		s.mu.Unlock()
		select {
		case <-ch:
		case <-timer.C:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// applyView sets the tab's viewport.
func (t *Tab) applyView(ctx context.Context, v Viewport) error {
	err := t.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{"width": v.Width, "height": v.Height, "deviceScaleFactor": 1, "mobile": v.Mobile}, nil)
	if err != nil {
		return err
	}
	_ = t.call(ctx, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": v.Mobile}, nil)
	t.mu.Lock()
	t.view = v
	t.mu.Unlock()
	return nil
}

// Page is what an action found the page to be after it: where it is, what it is called, and how loading it went.
type Page struct {
	URL      string
	Title    string
	Status   int
	Loading  bool // still loading when the wait ended
	Moved    bool // the action loaded another document
	Errors   int  // console errors and failed requests since the last result
	Note     string
	Viewport Viewport
}

// settle waits, after an action, for a navigation it started to load (up to navTimeout), and describes the page.
func (t *Tab) settle(ctx context.Context, before mark, linger time.Duration) Page {
	moved := t.navs.wait(ctx, before.nav, linger)
	loading := false
	if moved {
		// the load of a document committed after the action began (a late load of the page it left does not count), or, when
		// nothing was committed (a download, a 204, a fragment), the frame having stopped loading
		until := time.Now().Add(navTimeout)
		for seq := before.load; ; {
			left := time.Until(until)
			if left <= 0 || ctx.Err() != nil {
				loading = true
				break
			}
			if t.loads.wait(ctx, seq, min(left, 100*time.Millisecond)) {
				seq = t.loads.seq()
			}
			t.mu.Lock()
			after, none := t.loaded > before.commit, t.commits == before.commit
			t.mu.Unlock()
			if after || none && t.stops.seq() > before.stop {
				break
			}
		}
	}
	p := t.describe(ctx)
	p.Moved, p.Loading = moved, loading
	return p
}

// mark is where the tab's navigations, loads, stops and commits stood before an action, for settle.
type mark struct{ nav, load, stop, commit uint64 }

// mark records where the tab stands before an action that may navigate.
func (t *Tab) mark() mark {
	t.mu.Lock()
	c := t.commits
	t.mu.Unlock()
	return mark{nav: t.navs.seq(), load: t.loads.seq(), stop: t.stops.seq(), commit: c}
}

// describe reads the page's title and URL, and counts the errors since the last result.
func (t *Tab) describe(ctx context.Context) Page {
	var r struct {
		Result struct {
			Value *string `json:"value"`
		} `json:"result"`
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if t.call(cctx, "Runtime.evaluate", map[string]any{"expression": "document.title", "returnByValue": true}, &r) == nil && r.Result.Value != nil {
		t.mu.Lock()
		t.title = *r.Result.Value
		t.mu.Unlock()
	} else if ctx.Err() == nil {
		// The target can still show a placeholder host when the renderer
		// does not answer. Chromium also tracks titles outside the renderer.
		t.historyTitle(ctx)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	p := Page{URL: t.url, Title: t.title, Status: t.status, Viewport: t.view}
	for _, e := range t.entries {
		if e.Seq > t.toldSeq && e.Level == "error" {
			p.Errors++
		}
		if e.Seq > t.toldSeq && (e.Kind == "blocked" || e.Kind == "tab") {
			p.Note = joinNote(p.Note, e.Text)
		}
	}
	t.toldSeq = t.nextSeq
	return p
}

// historyTitle uses only the active history entry, and only for the same URL.
func (t *Tab) historyTitle(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var h struct {
		Current int                           `json:"currentIndex"`
		Entries []struct{ URL, Title string } `json:"entries"`
	}
	if t.call(ctx, "Page.getNavigationHistory", nil, &h) != nil || h.Current < 0 || h.Current >= len(h.Entries) {
		return
	}
	e := h.Entries[h.Current]
	t.mu.Lock()
	defer t.mu.Unlock()
	if e.URL == t.url && e.Title != "" {
		t.title = e.Title
	}
}

// joinNote appends a sentence to a note.
func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

// Navigate loads rawURL in the tab, already allowed by the caller, and waits for it to load.
func (t *Tab) Navigate(ctx context.Context, agent, rawURL string) (Page, error) {
	t.begin(agent, "open "+clip(rawURL, 200))
	defer t.end()
	t.Allow(rawURL)
	t.mu.Lock()
	t.status = 0
	logBefore := t.nextSeq
	t.mu.Unlock()
	loadBefore := t.loads.seq()
	var r struct {
		LoaderID  string `json:"loaderId"`
		ErrorText string `json:"errorText"`
	}
	t.unstick(ctx)
	nctx, cancel := t.navContext(ctx)
	defer cancel()
	// Page.navigate is answered once the response arrives; a redirect the gate asks the person about waits for that answer, so the
	// call is bounded by navContext (navTimeout of no answer while no question waits), not by callTimeout.
	if err := t.conn.Call(nctx, t.session, "Page.navigate", map[string]any{"url": rawURL}, &r); err != nil {
		if nctx.Err() != nil && ctx.Err() == nil {
			sctx, c2 := context.WithTimeout(context.Background(), 2*time.Second)
			_ = t.call(sctx, "Page.stopLoading", nil, nil)
			c2()
			return Page{}, fmt.Errorf("the page did not open: no answer came from %s in %s; the tab stopped loading it", clip(rawURL, 200), navTimeout)
		}
		return Page{}, err
	}
	if r.ErrorText != "" {
		why := r.ErrorText
		if why == "net::ERR_ABORTED" { // a refused download is announced just after its navigation is aborted
			for i := 0; i < 10 && t.blockedSince(logBefore) == ""; i++ {
				time.Sleep(50 * time.Millisecond)
			}
		}
		if b := t.blockedSince(logBefore); b != "" {
			why = b
		} else if strings.Contains(why, "CONNECTION_REFUSED") {
			why += ": nothing answers at that address (is the server running?)"
		}
		t.mu.Lock()
		t.toldSeq = t.nextSeq // the error tells what this navigation logged; the next result does not repeat it
		t.mu.Unlock()
		return Page{}, fmt.Errorf("the page did not open: %s", why)
	}
	loading := false
	if r.LoaderID != "" {
		// the load this navigation waits for is of its own document or one committed after it (a page that went on by script): a
		// late load of a document committed before it (the page the tab held, an error page a refused open left) does not count
		until := time.Now().Add(navTimeout)
		var c uint64 // the commit number of the navigation's document, kept once seen (commitOf forgets the oldest entries)
		for seq := loadBefore; ; {
			if !t.loads.wait(ctx, seq, time.Until(until)) {
				loading = true
				break
			}
			seq = t.loads.seq()
			t.mu.Lock()
			if c == 0 {
				c = t.commitOf[r.LoaderID]
			}
			own := c > 0 && t.loaded >= c
			t.mu.Unlock()
			if own {
				break
			}
		}
	}
	p := t.describe(ctx)
	p.Moved, p.Loading = true, loading
	return p, nil
}

// commitsKept is how many of the latest main-frame commits commitOf remembers: far more than a navigation can see go by (its own
// document and the pages a script moved on to) before it reads its own.
const commitsKept = 64

// noteCommitLocked numbers a main-frame commit and records its loader id. Entries older than the latest commitsKept are dropped, a few
// at a time, so a recent navigation's own entry is never among them.
func (t *Tab) noteCommitLocked(loader string) {
	t.commits++
	if t.commitOf == nil {
		t.commitOf = map[string]uint64{}
	}
	if len(t.commitOf) >= 2*commitsKept {
		for id, c := range t.commitOf {
			if c+commitsKept <= t.commits {
				delete(t.commitOf, id)
			}
		}
	}
	t.commitOf[loader] = t.commits
}

// navContext is ctx for a navigation: it ends once navTimeout has passed with no answer from the page since the last of the
// gate's permission questions was answered, so a redirect a person takes a while to allow is not called a server that never
// answered; each question waits askTimeout at most.
func (t *Tab) navContext(ctx context.Context) (context.Context, context.CancelFunc) {
	limit := navTimeout // read once: the watchdog may still tick after the navigation returned
	// no wall-clock cap: each question is bounded by askTimeout already, and a redirect chain may ask more than one
	nctx, cancel := context.WithCancel(ctx)
	go func() {
		const tick = 100 * time.Millisecond
		quiet := time.Duration(0)
		tk := time.NewTicker(tick)
		defer tk.Stop()
		for {
			select {
			case <-nctx.Done():
				return
			case <-tk.C:
				t.mu.Lock()
				waiting := t.asking > 0
				t.mu.Unlock()
				if waiting {
					quiet = 0 // the page's time to answer starts again after the person's answer
					continue
				}
				if quiet += tick; quiet >= limit {
					cancel()
					return
				}
			}
		}
	}()
	return nctx, cancel
}

// unstick stops a script of the page that keeps its renderer busy (an endless loop), which would keep a new page from the
// tab: the page is asked to evaluate nothing, and when it has not answered in two seconds its script is stopped.
func (t *Tab) unstick(ctx context.Context) {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := t.call(pctx, "Runtime.evaluate", map[string]any{"expression": "0"}, nil); err != nil && pctx.Err() != nil && ctx.Err() == nil {
		tctx, c2 := context.WithTimeout(context.Background(), 2*time.Second)
		_ = t.call(tctx, "Runtime.terminateExecution", nil, nil)
		c2()
		t.log(entry{Kind: "error", Level: "error", Text: "the page's script kept it busy and was stopped"})
	}
}

// blockedSince is the reason of the gate's newest refusal logged after the console line numbered seq, "" when there is none.
func (t *Tab) blockedSince(seq uint64) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := len(t.entries) - 1; i >= 0; i-- {
		e := t.entries[i]
		if e.Seq <= seq {
			break
		}
		if e.Kind == "blocked" {
			return e.Text
		}
	}
	return ""
}

// History goes back (-1) or forward (1) in the tab's history, or reloads it (0).
func (t *Tab) History(ctx context.Context, agent string, delta int) (Page, error) {
	what := map[int]string{-1: "back", 0: "reload", 1: "forward"}[delta]
	t.begin(agent, what)
	defer t.end()
	t.unstick(ctx)
	before := t.mark()
	if delta == 0 {
		if err := t.call(ctx, "Page.reload", map[string]any{}, nil); err != nil {
			return Page{}, err
		}
		return t.settle(ctx, before, 2*time.Second), nil
	}
	var h struct {
		Current int `json:"currentIndex"`
		Entries []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if err := t.call(ctx, "Page.getNavigationHistory", nil, &h); err != nil {
		return Page{}, err
	}
	i := h.Current + delta
	if i < 0 || i >= len(h.Entries) {
		return Page{}, fmt.Errorf("there is no page to go %s to", what)
	}
	if err := t.call(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[i].ID}, nil); err != nil {
		return Page{}, err
	}
	return t.settle(ctx, before, 2*time.Second), nil
}

// SetViewport resizes the tab.
func (t *Tab) SetViewport(ctx context.Context, agent string, v Viewport) (Page, error) {
	t.begin(agent, fmt.Sprintf("viewport %dx%d", v.Width, v.Height))
	defer t.end()
	if err := t.applyView(ctx, v); err != nil {
		return Page{}, err
	}
	return t.describe(ctx), nil
}

// ConsoleLines returns the console lines the tab logged since the last call (all it keeps with all), and marks them seen.
func (t *Tab) ConsoleLines(all bool) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []string
	for _, e := range t.entries {
		if !all && e.Seq <= t.seenSeq {
			continue
		}
		lvl := e.Level
		if lvl == "" || lvl == "log" || lvl == "info" {
			lvl = e.Kind
		}
		out = append(out, "["+lvl+"] "+e.Text)
	}
	t.seenSeq = t.nextSeq
	return out
}

// capture takes a screenshot with the given parameters and returns its bytes.
func (t *Tab) capture(ctx context.Context, params map[string]any) ([]byte, error) {
	var r struct {
		Data string `json:"data"`
	}
	if err := t.call(ctx, "Page.captureScreenshot", params, &r); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(r.Data)
}

// maxShotBytes is the largest PNG a screenshot returns; a larger picture is taken again as a JPEG.
const maxShotBytes = 1536 << 10

// ShotOpts selects what a screenshot shows: the viewport, the whole page (cut at three viewports' height), or an element.
type ShotOpts struct {
	Ref  string
	Full bool
}

// Screenshot takes a picture of the tab for agent, keeps it as the session's newest, and returns it with what it shows.
func (t *Tab) Screenshot(ctx context.Context, agent string, o ShotOpts) (Shot, string, error) {
	t.begin(agent, "screenshot")
	defer t.end()
	params := map[string]any{"format": "png"}
	what := "the viewport"
	switch {
	case o.Ref != "":
		box, err := t.box(ctx, o.Ref, true)
		if err != nil {
			return Shot{}, "", err
		}
		sx, sy := t.scrollOffset(ctx)
		params["clip"] = map[string]any{"x": box.X + sx, "y": box.Y + sy, "width": max(box.W, 1), "height": max(box.H, 1), "scale": 1}
		what = fmt.Sprintf("element %s (%.0f×%.0f)", o.Ref, box.W, box.H)
	case o.Full:
		var lm struct {
			Content struct {
				Width  float64 `json:"width"`
				Height float64 `json:"height"`
			} `json:"cssContentSize"`
		}
		if err := t.call(ctx, "Page.getLayoutMetrics", nil, &lm); err != nil {
			return Shot{}, "", err
		}
		v := t.Info()
		h, w := lm.Content.Height, max(lm.Content.Width, float64(v.Width))
		cut := float64(3 * v.Height)
		what = fmt.Sprintf("the whole page (%.0f×%.0f)", w, h)
		if h > cut {
			what = fmt.Sprintf("the page's first %.0f of %.0f pixels", cut, h)
			h = cut
		}
		params["clip"] = map[string]any{"x": 0, "y": 0, "width": w, "height": max(h, 1), "scale": 1}
		params["captureBeyondViewport"] = true
	}
	data, err := t.capture(ctx, params)
	if err != nil {
		return Shot{}, "", err
	}
	mt := "image/png"
	if len(data) > maxShotBytes {
		params["format"], params["quality"] = "jpeg", 70
		if j, err := t.capture(ctx, params); err == nil {
			data, mt = j, "image/jpeg"
		}
	}
	info := t.Info()
	s := Shot{Data: data, Type: mt, Tab: t.id, Agent: agent, URL: info.URL, At: time.Now()}
	t.m.keepShot(s)
	return s, what, nil
}

// scrollOffset is how far the page is scrolled, in CSS pixels.
func (t *Tab) scrollOffset(ctx context.Context) (x, y float64) {
	var lm struct {
		V struct {
			PageX float64 `json:"pageX"`
			PageY float64 `json:"pageY"`
		} `json:"cssVisualViewport"`
	}
	if t.call(ctx, "Page.getLayoutMetrics", nil, &lm) == nil {
		return lm.V.PageX, lm.V.PageY
	}
	return 0, 0
}

// Box is a rectangle in CSS pixels of the viewport.
type Box struct{ X, Y, W, H float64 }

// center is the middle of the box.
func (b Box) center() (float64, float64) { return b.X + b.W/2, b.Y + b.H/2 }

// nodeOf reads a ref ("e42") as the backend node id it stands for.
func nodeOf(ref string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(ref), "e"), 10, 64)
	if err != nil || n <= 0 || !strings.HasPrefix(strings.TrimSpace(ref), "e") {
		return 0, fmt.Errorf("%q is not an element ref: refs look like e42 and come from read", ref)
	}
	return n, nil
}

// box scrolls the element into view (when scroll is set) and returns where it is in the viewport.
func (t *Tab) box(ctx context.Context, ref string, scroll bool) (Box, error) {
	n, err := nodeOf(ref)
	if err != nil {
		return Box{}, err
	}
	if scroll {
		_ = t.call(ctx, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": n}, nil)
	}
	var q struct {
		Quads [][]float64 `json:"quads"`
	}
	if err := t.call(ctx, "DOM.getContentQuads", map[string]any{"backendNodeId": n}, &q); err != nil {
		var pe *ProtocolError
		if errors.As(err, &pe) {
			return Box{}, fmt.Errorf("element %s is gone or has no box (the page changed): read the page again", ref)
		}
		return Box{}, err
	}
	if len(q.Quads) == 0 || len(q.Quads[0]) < 8 {
		return Box{}, fmt.Errorf("element %s is not visible: it has no box on the page", ref)
	}
	p := q.Quads[0]
	minX, minY, maxX, maxY := p[0], p[1], p[0], p[1]
	for i := 0; i+1 < len(p); i += 2 {
		minX, maxX = min(minX, p[i]), max(maxX, p[i])
		minY, maxY = min(minY, p[i+1]), max(maxY, p[i+1])
	}
	return Box{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}, nil
}

// Target is where an action points: an element ref, or a point in CSS pixels of the viewport.
type Target struct {
	Ref  string
	X, Y float64
	HasX bool
}

// point resolves a target to a point in the viewport, scrolling an element into view.
func (t *Tab) point(ctx context.Context, tg Target) (float64, float64, error) {
	if tg.Ref != "" {
		b, err := t.box(ctx, tg.Ref, true)
		if err != nil {
			return 0, 0, err
		}
		x, y := b.center()
		return x, y, nil
	}
	if !tg.HasX {
		return 0, 0, errors.New("say where: a ref from read, or x and y")
	}
	v := t.Info()
	if tg.X < 0 || tg.Y < 0 || tg.X >= float64(v.Width) || tg.Y >= float64(v.Height) {
		return 0, 0, fmt.Errorf("(%.0f, %.0f) is outside the %d×%d viewport", tg.X, tg.Y, v.Width, v.Height)
	}
	return tg.X, tg.Y, nil
}

// mouse sends mouse events at (x, y).
func (t *Tab) mouse(ctx context.Context, x, y float64, kinds ...string) error {
	for _, k := range kinds {
		p := map[string]any{"type": k, "x": x, "y": y}
		if k != "mouseMoved" {
			p["button"], p["clickCount"] = "left", 1
		}
		if err := t.call(ctx, "Input.dispatchMouseEvent", p, nil); err != nil {
			return err
		}
	}
	return nil
}

// Click clicks the target and waits for a page it opens.
func (t *Tab) Click(ctx context.Context, agent string, tg Target) (Page, error) {
	t.begin(agent, "click "+tg.label())
	defer t.end()
	x, y, err := t.point(ctx, tg)
	if err != nil {
		return Page{}, err
	}
	before := t.mark()
	if err := t.mouse(ctx, x, y, "mouseMoved", "mousePressed", "mouseReleased"); err != nil {
		return Page{}, err
	}
	return t.settle(ctx, before, 400*time.Millisecond), nil
}

// Hover moves the mouse over the target.
func (t *Tab) Hover(ctx context.Context, agent string, tg Target) (Page, error) {
	t.begin(agent, "hover "+tg.label())
	defer t.end()
	x, y, err := t.point(ctx, tg)
	if err != nil {
		return Page{}, err
	}
	if err := t.mouse(ctx, x, y, "mouseMoved"); err != nil {
		return Page{}, err
	}
	time.Sleep(150 * time.Millisecond) // let a hover effect start
	return t.describe(ctx), nil
}

// Scroll scrolls an element into view, or the page (or the element under x, y) by dy pixels.
func (t *Tab) Scroll(ctx context.Context, agent string, tg Target, dy float64) (Page, error) {
	t.begin(agent, "scroll")
	defer t.end()
	if tg.Ref != "" {
		if _, err := t.box(ctx, tg.Ref, true); err != nil {
			return Page{}, err
		}
		return t.describe(ctx), nil
	}
	v := t.Info()
	x, y := float64(v.Width)/2, float64(v.Height)/2
	if tg.HasX {
		x, y = tg.X, tg.Y
	}
	if err := t.call(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": x, "y": y, "deltaX": 0, "deltaY": dy}, nil); err != nil {
		return Page{}, err
	}
	time.Sleep(200 * time.Millisecond) // smooth scrolling
	return t.describe(ctx), nil
}

// label names the target in a tab's last action.
func (tg Target) label() string {
	if tg.Ref != "" {
		return tg.Ref
	}
	return fmt.Sprintf("%.0f,%.0f", tg.X, tg.Y)
}

// Type puts text into the target (an element, or what has the focus when no target is given), replacing what an input field
// holds, and presses Enter after it with submit.
func (t *Tab) Type(ctx context.Context, agent string, tg Target, text string, submit bool) (Page, error) {
	t.begin(agent, "type")
	defer t.end()
	if tg.Ref != "" {
		n, err := nodeOf(tg.Ref)
		if err != nil {
			return Page{}, err
		}
		if err := t.call(ctx, "DOM.focus", map[string]any{"backendNodeId": n}, nil); err != nil {
			return Page{}, fmt.Errorf("element %s cannot take text (it is gone or cannot have the focus): %w", tg.Ref, err)
		}
		set := `function(v){ if (this.tagName === 'SELECT') { const o = [...this.options].find(o => o.value === v || o.text.trim() === v); if (!o) return 'no option ' + JSON.stringify(v); this.value = o.value; this.dispatchEvent(new Event('input', {bubbles: true})); this.dispatchEvent(new Event('change', {bubbles: true})); return 'selected'; }
			if ('value' in this && this.tagName !== 'BUTTON') { this.select && this.select(); this.value = ''; this.dispatchEvent(new Event('input', {bubbles: true})); } return ''; }`
		res, err := t.callOn(ctx, n, set, text)
		if err != nil {
			return Page{}, err
		}
		if strings.HasPrefix(res, "no option") {
			return Page{}, fmt.Errorf("element %s is a list without the option %s", tg.Ref, strings.TrimPrefix(res, "no option "))
		}
		if res == "selected" {
			return t.describe(ctx), nil
		}
	} else if tg.HasX {
		x, y, err := t.point(ctx, tg)
		if err != nil {
			return Page{}, err
		}
		if err := t.mouse(ctx, x, y, "mouseMoved", "mousePressed", "mouseReleased"); err != nil {
			return Page{}, err
		}
	}
	if err := t.call(ctx, "Input.insertText", map[string]any{"text": text}, nil); err != nil {
		return Page{}, err
	}
	if !submit {
		return t.describe(ctx), nil
	}
	before := t.mark()
	if err := t.key(ctx, "Enter"); err != nil {
		return Page{}, err
	}
	return t.settle(ctx, before, 500*time.Millisecond), nil
}

// Press presses a key or a combination ("Enter", "Control+a").
func (t *Tab) Press(ctx context.Context, agent, keys string) (Page, error) {
	t.begin(agent, "press "+clip(keys, 40))
	defer t.end()
	before := t.mark()
	if err := t.key(ctx, keys); err != nil {
		return Page{}, err
	}
	return t.settle(ctx, before, 400*time.Millisecond), nil
}

// callOn runs a function on the element backend node n with one argument, in the page, and returns its string result.
func (t *Tab) callOn(ctx context.Context, n int64, fn string, arg any) (string, error) {
	var obj struct {
		Object struct {
			ObjectID string `json:"objectId"`
		} `json:"object"`
	}
	if err := t.call(ctx, "DOM.resolveNode", map[string]any{"backendNodeId": n}, &obj); err != nil {
		return "", fmt.Errorf("element e%d is gone (the page changed): read the page again", n)
	}
	defer func() {
		_ = t.call(context.Background(), "Runtime.releaseObject", map[string]any{"objectId": obj.Object.ObjectID}, nil)
	}()
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	args := []map[string]any{}
	if arg != nil {
		args = append(args, map[string]any{"value": arg})
	}
	if err := t.call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": obj.Object.ObjectID, "functionDeclaration": fn,
		"arguments": args, "returnByValue": true}, &r); err != nil {
		return "", err
	}
	if r.Exception != nil {
		return "", errors.New(r.Exception.Text)
	}
	var s string
	if json.Unmarshal(r.Result.Value, &s) != nil {
		return string(r.Result.Value), nil
	}
	return s, nil
}

// eval evaluates an expression in the page and decodes its value into out. A page that does not answer in time has its
// script stopped, so that a loop in it does not hold the tab.
func (t *Tab) eval(ctx context.Context, expr string, out any) error {
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	ectx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := t.call(ectx, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true, "timeout": 8000}, &r)
	if err != nil {
		if ectx.Err() != nil {
			tctx, c2 := context.WithTimeout(context.Background(), 2*time.Second)
			_ = t.call(tctx, "Runtime.terminateExecution", nil, nil)
			c2()
			return errors.New("the page did not answer in 10 seconds (a script may be stuck): close the tab or reload it")
		}
		return err
	}
	if r.Exception != nil {
		return errors.New(r.Exception.Text)
	}
	if out != nil && len(r.Result.Value) > 0 {
		return json.Unmarshal(r.Result.Value, out)
	}
	return nil
}

// Text returns the page's visible text (document.body.innerText), at most limit bytes, and whether it was cut.
func (t *Tab) Text(ctx context.Context, agent string, limit int) (string, bool, error) {
	t.begin(agent, "read text")
	defer t.end()
	var s string
	if err := t.eval(ctx, "document.body ? document.body.innerText : ''", &s); err != nil {
		return "", false, err
	}
	if len(s) > limit {
		return clip(s, limit), true, nil
	}
	return s, false, nil
}

// Wait waits for text to appear on the page, or the element ref to be visible, or simply for d when neither is given.
func (t *Tab) Wait(ctx context.Context, agent, text, ref string, d time.Duration) (Page, bool, error) {
	t.begin(agent, "wait")
	defer t.end()
	deadline := time.Now().Add(d)
	for {
		found := false
		switch {
		case text != "":
			q, _ := json.Marshal(text)
			_ = t.eval(ctx, "!!document.body && document.body.innerText.includes("+string(q)+")", &found)
		case ref != "":
			_, err := t.box(ctx, ref, false)
			found = err == nil
		}
		if found {
			return t.describe(ctx), true, nil
		}
		if time.Now().After(deadline) {
			return t.describe(ctx), text == "" && ref == "", nil
		}
		select {
		case <-ctx.Done():
			return Page{}, false, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}
