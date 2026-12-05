package perm

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The publish check is asked about each publishing command in the fork and github git modes, with the command's program,
// arguments, directories and heredoc text; its refusal holds in every permission mode, bypass and yolo included, and a command
// that does not publish never reaches it.
func TestPublishCheckSeesPublishingCommandsOnly(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	var seen []Publish
	check := func(p Publish) string {
		mu.Lock()
		seen = append(seen, p)
		mu.Unlock()
		if slices.Contains(p.Args, "secret-branch") || slices.ContainsFunc(p.Stdin, func(s string) bool { return strings.Contains(s, "PRIVATE") }) {
			return "it carries private text"
		}
		return ""
	}
	cases := []struct {
		git     string
		mode    Mode
		cmd     string
		asked   bool
		refused bool
	}{
		{GitFork, ModeYolo, "git push origin secret-branch", true, true},
		{GitFork, ModeBypass, "git push origin dev", true, false},
		{GitHub, ModeYolo, "gh pr create --title t --body-file - <<'EOF'\nPRIVATE words\nEOF", true, true},
		{GitHub, ModeYolo, "gh pr create --title t --body-file - <<'EOF'\nclean words\nEOF", true, false},
		{GitHub, ModeYolo, "cat <<'EOF' > notes.txt\nPRIVATE\nEOF\ngh pr comment 3 --body ok", true, false},
		{GitHub, ModeYolo, "gh api repos/o/r/issues -f title=x", true, false},
		{GitHub, ModeYolo, "gh pr view 3", false, false},
		{GitHub, ModeYolo, "git commit -m secret-branch", false, false},
		{GitHub, ModeYolo, "git status", false, false},
		{GitLocal, ModeYolo, "git push origin dev", false, true}, // the git mode refuses it before the check is asked
	}
	for _, c := range cases {
		seen = nil
		e := f.engine(t, Config{Mode: c.mode, Git: c.git, PublishCheck: check})
		d := e.Check(bg, f.request(bash(c.cmd)))
		if got := len(seen) > 0; got != c.asked {
			t.Errorf("%s %q: asked %v, want %v", c.git, c.cmd, got, c.asked)
		}
		if d.Allow == c.refused {
			t.Errorf("%s %q: allow %v (%s), want refused %v", c.git, c.cmd, d.Allow, d.Reason, c.refused)
		}
		if c.refused && c.git != GitLocal && !strings.HasPrefix(d.Reason, "publish guard: it carries private text") {
			t.Errorf("%q: reason %q does not name the publish guard", c.cmd, d.Reason)
		}
	}
}

// The check is told where the command runs: the request's directory, or where a cd on the line led.
func TestPublishCheckGetsTheCommandsDirectory(t *testing.T) {
	f := newFixture(t)
	var got Publish
	e := f.engine(t, Config{Mode: ModeBypass, Git: GitFork, PublishCheck: func(p Publish) string { got = p; return "" }})
	e.Check(bg, f.request(bash("cd sub && git push fork HEAD")))
	if want := filepath.Join(f.root, "sub"); !slices.Contains(got.Dirs, want) || got.Program != "git" || got.What != "git push" {
		t.Errorf("publish = %+v, want git push in %s", got, want)
	}
	e.Check(bg, f.request(bash("git push fork HEAD")))
	if len(got.Dirs) != 1 || got.Dirs[0] != f.root {
		t.Errorf("dirs = %v, want the workspace root", got.Dirs)
	}
}

// heredocBody reads the body of the named heredoc, honouring <<- tab stripping, and a here-string's word is its text.
func TestStdinTexts(t *testing.T) {
	line := "echo a <<X\nfirst\nX\ngh pr create --body-file - <<-'END'\n\tsecond line\n\tEND\n"
	if b, _, ok := heredocBody(line, strings.Index(line, "gh "), "END", true); !ok || b != "\tsecond line\n" {
		t.Errorf("body = %q %v", b, ok)
	}
	if b, _, ok := heredocBody(line, 0, "X", false); !ok || b != "first\n" {
		t.Errorf("body = %q %v", b, ok)
	}
}
