// Package browser runs the session's web browser: one headless Chrome or Chromium per session, started on first use with a
// fresh temporary profile and closed with the session, driven over the DevTools protocol (a websocket, golang.org/x/net/
// websocket). Every agent works in tabs of its own; the person watches the same tabs and points at them (docs/BROWSER.md).
//
// The browser is bounded: its start, every protocol call, page loads and the size of what it returns are limited in time
// or bytes, its memory is watched (on Linux), a page that hangs its renderer leaves the calls unanswered rather than the
// agent waiting, downloads are refused, and every request a page makes passes a gate (gate.go): a top-level navigation is
// asked about as the agent's network access, and a page from the internet may not reach this machine or the local network.
// Project files are served from a loopback file server confined to the project (files.go), never as file:// URLs.
package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MaxTabs is the most tabs a session's browser keeps open.
const MaxTabs = 12

// defaultMemoryMB is the memory, in MiB, the browser and its pages may hold before the watchdog closes it.
const defaultMemoryMB = 3072

// Config configures a Manager. The zero value finds the browser in the usual places and watches its memory.
type Config struct {
	// Path names the browser program (tools.browser_path); SLEIPNIR_BROWSER comes before it.
	Path string
	// Offline refuses every request over the network: the session's commands run in a sandbox with the network off, and the
	// browser keeps to the project's own files.
	Offline bool
	// MemoryMB is the memory the browser may hold before it is closed (default 3072); negative turns the watchdog off.
	MemoryMB int
	// Notice tells the person something about the browser (it started, it was closed for its memory).
	Notice func(text string)
	// Start replaces starting a browser program (tests): it returns the websocket address of a running browser, the Origin to
	// send, and the function that stops it.
	Start func(ctx context.Context) (ws, origin string, stop func(), err error)
}

// Manager is a session's browser. Its methods are safe for concurrent use; a tab's actions run one at a time.
type Manager struct {
	cfg Config

	startMu sync.Mutex // one start at a time

	mu       sync.Mutex
	conn     *Conn
	proc     *process
	stop     func()
	bin      string
	tabs     map[string]*Tab // by id
	sessions map[string]sessRef
	current  map[string]string // agent -> the tab it acts in
	focus    string            // the tab acted in last
	n        int
	files    *fileServer
	shot     Shot
	note     string // why the browser stopped, said once to the next caller
	closed   bool
}

// sessRef is a protocol session of the browser: a tab's own, or one of a frame or worker inside it.
type sessRef struct {
	tab  *Tab
	main bool
}

// Shot is a picture of a page: its bytes, its media type, and where and when it was taken.
type Shot struct {
	Data  []byte
	Type  string
	Tab   string
	Agent string
	URL   string
	At    time.Time
}

// New returns a Manager that starts nothing until a tab is asked for.
func New(cfg Config) *Manager {
	if cfg.MemoryMB == 0 {
		cfg.MemoryMB = defaultMemoryMB
	}
	return &Manager{cfg: cfg, tabs: map[string]*Tab{}, sessions: map[string]sessRef{}, current: map[string]string{}}
}

// Offline reports whether the browser keeps to the project's files.
func (m *Manager) Offline() bool { return m.cfg.Offline }

