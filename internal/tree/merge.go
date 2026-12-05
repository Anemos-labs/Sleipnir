package tree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"

	"github.com/anemos-labs/sleipnir/internal/gitx"
	"github.com/anemos-labs/sleipnir/internal/workspace"
)

// sleipnirAuthor writes the snapshot commits of the tree: they are private, never on a branch the person publishes.
var sleipnirAuthor = gitx.Author{Name: "Sleipnir", Email: "sleipnir@localhost"}

// Trees makes and merges children's worktrees. A nil *Trees means the session has no repository: children share their
// parent's directory.
type Trees struct {
	// Mgr creates the trees; its Repo is the person's repository.
	Mgr *workspace.Manager
	// Subdir is where the session works, relative to the repository's root ("" for the root): a child's directory is the
	// same subdirectory of its tree.
	Subdir string
	// BeforeWrite, when set, is told each file a merge is about to change in a directory (an absolute path), before it
	// changes, once for each agent whose work the file is: the checkpoint store snapshots it so the merge can be rewound,
	// and records who wrote it.
	BeforeWrite func(agent, path string)
	// AfterWrite, when set, is told each file a merge changed, with the agent that wrote it last.
	AfterWrite func(agent, path string)
}

// mergeRead, set only by tests, runs between a merge's reading of the parent's files and its check that they are unchanged.
var mergeRead func()

// mergeLocks serializes merges into one work tree: two children that finish together must not both read a file as it was
// and each write their own merge of it, losing the other's change.
var mergeLocks sync.Map // work tree root -> *sync.Mutex

