package perm

import "testing"

// browserOpen is a request of the browser tool to open url.
func browserOpen(url string) rq {
	return rq{tool: "browser", network: true, input: `{"action":"open","url":"` + url + `"}`}
}

// The browser opening a page is network access under the rules of web_fetch: plan mode refuses it, default mode asks, and
// accept-edits mode lets through a public page and a dev server on this machine but asks for the rest of the local network.
// A rule about web_fetch covers the browser, so a denied domain stays denied and the read-only profile's WebFetch reaches it.
func TestBrowserIsNetworkAccessLikeWebFetch(t *testing.T) {
	f := newFixture(t)
	cases := []tc{
		{name: "accept-edits opens a public page", mode: ModeAcceptEdits, req: browserOpen("https://example.com/docs"), want: "allow", why: "reading a public website"},
		{name: "accept-edits opens a dev server on 127.0.0.1", mode: ModeAcceptEdits, req: browserOpen("http://127.0.0.1:5173/"), want: "allow"},
		{name: "accept-edits opens a dev server on localhost", mode: ModeAcceptEdits, req: browserOpen("http://localhost:3000/cart"), want: "allow"},
		{name: "accept-edits opens a dev server on [::1]", mode: ModeAcceptEdits, req: browserOpen("http://[::1]:8080/"), want: "allow"},
		{name: "accept-edits asks for the local network", mode: ModeAcceptEdits, req: browserOpen("http://192.168.1.1/admin"), want: "ask", why: "192.168.1.1"},
		{name: "accept-edits asks for a metadata service", mode: ModeAcceptEdits, req: browserOpen("http://169.254.169.254/latest/meta-data/"), want: "ask"},
		{name: "default mode asks", req: browserOpen("http://127.0.0.1:5173/"), want: "ask", why: "needs approval"},
		{name: "plan mode refuses", mode: ModePlan, req: browserOpen("http://127.0.0.1:5173/"), want: "deny", why: "plan mode"},
		{name: "bypass mode opens", mode: ModeBypass, req: browserOpen("https://example.com/"), want: "allow"},
		{name: "a WebFetch deny rule covers the browser", mode: ModeAcceptEdits, deny: []string{"WebFetch(domain:example.com)"}, req: browserOpen("https://docs.example.com/"), want: "deny", why: "denied by rule"},
		{name: "a WebFetch allow rule lifts plan mode's ban for the browser", mode: ModePlan, allow: []string{"WebFetch(domain:localhost)"}, req: browserOpen("http://localhost:3000/"), want: "allow"},
		{name: "the read-only profile's WebFetch reaches the browser", mode: ModePlan, allow: []string{"WebFetch"}, req: browserOpen("http://127.0.0.1:5173/"), want: "allow"},
		{name: "a Browser rule names the tool itself", mode: ModeDefault, allow: []string{"Browser(domain:example.com)"}, req: browserOpen("https://example.com/"), want: "allow"},
		{name: "a Browser rule does not cover web_fetch", mode: ModeDefault, allow: []string{"Browser(domain:example.com)"}, req: webFetch("https://example.com/"), want: "ask"},
	}
	runCases(t, f, cases)
}