// ensure starts the browser if it is not running and returns its connection.
func (m *Manager) ensure(ctx context.Context) (*Conn, error) {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errClosed
	}
	if c := m.conn; c != nil {
		m.mu.Unlock()
		return c, nil
	}
	m.mu.Unlock()

	var ws, origin, bin string
	var stop func()
	var proc *process
	var noSandbox bool
	if m.cfg.Start != nil {
		var err error
		if ws, origin, stop, err = m.cfg.Start(ctx); err != nil {
			return nil, err
		}
		bin = "browser"
	} else {
		var err error
		if bin, err = Find(m.cfg.Path); err != nil {
			return nil, err
		}
		if proc, noSandbox, err = launch(ctx, bin); err != nil {
			return nil, err
		}
		ws, origin, stop = proc.ws, proc.origin, proc.stop
	}
	// A browser's first start on a machine (or under a new home directory) builds its font cache before it answers: the
	// protocol gets as long as the start itself.
	dctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	conn, err := Dial(dctx, ws, origin, m.onEvent)
	if err == nil {
		err = conn.Call(dctx, "", "Browser.setDownloadBehavior", map[string]any{"behavior": "deny", "eventsEnabled": true}, nil)
		if err == nil {
			err = conn.Call(dctx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil)
		}
	}
	if err != nil {
		if conn != nil {
			conn.Close()
		}
		stop()
		return nil, fmt.Errorf("the browser %s started but its protocol did not answer: %w", bin, err)
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		conn.Close()
		stop()
		return nil, errClosed
	}
	m.conn, m.proc, m.stop, m.bin = conn, proc, stop, bin
	m.mu.Unlock()
	go m.watch(conn, proc)
	msg := "the browser started (" + filepath.Base(bin) + ", headless, a fresh profile); it closes with the session"
	if noSandbox {
		msg += "; it runs without Chrome's own sandbox, which this system does not allow"
	}
	m.say(msg)
	return conn, nil
}