// lockTree locks a work tree for a merge and returns the unlock.
func lockTree(root string) func() {
	m, _ := mergeLocks.LoadOrStore(filepath.Clean(root), &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// repoFor returns the repository whose work tree is dir's: the person's checkout or a parent's tree.
func repoFor(dir string) (*gitx.Repo, error) {
	return gitx.Open(dir)
}

// Base records the state of a directory (its uncommitted changes and untracked files included) as a private commit, the
// base a child's tree starts from and its changes are measured against.
func (t *Trees) Base(ctx context.Context, dir string) (string, error) {
	repo, err := repoFor(dir)
	if err != nil {
		return "", err
	}
	tree, err := repo.SnapshotTree(ctx)
	if err != nil {
		return "", err
	}
	var parents []string
	if head, err := repo.Head(ctx); err == nil && head != "" {
		parents = []string{head}
	}
	return repo.CommitTree(ctx, tree, parents, "sleipnir: base of a child agent", sleipnirAuthor)
}

// Create makes a child's tree at base and returns it with the directory the child works in.
func (t *Trees) Create(ctx context.Context, id, base string) (*workspace.Tree, string, error) {
	// Reuse: a resumed session's child takes back a worktree a stopped run left, with whatever it holds.
	wt, err := t.Mgr.Create(ctx, id, workspace.CreateOptions{Base: base, Reuse: true})
	if err != nil {
		return nil, "", err
	}
	dir := wt.Path
	if t.Subdir != "" {
		dir = filepath.Join(wt.Path, filepath.FromSlash(t.Subdir))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, "", err
		}
	}
	return wt, dir, nil
}

// Adopt takes back the tree a stopped run of this session left for a child, with the directory the child works in; nil when it left none.
func (t *Trees) Adopt(ctx context.Context, id string) (*workspace.Tree, string, error) {
	if _, err := os.Lstat(filepath.Join(t.Mgr.Dir, id)); err != nil {
		return nil, "", nil
	}
	return t.Create(ctx, id, "HEAD")
}

// Changed lists the files of a child's tree that differ from base, uncommitted and untracked ones included.
func (t *Trees) Changed(ctx context.Context, child *workspace.Tree, base string) ([]string, error) {
	repo := child.Repo()
	tree, err := repo.SnapshotTree(ctx)
	if err != nil {
		return nil, err
	}
	return repo.ChangedPaths(ctx, base, tree)
}

// MergeResult is what a merge of a child's changes did.
type MergeResult struct {
	// Applied lists the files changed in the parent's directory (relative to the repository root).
	Applied []string `json:"applied,omitempty"`
	// Conflicts lists the files both sides changed differently; when there are any, nothing was applied.
	Conflicts []string `json:"conflicts,omitempty"`
	// Head is the child's snapshot commit the merge read.
	Head string `json:"head,omitempty"`
}

// Merge brings a child's changes since base into the parent's work tree (parentDir is inside it). Each file the child
// changed is merged three ways: the base, the parent's file as it is now, and the child's. A file the parent did not
// change since base takes the child's version; a file both changed is merged by lines, and if the lines overlap it is a
// conflict. With any conflict nothing is written. The child's tree is left as it is, so the parent may send it back to
// resolve a conflict (after it updates its tree with Rebase). by names the agents whose work a file of the child's tree is
// (a path relative to the repository's root), the one that wrote it last at the end; it names at least one.
func (t *Trees) Merge(ctx context.Context, child *workspace.Tree, base, parentDir string, by func(rel string) []string) (*MergeResult, error) {
	childRepo := child.Repo()
	tree, err := childRepo.SnapshotTree(ctx)
	if err != nil {
		return nil, err
	}
	head, err := childRepo.CommitTree(ctx, tree, []string{base}, "sleipnir: work of a child agent", sleipnirAuthor)
	if err != nil {
		return nil, err
	}
	res := &MergeResult{Head: head}
	paths, err := childRepo.ChangedPaths(ctx, base, head)
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return res, nil
	}
	// The parent's repository holds the child's commits too; a file over maxMerged is an error, never taken for a missing one.
	parentRepo, err := gitx.Open(parentDir, gitx.WithMaxOutput(maxMerged))
	if err != nil {
		return nil, err
	}
	root := parentRepo.Root()
	defer lockTree(root)()
	baseModes, err := modes(ctx, parentRepo, base, paths)
	if err != nil {
		return nil, err
	}
	headModes, err := modes(ctx, parentRepo, head, paths)
	if err != nil {
		return nil, err
	}
	var writes []write
	for _, rel := range paths {
		was, err := stored(ctx, parentRepo, base, rel, baseModes[rel])
		if err != nil {
			return nil, err
		}
		theirs, err := stored(ctx, parentRepo, head, rel, headModes[rel])
		if err != nil {
			return nil, err
		}
		ours, err := working(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		// A checkout with CRLF line endings (core.autocrlf, eol=crlf) holds LF in the repository: the parent's file is compared and
		// merged with LF endings, so that it differs from the stored versions only where it was changed, and what is written goes
		// back with CRLF.
		stored, crlf := ours, false
		if ours.text() && was.text() && !bytes.ContainsRune(was.data, '\r') && allCRLF(ours.data) {
			stored.data, crlf = bytes.ReplaceAll(ours.data, []byte("\r\n"), []byte("\n")), true
		}
		checkout := func(b []byte) []byte {
			if crlf && !bytes.ContainsRune(b, '\r') {
				return bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n"))
			}
			return b
		}
		w := write{rel: rel, entry: theirs, was: ours}
		w.perm = ours.perm
		if theirs.exec == was.exec && ours.ok {
			w.exec = ours.exec // the child did not change it
		}
		switch {
		case was.other || theirs.other || ours.other:
			res.Conflicts = append(res.Conflicts, rel) // a submodule, or something that is no file
		case stored.same(was):
			// The parent did not touch it: take the child's version.
			if theirs.ok || ours.ok {
				if theirs.text() {
					w.data = checkout(theirs.data)
				}
				writes = append(writes, w)
			}
		case stored.same(theirs):
			// Both made the same change, or both deleted it; the child may have made it executable, too.
			if ours.ok && w.exec != ours.exec {
				w.data = ours.data // the content is the parent's already, line endings included
				writes = append(writes, w)
			}
		case stored.text() && theirs.text() && was.text():
			merged, clean, err := mergeFile(ctx, parentRepo, was.data, stored.data, theirs.data)
			if err != nil {
				return nil, err
			}
			if !clean {
				res.Conflicts = append(res.Conflicts, rel)
				continue
			}
			w.data = checkout(merged)
			writes = append(writes, w)
		default:
			// Added on both sides with different content, deleted on one and changed on the other, a link, or binary.
			res.Conflicts = append(res.Conflicts, rel)
		}
	}
	// The parent's agent and the person edit its directory without this lock: a file changed since the merge read it is a conflict,
	// not something to overwrite with a merge of its older copy.
	if mergeRead != nil {
		mergeRead()
	}
	if len(res.Conflicts) == 0 {
		for _, w := range writes {
			now, err := working(filepath.Join(root, filepath.FromSlash(w.rel)))
			if err != nil {
				return nil, err
			}
			if !now.same(w.was) || now.exec != w.was.exec {
				res.Conflicts = append(res.Conflicts, w.rel)
			}
		}
	}
	if len(res.Conflicts) > 0 {
		sort.Strings(res.Conflicts)
		return res, nil
	}
	for _, w := range writes { // before anything is written
		if !inside(root, filepath.Join(root, filepath.FromSlash(w.rel))) {
			return nil, fmt.Errorf("merge: %s leaves the work tree", w.rel)
		}
	}
	for _, w := range writes {
		abs := filepath.Join(root, filepath.FromSlash(w.rel))
		agents := by(w.rel)
		if t.BeforeWrite != nil {
			for _, a := range agents {
				t.BeforeWrite(a, abs)
			}
		}
		if err := place(abs, w.entry); err != nil {
			return &MergeResult{Head: res.Head}, t.undo(root, writes, res.Applied, by, fmt.Errorf("merge: writing %s: %w", w.rel, err))
		}
		if t.AfterWrite != nil {
			t.AfterWrite(agents[len(agents)-1], abs)
		}
		res.Applied = append(res.Applied, w.rel)
	}
	return res, nil
}

// place makes the file at abs hold e, or removes it when e is not ok.
func place(abs string, e entry) error {
	if !e.ok {
		if err := os.Remove(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	return writeAtomic(abs, e)
}

// undo puts back the files a merge had written before one of its writes failed, newest first, so that the merge is applied whole
// or not at all; the checkpoint hooks are told of each, as of any write. It returns why the merge failed, and what could not be
// put back.
func (t *Trees) undo(root string, writes []write, applied []string, by func(string) []string, why error) error {
	was := make(map[string]entry, len(writes))
	for _, w := range writes {
		was[w.rel] = w.was
	}
	var failed []string
	for i := len(applied) - 1; i >= 0; i-- {
		rel := applied[i]
		abs := filepath.Join(root, filepath.FromSlash(rel))
		agents := by(rel)
		if t.BeforeWrite != nil {
			for _, a := range agents {
				t.BeforeWrite(a, abs)
			}
		}
		if err := place(abs, was[rel]); err != nil {
			failed = append(failed, rel+" ("+err.Error()+")")
			continue
		}
		if t.AfterWrite != nil {
			t.AfterWrite(agents[len(agents)-1], abs)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%w; these files keep the merge's version, as they could not be put back: %s", why, strings.Join(failed, ", "))
	}
	return fmt.Errorf("%w; the files it had written were put back, and nothing of it is applied", why)
}

// Rebase brings a child's tree up to its parent's current state, keeping the child's own changes: the child's work is
// snapshotted, its tree reset to a fresh base of the parent's directory, and its changes merged back in. It returns the new
// base and the files that conflicted (left with the child's version and conflict markers for it to resolve).
func (t *Trees) Rebase(ctx context.Context, child *workspace.Tree, oldBase, parentDir string) (string, []string, error) {
	parentRepo, err := repoFor(parentDir)
	if err != nil {
		return "", nil, err
	}
	unlock := lockTree(parentRepo.Root())
	newBase, err := t.Base(ctx, parentDir)
	unlock()
	if err != nil {
		return "", nil, err
	}
	repo := child.Repo()
	// The child's own children merge into its tree under this lock: one that finished meanwhile must not have its merge taken by
	// the snapshot's reset and clean below after it was recorded as merged.
	defer lockTree(repo.Root())()
	tree, err := repo.SnapshotTree(ctx)
	if err != nil {
		return "", nil, err
	}
	work, err := repo.CommitTree(ctx, tree, []string{oldBase}, "sleipnir: work before rebase", sleipnirAuthor)
	if err != nil {
		return "", nil, err
	}
	res, err := repo.Git(ctx, "merge-tree", "--write-tree", "--merge-base="+oldBase, newBase, work)
	if err != nil && (res == nil || res.ExitCode != 1) { // exit 1: conflicts, with the merged tree on the first line
		return "", nil, err
	}
	lines := strings.Split(strings.TrimSpace(res.Stdout), "\n")
	if len(lines) == 0 || lines[0] == "" {
		return "", nil, fmt.Errorf("rebase: merge-tree gave no tree: %s", res.Stderr)
	}
	merged := strings.TrimSpace(lines[0])
	var conflicts []string
	if res.ExitCode == 1 {
		for _, l := range lines[1:] {
			if l == "" {
				break
			}
			// "<mode> <object> <stage>\t<path>"
			if i := strings.IndexByte(l, '\t'); i >= 0 {
				p := l[i+1:]
				if len(conflicts) == 0 || conflicts[len(conflicts)-1] != p {
					conflicts = append(conflicts, p)
				}
			}
		}
	} else if res.ExitCode != 0 {
		return "", nil, fmt.Errorf("rebase: merge-tree: %s", strings.TrimSpace(res.Stderr))
	}
	// Point the child's tree at the new base, then lay the merged files over it, leaving them uncommitted: the child's
	// changes stay its own work in progress, measured against the new base.
	if _, err := repo.Git(ctx, "reset", "--hard", newBase); err != nil {
		return "", nil, err
	}
	if _, err := repo.Git(ctx, "clean", "-fdq"); err != nil {
		return "", nil, err
	}
	if r, err := repo.Git(ctx, "read-tree", "-u", "--reset", merged); err != nil || r.ExitCode != 0 {
		return "", nil, gitFailed("read-tree -u", r, err)
	}
	// A conflicted file without markers (a binary file, or one a side deleted) holds the parent's version in the merged tree: the
	// child's own comes back, so that its work is never replaced by the parent's; it is still told the file conflicted.
	for _, p := range conflicts {
		b, err := os.ReadFile(filepath.Join(child.Path, filepath.FromSlash(p)))
		if err == nil && bytes.Contains(b, []byte("<<<<<<< ")) {
			continue
		}
		if r, err := repo.Git(ctx, "cat-file", "-e", work+":"+p); err != nil || r.ExitCode != 0 {
			continue // the child deleted it
		}
		if r, err := repo.Git(ctx, "checkout", work, "--", p); err != nil || r.ExitCode != 0 {
			return "", nil, gitFailed("checkout "+p, r, err)
		}
	}
	if r, err := repo.Git(ctx, "read-tree", newBase); err != nil || r.ExitCode != 0 {
		return "", nil, gitFailed("read-tree", r, err)
	}
	return newBase, conflicts, nil
}

// gitFailed explains a git command that failed or exited non-zero.
func gitFailed(what string, r *gitx.Result, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return fmt.Errorf("%s: exit %d: %s", what, r.ExitCode, strings.TrimSpace(r.Stderr))
}

// maxMerged bounds a file that a merge reads.
const maxMerged = 512 << 20

// entry is a path's content on one side of a merge: a file or, with link, a symbolic link's target.
type entry struct {
	ok, link, exec bool
	other          bool // neither a file nor a link
	data           []byte
	perm           fs.FileMode // of the parent's file (0: none)
}

// write is a path a merge changes: it becomes entry, or is removed when entry is not ok.
type write struct {
	rel string
	entry
	was entry // the parent's file as the merge read it
}

// same reports whether two sides hold the same content.
func (e entry) same(o entry) bool {
	return e.ok == o.ok && e.link == o.link && bytes.Equal(e.data, o.data)
}

// text reports whether e is a file that can be merged by lines.
func (e entry) text() bool { return e.ok && !e.link && text(e.data) }

// modes are the git modes of paths at a revision; a path that does not exist there is missing.
func modes(ctx context.Context, repo *gitx.Repo, rev string, paths []string) (map[string]string, error) {
	out := map[string]string{}
	for len(paths) > 0 {
		n := min(len(paths), 500)
		res, err := repo.Git(ctx, append([]string{"ls-tree", "-z", "--full-tree", rev, "--"}, paths[:n]...)...)
		if err != nil {
			return nil, err
		}
		for _, l := range strings.Split(res.Stdout, "\x00") { // "<mode> <type> <object>\t<path>"
			if head, p, ok := strings.Cut(l, "\t"); ok {
				out[p], _, _ = strings.Cut(head, " ")
			}
		}
		paths = paths[n:]
	}
	return out, nil
}

// stored is a path's content at a revision, where its git mode is mode ("": it does not exist there).
func stored(ctx context.Context, repo *gitx.Repo, rev, rel, mode string) (entry, error) {
	switch mode {
	case "":
		return entry{}, nil
	case "100644", "100664", "100755", "120000":
		b, err := repo.Show(ctx, rev, rel)
		if err != nil {
			return entry{}, fmt.Errorf("%s: %w", rel, err)
		}
		return entry{ok: true, link: mode == "120000", exec: mode == "100755", data: b}, nil
	}
	return entry{ok: true, other: true}, nil
}

// working is a path's content in a work tree.
func working(p string) (entry, error) {
	st, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return entry{}, nil
	}
	if err != nil {
		return entry{}, err
	}
	e := entry{ok: true, perm: st.Mode().Perm(), exec: st.Mode()&0o100 != 0}
	switch {
	case st.Mode()&fs.ModeSymlink != 0:
		to, err := os.Readlink(p)
		e.link, e.exec, e.perm, e.data = true, false, 0, []byte(to)
		return e, err
	case st.Mode().IsRegular():
		e.data, err = os.ReadFile(p)
		return e, err
	}
	e.other = true
	return e, nil
}

// allCRLF reports whether data has line breaks and every one is CRLF.
func allCRLF(data []byte) bool {
	n := bytes.Count(data, []byte("\n"))
	return n > 0 && bytes.Count(data, []byte("\r\n")) == n
}

// mergeFile merges three versions of a text file with git merge-file. clean is false when the changes overlap.
func mergeFile(ctx context.Context, repo *gitx.Repo, base, ours, theirs []byte) ([]byte, bool, error) {
	dir, err := os.MkdirTemp("", "sleipnir-merge-")
	if err != nil {
		return nil, false, err
	}
	defer os.RemoveAll(dir)
	names := [3]string{filepath.Join(dir, "ours"), filepath.Join(dir, "base"), filepath.Join(dir, "theirs")}
	for i, b := range [][]byte{ours, base, theirs} {
		if err := os.WriteFile(names[i], b, 0o600); err != nil {
			return nil, false, err
		}
	}
	res, err := repo.Git(ctx, "merge-file", "-p", names[0], names[1], names[2])
	if err != nil {
		// merge-file exits with the number of conflicts (capped at 127); gitx reports any non-zero exit as an error.
		var ge *gitx.Error
		if errors.As(err, &ge) && ge.ExitCode > 0 && ge.ExitCode < 128 {
			return nil, false, nil
		}
		return nil, false, err
	}
	if res.ExitCode < 0 {
		return nil, false, fmt.Errorf("merge-file: %s", strings.TrimSpace(res.Stderr))
	}
	if res.Truncated {
		return nil, false, errors.New("merge-file: the merged file is too large")
	}
	return []byte(res.Stdout), res.ExitCode == 0, nil
}

// text reports whether b looks like text (no NUL byte in its first 8000 bytes, as git decides).
func text(b []byte) bool {
	return !bytes.Contains(b[:min(len(b), 8000)], []byte{0})
}

// inside reports whether p is root or below it.
func inside(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !path.IsAbs(rel)
}

// writeAtomic puts e at p through a temporary file in the same directory.
func writeAtomic(p string, e entry) error {
	perm := e.perm
	if perm == 0 {
		perm = 0o644
	}
	perm &^= 0o111
	if e.exec {
		perm |= (perm & 0o444) >> 2
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".sleipnir-merge-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if e.link {
		f.Close()
		if err = os.Remove(tmp); err == nil {
			err = os.Symlink(string(e.data), tmp)
		}
	} else {
		if _, err = f.Write(e.data); err == nil {
			err = f.Chmod(perm)
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
