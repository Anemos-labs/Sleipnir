package wire

// BrowserState is GET /api/sessions/{id}/browser: whether the session's browser runs, its tabs, the tab the person sees
// (focus: the one acted in last), and when the newest screenshot an agent took was taken. Off is true when the browser
// plugin is off in the session.
type BrowserState struct {
	Off     bool         `json:"off,omitempty"`
	Running bool         `json:"running"`
	Program string       `json:"program,omitempty"`
	Offline bool         `json:"offline,omitempty"`
	Focus   string       `json:"focus,omitempty"`
	Tabs    []BrowserTab `json:"tabs"`
	ShotAt  string       `json:"shotAt,omitempty"`
}

// BrowserTab is one tab: its id, page, viewport, the agent that opened it, the agent (or "you") that acted in it last, with
// what and when.
type BrowserTab struct {
	ID      string `json:"id"`
	URL     string `json:"url"`
	Title   string `json:"title,omitempty"`
	Owner   string `json:"owner"`
	Agent   string `json:"agent"`
	Action  string `json:"action,omitempty"`
	ActedAt string `json:"actedAt,omitempty"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Mobile  bool   `json:"mobile,omitempty"`
}

// BrowserNavigate is POST /api/sessions/{id}/browser/navigate: the person opens url in tab (the focused tab when empty), or
// goes back, forward or reloads (action), or only shows tab (action "focus").
type BrowserNavigate struct {
	Tab    string `json:"tab,omitempty"`
	URL    string `json:"url,omitempty"`
	Action string `json:"action,omitempty"`
}

// BrowserPoint is POST /api/sessions/{id}/browser/point: the person points at a spot (w and h zero) or a box of tab, in CSS
// pixels of its viewport, with a note.
type BrowserPoint struct {
	Tab  string  `json:"tab,omitempty"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w,omitempty"`
	H    float64 `json:"h,omitempty"`
	Note string  `json:"note,omitempty"`
}

// BrowserPointed answers a BrowserPoint: the message that carries the pointing (the page, the element there, and the crop
// attached as an image token), which the page sends like any message the person writes.
type BrowserPointed struct {
	Text string `json:"text"`
}
