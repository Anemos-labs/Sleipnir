package perm

import (
	"context"
	"testing"
)

// On a file system that ignores case (macOS's and Windows's by default) ~/.Sleipnir and .CLAUDE are the steering directories
// themselves, and the long s (U+017F) is an s: the rules that guard them hold for every spelling.
func TestSteeringRulesHoldForEveryCaseWhereNamesFoldCase(t *testing.T) {
	old := foldPathCase
	foldPathCase = true
	defer func() { foldPathCase = old }()
	f := newFixture(t)
	steer := []string{"Edit(./.sleipnir/**)", "Edit(./.claude/**)", "Edit(./.agents/skills/**)", "Edit(~/.sleipnir/**)", "Edit(~/.claude/**)"}
	e := f.engine(t, Config{Mode: ModeBypass, Tmp: t.TempDir(), Ask: steer})
	for _, p := range []string{f.home + "/.Sleipnir/config.json", f.root + "/.CLAUDE/settings.json", f.root + "/.Agents/Skills/x/SKILL.md",
		f.home + "/.ſleipnir/config.json"} {
		d := e.Check(context.Background(), Request{Agent: "be-1", Tool: "write", Paths: []string{p}, Writes: true})
		if outcome(d) == "allow" {
			t.Errorf("a write to %s was allowed", p)
		}
	}
	d := e.Check(context.Background(), Request{Agent: "be-1", Tool: "write", Paths: []string{f.root + "/src/a.go"}, Writes: true})
	if outcome(d) != "allow" {
		t.Errorf("an ordinary write: %s", d.Reason)
	}
}
