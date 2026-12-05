package perm

import (
	"os"
	"strings"
	"testing"
)

// TestMain judges pushes in the package's older tests as they were judged before git modes: those tests are about what a push
// risks, which the github mode still asks about.
func TestMain(m *testing.M) {
	unsetGitMode = GitHub
	os.Exit(m.Run())
}

// The git mode refuses publishing in every permission mode: local refuses pushes and gh writes, fork allows pushes but not gh
// writes, github leaves them to the mode and rules. Reads stay allowed.
func TestGitModeRefusesPublishingInEveryMode(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		git, cmd string
		mode     Mode
		refused  bool
	}{
		{GitLocal, "git push origin dev", ModeYolo, true},
		{GitLocal, "git -C sub push", ModeBypass, true},
		{GitLocal, "git -c user.name=x push origin HEAD", ModeBypass, true},
		{GitLocal, "cd sub && git push", ModeBypass, true},
		{GitLocal, "gh pr create --title t --body b", ModeYolo, true},
		{GitLocal, "gh -R o/r pr merge 3 --auto", ModeYolo, true},
		{GitLocal, "gh api -X POST repos/o/r/issues", ModeYolo, true},
		{GitLocal, "gh api repos/o/r/pulls -f title=x", ModeYolo, true},
		{GitLocal, "gh api graphql -f query='mutation { x }'", ModeYolo, true},
		{GitLocal, "gh repo create x --public", ModeYolo, true},
		{GitLocal, "gh gist create notes.txt", ModeYolo, true},
		{GitLocal, "git send-email x.patch", ModeYolo, true},
		{GitLocal, "git commit -m x", ModeBypass, false},
		{GitLocal, "git fetch origin", ModeBypass, false},
		{GitLocal, "gh pr view 3", ModeBypass, false},
		{GitLocal, "gh pr checks 3", ModeBypass, false},
		{GitLocal, "gh api repos/o/r/pulls", ModeBypass, false},
		{GitLocal, "gh run list", ModeBypass, false},
		{GitLocal, "gh api graphql -f query='query { viewer { login } }'", ModeBypass, false},
		{GitLocal, "gh api -X GET search/issues -f q=x", ModeBypass, false},
		{GitLocal, "gh api --method PATCH repos/o/r/pulls/3", ModeYolo, true},
		{GitLocal, "gh api -XDELETE repos/o/r/git/refs/heads/x", ModeYolo, true},
		{GitFork, "git push fork dev", ModeBypass, false},
		{GitFork, "gh repo fork --remote", ModeBypass, false},
		{GitFork, "gh pr create --fill", ModeYolo, true},
		{GitFork, "gh issue comment 3 -b x", ModeYolo, true},
		{GitHub, "git push origin dev", ModeBypass, false},
		{GitHub, "gh pr create --fill", ModeBypass, false},
	}
	for _, c := range cases {
		e := f.engine(t, Config{Mode: c.mode, Git: c.git})
		d := e.Check(bg, f.request(bash(c.cmd)))
		refused := !d.Allow && strings.Contains(d.Reason, "git mode is")
		if refused != c.refused {
			t.Errorf("%s / %s: %q: refused %v (allow %v: %s), want refused %v", c.git, c.mode, c.cmd, refused, d.Allow, d.Reason, c.refused)
		}
	}
}

// An unknown git mode is refused; an empty one is local.
func TestGitModeValues(t *testing.T) {
	if m, err := NormalGitMode(""); err != nil || m != GitLocal {
		t.Errorf("empty: %q %v", m, err)
	}
	if _, err := NormalGitMode("public"); err == nil {
		t.Error("an unknown mode was accepted")
	}
	if _, err := NewEngine(Config{Git: "public"}); err == nil {
		t.Error("the engine took an unknown mode")
	}
}
