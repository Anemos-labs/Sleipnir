// Package plugweb runs the web parts of plugins in `sleipnir web`: a plugin's script and style sheet (plugin.json's "web", plugin API
// 2) shown in a slot of the page (a panel of the side panel, a band over the conversation, an avatar in its corner), in a sandboxed
// frame that sees the session's events and nothing else.
//
// The service keeps the parts the page shows: those of the installed plugins that are on in a live session (Options.Sources), and
// those an agent loaded from a directory while it writes the plugin (Load, the sleipnir tool's ui action). It looks at their files
// every Interval and, when one changed, pushes the part again on the page's stream ("plugweb" frames), so that every open page swaps
// it in place: no reload of the page, no restart of a session.
//
// # The frame
//
// GET /api/plugweb/frame is the frame's document: a driver (frame.js) and nothing else, served with a policy that makes it a sandboxed
// document of an opaque origin (scripts run, nothing loads, nothing connects, no form, no navigation of the page), framed by this
// server's page only. The page sends it the part's code and the session's events with postMessage; the frame answers with its height,
// what it logged, its errors and, when asked, what it drew. It cannot read the page, its cookie, the API or anything outside its own
// document.
//
// # Looking at a part
//
// An agent that builds a part checks it with Inspect: the service asks every open page (an "inspect" frame) for the part's frame state,
// waits for the first answer (POST /api/plugweb/report), and says what the frame drew (its text and markup), its size, the state the
// part reported, and the console lines and errors of the part's current version, which the pages report as they happen.
package plugweb

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/plugin"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

//go:embed frame.js
var driver string

// FrameType is the type of the stream frames the service publishes.
const FrameType = "plugweb"

// framePolicy is the frame's policy. A part's scripts are inline and not known in advance, so the frame allows inline scripts;
// everything else is closed: it loads nothing from any address (only data: and blob: pictures and sounds it makes), connects nowhere,
// submits no form, is framed by this origin only, and is sandboxed with scripts allowed and no origin, so it cannot read the page, its
// cookie or the API, open a window or navigate the page.
const framePolicy = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; " +
	"frame-ancestors 'self'; form-action 'none'; base-uri 'none'; sandbox allow-scripts"

// frameHTML is the frame's document: an empty page and its driver.
var frameHTML = []byte("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width\"><title>plugin</title></head><body><script>" +
	driver + "</script></body></html>")

// Source is a plugin whose web part the page shows: its id and directory. Dev marks one an agent loaded from a directory (Load).
type Source struct {
	ID, Dir string
	Dev     bool
}

// Part is a web part as the page receives it. Version names the content (the files and the declaration): a part whose version
// changed is swapped. Error, when set, says why the part cannot run (its manifest or a file could not be read); the page shows it in
// the slot instead.
type Part struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Slot    string `json:"slot"`
	Height  int    `json:"height,omitempty"`
	Dev     bool   `json:"dev,omitempty"`
	Version string `json:"version"`
	Script  string `json:"script,omitempty"`
	Style   string `json:"style,omitempty"`
	Error   string `json:"error,omitempty"`

	files []string // the declared script and style sheet, relative to the plugin directory, watched by name
}

// Op is the data of a "plugweb" frame: put (a part to show, new or changed), remove (a part that is gone, by ID) or inspect (a request
// for the frame state of the part ID, answered with Req).
type Op struct {
	Op   string `json:"op"`
	Part *Part  `json:"part,omitempty"`
	ID   string `json:"id,omitempty"`
	Req  string `json:"req,omitempty"`
}

// Log is a console line or an error of a part's frame. Level is log, info, warn, error (console.error) or uncaught (an error nothing
// caught, or a rejection nothing handled).
type Log struct {
	Level   string `json:"level"`
	Text    string `json:"text"`
	Version string `json:"version,omitempty"`
	At      int64  `json:"at,omitempty"`
}

// Snapshot is what a page says of a part's frame: whether it is mounted and seen, its size, what it drew and the state it reported.
type Snapshot struct {
	Mounted bool            `json:"mounted"`
	Visible bool            `json:"visible"`
	W       int             `json:"w"`
	H       int             `json:"h"`
	Text    string          `json:"text,omitempty"`
	HTML    string          `json:"html,omitempty"`
	State   json.RawMessage `json:"state,omitempty"`
	Hidden  bool            `json:"hidden,omitempty"`
	Session string          `json:"session,omitempty"`
	// Version is the version of the part the answering frame runs (set from the report).
	Version string `json:"-"`
}

