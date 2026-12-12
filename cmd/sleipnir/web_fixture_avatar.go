package main

import (
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/web/plugweb"
)

// avatar makes the scenario of an agent that extends the page it runs on. The session waits for the person (with the page open, so
// that the part is seen arriving); asked for a face that speaks when it does ("add a talking avatar"), the main agent
// writes the talking avatar plugin (plugweb.Example) into the project, shows it on the page with the sleipnir tool's ui action, looks
// at what it drew, changes its colour (the page swaps the part in place) and answers at length, so that the face speaks.
func (fx *webFixture) avatar() (fixtureScenario, error) {
	project := filepath.Join(fx.dir, "avatar")
	if err := writeProject(project, map[string]string{"README.md": "# A project\n"}, true); err != nil {
		return fixtureScenario{}, err
	}
	files := map[string]string{}
	err := fs.WalkDir(plugweb.Example(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(plugweb.Example(), p)
		files["plugins/talking-avatar/"+p] = string(b)
		return err
	})
	if err != nil {
		return fixtureScenario{}, err
	}
	css := files["plugins/talking-avatar/web/avatar.css"]
	var st steps
	base := fx.serve(project, func(c *mock.Call) mock.Reply {
		if isJudge(c) {
			return judgeDone
		}
		if strings.Contains(c.LastUser(), "<compactor-task>") {
			return mock.Reply{Text: `{"keep_from":"t1","spine":[],"mask":[],"notes":[],"promote":[]}`}
		}
		if c.Messages[len(c.Messages)-1].Role != "tool" && !strings.Contains(c.LastUser(), "avatar") {
			return mock.Reply{Text: "The face in the corner speaks whenever I write. Ask me anything and watch it talk: each vowel opens its mouth, and its outline warms while I work."}
		}
		switch st.next("main") {
		case 0:
			return mock.Reply{Text: "A plugin with a web part in the avatar slot: first its manifest.", ToolCalls: []mock.ToolCall{
				fixtureCall("w1", "write", map[string]any{"path": "plugins/talking-avatar/plugin.json", "content": files["plugins/talking-avatar/plugin.json"]})}}
		case 1:
			return mock.Reply{Text: "The face and its style.", ToolCalls: []mock.ToolCall{
				fixtureCall("w2", "write", map[string]any{"path": "plugins/talking-avatar/web/avatar.js", "content": files["plugins/talking-avatar/web/avatar.js"]}),
				fixtureCall("w3", "write", map[string]any{"path": "plugins/talking-avatar/web/avatar.css", "content": strings.Replace(css, "stroke:var(--accent,#7aa2f7)", "stroke:var(--info,#7dcfff)", 1)})}}
		case 2:
			return mock.Reply{Text: "The sleipnir tool shows it on the page.", ToolCalls: []mock.ToolCall{
				fixtureCall("g1", "tools", map[string]any{"action": "load", "group": "harness"})}}
		case 3:
			return mock.Reply{Text: "Showing it on this page.", ToolCalls: []mock.ToolCall{
				fixtureCall("u1", "sleipnir", map[string]any{"action": "ui", "op": "load", "source": "plugins/talking-avatar"})}}
		case 4:
			return mock.Reply{Text: "Its outline should take the accent colour: changing the style, which the page swaps in place.", ToolCalls: []mock.ToolCall{
				fixtureCall("w4", "write", map[string]any{"path": "plugins/talking-avatar/web/avatar.css", "content": css})}}
		case 5:
			return mock.Reply{Text: "Looking at it again.", ToolCalls: []mock.ToolCall{
				fixtureCall("u2", "sleipnir", map[string]any{"action": "ui", "op": "inspect", "id": "talking-avatar"})}}
		}
		return mock.Reply{Text: "The avatar is in the lower right corner of the conversation, and it runs without errors. While I write, its mouth follows my words: " +
			"open on vowels, half open on consonants, shut on spaces. Its outline turns warm while I work, it names the tool I run, and its voice button reads each finished sentence aloud. " +
			"It lives in plugins/talking-avatar: change its files and the page swaps it in place. To keep it after this server stops, install it with the sleipnir tool and turn it on."}
	}, nil)
	return fixtureScenario{name: "avatar", project: project, base: base,
		args: []string{"--cwd", project, "--mode", "bypass"}}, nil
}
