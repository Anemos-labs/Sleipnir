package workspace

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/anemos-labs/sleipnir/internal/gitx"
)

// Tree is one agent's isolated working directory. Methods are safe for concurrent
// use (they serialize per tree); the agent itself edits the files directly under
// Path with the ordinary tools.
type Tree struct {
	// Path is the absolute, symlink-resolved directory: what tools.Env.Cwd and Root
	// should be for the agent.
	Path string
	// Branch is the tree's branch ("" for a detached tree).
	Branch string
	// Base is the commit the tree started from. Everything Diff, Changed and Reset
	// say is relative to it.
	Base string
	// Agent is the id the tree was created for.
	Agent string
	// Mode says how the tree was made.
	Mode Mode

	m    *Manager
	repo *gitx.Repo

	mu      sync.Mutex // serializes operations on this tree
	removed atomic.Bool
}

// isRemoved atomically reports whether the worktree was removed.
func (t *Tree) isRemoved() bool { return t.removed.Load() }

// Repo returns the git handle for the tree (for callers that need Status, Log ...).
func (t *Tree) Repo() *gitx.Repo { return t.repo }

// check returns ErrRemoved after worktree removal and nil otherwise.
func (t *Tree) check() error {
	if t.isRemoved() {
		return ErrRemoved
	}
	return nil
}

// onOwnBranchLocked refuses to act (what: "commit") while the tree's HEAD names another branch than its own (any branch, for a
// detached tree). A commit
// moves whatever branch HEAD names, and HEAD is the agent's to rewrite (git symbolic-ref HEAD refs/heads/main).
func (t *Tree) onOwnBranchLocked(ctx context.Context, what string) error {
	cur, err := t.repo.Branch(ctx)
	if err != nil {
		return err
	}
	if t.Branch == "" && cur != "" { // a detached tree that checked out a branch would move that branch
		return fmt.Errorf("workspace: the detached tree of %s has %q checked out; detach HEAD again (git checkout --detach) to %s", t.Agent, cur, what)
	}
	if cur != t.Branch {
		return fmt.Errorf("workspace: the tree of %s has %q checked out, not its branch %s; check out %s again to %s", t.Agent, cur, t.Branch, t.Branch, what)
	}
	return nil
}

// author is the identity of commits made on behalf of this tree's agent.
func (t *Tree) author() gitx.Author {
	return t.m.agentAuthor(t.Agent)
}

// Head returns the commit the tree is on.
func (t *Tree) Head(ctx context.Context) (string, error) {
	if err := t.check(); err != nil {
		return "", err
	}
	return t.repo.Head(ctx)
}

// Changed lists the files that differ from Base, committed or not, including new
// untracked (but not ignored) files. A rename is reported as its two ends, the
// deleted old path and the added new path, because a scope check must see both.
// Paths are relative to the tree, slash-separated, sorted.
func (t *Tree) Changed(ctx context.Context) ([]string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.check(); err != nil {
		return nil, err
	}
	return t.repo.ChangedPaths(ctx, t.Base, "")
}

// Diff returns everything the agent changed relative to Base as one patch:
// committed and uncommitted changes and new files, binary-safe (git apply takes
// it), with renames detected. It fails with ErrTooLarge rather than return a cut
// patch; DiffWith gives control over caps.
func (t *Tree) Diff(ctx context.Context) (string, error) {
	d, err := t.DiffWith(ctx, gitx.DiffOptions{Renames: true, MaxPatchBytes: t.m.maxDiffBytes()})
	if err != nil {
		return "", err
	}
	if d.Truncated {
		return "", fmt.Errorf("%w: the patch exceeds %d bytes; use DiffWith or merge the branch", ErrTooLarge, t.m.maxDiffBytes())
	}
	return d.Patch, nil
}

// DiffWith is Diff with options and the structured result (file list, stat).
func (t *Tree) DiffWith(ctx context.Context, opts gitx.DiffOptions) (*gitx.Diff, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.check(); err != nil {
		return nil, err
	}
	return t.repo.Diff(ctx, t.Base, opts)
}

// TooLargeError lists files refused for exceeding Manager.MaxFileBytes, or a
// change refused for touching more files than can be checked.
type TooLargeError struct {
	Files []string
	Limit int64
	// Committed says the files are already in commits of the tree (the agent ran git
	// commit itself), so removing them from the work tree is not enough.
	Committed bool
	// TooMany, when non-zero, means the change touches more than this many files and
	// was refused unexamined.
	TooMany int
	// TooManyCommits, when non-zero, means the submission holds more than this many
	// commits and was refused unexamined.
	TooManyCommits int
}

