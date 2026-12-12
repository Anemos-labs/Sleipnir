package plugweb

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// frames collects what the service publishes.
type frames struct {
	mu  sync.Mutex
	got []Op
	on  func(Op)
}

func (f *frames) publish(fr wire.Frame) {
	if fr.Type != FrameType {
		panic("frame type " + fr.Type)
	}
	op := fr.Data.(Op)
	f.mu.Lock()
	f.got = append(f.got, op)
	on := f.on
	f.mu.Unlock()
	if on != nil {
		on(op)
	}
}

func (f *frames) take() []Op {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.got
	f.got = nil
	return out
}

// writePlugin writes a plugin with a web part into dir.
func writePlugin(t *testing.T, dir, id, script string) {
	t.Helper()
	write(t, filepath.Join(dir, "plugin.json"), `{"id":"`+id+`","title":"Face","api":2,"web":{"script":"web/face.js","style":"web/face.css","slot":"avatar","height":120}}`)
	write(t, filepath.Join(dir, "web", "face.js"), script)
	write(t, filepath.Join(dir, "web", "face.css"), ".f{color:red}")
}

func write(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestScanPushesWhatChanged: a new part is put with its code, an unchanged one is not sent again, a changed file puts a new version,
// a file touched without a change sends nothing, and a part whose source is gone is removed.
func TestScanPushesWhatChanged(t *testing.T) {
	dir := t.TempDir()
	writePlugin(t, dir, "face", "sleipnir.root.textContent = 'one';")
	var mu sync.Mutex
	srcs := []Source{{ID: "face", Dir: dir}}
	fr := &frames{}
	s := New(Options{Publish: fr.publish, Sources: func() []Source { mu.Lock(); defer mu.Unlock(); return srcs }})

	s.Scan()
	got := fr.take()
	if len(got) != 1 || got[0].Op != "put" || got[0].Part.Script != "sleipnir.root.textContent = 'one';" || got[0].Part.Style != ".f{color:red}" ||
		got[0].Part.Slot != "avatar" || got[0].Part.Height != 120 || got[0].Part.Title != "Face" || got[0].Part.Error != "" {
		t.Fatalf("first scan: %+v", got)
	}
	v1 := got[0].Part.Version
	if s.Scan(); len(fr.take()) != 0 {
		t.Fatal("an unchanged part was sent again")
	}

	write(t, filepath.Join(dir, "web", "face.js"), "sleipnir.root.textContent = 'two, longer';")
	s.Scan()
	got = fr.take()
	if len(got) != 1 || got[0].Op != "put" || got[0].Part.Version == v1 || !strings.Contains(got[0].Part.Script, "two") {
		t.Fatalf("after a change: %+v", got)
	}

	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "web", "face.js"), future, future); err != nil {
		t.Fatal(err)
	}
	if s.Scan(); len(fr.take()) != 0 {
		t.Fatal("a file touched without a change put the part again")
	}

	mu.Lock()
	srcs = nil
	mu.Unlock()
	s.Scan()
	if got = fr.take(); len(got) != 1 || got[0].Op != "remove" || got[0].ID != "face" {
		t.Fatalf("a part whose plugin is gone: %+v", got)
	}
	if len(s.Parts()) != 0 {
		t.Fatal("the part is still listed")
	}
}

// TestScanSeesTheDeclaredFilesInAFullDirectory: the declared script is watched by name, so an edit of it is seen even when the web
// directory holds more files than the walk looks at and the script sorts after them.
func TestScanSeesTheDeclaredFilesInAFullDirectory(t *testing.T) {
	dir := t.TempDir()
	writePlugin(t, dir, "face", "sleipnir.root.textContent = 'one';")
	for i := 0; i < 210; i++ {
		write(t, filepath.Join(dir, "web", fmt.Sprintf("a%03d.txt", i)), "x")
	}
	fr := &frames{}
	s := New(Options{Publish: fr.publish, Sources: func() []Source { return []Source{{ID: "face", Dir: dir}} }})
	s.Scan()
	s.Scan() // the second look learns the declared files' signature
	fr.take()
	write(t, filepath.Join(dir, "web", "face.js"), "sleipnir.root.textContent = 'two, longer';")
	s.Scan()
	if got := fr.take(); len(got) != 1 || got[0].Op != "put" || !strings.Contains(got[0].Part.Script, "two") {
		t.Fatalf("a script edit in a full web directory: %+v", got)
	}
	/* the manifest names another file with the same content, past the walk's cutoff: nothing to push, but that file is watched now */
	write(t, filepath.Join(dir, "web", "zz.js"), "sleipnir.root.textContent = 'two, longer';")
	write(t, filepath.Join(dir, "plugin.json"), `{"id":"face","title":"Face","api":2,"web":{"script":"web/zz.js","style":"web/face.css","slot":"avatar","height":120}}`)
	s.Scan()
	if got := fr.take(); len(got) != 0 {
		t.Fatalf("the same content under another name was pushed: %+v", got)
	}
	write(t, filepath.Join(dir, "web", "zz.js"), "sleipnir.root.textContent = 'three';")
	s.Scan()
	if got := fr.take(); len(got) != 1 || !strings.Contains(got[0].Part.Script, "three") {
		t.Fatalf("an edit of the newly named script: %+v", got)
	}
}

