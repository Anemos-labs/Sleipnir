package session_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/gitx"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/workspace"
)

// Removing a stored session that recorded worktrees refuses while a process holds the session, and otherwise salvages the edits
// left in its trees onto their branches, removes the trees and the obsolete recovery pin, and then the session.
func TestStoredSessionPruneExcludesLiveRunsAndSalvagesWorkerEdits(t *testing.T) {
	ctx := context.Background()
	repo := isoRepo(t)
	home := t.TempDir()
	dir, _, m := forgeIsolated(t, home, repo, "20260101-000000-a1b2c3")
	id := filepath.Base(dir)
	held, err := session.LockForTest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.RemoveStoredSession(ctx, dir); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("live session: %v", err)
	}
	held()
	gitRepo, err := gitx.Open(repo)
	if err != nil {
		t.Fatal(err)
	}
	base := git(t, repo, "rev-parse", "HEAD")
	if err := gitRepo.CreateBranch(ctx, "sleipnir/"+id+"/_resume", base); err != nil {
		t.Fatal(err)
	}
	w, err := m.Create(ctx, "worker", workspace.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Path, "unsaved.txt"), []byte("preserve unique work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.Release(ctx); err != nil {
		t.Fatal(err)
	}
	report, err := session.RemoveStoredSession(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if report == nil || len(report.BranchesKept) == 0 {
		t.Fatalf("salvaged branch not reported: %+v", report)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("session was not removed: %v", err)
	}
	if _, err := os.Stat(w.Path); !os.IsNotExist(err) {
		t.Fatalf("cache tree was not removed: %v", err)
	}
	if got := git(t, repo, "show", w.Branch+":unsaved.txt"); got != "preserve unique work" {
		t.Fatalf("salvaged work: %q", got)
	}
	if _, err := gitRepo.BranchSHA(ctx, "sleipnir/"+id+"/_resume"); err == nil {
		t.Fatal("obsolete recovery pin remains")
	}
}