func (e *TooLargeError) Error() string {
	if e.TooManyCommits > 0 {
		return fmt.Sprintf("workspace: the submission holds more than %d commits, too many to check one by one: squash them", e.TooManyCommits)
	}
	if e.TooMany > 0 {
		if e.Limit < 0 {
			return fmt.Sprintf("workspace: the change touches more than %d files, too many to check for nested repositories", e.TooMany)
		}
		return fmt.Sprintf("workspace: the change touches more than %d files, too many to check against the %d byte limit", e.TooMany, e.Limit)
	}
	list := e.Files
	more := ""
	if len(list) > 5 {
		list, more = list[:5], fmt.Sprintf(" and %d more", len(e.Files)-5)
	}
	if e.Committed {
		return fmt.Sprintf("workspace: %d committed file(s) exceed the %d byte limit (%s%s): take them out of the commits (for example git reset --soft to the starting point, unstage them, and commit again) or raise MaxFileBytes",
			len(e.Files), e.Limit, strings.Join(list, ", "), more)
	}
	return fmt.Sprintf("workspace: %d file(s) exceed the %d byte limit (%s%s): remove them, add them to .gitignore, or raise MaxFileBytes",
		len(e.Files), e.Limit, strings.Join(list, ", "), more)
}

// Is makes worktree size-limit errors match the ErrTooLarge sentinel.
func (e *TooLargeError) Is(target error) bool { return target == ErrTooLarge }

// Commit records everything the agent changed on the tree's branch and returns
// the new commit, or "" with a nil error when there was nothing to commit.
// Untracked files inside a dependency store (node_modules, .venv and the other
// gitx.DependencyStores) are left out even when no ignore rule covers them. The
// commit is attributed to the agent, is unsigned, and runs no hooks. Files larger
// than Manager.MaxFileBytes are refused (TooLargeError), and so are directories
// that are git repositories of their own (NestedRepoError) and unresolved conflict
// markers.
func (t *Tree) Commit(ctx context.Context, msg string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.check(); err != nil {
		return "", err
	}
	return t.commitLocked(ctx, msg)
}

func (t *Tree) commitLocked(ctx context.Context, msg string) (string, error) {
	if strings.TrimSpace(msg) == "" {
		msg = "sleipnir: work by " + t.Agent
	}
	built, err := t.checkFileSizes(ctx)
	if err != nil {
		return "", err
	}
	if err := t.onOwnBranchLocked(ctx, "commit"); err != nil {
		return "", err
	}
	opts := workCommit
	opts.Leave = built
	sha, err := t.repo.CommitAllWith(ctx, t.m.withAgentTrailer(msg, t.Agent), t.author(), opts)
	if err != nil {
		return "", err
	}
	if sha != "" {
		t.m.emit(EventCommit, t.Agent, "", map[string]any{"commit": sha})
	}
	return sha, nil
}

// checkFileSizes refuses to record what must not become history: files above the
// size limit and nested repositories. It returns the untracked executables a build wrote, which the commit leaves out.
func (t *Tree) checkFileSizes(ctx context.Context) ([]string, error) {
	return t.m.checkCommittable(ctx, t.repo, t.Path)
}

// Reset returns the tree to Base: tracked files are restored, commits made since
// are dropped from the branch (they stay in the reflog), untracked files are
// deleted, and a merge in progress is abandoned. Ignored files (build caches) are
// kept. The tree's checkpoint history no longer describes it afterwards: begin a
// new checkpoint.
func (t *Tree) Reset(ctx context.Context) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.check(); err != nil {
		return err
	}
	// reset --hard moves whatever branch HEAD names: with another branch checked out in the tree (one of the person's), that branch
	// would be rewound to Base. A detached HEAD moves no branch.
	if cur, err := t.repo.Branch(ctx); err != nil {
		return err
	} else if cur != "" && cur != t.Branch {
		return fmt.Errorf("workspace: the tree of %s has %q checked out, not its branch %s; check out %s again to reset", t.Agent, cur, t.Branch, t.Branch)
	}
	if err := t.repo.ResetHard(ctx, t.Base); err != nil {
		return err
	}
	if err := t.repo.CleanUntracked(ctx); err != nil {
		return err
	}
	t.m.emit(EventReset, t.Agent, "", map[string]any{"base": t.Base})
	return nil
}

// Dirty reports whether the tree has uncommitted changes.
func (t *Tree) Dirty(ctx context.Context) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.check(); err != nil {
		return false, err
	}
	ok, err := t.repo.IsClean(ctx)
	return !ok, err
}
