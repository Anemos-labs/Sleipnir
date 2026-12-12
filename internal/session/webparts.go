package session

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/tools"
)

// WebParts is what a host with a web page (`sleipnir web`) offers the agent that writes a plugin's web part (plugin.json "web",
// docs/PLUGINS.md): show it on the open pages from its directory and keep it in step with its files, look at what it drew and what
// it logged, and take it back. The sleipnir tool's ui action reaches it; a host without a page (the terminal chat) does not implement
// it.
type WebParts interface {
	// WebPartLoad shows the web part of the plugin in dir on every open page and pushes each later change of its files; it returns
	// what the agent is told, with what the part did when it first ran when a page is open.
	WebPartLoad(ctx context.Context, dir string) (string, error)
	// WebPartInspect says what the part id drew on an open page, the state it reported, and the console lines and errors of its
	// current version.
	WebPartInspect(ctx context.Context, id string) (string, error)
	// WebPartUnload takes back a part WebPartLoad showed.
	WebPartUnload(id string) (string, error)
	// WebPartList lists the parts the page shows.
	WebPartList() string
}

// ui runs the sleipnir tool's ui action: the web parts of plugins on the page of `sleipnir web`.
func (t harnessTool) ui(ctx context.Context, in harnessInput, cwd string, ask func(string) *tools.Result) *tools.Result {
	h := t.s.currentHost()
	w, ok := h.(WebParts)
	if h == nil || !ok {
		return tools.Errorf("ui: a plugin's web part runs on the page of the web interface (sleipnir web); this session has no page. " +
			"Write and check the plugin here (plugins op check), and run it in sleipnir web")
	}
	id := strings.TrimSpace(in.ID)
	switch op := strings.ToLower(strings.TrimSpace(in.Op)); op {
	case "", "list":
		return &tools.Result{Text: w.WebPartList()}
	case "load":
		src := strings.TrimSpace(in.Source)
		if src == "" {
			return tools.Errorf("ui load: source is the plugin's directory (with plugin.json and its web part)")
		}
		if !filepath.IsAbs(src) {
			src = filepath.Join(cwd, src)
		}
		if r := ask("show the web part of the plugin in " + clipLine(src, 200) + " on the page, and follow its files"); r != nil {
			return r
		}
		out, err := w.WebPartLoad(ctx, src)
		if err != nil {
			return tools.Errorf("ui load: %v", err)
		}
		return &tools.Result{Text: tools.SanitizeForTerminal(out)}
	case "inspect":
		if id == "" {
			return tools.Errorf("ui inspect: id is the plugin whose web part to look at (ui op list names them)")
		}
		out, err := w.WebPartInspect(ctx, id)
		if err != nil {
			return tools.Errorf("ui inspect: %v", err)
		}
		return &tools.Result{Text: tools.SanitizeForTerminal(out)}
	case "unload":
		if id == "" {
			return tools.Errorf("ui unload: id is the plugin whose loaded web part to take back")
		}
		if r := ask("take the web part of " + clipLine(id, 64) + " off the page"); r != nil {
			return r
		}
		out, err := w.WebPartUnload(id)
		if err != nil {
			return tools.Errorf("ui unload: %v", err)
		}
		return &tools.Result{Text: out}
	default:
		return tools.Errorf("ui: op is list, load, inspect or unload")
	}
}
