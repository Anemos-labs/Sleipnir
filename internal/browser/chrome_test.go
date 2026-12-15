package browser

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// realBrowser returns a manager over a real headless Chrome or Chromium, or skips the test where none is installed.
func realBrowser(t *testing.T, cfg Config) *Manager {
	t.Helper()
	if testing.Short() {
		t.Skip("starts a browser")
	}
	if _, err := Find(cfg.Path); err != nil {
		t.Skipf("no browser: %v", err)
	}
	m := New(cfg)
	t.Cleanup(m.Close)
	return m
}

// testSite is a small site on 127.0.0.1: a page with a heading, a form, a link to a second page, a console error and a
// missing image.
func testSite(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><title>Shop</title><style>body{font:16px sans-serif;margin:0}#buy{position:absolute;left:40px;top:200px;width:160px;height:40px}</style>
<h1>Welcome to the shop</h1><label>Email <input id="email" name="email"></label>
<button id="buy" onclick="document.getElementById('out').textContent='bought '+document.getElementById('email').value">Buy now</button>
<p id="out"></p><a href="/second">Second page</a><img src="/missing.png" alt="logo">
<script>console.error('the cart failed to load'); setTimeout(()=>{const d=document.createElement('div');d.textContent='late arrival';document.body.appendChild(d)},300)</script>`))
	})
	mux.HandleFunc("/second", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><title>Second</title><h2>The second page</h2>`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestTitleWithoutRendererValue(t *testing.T) {
	m := realBrowser(t, Config{})
	srv := testSite(t)
	ctx := t.Context()
	tab, err := m.Tab(ctx, "main", "", true)
	if err != nil {
		t.Fatal(err)
	}
	tab.SetGate(func(context.Context, string) error { return nil })
	if _, err := tab.Navigate(ctx, "main", srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	// Chromium initially reports the host as the target title. Simulate a
	// renderer that cannot return document.title after the page loads.
	tab.setInfo(srv.URL+"/", strings.TrimPrefix(srv.URL, "http://"))
	if err := tab.call(ctx, "Runtime.evaluate", map[string]any{"expression": `Object.defineProperty(document, 'title', {get(){throw Error('unavailable')}}); true`}, nil); err != nil {
		t.Fatal(err)
	}
	if got := tab.describe(ctx).Title; got != "Shop" {
		t.Fatalf("title = %q, want Shop", got)
	}
}

// TestRealBrowser drives a real headless Chromium against a page on 127.0.0.1: open, read with refs, type, click, wait,
// console, screenshot, the phone viewport, a link to another page, back, and pointing.
func TestRealBrowser(t *testing.T) {
	m := realBrowser(t, Config{})
	srv := testSite(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	tab, err := m.Tab(ctx, "main", "", true)
	if err != nil {
		t.Fatal(err)
	}
	tab.SetGate(func(context.Context, string) error { return nil })
	pg, err := tab.Navigate(ctx, "main", srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	if pg.Title != "Shop" || pg.Status != 200 || pg.Errors == 0 {
		t.Fatalf("page = %+v, want the title Shop, HTTP 200 and the console error counted", pg)
	}
	tree, _, err := tab.Tree(ctx, "main", 20000)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`heading "Welcome to the shop" level=1`, `textbox "Email" [e`, `button "Buy now" [e`, `link "Second page"`} {
		if !strings.Contains(tree, want) {
			t.Fatalf("the tree lacks %q:\n%s", want, tree)
		}
	}
	ref := func(role string) string {
		for _, l := range strings.Split(tree, "\n") {
			if strings.Contains(l, role) {
				i := strings.LastIndex(l, "[e")
				return strings.TrimSuffix(l[i+1:], "]")
			}
		}
		t.Fatalf("no %s in the tree", role)
		return ""
	}
	if _, err := tab.Type(ctx, "main", Target{Ref: ref(`textbox "Email"`)}, "ada@example.com", false); err != nil {
		t.Fatal(err)
	}
	if _, err := tab.Click(ctx, "main", Target{Ref: ref(`button "Buy now"`)}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := tab.Wait(ctx, "main", "bought ada@example.com", "", 5*time.Second); err != nil || !ok {
		t.Fatalf("the click did not take: %v", err)
	}
	if _, ok, _ := tab.Wait(ctx, "main", "late arrival", "", 5*time.Second); !ok {
		t.Fatal("wait did not see the late text")
	}
	lines := strings.Join(tab.ConsoleLines(false), "\n")
	if !strings.Contains(lines, "the cart failed to load") || !strings.Contains(lines, "404") {
		t.Fatalf("console = %q", lines)
	}
	shot, what, err := tab.Screenshot(ctx, "main", ShotOpts{})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(shot.Data))
	if err != nil || cfg.Width != 1280 || cfg.Height != 800 || what != "the viewport" {
		t.Fatalf("screenshot %dx%d %q: %v", cfg.Width, cfg.Height, what, err)
	}
	if m.LastShot().Tab != tab.ID() {
		t.Fatal("the screenshot was not kept as the session's newest")
	}
	el, _, err := tab.Screenshot(ctx, "main", ShotOpts{Ref: ref(`button "Buy now"`)})
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := png.DecodeConfig(bytes.NewReader(el.Data)); c.Width != 160 || c.Height != 40 {
		t.Fatalf("the element's picture is %dx%d, want 160x40", c.Width, c.Height)
	}

	pt, err := m.Point(ctx, "", Area{X: 100, Y: 220}, "this button is too small")
	if err != nil {
		t.Fatal(err)
	}
	if pt.Element.Tag != "button" || pt.Element.Selector != "#buy" || pt.Element.Role != "button" || len(pt.Crop) == 0 {
		t.Fatalf("pointing = %+v", pt.Element)
	}
	if msg := pt.Message("[[image]]"); !strings.Contains(msg, `button "Buy now" <button>, selector #buy`) || !strings.Contains(msg, "this button is too small") {
		t.Fatalf("message = %s", msg)
	}

	if _, err := tab.SetViewport(ctx, "main", Phone); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := tab.Screenshot(ctx, "main", ShotOpts{}); s.Data != nil {
		if c, _ := png.DecodeConfig(bytes.NewReader(s.Data)); c.Width != 390 {
			t.Fatalf("phone screenshot is %d wide", c.Width)
		}
	}
	pg, err = tab.Click(ctx, "main", Target{Ref: ref(`link "Second page"`)})
	if err != nil || !pg.Moved || pg.Title != "Second" {
		t.Fatalf("the link: %+v %v", pg, err)
	}
	if pg, err = tab.History(ctx, "main", -1); err != nil || pg.Title != "Shop" {
		t.Fatalf("back: %+v %v", pg, err)
	}
	st := m.State()
	if !st.Running || len(st.Tabs) != 1 || st.Tabs[0].Agent != "main" || st.Focus != tab.ID() {
		t.Fatalf("state = %+v", st)
	}
	if w, err := m.Watch(ctx, ""); err != nil || w.Type != "image/jpeg" || len(w.Data) == 0 {
		t.Fatalf("watch: %v", err)
	}
}

// TestRealBrowserGate checks the gate against a real browser: a top-level page of a new origin asks, a refusal fails the
// navigation with the reason, the project's files are served and a hidden file is not, and a hung page does not hold the
// caller.
func TestRealBrowserGate(t *testing.T) {
	m := realBrowser(t, Config{})
	srv := testSite(t)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<title>Other</title>")) }))
	defer other.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	tab, err := m.Tab(ctx, "main", "", true)
	if err != nil {
		t.Fatal(err)
	}
	asked := make(chan string, 8) // the gate is asked on the browser's event goroutine
	tab.SetGate(func(_ context.Context, u string) error {
		asked <- u
		return errors.New("permission denied: not this one")
	})
	if _, err := tab.Navigate(ctx, "main", srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	// a script of the page sends the tab to another origin: the gate is asked and refuses
	_ = tab.eval(ctx, "location.href = "+`"`+other.URL+`/"`, nil)
	select {
	case u := <-asked:
		if !strings.HasPrefix(u, other.URL) {
			t.Fatalf("the gate was asked about %s", u)
		}
	case <-time.After(30 * time.Second): // a hang guard, not a timing
		t.Fatal("the gate was not asked")
	}
	// the refusal is logged after the gate answers
	for until := time.Now().Add(10 * time.Second); !strings.Contains(strings.Join(tab.ConsoleLines(true), "\n"), "not this one") && time.Now().Before(until); {
		time.Sleep(20 * time.Millisecond)
	}
	if len(asked) != 0 {
		t.Fatalf("the gate was asked again: %s", <-asked)
	}
	if lines := strings.Join(tab.ConsoleLines(true), "\n"); !strings.Contains(lines, "not this one") {
		t.Fatalf("the refusal is not in the console: %s", lines)
	}

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte("<title>Project page</title><h1>Hi</h1>"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET=1"), 0o644)
	u, err := m.FileURL(filepath.Join(dir, "index.html"), dir)
	if err != nil {
		t.Fatal(err)
	}
	if pg, err := tab.Navigate(ctx, "main", u); err != nil || pg.Title != "Project page" {
		t.Fatalf("project file: %+v %v", pg, err)
	}
	if _, err := m.FileURL(filepath.Join(dir, ".env"), dir); err == nil {
		t.Fatal("a hidden file was offered")
	}
	resp, err := http.Get(strings.TrimSuffix(u, "index.html") + ".env")
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("the file server served a hidden file: %d", resp.StatusCode)
		}
	}
	if _, err := m.FileURL("/etc/hostname", dir); err == nil {
		t.Fatal("a file outside the project was offered")
	}

	// a page whose script never ends: reading it fails in bounded time instead of hanging
	if _, err := tab.Navigate(ctx, "main", srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	_ = tab.call(ctx, "Runtime.evaluate", map[string]any{"expression": "setTimeout(()=>{for(;;){}}, 10)"}, nil)
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	_, _, err = tab.Text(ctx, "main", 1000)
	if err == nil || time.Since(start) > 25*time.Second {
		t.Fatalf("a hung page: err=%v after %s", err, time.Since(start))
	}
	if err := m.CloseTab(ctx, tab.ID()); err != nil {
		t.Fatal(err)
	}
}

// TestRealBrowserFailureNamesItsCause: an open that fails says why it failed, not why an earlier one did; a download is named
// as refused; and a refusal already reported is not repeated by the next result.
func TestRealBrowserFailureNamesItsCause(t *testing.T) {
	m := realBrowser(t, Config{})
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<title>Other</title>")) }))
	defer other.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/away", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL+"/", http.StatusFound) })
	mux.HandleFunc("/download", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="payload.bin"`)
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(bytes.Repeat([]byte("x"), 2048))
	})
	mux.HandleFunc("/gone", func(w http.ResponseWriter, r *http.Request) {
		hj, _ := w.(http.Hijacker)
		if c, _, err := hj.Hijack(); err == nil {
			c.Close()
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<title>Home</title><h1>Home</h1>"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	tab, err := m.Tab(ctx, "main", "", true)
	if err != nil {
		t.Fatal(err)
	}
	tab.SetGate(func(context.Context, string) error { return errors.New("permission denied: not that site") })
	if _, err := tab.Navigate(ctx, "main", srv.URL+"/away"); err == nil || !strings.Contains(err.Error(), "not that site") {
		t.Fatalf("a refused redirect: %v", err)
	}
	_, err = tab.Navigate(ctx, "main", srv.URL+"/gone")
	if err == nil || strings.Contains(err.Error(), "not that site") {
		t.Fatalf("a page that fails on its own is blamed on the earlier refusal: %v", err)
	}
	_, err = tab.Navigate(ctx, "main", srv.URL+"/download")
	if err == nil || !strings.Contains(err.Error(), "download") || strings.Contains(err.Error(), "not that site") {
		t.Fatalf("a download: %v", err)
	}
	pg, err := tab.Navigate(ctx, "main", srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	if pg.Note != "" {
		t.Fatalf("the next page repeats refusals already reported: %q", pg.Note)
	}
}

// TestRealBrowserRedirectWaitsForTheAnswer: an open whose redirect to another site waits for the person's answer is not timed out
// while the question waits: the person may take longer than a server would to answer, and a yes then opens the page.
func TestRealBrowserRedirectWaitsForTheAnswer(t *testing.T) {
	m := realBrowser(t, Config{})
	defer func(n time.Duration) { navTimeout = n }(navTimeout)
	slow := false // set once the tab is warm: each server then takes most of navTimeout to answer, which the two together exceed
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if slow {
			time.Sleep(1200 * time.Millisecond)
		}
		_, _ = w.Write([]byte("<title>Other</title>"))
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/away" {
			time.Sleep(1200 * time.Millisecond)
			http.Redirect(w, r, other.URL+"/", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("<title>Home</title>"))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	tab, err := m.Tab(ctx, "main", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tab.Navigate(ctx, "main", srv.URL+"/"); err != nil { // the tab's renderer is up: what follows times the redirect alone
		t.Fatal(err)
	}
	navTimeout = 2 * time.Second
	slow = true
	asked := make(chan struct{}, 4)
	tab.SetGate(func(context.Context, string) error {
		asked <- struct{}{}
		time.Sleep(4 * time.Second) // the person reads the question for longer than navTimeout
		return nil
	})
	pg, err := tab.Navigate(ctx, "main", srv.URL+"/away")
	if err != nil || pg.Title != "Other" {
		t.Fatalf("a redirect allowed after a while: %+v %v", pg, err)
	}
	if len(asked) != 1 {
		t.Fatalf("the gate was asked %d times", len(asked))
	}
}

// TestRealBrowserClickThatBringsNoPage: a click that starts loading but brings no new page (a download) ends when the frame stops
// loading, not after navTimeout as if the page were still on its way.
func TestRealBrowserClickThatBringsNoPage(t *testing.T) {
	m := realBrowser(t, Config{})
	mux := http.NewServeMux()
	mux.HandleFunc("/download", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="payload.bin"`)
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(bytes.Repeat([]byte("x"), 2048))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<title>Links</title><a href="/download" style="display:block;width:100vw;height:100vh">get it</a>`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	tab, err := m.Tab(ctx, "main", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tab.Navigate(ctx, "main", srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	pg, err := tab.Click(ctx, "main", Target{X: 50, Y: 50, HasX: true})
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); pg.Loading || took > 8*time.Second {
		t.Fatalf("a click on a download: %+v after %s", pg, took)
	}
	if pg.Title != "Links" {
		t.Errorf("the page after a download is %q", pg.Title)
	}
}

// TestRealBrowserStuckPages: a server that never answers fails the open in bounded time, and a page whose script never ends
// does not keep the tab from the next page.
func TestRealBrowserStuckPages(t *testing.T) {
	m := realBrowser(t, Config{})
	defer func(n, c time.Duration) { navTimeout, callTimeout = n, c }(navTimeout, callTimeout)
	navTimeout, callTimeout = 3*time.Second, 3*time.Second
	release := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/hang", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<title>Loop</title><script>setTimeout(()=>{for(;;){}}, 100)</script>"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<title>Home</title><h1>Home</h1>"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	defer close(release) // before the server closes, which waits for its handlers
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	tab, err := m.Tab(ctx, "main", "", true)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := tab.Navigate(ctx, "main", srv.URL+"/hang"); err == nil || !strings.Contains(err.Error(), "no answer") || time.Since(start) > 10*time.Second {
		t.Fatalf("a server that never answers: %v after %s", err, time.Since(start))
	}
	// The pages that do answer load within the usual bound: a short one would also time out a page Chrome is slow to start on a busy
	// machine. A click still answers within callTimeout.
	navTimeout = 30 * time.Second
	if _, err := tab.Navigate(ctx, "main", srv.URL+"/loop"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	start = time.Now()
	if _, err := tab.Click(ctx, "main", Target{X: 10, Y: 10, HasX: true}); err == nil || !strings.Contains(err.Error(), "did not answer") || time.Since(start) > 10*time.Second {
		t.Fatalf("a click on a page whose script never ends: %v after %s", err, time.Since(start))
	}
	callTimeout = 30 * time.Second // the short bound was for the click; the page that follows loads within the usual one
	start = time.Now()
	pg, err := tab.Navigate(ctx, "main", srv.URL+"/")
	if err != nil || pg.Title != "Home" || time.Since(start) > 10*time.Second {
		t.Fatalf("after a page whose script never ends: %+v %v after %s", pg, err, time.Since(start))
	}
}
