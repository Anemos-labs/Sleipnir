package browser

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/weburl"
)

// askTimeout bounds how long a paused navigation waits for its gate (a person answering a permission question).
const askTimeout = 10 * time.Minute

// metadataHosts are the cloud metadata services, which no page of the browser may reach.
var metadataHosts = map[string]bool{
	"169.254.169.254": true, "metadata.google.internal": true, "metadata": true, "fd00:ec2::254": true, "100.100.100.200": true,
	"168.63.129.16": true, // Azure's wire server
}

// originOf is the scheme, host and port of an http(s) URL ("https://example.com:443"), "" for anything else.
func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// paused decides a request the page made and lets it go on or fails it (gate). session is the protocol session that paused it
// (the tab's, or one of a frame or worker inside it: child).
func (t *Tab) paused(session string, raw json.RawMessage, child bool) {
	var p struct {
		RequestID    string `json:"requestId"`
		FrameID      string `json:"frameId"`
		ResourceType string `json:"resourceType"`
		Request      struct {
			URL string `json:"url"`
		} `json:"request"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return
	}
	top := !child && p.ResourceType == "Document" && p.FrameID == t.target
	why := t.decide(p.Request.URL, top)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if why == "" {
		_ = t.conn.Call(ctx, session, "Fetch.continueRequest", map[string]any{"requestId": p.RequestID}, nil)
		return
	}
	t.log(entry{Kind: "blocked", Level: "error", Text: "refused " + clip(p.Request.URL, 200) + ": " + why})
	reason := "BlockedByClient"
	if top {
		reason = "AccessDenied"
	}
	_ = t.conn.Call(ctx, session, "Fetch.failRequest", map[string]any{"requestId": p.RequestID, "errorReason": reason}, nil)
}

// decide returns "" when the request may go, else why not. A top-level page asks the tab's gate unless its origin was allowed;
// any other request is let through unless it reaches a metadata service, or this machine or the local network from a page
// that is not itself there, or the network at all while the browser is offline.
func (t *Tab) decide(raw string, top bool) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "the address cannot be read"
	}
	switch u.Scheme {
	case "http", "https", "ws", "wss":
	case "file":
		return "files are opened through the project's file server (open takes a path of the project)"
	default:
		return "" // data:, blob:, about: and the browser's own pages stay inside the browser
	}
	if t.m.ownsFile(u) {
		return ""
	}
	if t.m.cfg.Offline {
		return "the network is off for this session (its sandbox has no network): the browser opens the project's files only"
	}
	host := strings.ToLower(strings.Trim(u.Hostname(), "[]"))
	if metadataHosts[host] {
		return "a cloud metadata service is never reachable from the browser"
	}
	if !top {
		if weburl.LocalHost(host) != "" && !t.topIsLocal() {
			return "a page from the internet may not reach this machine or the local network"
		}
		return ""
	}
	o := originOf(raw)
	t.mu.Lock()
	ok, ask := t.allowed[o], t.ask
	t.mu.Unlock()
	if ok {
		return ""
	}
	if ask == nil {
		return "nobody may allow this page"
	}
	ctx, cancel := context.WithTimeout(context.Background(), askTimeout)
	defer cancel()
	t.mu.Lock()
	t.asking++ // a navigation waiting on this question is not timed out meanwhile (navContext)
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.asking--
		t.mu.Unlock()
	}()
	if err := ask(ctx, raw); err != nil {
		return err.Error()
	}
	t.Allow(raw)
	return ""
}

// topIsLocal reports whether the tab's page is on this machine or the local network (a dev server), or a project file.
func (t *Tab) topIsLocal() bool {
	t.mu.Lock()
	raw := t.url
	t.mu.Unlock()
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme == "about" || u.Scheme == "data" || u.Scheme == "" {
		return true // a blank tab loads what the agent opens next, which the gate judges as a page
	}
	return t.m.ownsFile(u) || weburl.LocalHost(u.Hostname()) != ""
}
