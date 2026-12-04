package workspace

import (
	"path/filepath"
	"strings"
	"testing"
)

// A project with a submodule: the agents' trees hold the gitlink as an empty
// directory (their content is not fetched: that would need the network), nothing
// reports the empty directory as a change, and creating, diffing and committing
// work around it.
func TestSubmodulesAreCarriedAsGitlinksNotFetched(t *testing.T) {
	skipWithoutUnix(t)
	dir := newRepo(t)
	lib := filepath.Join(t.TempDir(), "lib")
	rawGit(t, filepath.Dir(lib), "init", "-q", "-b", "main", lib)
	writeFile(t, filepath.Join(lib, "lib.go"), "package lib\n")
	rawGit(t, lib, "add", "-A")
	rawGit(t, lib, "commit", "-qm", "lib")
	rawGit(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", lib, "vendor/lib")
	rawGit(t, dir, "commit", "-qm", "add a submodule")

	m := newManager(t, openRepo(t, dir))
	a := mustCreate(t, m, "a")
	b := mustCreate(t, m, "b")
	for _, tr := range []*Tree{a, b} {
		if !exists(filepath.Join(tr.Path, "vendor", "lib")) {
			t.Fatalf("%s: the submodule's directory is missing", tr.Agent)
		}
		if ch, err := tr.Changed(tctx(t)); err != nil || len(ch) != 0 {
			t.Fatalf("%s: a fresh tree reports changes: %v, %v", tr.Agent, ch, err)
		}
		if dirty, err := tr.Dirty(tctx(t)); err != nil || dirty {
			t.Fatalf("%s: a fresh tree is dirty: %v, %v", tr.Agent, dirty, err)
		}
	}
	edit(t, a, "a.txt", "a\n")
	edit(t, b, "b.txt", "b\n")
	for _, tr := range []*Tree{a, b} {
		patch, err := tr.Diff(tctx(t))
		if err != nil || strings.Contains(patch, "Subproject") || !strings.Contains(patch, tr.Agent+".txt") {
			t.Fatalf("%s: Diff: %v\n%s", tr.Agent, err, patch)
		}
		sha, err := tr.Commit(tctx(t), tr.Agent)
		if err != nil {
			t.Fatal(err)
		}
		ls, err := tr.Repo().Git(tctx(t), "ls-tree", sha, "vendor/lib")
		if err != nil || !strings.Contains(ls.Stdout, "160000") {
			t.Fatalf("%s: the gitlink must survive the commit: %q, %v", tr.Agent, ls.Stdout, err)
		}
	}
	for _, tr := range []*Tree{a, b} {
		if err := tr.Remove(tctx(t), true); err != nil {
			t.Fatalf("Remove %s: %v", tr.Agent, err)
		}
	}
}
