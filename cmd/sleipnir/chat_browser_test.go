package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/browser"
	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// /browser says the browser is not running before an agent opened a page; its arguments are read as a point or a box with a
// note; a wrong one prints the usage.
func TestBrowserSlashWithoutAPage(t *testing.T) {
	s := chatSession(t, false, nil)
	var out strings.Builder
	slashTo(context.Background(), s, "/browser", &out, &out)
	if !strings.Contains(out.String(), "not running") {
		t.Fatalf("/browser: %q", out.String())
	}
	out.Reset()
	if _, send := slashTo(context.Background(), s, "/browser point 10", &out, &out); send != "" || !strings.Contains(out.String(), "usage: /browser") {
		t.Fatalf("/browser point 10: %q %q", send, out.String())
	}
	a, note, err := parsePoint([]string{"10", "20", "30", "40", "too", "small"})
	if err != nil || a != (browser.Area{X: 10, Y: 20, W: 30, H: 40}) || note != "too small" {
		t.Fatalf("parsePoint = %+v %q %v", a, note, err)
	}
	if a, note, _ := parsePoint([]string{"5", "6", "here"}); a != (browser.Area{X: 5, Y: 6}) || note != "here" {
		t.Fatalf("parsePoint of a spot = %+v %q", a, note)
	}
}

// With a real headless Chromium (skipped where there is none), the terminal opens a page, lists the tab with who drove it,
// saves a picture to a file that can be opened, and a pointing becomes the message the chat sends to the agent.
func TestBrowserSlashRealChromium(t *testing.T) {
	bin, err := browser.Find("")
	if err != nil || testing.Short() {
		t.Skipf("no browser: %v", err)
	}
	s := chatSessionWith(t, false, nil, func(o *session.Options) {
		o.Config = config.Defaults()
		o.Config.Tools.BrowserPath = bin
	}, nil)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><title>Docs</title><h1 style="margin:40px">Hello</h1>`))
	}))
	defer page.Close()
	ctx := context.Background()
	var out strings.Builder
	slashTo(ctx, s, "/browser open "+page.URL+"/", &out, &out)
	if !strings.Contains(out.String(), "tab t1: "+page.URL+"/") {
		t.Fatalf("/browser open: %q", out.String())
	}
	out.Reset()
	slashTo(ctx, s, "/browser", &out, &out)
	if !regexp.MustCompile(`\* t1  http://127\.0\.0\.1:\d+/ "Docs"  1280x800  by you \(open `).MatchString(out.String()) {
		t.Fatalf("/browser: %q", out.String())
	}
	out.Reset()
	slashTo(ctx, s, "/browser shot", &out, &out)
	m := regexp.MustCompile(`saved to (\S+\.jpg)`).FindStringSubmatch(out.String())
	if m == nil {
		t.Fatalf("/browser shot: %q", out.String())
	}
	if fi, err := os.Stat(m[1]); err != nil || fi.Size() == 0 {
		t.Fatalf("the picture %s: %v", m[1], err)
	}
	out.Reset()
	_, send := slashTo(ctx, s, "/browser point 60 60 the heading is too big", &out, &out)
	if !strings.Contains(send, `heading "Hello" <h1>`) || !strings.Contains(send, "the heading is too big") || !strings.Contains(send, "[[image:") {
		t.Fatalf("/browser point sends %q (%q)", send, out.String())
	}
}
