package plugin

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"
)

// A plugin of API 2 or later may carry a web part: a script (and a style sheet) that `sleipnir web` runs in a sandboxed frame in
// one of the page's slots, fed with the session's events (internal/web/plugweb). plugin.json declares it:
//
//	"web": {"script": "web/panel.js", "style": "web/panel.css", "slot": "avatar", "title": "Avatar", "height": 180}
//
// The files are read from the plugin's directory, never from outside it; the page swaps the part in place when they change.

// WebAPIVersion is the first plugin API that reads the "web" field. A plugin of an older API that has one is read without it, as it
// always was, and Check says so.
const WebAPIVersion = 2

// Web part slots: where the page shows a plugin's web part.
const (
	// SlotPanel is a frame in the Panels tab of the page's side panel, as tall as its content.
	SlotPanel = "panel"
	// SlotBand is a frame across the top of the conversation, as tall as its content up to a third of the window.
	SlotBand = "band"
	// SlotAvatar is a small frame of a fixed size at the lower right corner of the conversation.
	SlotAvatar = "avatar"
)

// WebSlots are the slots a web part may name, in the order the page lays them out.
var WebSlots = []string{SlotPanel, SlotBand, SlotAvatar}

// Bounds of a web part's declared height in CSS pixels, and of its files.
const (
	WebMinHeight = 24
	WebMaxHeight = 800
	// WebMaxBytes bounds the script and the style sheet, each.
	WebMaxBytes = 512 << 10
)

// WebPart is a plugin's web part as plugin.json declares it. Script and Style are slash-separated paths relative to the plugin's
// directory; Height is the frame's height for the avatar slot and the starting height for the others (0: the slot's default).
type WebPart struct {
	Script string `json:"script"`
	Style  string `json:"style,omitempty"`
	Slot   string `json:"slot"`
	Title  string `json:"title,omitempty"`
	Height int    `json:"height,omitempty"`
}

// readWeb reads the "web" field of a manifest: nil when there is none or the plugin's API is older than WebAPIVersion, an error when
// it is there and wrong.
func readWeb(raw json.RawMessage, api int) (*WebPart, error) {
	if len(raw) == 0 || string(raw) == "null" || api < WebAPIVersion {
		return nil, nil
	}
	var w WebPart
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, fmt.Errorf("web: %w", err)
	}
	if err := w.normalize(); err != nil {
		return nil, fmt.Errorf("web: %w", err)
	}
	return &w, nil
}

// normalize checks a web part and fills its defaults: the slot is panel when it names none, the title is cleaned to one line.
func (w *WebPart) normalize() error {
	w.Slot = strings.ToLower(strings.TrimSpace(w.Slot))
	if w.Slot == "" {
		w.Slot = SlotPanel
	}
	if !contains(WebSlots, w.Slot) {
		return fmt.Errorf("slot %q is not one of %s", w.Slot, strings.Join(WebSlots, ", "))
	}
	var err error
	if w.Script, err = webPath(w.Script, ".js"); err != nil {
		return fmt.Errorf("script: %w", err)
	}
	if w.Style != "" {
		if w.Style, err = webPath(w.Style, ".css"); err != nil {
			return fmt.Errorf("style: %w", err)
		}
	}
	if w.Height != 0 && (w.Height < WebMinHeight || w.Height > WebMaxHeight) {
		return fmt.Errorf("height %d is outside %d to %d", w.Height, WebMinHeight, WebMaxHeight)
	}
	w.Title = strings.Join(strings.Fields(w.Title), " ")
	if len(w.Title) > 80 {
		cut := 80
		for cut > 0 && !utf8.RuneStart(w.Title[cut]) {
			cut--
		}
		w.Title = w.Title[:cut]
	}
	return nil
}

// webPath checks a path of a web part's file: relative, slash-separated, inside the plugin's directory, with the given extension.
func webPath(p, ext string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("no file named")
	}
	if strings.Contains(p, "\\") || strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("%q is not a relative path with slashes", p)
	}
	c := path.Clean(p)
	if c == ".." || strings.HasPrefix(c, "../") {
		return "", fmt.Errorf("%q leads out of the plugin's directory", p)
	}
	if !strings.HasSuffix(strings.ToLower(c), ext) {
		return "", fmt.Errorf("%q is not a %s file", p, ext)
	}
	return c, nil
}

// WebFile reads a file of the plugin's web part (rel as WebPart names it) through the plugin's directory as a root: a link cannot lead
// out of it, and the file must be a regular file of at most WebMaxBytes.
func WebFile(dir, rel string) ([]byte, error) {
	b, err := readDocMax(dir, rel, WebMaxBytes)
	if err != nil {
		return nil, err
	}
	return b, nil
}