// Report is the body of POST /api/plugweb/report: lines of a part's frame, and the answer to an inspect request (Req, Snap).
type Report struct {
	ID      string    `json:"id"`
	Version string    `json:"version"`
	Logs    []Log     `json:"logs,omitempty"`
	Req     string    `json:"req,omitempty"`
	Snap    *Snapshot `json:"snap,omitempty"`
}

// Options configure the service.
type Options struct {
	// Sources lists the installed plugins whose web parts the page shows (those that are on in a live session); nil: none.
	Sources func() []Source
	// Publish sends a frame to every open page.
	Publish func(wire.Frame)
	// Interval is how often the files are looked at (default 400 ms).
	Interval time.Duration
	// Now is the clock (tests).
	Now func() time.Time
}

// Bounds of what the service keeps of the pages' reports.
const (
	maxLogs      = 200
	maxLogText   = 2000
	maxSnapText  = 8000
	maxSnapHTML  = 16000
	maxSnapState = 8000
	reportBody   = 256 << 10
)

// entry is a part the service shows, with the signature of its files when they were read.
type entry struct {
	src     Source
	sig     string
	part    Part
	loaded  time.Time
	logs    []Log
	last    *Snapshot
	lastAt  time.Time
	removed bool
}

// Service is the web parts of one server.
type Service struct {
	o Options

	mu      sync.Mutex
	parts   map[string]*entry
	dev     map[string]Source
	waiters map[string]chan Snapshot
	stop    context.CancelFunc
	done    chan struct{}
	scanMu  sync.Mutex
}

// New makes the service; Start begins looking at the files.
func New(o Options) *Service {
	if o.Interval <= 0 {
		o.Interval = 400 * time.Millisecond
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Publish == nil {
		o.Publish = func(wire.Frame) {}
	}
	return &Service{o: o, parts: map[string]*entry{}, dev: map[string]Source{}, waiters: map[string]chan Snapshot{}}
}

// Register adds the service's routes to srv: the frame, the list of parts and the pages' reports.
func (s *Service) Register(srv *web.Server) {
	srv.HandleFunc("GET /api/plugweb/frame", handleFrame, web.RouteOpts{})
	srv.HandleFunc("GET /api/plugweb", func(w http.ResponseWriter, r *http.Request) {
		_ = web.WriteJSON(w, http.StatusOK, map[string]any{"parts": s.Parts()})
	}, web.RouteOpts{})
	srv.HandleFunc("POST /api/plugweb/report", func(w http.ResponseWriter, r *http.Request) {
		var rep Report
		if !web.DecodeJSON(w, r, &rep) {
			return
		}
		kept := s.Report(rep)
		_ = web.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "kept": kept})
	}, web.RouteOpts{MaxBody: reportBody})
}

// handleFrame serves the frame's document.
func handleFrame(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", framePolicy)
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	_, _ = w.Write(frameHTML)
}

