package session_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/gitx"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/workspace"
)

// ageAll sets the modification time of everything under dir (links not followed) to at.
func ageAll(t *testing.T, dir string, at time.Time) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink != 0 {
			return err
		}
		return os.Chtimes(p, at, at)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// fakeSession records a session directory with an event log and a scratch file, last written at.
func fakeSession(t *testing.T, home, id string, at time.Time) string {
	t.Helper()
	dir := filepath.Join(session.SessionsDir(home), id)
	if err := os.MkdirAll(filepath.Join(dir, "tmp", "go-build"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(`{"type":"session.start"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tmp", "go-build", "obj"), []byte(strings.Repeat("x", 4096)), 0o600); err != nil {
		t.Fatal(err)
	}
	ageAll(t, dir, at)
	return dir
}

// The cleanup of the data directory: asked to (Sessions), an old session goes and the newest are kept; the scratch directory of a
// session nobody holds is emptied once it has gone a day unwritten, and the worktrees of a session that is gone are released, their
// unsaved edits committed onto their branches first, in the data directory and in the cache directory of earlier versions alike. A
// tree whose owner is running is left as it is. A dry run measures all of that and changes nothing, and without Sessions no session
// is deleted.
func TestStorageCleanupRemovesWhatIsOldAndKeepsTheWork(t *testing.T) {
	t.Setenv("SLEIPNIR_HOME", "")
	ctx := context.Background()
	repo := isoRepo(t)
	home := t.TempDir()
	now := time.Now()
	old := now.Add(-60 * 24 * time.Hour)

	oldSess := fakeSession(t, home, "20260101-000000-aaaaaa", old)
	keptSess := fakeSession(t, home, "20260102-000000-bbbbbb", old.Add(time.Hour)) // among the newest two: kept, its scratch emptied
	freshSess := fakeSession(t, home, "20260103-000000-cccccc", now.Add(-time.Hour))

	r, err := gitx.Open(repo)
	if err != nil {
		t.Fatal(err)
	}
	makeTree := func(top, sid string) *workspace.Tree {
		m := &workspace.Manager{Repo: r, Dir: filepath.Join(top, sid), Prefix: "sleipnir/" + sid}
		tr, err := m.Create(ctx, "be-1", workspace.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return tr
	}
	legacy := filepath.Join(home, ".cache", "sleipnir", "worktrees")
	gone := makeTree(session.WorktreesDir(home), "20250101-000000-dddddd")
	goneOld := makeTree(legacy, "20250102-000000-eeeeee")
	running := makeTree(session.WorktreesDir(home), "20250103-000000-ffffff")
	for _, tr := range []*workspace.Tree{gone, goneOld} {
		if err := os.WriteFile(filepath.Join(tr.Path, "wip.txt"), []byte("unsaved work of "+tr.Branch+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		crash(t, repo, tr.Path)
	}
	for _, tr := range []*workspace.Tree{gone, goneOld, running} {
		ageAll(t, filepath.Dir(tr.Path), old)
	}

	opts := session.CleanOptions{Sessions: true, OlderThan: 30 * 24 * time.Hour, Keep: 2, Now: now}
	auto := opts
	auto.Sessions, auto.DryRun = false, true
	if plan, err := session.CleanStorage(ctx, home, auto); err != nil || len(plan.Sessions.Delete) != 0 {
		t.Fatalf("without Sessions a session is planned for deletion: %v %v", plan.Sessions.Delete, err)
	}
	dry := opts
	dry.DryRun = true
	plan, err := session.CleanStorage(ctx, home, dry)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Sessions.Delete) != 1 || plan.Sessions.Delete[0].ID != filepath.Base(oldSess) || plan.Scratch != 1 || len(plan.Trees) != 3 || plan.Freed() == 0 {
		t.Fatalf("dry run: %d sessions, %d scratch, trees %v, %d bytes", len(plan.Sessions.Delete), plan.Scratch, plan.Trees, plan.Freed())
	}
	for _, p := range []string{oldSess, filepath.Join(keptSess, "tmp", "go-build", "obj"), gone.Path, goneOld.Path} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("a dry run removed %s", p)
		}
	}

	rep, err := session.CleanStorage(ctx, home, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Errors) > 0 {
		t.Errorf("errors: %v", rep.Errors)
	}
	if _, err := os.Stat(oldSess); !os.IsNotExist(err) {
		t.Errorf("the old session is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(keptSess, "events.jsonl")); err != nil {
		t.Errorf("the newest old session was deleted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(keptSess, "tmp")); !os.IsNotExist(err) {
		t.Errorf("the scratch directory of an idle session was not emptied: %v", err)
	}
	if _, err := os.Stat(filepath.Join(freshSess, "tmp", "go-build", "obj")); err != nil {
		t.Errorf("the scratch directory of a session written an hour ago was emptied: %v", err)
	}
	for _, tr := range []*workspace.Tree{gone, goneOld} {
		if _, err := os.Stat(tr.Path); !os.IsNotExist(err) {
			t.Errorf("the tree of a session that is gone is still there: %s", tr.Path)
		}
		if got := git(t, repo, "show", tr.Branch+":wip.txt"); got != "unsaved work of "+tr.Branch {
			t.Errorf("the unsaved work of %s was not kept on its branch: %q", tr.Branch, got)
		}
	}
	if len(rep.Kept) != 3 {
		t.Errorf("the branches holding the salvaged work are not reported: %v", rep.Kept)
	}
	if _, err := os.Stat(running.Path); err != nil {
		t.Errorf("the tree of a running owner was removed: %v", err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Errorf("the old cache location is still there once empty: %v", err)
	}
}

// The automatic cleanup runs once a day at most, never when the person turned it off, and never deletes a session, however old.
func TestAutoCleanRunsOnceADayUnlessTurnedOffAndKeepsEverySession(t *testing.T) {
	t.Setenv("SLEIPNIR_HOME", "")
	ctx := context.Background()
	home := t.TempDir()
	now := time.Now()
	old := fakeSession(t, home, "20260101-000000-aaaaaa", now.Add(-900*24*time.Hour))
	if rep, err := session.AutoClean(ctx, home, config.Storage{Clean: "off"}, nil, now); rep != nil || err != nil {
		t.Fatalf("turned off: %+v %v", rep, err)
	}
	rep, err := session.AutoClean(ctx, home, config.Storage{}, nil, now)
	if err != nil || rep == nil {
		t.Fatalf("first run: %+v %v", rep, err)
	}
	if _, err := os.Stat(filepath.Join(old, "events.jsonl")); err != nil || len(rep.Removed) != 0 {
		t.Fatalf("the automatic cleanup deleted a session: %v %+v", err, rep.Removed)
	}
	if rep.Scratch != 1 {
		t.Errorf("the idle session's scratch directory was not emptied: %+v", rep)
	}
	if rep2, err := session.AutoClean(ctx, home, config.Storage{}, nil, now.Add(time.Hour)); rep2 != nil || err != nil {
		t.Fatalf("an hour later it ran again: %+v %v", rep2, err)
	}
	if rep3, err := session.AutoClean(ctx, home, config.Storage{}, nil, now.Add(25*time.Hour)); rep3 == nil || err != nil {
		t.Fatalf("a day later it did not run: %+v %v", rep3, err)
	}
}

// The worktrees a stored session recorded (its session.isolation record) that hold nothing of their own are reclaimed once the
// session has gone idle, and the session's history stays.
func TestIdleRecordedTreesAreReclaimedAndTheHistoryStays(t *testing.T) {
	t.Setenv("SLEIPNIR_HOME", "")
	repo := isoRepo(t)
	home := t.TempDir()
	dir, trees, m := forgeIsolated(t, home, repo, "20260101-000000-abcdef")
	ctx := context.Background()
	tr, err := m.Create(ctx, "be-1", workspace.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if n := session.DirSize(trees); n == 0 {
		t.Fatal("no trees to reclaim")
	}
	now := time.Now()
	// Not idle yet: nothing is touched.
	if rep, err := session.CleanStorage(ctx, home, session.CleanOptions{TreesIdle: time.Hour, Now: now}); err != nil || rep.Idle != 0 {
		t.Fatalf("a session written a moment ago lost its trees: %+v %v", rep, err)
	}
	// The tree's owner is this process; a real stopped session's is gone.
	crash(t, repo, tr.Path)
	ageAll(t, dir, now.Add(-48*time.Hour))
	rep, err := session.CleanStorage(ctx, home, session.CleanOptions{TreesIdle: time.Hour, Now: now})
	if err != nil || rep.Idle != 1 || rep.TreesBytes == 0 || len(rep.Errors) > 0 {
		t.Fatalf("the idle session's trees were not reclaimed: %+v %v", rep, err)
	}
	if _, err := os.Stat(tr.Path); !os.IsNotExist(err) {
		t.Fatalf("be-1's tree is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "events.jsonl")); err != nil {
		t.Fatalf("the session's history went with its trees: %v", err)
	}
}

// forgeIsolated records a stored session id of the project at repo, in the sessions directory of home, whose log holds the worktree
// record (session.isolation) of trees under session.WorktreesDir(home): its directory, the trees' directory, and a workspace manager of them.
func forgeIsolated(t *testing.T, home, repo, id string) (dir, trees string, m *workspace.Manager) {
	t.Helper()
	r, err := gitx.Open(repo)
	if err != nil {
		t.Fatal(err)
	}
	base := git(t, repo, "rev-parse", "HEAD")
	dir = filepath.Join(session.SessionsDir(home), id)
	trees = filepath.Join(session.WorktreesDir(home), id)
	l, err := events.Open(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	l.Emit("", events.TypeSessionStart, map[string]any{"root": repo, "cwd": repo})
	l.Emit("", "session.isolation", map[string]any{"version": 1, "root": repo, "cwd": repo, "dir": trees, "prefix": "sleipnir/" + id, "base": base})
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return dir, trees, &workspace.Manager{Repo: r, Dir: trees, Prefix: "sleipnir/" + id, Base: base}
}

// deadPID is the pid of a process that has exited.
func deadPID(t *testing.T) int {
	t.Helper()
	c := exec.Command("sh", "-c", "exit 0")
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	return c.Process.Pid
}

// crash makes the marker of the tree at path say its owner is gone.
func crash(t *testing.T, repo, path string) {
	t.Helper()
	markers, _ := filepath.Glob(filepath.Join(repo, ".git", "worktrees", "*", "sleipnir-workspace.json"))
	for _, mk := range markers {
		var doc map[string]any
		if err := json.Unmarshal([]byte(readFile(t, mk)), &doc); err != nil {
			t.Fatal(err)
		}
		if mp, _ := doc["path"].(string); mp != path && !sameDir(mp, path) {
			continue
		}
		doc["pid"] = deadPID(t)
		delete(doc, "start")
		b, _ := json.Marshal(doc)
		if err := os.WriteFile(mk, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatalf("no marker for %s", path)
}

// sameDir reports whether a and b name the same directory once links are resolved (macOS's temporary directory is under a link).
func sameDir(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The usage lists the areas of the data directory, scratch apart from the sessions, and the worktrees of earlier versions.
func TestStorageUsageNamesEachArea(t *testing.T) {
	t.Setenv("SLEIPNIR_HOME", "")
	home := t.TempDir()
	fakeSession(t, home, "20260101-000000-aaaaaa", time.Now())
	legacy := filepath.Join(home, ".cache", "sleipnir", "worktrees", "x", "be-1")
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "f"), []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	areas, total := session.StorageUsage(home)
	got := map[string]int64{}
	var sum int64
	for _, a := range areas {
		got[a.Key] = a.Bytes
		sum += a.Bytes
	}
	if got["scratch"] != 4096 || got["sessions"] <= 0 || got["legacy-worktrees"] != 5 {
		t.Errorf("areas: %+v", areas)
	}
	if sum != total {
		t.Errorf("the areas add up to %d, the total is %d", sum, total)
	}
}
