package session_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/browser"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// browserPage is a page on 127.0.0.1 with a field and a button that writes what was typed.
func browserPage(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><title>Sign up</title><label>Email <input id="e"></label>
<button onclick="document.getElementById('o').textContent='welcome '+document.getElementById('e').value">Join</button><p id="o"></p>`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/"
}

// A scripted model drives the browser tool of a real session against a real headless Chromium (skipped where there is none):
// it opens a page of 127.0.0.1, looks at it, reads its refs, types into the field, clicks the button and waits for the
// result. A model that cannot see gets the page's structure from screenshot, and is told to have a seeing child judge it.
func TestBrowserToolDrivenByAModel(t *testing.T) {
	if _, err := browser.Find(""); err != nil || testing.Short() {
		t.Skipf("no browser: %v", err)
	}
	page := browserPage(t)
	for _, blind := range []bool{false, true} {
		var mu sync.Mutex
		var results []string
		ref := regexp.MustCompile(`textbox "Email" \[(e\d+)\]`)
		button := regexp.MustCompile(`button "Join" \[(e\d+)\]`)
		client, model := startMock(t, func(c *mock.Call) mock.Reply {
			if strings.Contains(c.System, "You describe one image") {
				return mock.Reply{Text: "A sign-up form with an Email field and a Join button."}
			}
			mu.Lock()
			defer mu.Unlock()
			if n := assistantTurns(c); n > 0 {
				results = append(results, lastTool(c))
			}
			read := ""
			for _, r := range results {
				if strings.Contains(r, "<page-content>") {
					read = r
				}
			}
			switch assistantTurns(c) {
			case 0:
				return mock.Reply{ToolCalls: []mock.ToolCall{call("o", "browser", map[string]any{"action": "open", "url": page})}}
			case 1:
				return mock.Reply{ToolCalls: []mock.ToolCall{call("s", "browser", map[string]any{"action": "screenshot"})}}
			case 2:
				return mock.Reply{ToolCalls: []mock.ToolCall{call("r", "browser", map[string]any{"action": "read"})}}
			case 3:
				e, b := ref.FindStringSubmatch(read), button.FindStringSubmatch(read)
				if e == nil || b == nil {
					return mock.Reply{Text: "no refs"}
				}
				return mock.Reply{ToolCalls: []mock.ToolCall{
					call("t", "browser", map[string]any{"action": "type", "ref": e[1], "text": "ada@example.com"}),
					call("c", "browser", map[string]any{"action": "click", "ref": b[1]}),
					call("w", "browser", map[string]any{"action": "wait", "text": "welcome ada@example.com", "timeout_sec": 5})}}
			}
			return mock.Reply{Text: "done"}
		})
		model.NoImages = blind
		o := opts(t, newRepo(t), client, model)
		s, err := session.New(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Load("web"); err != nil { // the browser tool loads on demand (the web group)
			t.Fatal(err)
		}
		if _, err := s.Run(context.Background(), "sign up on the page"); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		got := append([]string(nil), results...)
		mu.Unlock()
		if len(got) < 4 {
			s.Close()
			t.Fatalf("blind=%v: %d tool results: %q", blind, len(got), got)
		}
		if !strings.Contains(got[0], "Tab t1 is at "+page+` "Sign up" (HTTP 200)`) {
			t.Errorf("blind=%v: open: %s", blind, got[0])
		}
		if blind != strings.Contains(got[1], "Your model cannot see images") {
			t.Errorf("blind=%v: screenshot: %s", blind, got[1])
		}
		if !strings.Contains(got[len(got)-1], `the text "welcome ada@example.com" is on the page`) {
			t.Errorf("blind=%v: the form did not work: %q", blind, got)
		}
		if st := s.Browser().State(); !st.Running || len(st.Tabs) != 1 || st.Tabs[0].Agent != session.RootAgent {
			t.Errorf("blind=%v: state %+v", blind, st)
		}
		s.Close()
		if st := s.Browser().State(); st.Running {
			t.Errorf("blind=%v: the browser outlived its session", blind)
		}
	}
}
