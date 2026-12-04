package session

import (
	"context"
	"errors"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/browser"
)

// newBrowser makes the session's browser: nothing runs until an agent opens a page. A session whose commands run in a sandbox
// without network keeps its browser to the project's files; its notices go to the session's log.
func (s *Session) newBrowser() *browser.Manager {
	s.browser = browser.New(browser.Config{
		Path:    s.cfg.Tools.BrowserPath,
		Offline: s.box != nil && !s.box.Spec.Network,
		Notice:  func(text string) { s.noticeInfo("", text) },
	})
	return s.browser
}

// Browser is the session's browser, nil when the browser plugin is off.
func (s *Session) Browser() *browser.Manager { return s.browser }

// PointBrowser builds the message that carries what the person points at in the browser (tab "" is the tab acted in last):
// the page, the element there and a crop of the picture with the spot marked, attached as an image. The caller sends it to
// the main agent like any message the person writes.
func (s *Session) PointBrowser(ctx context.Context, tab string, a browser.Area, note string) (string, error) {
	if s.browser == nil {
		return "", errors.New("the browser is off in this session (the browser plugin)")
	}
	p, err := s.browser.Point(ctx, tab, a, note)
	if err != nil {
		return "", err
	}
	if s.Blobs == nil {
		return p.Message(""), nil
	}
	h, err := s.Blobs.Put(p.Crop)
	if err != nil {
		return "", err
	}
	return p.Message(agent.ImageToken(h, "the pointed area of "+p.Tab)), nil
}
