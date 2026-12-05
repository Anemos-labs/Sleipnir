package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/gitx"
)

// ---- a queue after a crash -------------------------------------------------

// ---- queue outcomes that are not merges ------------------------------------

// ---- manager -----------------------------------------------------------------

func TestManagerDefaultsAndMissingDir(t *testing.T) {
	dir := newRepo(t)
	repo := openRepo(t, dir)
	if _, err := (&Manager{Repo: repo}).Create(tctx(t), "a", CreateOptions{}); !errors.Is(err, ErrBadName) {
		t.Fatalf("a manager without Dir: %v", err)
	}
	m := &Manager{Repo: repo, Dir: filepath.Join(t.TempDir(), "trees"), Clock: testClock()} // no Prefix
	a := mustCreate(t, m, "a")
	if a.Branch != "sleipnir/a" {
		t.Fatalf("default prefix: branch %q", a.Branch)
	}
	if _, err := repo.BranchSHA(tctx(t), "sleipnir/a"); err != nil {
		t.Fatal(err)
	}
	if err := a.Remove(tctx(t), false); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Manager{Repo: repo, Dir: t.TempDir(), Prefix: "a/../b"}).Create(tctx(t), "x", CreateOptions{}); !errors.Is(err, ErrBadName) {
		t.Fatalf("a bad prefix: %v", err)
	}
}