// TestInstalledPartThatBreaksShowsWhy: an installed part whose script goes missing stays on the page as an error, and comes back when
// the script does; one whose manifest no longer declares a web part is removed.
func TestInstalledPartThatBreaksShowsWhy(t *testing.T) {
	dir := t.TempDir()
	writePlugin(t, dir, "face", "sleipnir.root.textContent = 'one';")
	fr := &frames{}
	s := New(Options{Publish: fr.publish, Sources: func() []Source { return []Source{{ID: "face", Dir: dir}} }})
	s.Scan()
	fr.take()
	if err := os.Remove(filepath.Join(dir, "web", "face.js")); err != nil {
		t.Fatal(err)
	}
	s.Scan()
	if got := fr.take(); len(got) != 1 || got[0].Op != "put" || !strings.Contains(got[0].Part.Error, "face.js") {
		t.Fatalf("a missing script: %+v", got)
	}
	write(t, filepath.Join(dir, "web", "face.js"), "sleipnir.root.textContent = 'back';")
	s.Scan()
	if got := fr.take(); len(got) != 1 || got[0].Op != "put" || got[0].Part.Error != "" || !strings.Contains(got[0].Part.Script, "back") {
		t.Fatalf("the script restored: %+v", got)
	}
	write(t, filepath.Join(dir, "plugin.json"), `{"id":"face","api":2}`)
	s.Scan()
	if got := fr.take(); len(got) != 1 || got[0].Op != "remove" {
		t.Fatalf("the web part taken out of the manifest: %+v", got)
	}
}

// TestWatchPushesAChangeWithinAnInterval: once started, the service sees an edit of a part's file by itself and pushes it.
func TestWatchPushesAChangeWithinAnInterval(t *testing.T) {
	dir := t.TempDir()
	writePlugin(t, dir, "face", "1;")
	put := make(chan Part, 8)
	fr := &frames{on: func(op Op) {
		if op.Op == "put" {
			put <- *op.Part
		}
	}}
	s := New(Options{Publish: fr.publish, Interval: 20 * time.Millisecond, Sources: func() []Source { return []Source{{ID: "face", Dir: dir}} }})
	s.Start(context.Background())
	defer s.Stop()
	first := <-put
	write(t, filepath.Join(dir, "web", "face.css"), ".f{color:blue; margin:0}")
	select {
	case p := <-put:
		if p.Version == first.Version || !strings.Contains(p.Style, "blue") {
			t.Fatalf("the pushed part: %+v", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("an edit of the style sheet was not pushed")
	}
}

// TestLoadShowsWhyAPartCannotRun: a plugin an agent loads is shown even when it cannot run, with the reason, and swapped for the
// running part once it is fixed; an installed plugin without a web part is not shown at all.
func TestLoadShowsWhyAPartCannotRun(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "plugin.json"), `{"id":"face","api":1,"web":{"script":"web/face.js"}}`)
	fr := &frames{}
	s := New(Options{Publish: fr.publish})
	p, err := s.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Error, `"web" is read from API 2 on`) || !p.Dev {
		t.Fatalf("a part of an API 1 plugin: %+v", p)
	}
	write(t, filepath.Join(dir, "plugin.json"), `{"id":"face","api":2,"web":{"script":"web/face.js"}}`)
	s.Scan()
	if got := fr.take(); len(got) < 2 || !strings.Contains(got[len(got)-1].Part.Error, "web/face.js") {
		t.Fatalf("a missing script: %+v", got)
	}
	write(t, filepath.Join(dir, "web", "face.js"), "1;")
	s.Scan()
	got := fr.take()
	if len(got) != 1 || got[0].Part.Error != "" || got[0].Part.Script != "1;" || got[0].Part.Slot != "panel" {
		t.Fatalf("the fixed part: %+v", got)
	}
	if !s.Unload("face") || len(s.Parts()) != 0 {
		t.Fatal("unload left the part")
	}
	if got := fr.take(); len(got) != 1 || got[0].Op != "remove" {
		t.Fatalf("unload: %+v", got)
	}

	plain := t.TempDir()
	write(t, filepath.Join(plain, "plugin.json"), `{"id":"plain","api":2}`)
	s2 := New(Options{Publish: fr.publish, Sources: func() []Source { return []Source{{ID: "plain", Dir: plain}} }})
	if s2.Scan(); len(s2.Parts()) != 0 {
		t.Fatal("an installed plugin without a web part is shown")
	}
}

