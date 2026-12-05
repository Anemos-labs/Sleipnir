package workspace

import (
	"strings"
	"testing"
)

func TestSmokeHappyPath(t *testing.T) {
	dir := newRepo(t)
	repo := openRepo(t, dir)
	m := newManager(t, repo)
	log := &eventLog{}
	m.OnEvent = log.fn()

	a := mustCreate(t, m, "be-1")
	b := mustCreate(t, m, "fe-1")
	if a.Base != b.Base || a.Branch != "sleipnir/s1/be-1" {
		t.Fatalf("trees: %+v %+v", a, b)
	}
	edit(t, a, "internal/util/util.go", "package util\n\nfunc Add(a, b int) int { return a + b }\n\nfunc Sub(a, b int) int { return a - b }\n")
	edit(t, b, "docs/guide.md", "# guide\n\nline one\nline two\nline three\nline four\nline five\nline six\n")

	changed, err := a.Changed(tctx(t))
	if err != nil || len(changed) != 1 || changed[0] != "internal/util/util.go" {
		t.Fatalf("Changed = %v, %v", changed, err)
	}

	patch, err := b.Diff(tctx(t))
	if err != nil || !strings.Contains(patch, "docs/guide.md") {
		t.Fatalf("Diff: %q, %v", patch, err)
	}
	if _, err := b.Commit(tctx(t), "T2 docs"); err != nil {
		t.Fatal(err)
	}
	if got := log.count(EventCommit); got != 1 {
		t.Fatalf("events: %v", log.types())
	}
	// uncommitted and unmerged work is refused without force
	if err := a.Remove(tctx(t), false); err == nil {
		t.Fatal("Remove of a tree with uncommitted work")
	}
	if err := b.Remove(tctx(t), false); err == nil {
		t.Fatal("Remove of a tree with unmerged commits")
	}
	if err := a.Remove(tctx(t), true); err != nil {
		t.Fatal(err)
	}
	if err := b.Remove(tctx(t), true); err != nil {
		t.Fatal(err)
	}
}
