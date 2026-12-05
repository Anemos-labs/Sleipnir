package gitx

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A git older than 2.36 (Ubuntu 22.04 has 2.34; MinGitVersion is 2.31) refuses `worktree list -z`. The list is read from its
// one-record-per-line output instead, so creating, listing and pruning worktrees keep working there.
func TestWorktreesAreListedByAGitWithoutDashZ(t *testing.T) {
	skipWithoutUnix(t)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip(err)
	}
	dir := newRepo(t)
	wrap := filepath.Join(t.TempDir(), "git")
	script := "#!/bin/sh\n" +
		"for a in \"$@\"; do [ \"$a\" = list ] && list=1; [ \"$a\" = -z ] && z=1; done\n" +
		"if [ -n \"$list\" ] && [ -n \"$z\" ]; then echo \"error: unknown switch \\`z'\" >&2; exit 129; fi\n" +
		"exec " + real + " \"$@\"\n"
	if err := os.WriteFile(wrap, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "wt")
	rawGit(t, dir, "worktree", "add", "-q", "-b", "side", other)
	r := openRepo(t, dir, WithGitPath(wrap))
	list, err := r.Worktrees(ctxT(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[1].Branch != "side" || list[0].Branch != "main" {
		t.Fatalf("worktrees %+v", list)
	}
	if got, _ := filepath.EvalSymlinks(list[1].Path); got != other {
		if want, _ := filepath.EvalSymlinks(other); got != want {
			t.Errorf("path %q, want %q", list[1].Path, other)
		}
	}
}

// A tag with the branch's name does not change the branch's name: git's short form would be "heads/feat/x", and a tree checked against
// its own branch would refuse every commit.
func TestBranchIsItsNameWhenATagSharesIt(t *testing.T) {
	dir := newRepo(t)
	rawGit(t, dir, "checkout", "-q", "-b", "feat/x")
	rawGit(t, dir, "tag", "feat/x")
	b, err := openRepo(t, dir).Branch(ctxT(t))
	if err != nil || b != "feat/x" {
		t.Fatalf("Branch() = %q, %v", b, err)
	}
}