// TestLoadedCopyWinsOverTheInstalledOne: an agent's copy of a plugin replaces the installed plugin of the same id on the page while it
// is loaded, and the installed one comes back when it is unloaded.
func TestLoadedCopyWinsOverTheInstalledOne(t *testing.T) {
	inst, dev := t.TempDir(), t.TempDir()
	writePlugin(t, inst, "face", "'installed';")
	writePlugin(t, dev, "face", "'dev';")
	fr := &frames{}
	s := New(Options{Publish: fr.publish, Sources: func() []Source { return []Source{{ID: "face", Dir: inst}} }})
	s.Scan()
	if _, err := s.Load(dev); err != nil {
		t.Fatal(err)
	}
	if ps := s.Parts(); len(ps) != 1 || ps[0].Script != "'dev';" || !ps[0].Dev {
		t.Fatalf("loaded: %+v", ps)
	}
	s.Unload("face")
	if ps := s.Parts(); len(ps) != 1 || ps[0].Script != "'installed';" || ps[0].Dev {
		t.Fatalf("unloaded: %+v", ps)
	}
}

// TestInspectAsksThePageAndSaysWhatItDrew: an inspection publishes a request, takes the page's answer, and says what the frame drew,
// the state the part reported and the console lines and errors of the current version only.
func TestInspectAsksThePageAndSaysWhatItDrew(t *testing.T) {
	dir := t.TempDir()
	writePlugin(t, dir, "face", "1;")
	var s *Service
	fr := &frames{}
	fr.on = func(op Op) {
		if op.Op != "inspect" {
			return
		}
		v := s.Parts()[0].Version
		go s.Report(Report{ID: op.ID, Version: v, Req: op.Req, Logs: []Log{{Level: "uncaught", Text: "boom (line 3)"}},
			Snap: &Snapshot{Mounted: true, Visible: true, W: 120, H: 120, Text: "hello", HTML: `<svg class="mouth"></svg>`, State: []byte(`{"speaking":true}`)}})
	}
	s = New(Options{Publish: fr.publish, Sources: func() []Source { return []Source{{ID: "face", Dir: dir}} }})
	s.Scan()
	v := s.Parts()[0].Version
	if n := s.Report(Report{ID: "face", Version: "an-older-version", Logs: []Log{{Level: "error", Text: "old trouble"}}}); n != 0 {
		t.Errorf("lines of a version no longer served were kept: %d", n)
	}
	if n := s.Report(Report{ID: "nobody", Version: v, Logs: []Log{{Level: "error", Text: "x"}}}); n != 0 {
		t.Errorf("lines of an unknown part were kept: %d", n)
	}
	if n := s.Report(Report{ID: "face", Version: v, Logs: []Log{{Level: "info", Text: "ready"}, {Level: "weird", Text: "odd level"}}}); n != 2 {
		t.Errorf("kept %d of 2 lines", n)
	}
	out, err := s.Inspect(context.Background(), "face", 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"slot avatar", "frame: mounted, on screen, 120×120 px", `state it reported (sleipnir.report): {"speaking":true}`,
		"text it shows:\nhello", `<svg class="mouth"></svg>`, "errors of this version (1):\n  uncaught: boom (line 3)", "info: ready", "log: odd level"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "old trouble") {
		t.Errorf("an error of an older version is reported:\n%s", out)
	}
	if _, err := s.Inspect(context.Background(), "nobody", time.Millisecond); err == nil || !strings.Contains(err.Error(), "these are: face") {
		t.Errorf("an unknown part: %v", err)
	}
}