func TestListLabelsTheOwnerOfEachTree(t *testing.T) {
	dir := newRepo(t)
	repo := openRepo(t, dir)
	m := newManager(t, repo)
	live := mustCreate(t, m, "live")
	gone := mustCreate(t, m, "gone")
	elsewhere := mustCreate(t, m, "elsewhere")
	orphan(t, gone)
	mk, err := readMarker(elsewhere.repo.GitDir())
	if err != nil {
		t.Fatal(err)
	}
	mk.BootID = "another-boot"
	must(t, writeMarker(elsewhere.repo.GitDir(), *mk))
	// Recorded by a version without owner locks: the boot id alone cannot tell.
	dropOwnerLock(elsewhere.repo.GitDir())
	must(t, os.Remove(filepath.Join(elsewhere.repo.GitDir(), ownerLockFile)))

	infos, err := m.List(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	owners := map[string]string{}
	for _, in := range infos {
		owners[in.Agent] = in.Owner
	}
	if owners["live"] != "alive" || owners["gone"] != "dead" || owners["elsewhere"] != "unknown" || len(owners) != 3 {
		t.Fatalf("owners: %v", owners)
	}
	_ = live
}

func TestCreateRefusesNamesThatAreTakenInWaysItCannotClear(t *testing.T) {
	dir := newRepo(t)
	repo := openRepo(t, dir)
	m := newManager(t, repo)
	mustCreate(t, m, "warmup")

	// the branch is checked out in a worktree somebody else made
	theirs := filepath.Join(t.TempDir(), "their-tree")
	rawGit(t, dir, "worktree", "add", "-q", "-b", "sleipnir/s1/x", theirs)
	if _, err := m.Create(tctx(t), "x", CreateOptions{}); !errors.Is(err, ErrExists) || !strings.Contains(err.Error(), "checked out") {
		t.Fatalf("Create over a branch checked out elsewhere: %v", err)
	}
	if !exists(theirs) {
		t.Fatal("the other worktree was disturbed")
	}

	// a registration at our path whose directory is gone, made by somebody else
	// (no marker of ours): not ours to clear
	yPath := filepath.Join(m.TreesDir(), "y")
	rawGit(t, dir, "worktree", "add", "-q", "--detach", yPath)
	must(t, os.RemoveAll(yPath))
	if _, err := m.Create(tctx(t), "y", CreateOptions{}); !errors.Is(err, ErrExists) || !strings.Contains(err.Error(), "not ours") {
		t.Fatalf("Create over a foreign stale registration: %v", err)
	}
}

// ---- removal -------------------------------------------------------------------

// `git worktree lock` can be run by any process in the tree, and makes git refuse
// to remove it. It must not make the tree unremovable for the manager that owns it
// (a clean, merged tree goes away quietly; a forced removal always works).
func TestATreeLockedByItsAgentCanStillBeRemoved(t *testing.T) {
	dir := newRepo(t)
	repo := openRepo(t, dir)
	m := newManager(t, repo)
	a := mustCreate(t, m, "a")
	b := mustCreate(t, m, "b")
	for _, tr := range []*Tree{a, b} {
		rawGit(t, tr.Path, "worktree", "lock", "--reason", "the agent says so", ".")
	}
	if err := a.Remove(tctx(t), false); err != nil {
		t.Fatalf("Remove of a clean locked tree: %v", err)
	}
	if err := b.Remove(tctx(t), true); err != nil {
		t.Fatalf("forced Remove of a locked tree: %v", err)
	}
	for _, tr := range []*Tree{a, b} {
		if exists(tr.Path) {
			t.Fatalf("%s survived", tr.Path)
		}
	}
	wts, _ := repo.Worktrees(tctx(t))
	if len(wts) != 1 {
		t.Fatalf("registrations left: %+v", wts)
	}
	admins, _ := os.ReadDir(filepath.Join(repo.CommonDir(), "worktrees"))
	if len(admins) != 0 {
		t.Fatalf("administrative directories left: %v", admins)
	}
	// and a locked, abandoned one is pruned like any other
	c := mustCreate(t, m, "c")
	rawGit(t, c.Path, "worktree", "lock", ".")
	orphan(t, c)
	fresh := &Manager{Repo: repo, Dir: m.Dir, Prefix: "sleipnir/s1", Clock: testClock()}
	rep, err := fresh.Prune(tctx(t), PruneOptions{})
	if err != nil || exists(c.Path) || len(rep.Removed) != 1 {
		t.Fatalf("Prune of a locked stale tree: %+v, %v", rep, err)
	}
}

// ---- Prune's refusals --------------------------------------------------------

func TestPruneKeepsWhatItCannotSalvageSafely(t *testing.T) {
	dir := newRepo(t)
	repo := openRepo(t, dir)
	m := newManager(t, repo)
	m.MaxFileBytes = 2000

	big := mustCreate(t, m, "big")
	edit(t, big, "dump.bin", strings.Repeat("x", 5000))
	detached := mustCreate(t, m, "detached", CreateOptions{Detach: true})
	edit(t, detached, "wip.txt", "wip\n")
	orphan(t, big)
	orphan(t, detached)

	fresh := &Manager{Repo: repo, Dir: m.Dir, Prefix: "sleipnir/s1", Clock: testClock(), MaxFileBytes: 2000}
	dry, err := fresh.Prune(tctx(t), PruneOptions{Salvage: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(dry.Removed) == 0 || !strings.Contains(dry.Removed[0].Reason, "would salvage") {
		t.Fatalf("dry run: %+v", dry)
	}
	rep, err := fresh.Prune(tctx(t), PruneOptions{Salvage: true})
	if err != nil {
		t.Fatal(err)
	}
	reasons := map[string]string{}
	for _, k := range rep.Kept {
		reasons[k.Agent] = k.Reason
	}
	if !strings.Contains(reasons["big"], "salvage failed") || !strings.Contains(reasons["detached"], "detached") {
		t.Fatalf("Kept: %+v", rep.Kept)
	}
	if !exists(filepath.Join(big.Path, "dump.bin")) || !exists(filepath.Join(detached.Path, "wip.txt")) {
		t.Fatal("work that could not be salvaged was deleted")
	}
}

// ---- conflicts -------------------------------------------------------------------

// ---- trees -----------------------------------------------------------------------

func TestDiffRefusesToReturnACutPatch(t *testing.T) {
	dir := newRepo(t)
	m := newManager(t, openRepo(t, dir))
	m.MaxDiffBytes = 200
	a := mustCreate(t, m, "a")
	edit(t, a, "big.txt", strings.Repeat("a long line of text\n", 100))
	if _, err := a.Diff(tctx(t)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Diff over the cap: %v", err)
	}
	d, err := a.DiffWith(tctx(t), gitx.DiffOptions{MaxPatchBytes: 200})
	if err != nil || !d.Truncated {
		t.Fatalf("DiffWith reports the cut: %+v, %v", d, err)
	}
}

// ---- copy mode ---------------------------------------------------------------------

func TestCopyModeRefusesWhatIsNotItsToUse(t *testing.T) {
	skipWithoutUnix(t)
	plain := newPlainDir(t)

	// the source is a file, not a directory
	file := filepath.Join(t.TempDir(), "afile")
	writeFile(t, file, "x")
	if _, err := newCopyManager(t, file).Create(tctx(t), "a", CreateOptions{}); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("copy mode over a file: %v", err)
	}
	if _, err := (&Manager{Dir: filepath.Join(t.TempDir(), "t")}).Create(tctx(t), "a", CreateOptions{}); !errors.Is(err, ErrBadName) {
		t.Fatalf("copy mode without a source: %v", err)
	}

	// a snapshot made for one source is not reused for another
	m := newCopyManager(t, plain)
	mustCreate(t, m, "a")
	other := newPlainDir(t)
	m2 := &Manager{Source: other, Dir: m.Dir, Prefix: "sleipnir/s1", Clock: testClock()}
	if _, err := m2.Create(tctx(t), "b", CreateOptions{}); !errors.Is(err, ErrExists) {
		t.Fatalf("a snapshot of another directory: %v", err)
	}

	// a directory that merely has the snapshot's name is not ours
	stray := filepath.Join(t.TempDir(), "trees")
	must(t, os.MkdirAll(filepath.Join(stray, shadowName, "keep"), 0o755))
	writeFile(t, filepath.Join(stray, shadowName, "keep", "precious.txt"), "do not touch\n")
	m3 := &Manager{Source: plain, Dir: stray, Prefix: "sleipnir/s1", Clock: testClock()}
	if _, err := m3.Create(tctx(t), "a", CreateOptions{}); err == nil {
		t.Fatal("copy mode used a directory that is not its snapshot")
	}
	if readFile(t, filepath.Join(stray, shadowName, "keep", "precious.txt")) != "do not touch\n" {
		t.Fatal("copy mode touched a directory that is not its own")
	}
	// Close with force removes our snapshot, and only ours
	if err := m.Close(tctx(t), true); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if exists(filepath.Join(m.TreesDir(), shadowName)) {
		t.Fatal("Close(force) left the snapshot")
	}
	if err := m3.Close(tctx(t), true); err == nil || !exists(filepath.Join(stray, shadowName, "keep")) {
		t.Fatalf("Close removed something that is not a snapshot of ours: %v", err)
	}
}

// A process that dies in the middle of a git command leaves its lock file, and git
// never removes one by itself. The next session adopting the dead one's tree finds
// it usable rather than refusing every write.
func TestAdoptingADeadOwnersTreeClearsItsStaleIndexLock(t *testing.T) {
	dir := newRepo(t)
	repo := openRepo(t, dir)
	m := newManager(t, repo)
	a := mustCreate(t, m, "a")
	edit(t, a, "a.txt", "work in progress\n")
	lock := filepath.Join(a.repo.GitDir(), "index.lock")
	writeFile(t, lock, "")
	orphan(t, a)

	fresh := &Manager{Repo: repo, Dir: m.Dir, Prefix: "sleipnir/s1", Clock: testClock()}
	adopted, err := fresh.Create(tctx(t), "a", CreateOptions{Reuse: true})
	if err != nil {
		t.Fatalf("adopt: %v", err)
	}
	if exists(lock) {
		t.Fatal("the dead process's lock file is still there")
	}
	if sha, err := adopted.Commit(tctx(t), "saved after the crash"); err != nil || sha == "" {
		t.Fatalf("Commit in the adopted tree: %q, %v", sha, err)
	}
	// a tree whose owner is alive keeps whatever lock it holds: it may be real
	live := mustCreate(t, m, "live")
	liveLock := filepath.Join(live.repo.GitDir(), "index.lock")
	writeFile(t, liveLock, "")
	if _, err := (&Manager{Repo: repo, Dir: m.Dir, Prefix: "sleipnir/s1", Clock: testClock()}).Create(tctx(t), "live", CreateOptions{Reuse: true}); !errors.Is(err, ErrExists) {
		t.Fatalf("adopting a live tree: %v", err)
	}
	if !exists(liveLock) {
		t.Fatal("the lock of a live tree was removed")
	}
	must(t, os.Remove(liveLock))
}

// Commits made on a detached HEAD are on no branch: the tree's HEAD and reflog are
// their only reference, so a prune without Force keeps the tree.
func TestPruneKeepsATreeWhoseDetachedHeadHoldsCommits(t *testing.T) {
	dir := newRepo(t)
	repo := openRepo(t, dir)
	m := newManager(t, repo)
	detached := mustCreate(t, m, "detached", CreateOptions{Detach: true})
	edit(t, detached, "work.txt", "work\n")
	rawGit(t, detached.Path, "add", "-A")
	rawGit(t, detached.Path, "commit", "-qm", "work on no branch")
	orphan(t, detached)

	fresh := &Manager{Repo: repo, Dir: m.Dir, Prefix: "sleipnir/s1", Clock: testClock()}
	rep, err := fresh.Prune(tctx(t), PruneOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(detached.Path, "work.txt")) {
		t.Fatalf("a tree whose HEAD holds the only reference to a commit was removed: %+v", rep)
	}
	if len(rep.Kept) != 1 || !strings.Contains(rep.Kept[0].Reason, "on no branch") {
		t.Fatalf("Kept: %+v", rep.Kept)
	}
}

// A .git that the agent replaced with a symlink is not written through: deleting
// the tree replaces the link, and what it pointed at is untouched.
func TestDeletingATreeDoesNotWriteThroughItsGitSymlink(t *testing.T) {
	dir := newRepo(t)
	repo := openRepo(t, dir)
	m := newManager(t, repo)
	tr := mustCreate(t, m, "linked")
	victim := filepath.Join(t.TempDir(), "victim")
	must(t, os.WriteFile(victim, []byte("precious\n"), 0o644))
	must(t, os.Remove(filepath.Join(tr.Path, ".git")))
	must(t, os.Symlink(victim, filepath.Join(tr.Path, ".git")))
	_ = tr.Remove(tctx(t), true)
	if got, err := os.ReadFile(victim); err != nil || string(got) != "precious\n" {
		t.Fatalf("the file the .git symlink named was overwritten: %q, %v", got, err)
	}
}

// A marker is a small regular file: a link (to a device, a FIFO, a large file) is not read, and neither is a file past the bound.
func TestReadMarkerIsBounded(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink("/dev/zero", filepath.Join(dir, markerFile)); err == nil {
		if _, err := readMarker(dir); err == nil || errors.Is(err, errNoMarker) {
			t.Errorf("a marker that links to a device: %v", err)
		}
		os.Remove(filepath.Join(dir, markerFile))
	}
	if err := os.WriteFile(filepath.Join(dir, markerFile), []byte(strings.Repeat(" ", maxMarker+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readMarker(dir); err == nil {
		t.Error("an oversized marker was read")
	}
}

// A detached tree whose HEAD was pointed at a branch commits nothing: the commit would move that branch.
func TestDetachedTreeRefusesToCommitOnABranch(t *testing.T) {
	dir := newRepo(t)
	m := newManager(t, openRepo(t, dir))
	d := mustCreate(t, m, "detached", CreateOptions{Detach: true})
	rawGit(t, d.Path, "checkout", "-q", "-b", "taken")
	edit(t, d, "x.txt", "x\n")
	if _, err := d.Commit(tctx(t), "x"); err == nil || !strings.Contains(err.Error(), "detach HEAD again") {
		t.Fatalf("Commit on a branch from a detached tree: %v", err)
	}
	rawGit(t, d.Path, "checkout", "-q", "--detach")
	if _, err := d.Commit(tctx(t), "x"); err != nil {
		t.Fatalf("Commit once detached again: %v", err)
	}
}

// A tree whose .git file was pointed at another repository is not adopted: the registration verified is the repository used.
func TestAdoptRefusesATreeWhoseGitFileNamesAnotherRepository(t *testing.T) {
	dir := newRepo(t)
	repo := openRepo(t, dir)
	m := newManager(t, repo)
	a := mustCreate(t, m, "a")
	orphan(t, a)
	other := newRepo(t)
	writeFile(t, filepath.Join(a.Path, ".git"), "gitdir: "+filepath.Join(other, ".git")+"\n")
	fresh := &Manager{Repo: repo, Dir: m.Dir, Prefix: "sleipnir/s1", Clock: testClock()}
	if _, err := fresh.Create(tctx(t), "a", CreateOptions{Reuse: true}); err == nil {
		t.Fatal("a tree opening another repository was adopted")
	}
}

// KeepUnmerged removes only what holds nothing of its own: a clean tree whose branch has no commit of its own goes, with its
// branch; a tree with uncommitted changes and a tree whose branch holds a commit that exists nowhere else stay, as they are.
func TestPruneKeepUnmergedRemovesOnlyEmptyTrees(t *testing.T) {
	dir := newRepo(t)
	repo := openRepo(t, dir)
	m := newManager(t, repo)
	empty := mustCreate(t, m, "empty")
	dirty := mustCreate(t, m, "dirty")
	edit(t, dirty, "wip.txt", "unsaved\n")
	committed := mustCreate(t, m, "committed")
	edit(t, committed, "done.txt", "done\n")
	rawGit(t, committed.Path, "add", "-A")
	rawGit(t, committed.Path, "commit", "-qm", "work of its own")
	for _, tr := range []*Tree{empty, dirty, committed} {
		orphan(t, tr)
	}
	fresh := &Manager{Repo: repo, Dir: m.Dir, Prefix: "sleipnir/s1", Clock: testClock()}
	rep, err := fresh.Prune(tctx(t), PruneOptions{KeepUnmerged: true})
	if err != nil {
		t.Fatal(err)
	}
	if exists(empty.Path) {
		t.Errorf("the empty tree was kept: %+v", rep)
	}
	if _, err := repo.BranchSHA(tctx(t), empty.Branch); err == nil {
		t.Errorf("the empty tree's branch was kept")
	}
	if !exists(filepath.Join(dirty.Path, "wip.txt")) || !exists(filepath.Join(committed.Path, "done.txt")) {
		t.Fatalf("a tree with work was removed: %+v", rep)
	}
	if len(rep.Kept) != 2 {
		t.Errorf("Kept: %+v", rep.Kept)
	}
}