// Start looks at the files every Interval until ctx ends or Stop is called.
func (s *Service) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.mu.Lock()
	s.stop, s.done = cancel, done
	s.mu.Unlock()
	go func() {
		defer close(done)
		t := time.NewTicker(s.o.Interval)
		defer t.Stop()
		for {
			s.Scan()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// Stop ends the looking Start began and waits for it.
func (s *Service) Stop() {
	s.mu.Lock()
	stop, done := s.stop, s.done
	s.mu.Unlock()
	if stop != nil {
		stop()
		<-done
	}
}

// Parts lists the parts the page shows, by id.
func (s *Service) Parts() []Part {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Part, 0, len(s.parts))
	for _, e := range s.parts {
		out = append(out, e.part)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// sources is every source to show: the dev loads first (an agent's copy wins over the installed plugin of the same id), then the
// installed ones.
func (s *Service) sources() []Source {
	s.mu.Lock()
	out := make([]Source, 0, len(s.dev))
	for _, d := range s.dev {
		out = append(out, d)
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	seen := map[string]bool{}
	for _, d := range out {
		seen[d.ID] = true
	}
	if s.o.Sources != nil {
		for _, src := range s.o.Sources() {
			if src.ID == "" || seen[src.ID] {
				continue
			}
			seen[src.ID] = true
			out = append(out, src)
		}
	}
	return out
}

// Scan looks at every source's files once and pushes what changed: a part that is new or whose files changed is put, a part whose
// source is gone is removed. It reports how many frames it published.
func (s *Service) Scan() int {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	srcs := s.sources()
	want := map[string]bool{}
	var frames []wire.Frame
	for _, src := range srcs {
		want[src.ID] = true
		s.mu.Lock()
		e := s.parts[src.ID]
		var files []string
		if e != nil {
			files = e.part.files
		}
		s.mu.Unlock()
		sig := signature(src.Dir, files...)
		s.mu.Lock()
		same := e != nil && e.sig == sig && e.src == src
		s.mu.Unlock()
		if same {
			continue
		}
		p, ok := read(src)
		if !ok {
			// an installed plugin without a web part is not shown; it may gain one later
			s.mu.Lock()
			if old := s.parts[src.ID]; old != nil {
				delete(s.parts, src.ID)
				frames = append(frames, removeFrame(src.ID))
			}
			s.mu.Unlock()
			continue
		}
		s.mu.Lock()
		if e != nil && e.part.Version == p.Version && e.src == src {
			e.sig = sig            // a touch, not a change
			e.part.files = p.files // the content is the same, but the manifest may name it from another path now
			s.mu.Unlock()
			continue
		}
		ne := &entry{src: src, sig: sig, part: p, loaded: s.o.Now()}
		s.parts[src.ID] = ne
		s.mu.Unlock()
		frames = append(frames, wire.Frame{Type: FrameType, Data: Op{Op: "put", Part: &p}, Critical: true})
	}
	s.mu.Lock()
	for id := range s.parts {
		if !want[id] {
			delete(s.parts, id)
			frames = append(frames, removeFrame(id))
		}
	}
	s.mu.Unlock()
	for _, f := range frames {
		s.o.Publish(f)
	}
	return len(frames)
}

// removeFrame is the frame that takes the part id off every page.
func removeFrame(id string) wire.Frame {
	return wire.Frame{Type: FrameType, Data: Op{Op: "remove", ID: id}, Critical: true}
}

// signature names the state of a plugin directory's files that a part is made of: the manifest and the web directory's files, by
// size and time of change. It changes when any of them does; it is cheap enough to compute on every look. files are the part's declared
// script and style sheet, relative to dir: they are looked at first, so that a web directory too full to walk whole still tracks them.
func signature(dir string, files ...string) string {
	var b strings.Builder
	stat := func(p string) {
		fi, err := os.Stat(p)
		if err != nil {
			b.WriteString(p + ":-;")
			return
		}
		fmt.Fprintf(&b, "%s:%d:%d;", p, fi.Size(), fi.ModTime().UnixNano())
	}
	stat(filepath.Join(dir, plugin.ManifestFile))
	stat(filepath.Join(dir, ".claude-plugin", plugin.ManifestFile))
	for _, f := range files {
		stat(filepath.Join(dir, filepath.FromSlash(f)))
	}
	var walk func(d string, depth int)
	walk = func(d string, depth int) {
		ents, err := os.ReadDir(d)
		if err != nil || depth > 3 {
			return
		}
		for i, e := range ents {
			if i >= 200 {
				break
			}
			p := filepath.Join(d, e.Name())
			if e.IsDir() {
				walk(p, depth+1)
				continue
			}
			stat(p)
		}
	}
	walk(filepath.Join(dir, "web"), 0)
	return b.String()
}

// read loads the part of src. ok is false only for an installed plugin that declares no web part; any other source gives a part, with
// Error set when it cannot run, so that the page shows why and an agent's inspect says so.
func read(src Source) (Part, bool) {
	p := Part{ID: src.ID, Title: src.ID, Slot: plugin.SlotPanel, Dev: src.Dev}
	fail := func(format string, args ...any) (Part, bool) {
		p.Error = fmt.Sprintf(format, args...)
		p.Version = version(p.Error)
		return p, true
	}
	m, err := plugin.LoadDir(src.Dir)
	if err != nil {
		return fail("the plugin does not load: %v", err)
	}
	if m.ID != src.ID {
		return fail("the plugin's id is %q now, not %q: load it again", m.ID, src.ID)
	}
	if m.Web == nil {
		if !src.Dev {
			return p, false
		}
		if m.API < plugin.WebAPIVersion {
			return fail(`the plugin says plugin API %d; "web" is read from API %d on: write "api": %d`, m.API, plugin.WebAPIVersion, plugin.WebAPIVersion)
		}
		return fail(`plugin.json declares no web part ("web": {"script": "web/panel.js", "slot": "panel"})`)
	}
	w := m.Web
	p.Title, p.Slot, p.Height = w.Title, w.Slot, w.Height
	p.files = []string{w.Script}
	if w.Style != "" {
		p.files = append(p.files, w.Style)
	}
	script, err := plugin.WebFile(src.Dir, w.Script)
	if err != nil {
		return fail("the script %s: %v", w.Script, err)
	}
	var style []byte
	if w.Style != "" {
		if style, err = plugin.WebFile(src.Dir, w.Style); err != nil {
			return fail("the style sheet %s: %v", w.Style, err)
		}
	}
	if !utf8.Valid(script) || !utf8.Valid(style) {
		return fail("the script and the style sheet must be UTF-8 text")
	}
	p.Script, p.Style = string(script), string(style)
	p.Version = version(p.Title, p.Slot, fmt.Sprint(p.Height), p.Script, p.Style)
	return p, true
}

// version names a part's content: the first 12 hex digits of the SHA-256 of its parts.
func version(parts ...string) string {
	h := sha256.New()
	for _, x := range parts {
		fmt.Fprintf(h, "%d:%s;", len(x), x)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Load shows the web part of the plugin in dir on every open page and keeps it in step with its files until Unload: the loop of an
// agent that writes a plugin. It returns the part (Error set when it cannot run yet; it is shown, and swapped once the files are
// fixed). An installed plugin of the same id is replaced on the page while the loaded one is there.
func (s *Service) Load(dir string) (Part, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Part{}, err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return Part{}, fmt.Errorf("%s is not a directory", dir)
	}
	m, err := plugin.LoadDir(abs)
	if err != nil {
		return Part{}, fmt.Errorf("the plugin does not load: %w", err)
	}
	s.mu.Lock()
	s.dev[m.ID] = Source{ID: m.ID, Dir: abs, Dev: true}
	s.mu.Unlock()
	s.Scan()
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.parts[m.ID]; e != nil {
		return e.part, nil
	}
	return Part{ID: m.ID}, fmt.Errorf("the part of %s could not be read", m.ID)
}

// Unload takes back a part Load showed; an installed plugin of the same id that is on comes back in its place. It reports whether
// there was one.
func (s *Service) Unload(id string) bool {
	s.mu.Lock()
	_, ok := s.dev[id]
	delete(s.dev, id)
	s.mu.Unlock()
	if ok {
		s.Scan()
	}
	return ok
}

// Report takes a page's report on a part: console lines and errors of its current version are kept (the newest maxLogs), and an
// answer to an inspect request goes to the Inspect that waits for it. It reports how many of the lines it kept: none for a part it
// does not show or a version it no longer serves.
func (s *Service) Report(r Report) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.parts[r.ID]
	if e == nil {
		return 0
	}
	kept := 0
	now := s.o.Now()
	if r.Version == e.part.Version {
		for _, l := range r.Logs {
			l.Text = clip(l.Text, maxLogText)
			switch l.Level {
			case "log", "info", "warn", "error", "uncaught", "debug":
			default:
				l.Level = "log"
			}
			l.Version, l.At = r.Version, now.UnixMilli()
			e.logs = append(e.logs, l)
			kept++
		}
		if n := len(e.logs); n > maxLogs {
			e.logs = append([]Log(nil), e.logs[n-maxLogs:]...)
		}
	}
	if r.Snap != nil {
		snap := *r.Snap
		snap.Version = r.Version
		snap.Text, snap.HTML = clip(snap.Text, maxSnapText), clip(snap.HTML, maxSnapHTML)
		if len(snap.State) > maxSnapState || !json.Valid(snap.State) {
			snap.State = nil
		}
		if r.Version == e.part.Version {
			e.last, e.lastAt = &snap, now
		}
		if ch, ok := s.waiters[r.Req]; ok && r.Req != "" {
			delete(s.waiters, r.Req)
			ch <- snap
		}
	}
	return kept
}

// clip cuts s to at most n bytes, on a rune boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}

// Inspect says what the part id looks like on an open page: it asks the pages, waits at most wait for the first answer, and writes,
// for the agent, the part's slot and version, the frame's state, what it drew, the state it reported and the console lines and errors
// of its current version. With no page open it says so, with the last answer it had and the lines the pages sent before.
func (s *Service) Inspect(ctx context.Context, id string, wait time.Duration) (string, error) {
	s.Scan() // a file written a moment ago is the version to look at
	s.mu.Lock()
	e := s.parts[id]
	var known []string
	for k := range s.parts {
		known = append(known, k)
	}
	s.mu.Unlock()
	if e == nil {
		sort.Strings(known)
		if len(known) == 0 {
			return "", fmt.Errorf("no web part %q is shown: load it first (ui op load with source, the plugin's directory)", id)
		}
		return "", fmt.Errorf("no web part %q is shown; these are: %s", id, strings.Join(known, ", "))
	}
	req := newReq()
	ch := make(chan Snapshot, 1)
	s.mu.Lock()
	s.waiters[req] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.waiters, req)
		s.mu.Unlock()
	}()
	s.o.Publish(wire.Frame{Type: FrameType, Data: Op{Op: "inspect", ID: id, Req: req}, Critical: true})
	var snap *Snapshot
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case got := <-ch:
		snap = &got
	case <-t.C:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e = s.parts[id]; e == nil {
		return "", fmt.Errorf("the web part %q was taken off the page meanwhile", id)
	}
	return s.describe(e, snap), nil
}

// newReq is a request id for an inspect.
func newReq() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// describe writes what the service knows of e for the agent; fresh is the page's answer to this inspect (nil: none came).
func (s *Service) describe(e *entry, fresh *Snapshot) string {
	var b strings.Builder
	p := e.part
	from := "installed"
	if p.Dev {
		from = "loaded from " + e.src.Dir
	}
	fmt.Fprintf(&b, "web part %s (%q, slot %s, %s), version %s, read at %s\n", p.ID, p.Title, p.Slot, from, p.Version, e.loaded.Format("15:04:05"))
	if p.Error != "" {
		fmt.Fprintf(&b, "NOT RUNNING: %s\n", p.Error)
	}
	snap := fresh
	switch {
	case fresh != nil:
	case e.last != nil:
		snap = e.last
		fmt.Fprintf(&b, "no open page answered now; the last answer, from %s:\n", e.lastAt.Format("15:04:05"))
	default:
		b.WriteString("no open page answered: open sleipnir web in a browser to see the part run (its console lines and errors are reported from there)\n")
	}
	if snap != nil {
		state := "mounted"
		if !snap.Mounted {
			state = "not mounted yet"
		}
		seen := "on screen"
		switch {
		case snap.Hidden:
			seen = "hidden by the person"
		case !snap.Visible:
			seen = "not on screen (its slot is closed, or another view is open)"
		}
		if snap.Version != "" && snap.Version != p.Version {
			fmt.Fprintf(&b, "the page still runs version %s: the current one has not started there yet\n", snap.Version)
		}
		fmt.Fprintf(&b, "frame: %s, %s, %d×%d px", state, seen, snap.W, snap.H)
		if snap.Session != "" {
			fmt.Fprintf(&b, ", fed by session %s", snap.Session)
		}
		b.WriteString("\n")
		if len(snap.State) > 0 {
			fmt.Fprintf(&b, "state it reported (sleipnir.report): %s\n", snap.State)
		}
		if t := strings.TrimSpace(snap.Text); t != "" {
			fmt.Fprintf(&b, "text it shows:\n%s\n", t)
		}
		if h := strings.TrimSpace(snap.HTML); h != "" {
			fmt.Fprintf(&b, "markup of its root:\n%s\n", h)
		}
	}
	var errs, logs []Log
	for _, l := range e.logs {
		if l.Level == "error" || l.Level == "uncaught" {
			errs = append(errs, l)
		} else {
			logs = append(logs, l)
		}
	}
	if len(errs) == 0 {
		b.WriteString("errors of this version: none\n")
	} else {
		fmt.Fprintf(&b, "errors of this version (%d):\n", len(errs))
		for _, l := range tail(errs, 20) {
			fmt.Fprintf(&b, "  %s: %s\n", l.Level, l.Text)
		}
	}
	if len(logs) > 0 {
		fmt.Fprintf(&b, "console of this version (last %d of %d):\n", min(len(logs), 30), len(logs))
		for _, l := range tail(logs, 30) {
			fmt.Fprintf(&b, "  %s: %s\n", l.Level, l.Text)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// tail is the last n of ls.
func tail(ls []Log, n int) []Log {
	if len(ls) > n {
		return ls[len(ls)-n:]
	}
	return ls
}

// List says which parts the page shows, one line each, for the agent.
func (s *Service) List() string {
	parts := s.Parts()
	if len(parts) == 0 {
		return "no plugin web part is shown. A plugin of plugin API 2 declares one in plugin.json (\"web\"): ui op load with source (its directory) shows it at once."
	}
	var b strings.Builder
	for _, p := range parts {
		from := "installed"
		if p.Dev {
			from = "loaded"
		}
		fmt.Fprintf(&b, "%s: %q in the %s slot (%s), version %s", p.ID, p.Title, p.Slot, from, p.Version)
		if p.Error != "" {
			b.WriteString(", NOT RUNNING: " + p.Error)
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