// TestInspectWithNoPageSaysSo: with no page open, an inspection says so and gives the last answer a page sent.
func TestInspectWithNoPageSaysSo(t *testing.T) {
	dir := t.TempDir()
	writePlugin(t, dir, "face", "1;")
	s := New(Options{Sources: func() []Source { return []Source{{ID: "face", Dir: dir}} }})
	s.Scan()
	out, err := s.Inspect(context.Background(), "face", 10*time.Millisecond)
	if err != nil || !strings.Contains(out, "no open page answered") {
		t.Fatalf("%v\n%s", err, out)
	}
	v := s.Parts()[0].Version
	s.Report(Report{ID: "face", Version: v, Snap: &Snapshot{Mounted: true, W: 5, H: 6, Text: "earlier"}})
	out, _ = s.Inspect(context.Background(), "face", 10*time.Millisecond)
	if !strings.Contains(out, "no open page answered now; the last answer") || !strings.Contains(out, "earlier") {
		t.Fatalf("the last answer is not given:\n%s", out)
	}
}

// TestReportIsBounded: a page's report is cut to the service's bounds, and a state that is not JSON is dropped.
func TestReportIsBounded(t *testing.T) {
	dir := t.TempDir()
	writePlugin(t, dir, "face", "1;")
	s := New(Options{Sources: func() []Source { return []Source{{ID: "face", Dir: dir}} }})
	s.Scan()
	v := s.Parts()[0].Version
	var logs []Log
	for i := 0; i < maxLogs+50; i++ {
		logs = append(logs, Log{Level: "log", Text: strings.Repeat("x", maxLogText+100)})
	}
	s.Report(Report{ID: "face", Version: v, Logs: logs, Snap: &Snapshot{HTML: strings.Repeat("<b>", maxSnapHTML), State: []byte("{not json")}})
	e := s.parts["face"]
	if len(e.logs) != maxLogs || len(e.logs[0].Text) > maxLogText+len("…") {
		t.Fatalf("logs kept: %d of %d bytes", len(e.logs), len(e.logs[0].Text))
	}
	if len(e.last.HTML) > maxSnapHTML+len("…") || e.last.State != nil {
		t.Fatalf("snapshot: %d bytes of markup, state %q", len(e.last.HTML), e.last.State)
	}
}

// TestFrameIsSandboxed: the frame's document runs only inline scripts, loads and reaches nothing, and is a sandbox of no origin that
// only this server's page may frame.
func TestFrameIsSandboxed(t *testing.T) {
	rec := httptest.NewRecorder()
	handleFrame(rec, httptest.NewRequest(http.MethodGet, "/api/plugweb/frame", nil))
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "script-src 'unsafe-inline'", "frame-ancestors 'self'", "form-action 'none'", "base-uri 'none'", "sandbox allow-scripts"} {
		if !strings.Contains(csp, want) {
			t.Errorf("the policy %q lacks %q", csp, want)
		}
	}
	for _, never := range []string{"connect-src", "allow-same-origin", "allow-top-navigation", "allow-popups", "allow-forms", "http:", "https:", "*"} {
		if strings.Contains(csp, never) {
			t.Errorf("the policy %q has %q", csp, never)
		}
	}
	if rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" || !strings.Contains(rec.Body.String(), "window.sleipnir") {
		t.Errorf("headers %v, body %.80s", rec.Header(), rec.Body.String())
	}
}

// TestExampleIsTheDocumentedOne: the talking avatar the fixture writes is the one docs/examples/plugins/talking-avatar documents.
func TestExampleIsTheDocumentedOne(t *testing.T) {
	docs := filepath.Join("..", "..", "..", "docs", "examples", "plugins", "talking-avatar")
	n := 0
	err := fs.WalkDir(Example(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		n++
		a, _ := fs.ReadFile(Example(), p)
		b, err := os.ReadFile(filepath.Join(docs, filepath.FromSlash(p)))
		if err != nil || string(a) != string(b) {
			t.Errorf("%s differs from the documented example (copy docs/examples/plugins/talking-avatar to internal/web/plugweb/example): %v", p, err)
		}
		return nil
	})
	if err != nil || n != 3 {
		t.Fatalf("%d files: %v", n, err)
	}
	p, ok := read(Source{ID: "talking-avatar", Dir: docs})
	if !ok || p.Error != "" || p.Slot != "avatar" {
		t.Fatalf("the documented example does not load as a part: %+v", p)
	}
}