// refusedDownload logs a download the browser refused in the console of the tab whose page started it, as a refusal, so
// that an open that ends in a download says why it did not open and a clicked link leaves a line.
func (m *Manager) refusedDownload(params json.RawMessage) {
	var p struct {
		FrameID  string `json:"frameId"`
		URL      string `json:"url"`
		Filename string `json:"suggestedFilename"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	m.mu.Lock()
	var t *Tab
	for _, x := range m.tabs {
		if x.target == p.FrameID {
			t = x
		}
	}
	m.mu.Unlock()
	if t != nil {
		t.log(entry{Kind: "blocked", Level: "error", Text: fmt.Sprintf("refused the download of %s (%s): the browser downloads nothing", clip(p.URL, 300), clip(p.Filename, 100))})
	}
}

// say passes a notice on, when there is a listener.
func (m *Manager) say(text string) {
	if m.cfg.Notice != nil {
		m.cfg.Notice(text)
	}
}

// watch resets the manager when the connection ends (the browser crashed or was closed), and closes the browser when its
// memory passes the limit.
func (m *Manager) watch(conn *Conn, proc *process) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-conn.Done():
			m.reset(conn, "the browser stopped")
			return
		case <-tick.C:
			if proc == nil || m.cfg.MemoryMB < 0 {
				continue
			}
			if rss, ok := groupRSS(proc.cmd.Process.Pid); ok && rss > int64(m.cfg.MemoryMB)<<20 {
				why := fmt.Sprintf("the browser was closed: its pages held %d MB, more than the %d MB it may", rss>>20, m.cfg.MemoryMB)
				m.say(why)
				m.reset(conn, why)
				return
			}
		}
	}
}

// reset forgets a browser that is gone, stopping its process; the next action starts a new one.
func (m *Manager) reset(conn *Conn, why string) {
	m.mu.Lock()
	if m.conn != conn {
		m.mu.Unlock()
		return
	}
	stop := m.stop
	m.conn, m.proc, m.stop = nil, nil, nil
	m.tabs, m.sessions, m.current, m.focus = map[string]*Tab{}, map[string]sessRef{}, map[string]string{}, ""
	if !m.closed {
		m.note = why + "; its tabs are gone, and the next action starts it again"
	}
	m.mu.Unlock()
	conn.Close()
	if stop != nil {
		stop()
	}
}

// Close stops the browser and the file server for good and removes the browser's profile.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	conn, stop, files := m.conn, m.stop, m.files
	m.conn, m.proc, m.stop, m.files = nil, nil, nil, nil
	m.tabs, m.sessions, m.current = map[string]*Tab{}, map[string]sessRef{}, map[string]string{}
	m.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
	if stop != nil {
		stop()
	}
	if files != nil {
		files.close()
	}
}

// TakeNote returns, once, why the browser stopped since the last action.
func (m *Manager) TakeNote() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.note
	m.note = ""
	return n
}

// Tab returns the tab agent acts in: the tab named id (any tab of the session), else the agent's own. With create, an agent
// that has no tab gets a new one. A browser that is not running is started only when a tab is made.
func (m *Manager) Tab(ctx context.Context, agent, id string, create bool) (*Tab, error) {
	m.mu.Lock()
	if id != "" {
		t := m.tabs[id]
		m.mu.Unlock()
		if t == nil {
			return nil, fmt.Errorf("there is no tab %s (tabs lists them)", id)
		}
		return t, nil
	}
	t := m.tabs[m.current[agent]]
	m.mu.Unlock()
	if t != nil || !create {
		if t == nil {
			return nil, errors.New("no page is open: open a URL first")
		}
		return t, nil
	}
	return m.NewTab(ctx, agent)
}

// NewTab opens a new tab for agent and makes it the agent's current one.
func (m *Manager) NewTab(ctx context.Context, agent string) (*Tab, error) {
	conn, err := m.ensure(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	n := len(m.tabs)
	m.mu.Unlock()
	if n >= MaxTabs {
		return nil, fmt.Errorf("the browser has %d tabs open, the most it keeps: close one first (close, or tabs to list them)", n)
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := conn.Call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &created); err != nil {
		return nil, err
	}
	t, err := m.attach(ctx, conn, created.TargetID, agent)
	if err != nil {
		_ = conn.Call(ctx, "", "Target.closeTarget", map[string]any{"targetId": created.TargetID}, nil)
		return nil, err
	}
	return t, nil
}

// attach attaches to a new page target and registers it as the current tab of agent.
func (m *Manager) attach(ctx context.Context, conn *Conn, target, agent string) (*Tab, error) {
	var att struct {
		SessionID string `json:"sessionId"`
	}
	if err := conn.Call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": target, "flatten": true}, &att); err != nil {
		return nil, err
	}
	return m.adopt(ctx, conn, target, att.SessionID, agent, false, nil)
}

// adopt registers an attached page as a tab of agent and prepares it. waiting says the target is paused until it is told to
// run; opener, when set, is the tab that opened it, whose gate it shares; otherwise it becomes the agent's current tab.
func (m *Manager) adopt(ctx context.Context, conn *Conn, target, session, agent string, waiting bool, opener *Tab) (*Tab, error) {
	m.mu.Lock()
	m.n++
	t := newTab(m, conn, "t"+strconv.Itoa(m.n), target, session, agent)
	if opener != nil {
		t.ask = opener.gateFunc()
	} else {
		m.current[agent] = t.id
		m.focus = t.id
	}
	m.tabs[t.id] = t
	m.sessions[session] = sessRef{tab: t, main: true}
	m.mu.Unlock()
	if err := t.setup(ctx, waiting); err != nil {
		m.forget(t)
		return nil, err
	}
	return t, nil
}

// forget removes a tab from the manager's tables.
func (m *Manager) forget(t *Tab) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tabs, t.id)
	for s, r := range m.sessions {
		if r.tab == t {
			delete(m.sessions, s)
		}
	}
	for a, id := range m.current {
		if id == t.id {
			delete(m.current, a)
		}
	}
	if m.focus == t.id {
		m.focus = ""
	}
}

// Use makes the tab the agent's current one and the one the person sees.
func (m *Manager) Use(agent string, t *Tab) {
	m.mu.Lock()
	if m.tabs[t.id] == t {
		m.current[agent] = t.id
		m.focus = t.id
	}
	m.mu.Unlock()
}

// CloseTab closes a tab of the session.
func (m *Manager) CloseTab(ctx context.Context, id string) error {
	m.mu.Lock()
	t, conn := m.tabs[id], m.conn
	m.mu.Unlock()
	if t == nil {
		return fmt.Errorf("there is no tab %s", id)
	}
	m.forget(t)
	if conn == nil {
		return nil
	}
	return conn.Call(ctx, "", "Target.closeTarget", map[string]any{"targetId": t.target}, nil)
}

// TabInfo describes a tab for the interfaces and the tabs action.
type TabInfo struct {
	ID      string    `json:"id"`
	URL     string    `json:"url"`
	Title   string    `json:"title,omitempty"`
	Owner   string    `json:"owner"`
	Agent   string    `json:"agent"`
	Action  string    `json:"action,omitempty"`
	ActedAt time.Time `json:"acted_at,omitempty"`
	Width   int       `json:"width"`
	Height  int       `json:"height"`
	Mobile  bool      `json:"mobile,omitempty"`
}

// State is the browser as the interfaces show it.
type State struct {
	Running bool      `json:"running"`
	Program string    `json:"program,omitempty"`
	Offline bool      `json:"offline,omitempty"`
	Focus   string    `json:"focus,omitempty"`
	Tabs    []TabInfo `json:"tabs"`
	ShotAt  time.Time `json:"shot_at,omitempty"`
	ShotTab string    `json:"shot_tab,omitempty"`
}

// State reports the browser: whether it runs, its tabs in the order they opened, and the tab acted in last.
func (m *Manager) State() State {
	m.mu.Lock()
	st := State{Running: m.conn != nil, Offline: m.cfg.Offline, Focus: m.focus, ShotAt: m.shot.At, ShotTab: m.shot.Tab}
	if m.conn != nil {
		st.Program = filepath.Base(m.bin)
	}
	tabs := make([]*Tab, 0, len(m.tabs))
	for _, t := range m.tabs {
		tabs = append(tabs, t)
	}
	m.mu.Unlock()
	sort.Slice(tabs, func(i, j int) bool { return tabNum(tabs[i].id) < tabNum(tabs[j].id) })
	st.Tabs = []TabInfo{}
	for _, t := range tabs {
		st.Tabs = append(st.Tabs, t.Info())
	}
	return st
}

// tabNum is the number of a tab id ("t12" is 12).
func tabNum(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "t"))
	return n
}

// LastShot is the newest screenshot an agent took, with where it was taken.
func (m *Manager) LastShot() Shot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.shot
}

// keepShot records an agent's screenshot as the newest.
func (m *Manager) keepShot(s Shot) {
	m.mu.Lock()
	m.shot = s
	m.mu.Unlock()
}

// Watch returns a fresh picture of a tab (the one acted in last when id is ""), as a JPEG, for the person's live view. It
// waits for no action of the tab, and at most five seconds.
func (m *Manager) Watch(ctx context.Context, id string) (Shot, error) {
	m.mu.Lock()
	if id == "" {
		id = m.focus
	}
	t := m.tabs[id]
	m.mu.Unlock()
	if t == nil {
		return Shot{}, errors.New("no page is open")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	data, err := t.capture(ctx, map[string]any{"format": "jpeg", "quality": 70})
	if err != nil {
		return Shot{}, err
	}
	info := t.Info()
	return Shot{Data: data, Type: "image/jpeg", Tab: t.id, Agent: info.Agent, URL: info.URL, At: time.Now()}, nil
}

// onEvent routes a protocol event to the tab whose session it came from, and handles the browser's own.
func (m *Manager) onEvent(ev Event) {
	if ev.Method == "Browser.downloadWillBegin" {
		m.refusedDownload(ev.Params)
		return
	}
	if ev.Method == "Target.targetInfoChanged" || ev.Method == "Target.targetDestroyed" || ev.Method == "Target.targetCrashed" {
		var p struct {
			TargetID   string `json:"targetId"`
			TargetInfo struct {
				TargetID string `json:"targetId"`
				URL      string `json:"url"`
				Title    string `json:"title"`
			} `json:"targetInfo"`
		}
		_ = json.Unmarshal(ev.Params, &p)
		id := p.TargetID
		if id == "" {
			id = p.TargetInfo.TargetID
		}
		m.mu.Lock()
		var t *Tab
		for _, x := range m.tabs {
			if x.target == id {
				t = x
			}
		}
		m.mu.Unlock()
		switch {
		case t == nil:
		case ev.Method == "Target.targetInfoChanged":
			t.setInfo(p.TargetInfo.URL, p.TargetInfo.Title)
		case ev.Method == "Target.targetCrashed":
			t.log(entry{Kind: "error", Text: "the page crashed (its renderer ended); open it again"})
		default:
			m.forget(t)
		}
		return
	}
	if ev.Session == "" {
		return
	}
	m.mu.Lock()
	ref, ok := m.sessions[ev.Session]
	conn := m.conn
	m.mu.Unlock()
	if !ok {
		return
	}
	if ev.Method == "Target.attachedToTarget" {
		var p struct {
			SessionID  string `json:"sessionId"`
			TargetInfo struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
				URL      string `json:"url"`
			} `json:"targetInfo"`
			Waiting bool `json:"waitingForDebugger"`
		}
		if json.Unmarshal(ev.Params, &p) != nil || conn == nil {
			return
		}
		if p.TargetInfo.Type == "page" {
			// a page the tab opened (window.open, a link with a target): a tab of the same agent, gated like the others
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
				defer cancel()
				nt, err := m.adopt(ctx, conn, p.TargetInfo.TargetID, p.SessionID, ref.tab.owner, p.Waiting, ref.tab)
				if err == nil {
					ref.tab.log(entry{Kind: "tab", Text: "the page opened a new tab " + nt.id + ": " + clip(p.TargetInfo.URL, 200)})
				}
			}()
			return
		}
		m.mu.Lock()
		m.sessions[p.SessionID] = sessRef{tab: ref.tab}
		m.mu.Unlock()
		go ref.tab.setupChild(p.SessionID, p.Waiting)
		return
	}
	ref.tab.event(ev, ref.main)
}

// Person is the name the person's own actions in the browser go under.
const Person = "you"

// PersonOpen opens an http(s) URL for the person: in tab id, else the tab acted in last, else a new tab of the person's. The
// person needs no permission; the browser's other limits hold (no metadata service, nothing over the network while offline).
func (m *Manager) PersonOpen(ctx context.Context, id, rawURL string) (TabInfo, error) {
	u := strings.TrimSpace(rawURL)
	if !strings.Contains(u, "://") {
		u = "http://" + u
	}
	if originOf(u) == "" {
		return TabInfo{}, errors.New("the address is not an http or https URL")
	}
	if m.cfg.Offline {
		return TabInfo{}, errors.New("the network is off for this session (its sandbox has no network)")
	}
	m.mu.Lock()
	if id == "" {
		id = m.focus
	}
	t := m.tabs[id]
	m.mu.Unlock()
	var err error
	if t == nil {
		if t, err = m.NewTab(ctx, Person); err != nil {
			return TabInfo{}, err
		}
	}
	if _, err := t.Navigate(ctx, Person, u); err != nil {
		return t.Info(), err
	}
	return t.Info(), nil
}

// PersonHistory goes back (-1), forward (1) or reloads (0) tab id (the tab acted in last when "") for the person.
func (m *Manager) PersonHistory(ctx context.Context, id string, delta int) (TabInfo, error) {
	m.mu.Lock()
	if id == "" {
		id = m.focus
	}
	t := m.tabs[id]
	m.mu.Unlock()
	if t == nil {
		return TabInfo{}, errors.New("no page is open in the browser")
	}
	_, err := t.History(ctx, Person, delta)
	return t.Info(), err
}

// Focus makes tab id the one the person sees.
func (m *Manager) Focus(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tabs[id] == nil {
		return fmt.Errorf("there is no tab %s", id)
	}
	m.focus = id
	return nil
}
