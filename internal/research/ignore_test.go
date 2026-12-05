package research

import (
	"os/exec"
	"strings"
	"testing"
)

// A research run is never part of the project's commits: git does not list its files, the question in its brief included.
func TestResearchRunsAreIgnoredByGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if _, err := NewStore(root).Create("What did the person ask, verbatim?", "quick", ModeReport, ""); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("git", "-C", root, "status", "--porcelain", "--untracked-files=all").CombinedOutput()
	if err != nil {
		t.Fatalf("git status: %v %s", err, out)
	}
	if s := strings.TrimSpace(string(out)); s != "" {
		t.Errorf("git sees research files:\n%s", s)
	}
}
