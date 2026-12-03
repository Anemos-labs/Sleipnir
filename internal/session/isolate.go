package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/anemos-labs/sleipnir/internal/plugin"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/checkpoint"
	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/gitx"
	"github.com/anemos-labs/sleipnir/internal/swarm"
	"github.com/anemos-labs/sleipnir/internal/tools"
	"github.com/anemos-labs/sleipnir/internal/workspace"
)

// Worktree isolation (swarm.isolation = "worktree", or Options.Isolation).
//
// The session decides early (planIsolation: before the provider is built, so a
// project that cannot be isolated fails at once) and builds late (buildIsolation: the
// workspace manager and merge queue that the swarm's Deps carry). The trees live in the
// data directory with everything else the harness keeps, never inside the repository:
//
//	<state>/worktrees/<session id>/<agent>       the trees; branch sleipnir/<session id>/<agent>
//	<state>/worktrees/<session id>/_integration  the merge queue's tree
//
// where <state> is $SLEIPNIR_HOME, else ~/.sleipnir (WorktreesDir). Worker edits remain
// there until the session is deleted, by hand or by the storage cleanup (docs/STORAGE.md),
// which first salvages them into Git branches; removing a tree by hand can lose
// uncommitted work. The rest of the state directory is protected (every write there asks,
// in every mode); the permission engine leaves the session's own trees out of that
// protection, as they are the agents' workspace. Nothing in the configuration chooses the
// location: a project's config file must not be able to point where a harness creates and
// deletes directories. Sessions started before the trees moved there keep theirs in the
// user's cache directory (<cache>/sleipnir/worktrees), where they are resumed and cleaned
// up as before (legacyWorktreesDir).
//
// The permission engine treats the session's directory as part of the workspace and
// applies every rule that is relative to the workspace inside each tree as it does in
// the checkout (perm.Config.TreeParents): the project's own protections (a denied
// directory, the ask rule on .sleipnir/) hold for a worker in its copy, because its
// work reaches the checkout by a merge. Every writer is also confined to its own tree
// (perm.Engine.Confine, done by the swarm).

// isoPlan is the session's decision about isolation.
type isoPlan struct {
	commit  bool
	repo    *gitx.Repo
	subdir  string // the session's directory relative to the repository root ("" for the root)
	top     string // <state>/worktrees: the directory every session's trees are under
	dir     string // <state>/worktrees/<session id>
	prefix  string // sleipnir/<session id>
	mgr     *workspace.Manager
	queue   *workspace.Queue
	ownsDir bool // the session created dir
	resume  *isolationRecord
	applied swarm.IntegrationState
	push    *progressPusher // nil when progress is not pushed
}

// isolationMode is the effective mode ("none" or "worktree") and whether the person
// asked for it explicitly (an option or flag rather than the configuration).
func (s *Session) isolationMode() (mode string, explicit bool, err error) {
	o := s.opts
	switch v := strings.ToLower(strings.TrimSpace(o.Isolation)); v {
	case "":
		return s.cfg.Swarm.IsolationMode(), false, nil
	case config.IsolationNone, "shared":
		return config.IsolationNone, true, nil
	case config.IsolationWorktree:
		return config.IsolationWorktree, true, nil
	default:
		return "", true, fmt.Errorf("isolation %q: want %q or %q", o.Isolation, config.IsolationNone, config.IsolationWorktree)
	}
}

// planIsolation decides whether this session's swarm isolates its writers and checks
// that it can: a git repository whose root is the project root, with a commit to
// start from and, for Options.Commit, a clean checkout on a branch. It touches
// nothing in the repository.
func (s *Session) planIsolation(ctx context.Context) error {
	o := s.opts
	mode, explicit, err := s.isolationMode()
	if err != nil {
		return err
	}
	var prior *isolationRecord
	var applied swarm.IntegrationState
	if o.Resume != "" {
		prior, applied, err = readIsolation(s.Dir)
		if err != nil {
			var corrupt *events.CorruptError
			info := inspectLog(s.Dir)
			if !errors.As(err, &corrupt) || prior != nil || info.isolated || info.recovery {
				return err
			}
			// Ordinary sessions have no durable checkout cursor to lose. Preserve
			// their existing best-effort resume policy; isolated recovery is strict.
			s.notice("", "resume: damaged event lines were skipped: "+err.Error())
		}
		if prior != nil {
			if !o.Swarm || (explicit && mode != config.IsolationWorktree) {
				return errors.New("this session must resume as a team with worktree isolation")
			}
			if o.Commit && !prior.Commit {
				return errors.New("this session applied uncommitted edits; its integration mode cannot change on resume")
			}
			if !samePathLoose(o.Root, prior.Root) || !samePathLoose(o.Cwd, prior.Cwd) {
				return fmt.Errorf("resume this isolated team from its original directory: %s", prior.Cwd)
			}
			mode, o.Commit = config.IsolationWorktree, prior.Commit
			s.opts.Isolation, s.opts.Commit = mode, prior.Commit
		}
	}
	repo, realRoot, err := checkIsolation(ctx, isolationCheck{mode: mode, explicit: explicit, swarm: o.Swarm, commit: o.Commit, root: o.Root, home: o.Home, id: s.ID}, sourceDirty)
	if err != nil || repo == nil {
		return err
	}

	top := WorktreesDir(o.Home)
	dir := filepath.Join(top, s.ID)
	if prior != nil {
		// A session started before the trees moved into the data directory resumes with its trees where they are.
		if legacy := legacyWorktreesDir(o.Home); legacy != "" && samePathLoose(prior.Dir, filepath.Join(legacy, s.ID)) {
			top, dir = legacy, prior.Dir
		}
	}
	plan := &isoPlan{commit: o.Commit, repo: repo, top: top, dir: dir, prefix: "sleipnir/" + s.ID}
	if prior != nil {
		if prior.Prefix != plan.prefix || !samePathLoose(prior.Dir, dir) {
			return fmt.Errorf("the session's worktrees belong at %s; restore the original data directory (SLEIPNIR_HOME) before resuming", prior.Dir)
		}
		base, err := repo.BranchSHA(ctx, plan.prefix+"/_resume")
		if err != nil || base != prior.Base {
			return fmt.Errorf("the session's recovery reference %s/_resume is missing or changed; its worktrees were left untouched", plan.prefix)
		}
		tip, err := repo.BranchSHA(ctx, plan.prefix+"/_integration")
		if err != nil {
			return fmt.Errorf("the session's integration reference is missing: %w", err)
		}
		if ok, err := repo.IsAncestor(ctx, base, tip); err != nil || !ok {
			return errors.New("the session's integration branch no longer descends from its original base")
		}
		if prior.Commit {
			branch, err := repo.Branch(ctx)
			if err != nil || branch != prior.Branch {
				return fmt.Errorf("resume this commit-mode session on its original branch %s", prior.Branch)
			}
		}
		plan.resume, plan.applied = prior, applied
	}
	if rel, err := filepath.Rel(realRoot, evalLoose(o.Cwd)); err == nil && rel != "." && filepath.IsLocal(rel) {
		plan.subdir = filepath.ToSlash(rel)
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		plan.ownsDir = true
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("worktree isolation: %w", err)
	}
	s.iso = plan
	return nil
}

// isolationCheck is what decides whether a session isolates its writers, and whether it can: the effective mode and whether it was asked
// for in so many words, whether the session is a team, Options.Commit, the project root, the user's home and the session's id (the name of
// its folder of trees).
type isolationCheck struct {
	mode     string
	explicit bool
	swarm    bool
	commit   bool
	root     string
	home     string
	id       string
}

// modeCheck is the part of checkIsolation that needs no repository: commit needs worktree isolation, and isolation (or commit) asked
// for a single agent is a mistake. isolated says whether the session isolates its writers (a team with worktree isolation).
func (c isolationCheck) modeCheck() (isolated bool, err error) {
	if c.commit && c.mode != config.IsolationWorktree {
		return false, errors.New("commit needs worktree isolation (--isolation worktree, or swarm.isolation in the configuration)")
	}
	if !c.swarm {
		// The configuration applies to swarms; a single agent has nobody to be isolated
		// from. Asking for it in so many words, though, is a mistake worth saying so.
		if c.commit || (c.explicit && c.mode == config.IsolationWorktree) {
			return false, errors.New("isolation applies to swarm sessions (--swarm N): a single agent edits your checkout directly")
		}
		return false, nil
	}
	return c.mode == config.IsolationWorktree, nil
}

// checkIsolation runs the checks of planIsolation that need no recorded session: the mode against the kind of session, then, for worktree
// isolation, a git repository with a work tree whose root is the project root, a commit to start from, for commit a checked-out branch and
// a clean checkout (dirty says whether it is clean), and a folder for the trees outside the repository and the protected configuration.
// It returns the repository (nil when the session is not isolated) and the project root with its links resolved. It changes nothing but
// what dirty does.
func checkIsolation(ctx context.Context, c isolationCheck, dirty func(context.Context, *gitx.Repo) (bool, error)) (*gitx.Repo, string, error) {
	if isolated, err := c.modeCheck(); err != nil || !isolated {
		return nil, "", err
	}

	repo, err := gitx.Open(c.root)
	switch {
	case err == nil:
	case gitx.KindOf(err) == gitx.KindNotARepo:
		return nil, "", fmt.Errorf("worktree isolation needs a git repository, and %s is not inside one (git init and commit, or use --isolation none)", c.root)
	case gitx.KindOf(err) == gitx.KindNoGit:
		return nil, "", fmt.Errorf("worktree isolation needs git: %w", err)
	default:
		return nil, "", fmt.Errorf("worktree isolation: cannot open the repository at %s: %w", c.root, err)
	}
	if repo.IsBare() {
		return nil, "", errors.New("worktree isolation needs a repository with a work tree, and this one is bare")
	}
	realRoot := evalLoose(c.root)
	if !samePathLoose(repo.Root(), realRoot) {
		return nil, "", fmt.Errorf("worktree isolation needs the project root to be the repository's root: the project root is %s and the repository's is %s (run from the repository's root, or use --isolation none)", c.root, repo.Root())
	}
	if _, err := repo.Head(ctx); err != nil {
		if gitx.KindOf(err) == gitx.KindNotFound {
			return nil, "", errors.New("worktree isolation starts every tree from a commit, and the repository has none yet: commit the project first")
		}
		return nil, "", fmt.Errorf("worktree isolation: %w", err)
	}
	if c.commit {
		if br, err := repo.Branch(ctx); err != nil {
			return nil, "", fmt.Errorf("commit: %w", err)
		} else if br == "" {
			return nil, "", errors.New("commit needs a checked-out branch to move, and HEAD is detached")
		}
		d, err := dirty(ctx, repo)
		if err != nil {
			return nil, "", fmt.Errorf("commit: %w", err)
		}
		if d {
			return nil, "", fmt.Errorf("commit needs a clean checkout: your working tree has uncommitted changes%s (commit or stash them, or leave --commit out: the result is then applied as uncommitted edits)", changedNames(ctx, repo))
		}
	}

	top := WorktreesDir(c.home)
	dir := filepath.Join(top, c.id)
	switch {
	case inside(repo.Root(), evalLoose(dir)):
		return nil, "", fmt.Errorf("worktree isolation keeps its trees under %s, which is inside the repository %s: set SLEIPNIR_HOME to a directory outside it", top, repo.Root())
	case inside(evalLoose(filepath.Join(c.home, ".claude")), evalLoose(dir)), inside(evalLoose(filepath.Join(c.home, ".agents")), evalLoose(dir)):
		return nil, "", fmt.Errorf("worktree isolation keeps its trees under %s, which is inside a protected configuration directory (every write there asks for approval): set SLEIPNIR_HOME to a directory outside it", top)
	}
	return repo, realRoot, nil
}

// changedNames is ", in a, b and 3 more" for the paths git status shows in repo (staged, modified, untracked, conflicted), so a refusal
// names what to commit or stash; "" when status cannot be read or shows nothing.
func changedNames(ctx context.Context, repo *gitx.Repo) string {
	st, err := repo.Status(ctx)
	if err != nil {
		return ""
	}
	seen := map[string]bool{}
	var paths []string
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	for _, c := range st.Conflicted {
		add(c.Path)
	}
	for _, c := range st.Staged {
		add(c.Path)
	}
	for _, c := range st.Unstaged {
		add(c.Path)
	}
	for _, p := range st.Untracked {
		add(p)
	}
	if len(paths) == 0 {
		return ""
	}
	const shown = 5
	names := make([]string, 0, shown)
	for _, p := range paths[:min(len(paths), shown)] {
		names = append(names, clipRunes(strings.Join(strings.Fields(p), " "), 120)) // a path may hold a newline: keep the refusal on one line
	}
	txt := strings.Join(names, ", ")
	if len(paths) > shown {
		txt += fmt.Sprintf(" and %d more", len(paths)-shown)
	}
	return ", in " + txt
}

// sourceDirty reports whether the working tree differs from HEAD (tracked edits and
// untracked, non-ignored files): the state the workspace manager calls "dirty".
func sourceDirty(ctx context.Context, repo *gitx.Repo) (bool, error) {
	tree, err := repo.SnapshotTree(ctx)
	if err != nil {
		return false, err
	}
	head, err := repo.ResolveTree(ctx, "HEAD")
	if err != nil {
		return false, err
	}
	return tree != head, nil
}

// buildIsolation creates or reopens the team's merge queue. Cleanup preserves
// resumable namespaces; older unpinned trees are salvaged before removal.
func (s *Session) buildIsolation(ctx context.Context) (*swarm.Isolation, error) {
	p := s.iso
	if p == nil {
		return nil, nil
	}
	s.pruneStale(ctx, p)

	mgr := &workspace.Manager{
		Repo: p.repo, Dir: p.dir, Prefix: p.prefix,
		// The trees start from what the person sees now, uncommitted edits included, and
		// the result is applied on top of exactly that. With Commit the checkout is clean
		// (planIsolation checked) and the base is the branch's commit.
		Snapshot: !p.commit,
		// The session directory is locked (New took it), so a tree of this session's
		// namespace that a reboot left behind is ours to take over.
		Exclusive: dirLocks,
		OnEvent:   workspace.EmitTo(s.Log),
	}
	// The commits are the person's: they publish this history. An unset identity
	// leaves each agent authoring its own.
	if owner, ok, err := p.repo.UserIdentity(ctx); err == nil && ok {
		mgr.Owner = owner
	}
	if p.resume != nil {
		mgr.Base, mgr.Snapshot = p.resume.Base, false
	}
	if v := s.opts.Verify; v != "" && !strings.Contains(v, "{dirs}") && s.opts.Swarm && s.opts.Sink != nil {
		// Every worker's tree holds only its own task's changes, so a command over the whole
		// repository fails on the others' bugs until they are merged, and they wait for each
		// other (a real run stood still for ten minutes on three one-line fixes).
		hint := `--verify "go test {dirs}"`
		if strings.Contains(v, "./...") {
			hint = "--verify " + strconv.Quote(strings.Replace(v, "./...", "{dirs}", 1))
		}
		s.opts.Sink.Notice("", "warn", "--verify has no {dirs} and the workers have trees of their own: a check of the whole repository cannot pass until every task is merged, so tasks that wait on each other may stall; name the directories of the task with {dirs}, as in "+hint)
	}
	branch, err := p.repo.Branch(ctx)
	if err != nil {
		return nil, err
	}
	p.push = s.progressPusher(ctx, p, branch)
	onEvent := mgr.OnEvent
	if p.push != nil {
		forward := mgr.OnEvent
		onEvent = func(e workspace.Event) {
			if forward != nil {
				forward(e)
			}
			if e.Type == workspace.EventMerged {
				if after, _ := e.Data["after"].(string); after != "" {
					p.push.Kick(after)
				}
			}
		}
	}
	q, err := workspace.NewQueue(ctx, mgr, workspace.QueueOptions{VerifyCmd: s.opts.Verify, Verify: s.queueVerifier(), Resume: p.resume != nil, OnEvent: onEvent,
		CombineVerify: swarm.CombineVerify(s.opts.Verify), MaxBatch: s.mergeBatch()})
	if err != nil {
		if errors.Is(err, workspace.ErrNoCommits) {
			return nil, errors.New("worktree isolation starts every tree from a commit, and the repository has none yet: commit the project first")
		}
		return nil, fmt.Errorf("worktree isolation: %w", err)
	}
	p.mgr, p.queue = mgr, q
	if p.resume != nil && q.Tip() != q.Base() {
		p.push.Kick(q.Tip()) // what the stopped run merged may never have reached the remote
	}
	if p.resume == nil {
		record := isolationRecord{Version: 1, Root: s.opts.Root, Cwd: s.opts.Cwd, Dir: p.dir, Prefix: p.prefix,
			Base: q.Base(), Commit: p.commit, Branch: branch}
		if err := p.repo.CreateBranch(ctx, p.prefix+"/_resume", q.Base()); err != nil {
			return nil, err
		}
		if _, err := s.Log.Emit("", isolationEvent, record); err != nil {
			return nil, err
		}
		if err := s.Log.Flush(); err != nil {
			return nil, err
		}
	}
	return &swarm.Isolation{Manager: mgr, Queue: q, Commit: p.commit, Subdir: p.subdir, Checkpoints: s.treeCheckpoints,
		Resumable: true, CheckoutBranch: branch, Applying: func() func([]string) {
			renew := s.trustWrite()
			return func(files []string) { renew(files, "the team's merge") }
		}, SaveIntegration: func(state swarm.IntegrationState) error {
			if _, err := s.Log.Emit("swarm", integrationStateEvent, state); err != nil {
				return err
			}
			return s.Log.Flush()
		}}, nil
}

// WorktreeIsolation reports whether this session's workers use private worktrees.
func (s *Session) WorktreeIsolation() bool { return s.iso != nil }

// pruneStale cleans up unpinned stale workspaces of this repository. It never touches a
// tree whose owner is running, and never destroys work: uncommitted changes are
// committed onto the tree's branch first, and a branch with commits that exist nowhere
// else is kept. What it kept is worth a line to the person.
func (s *Session) pruneStale(ctx context.Context, p *isoPlan) {
	sweeper := &workspace.Manager{Repo: p.repo, Dir: p.top, Prefix: "sleipnir", OnEvent: workspace.EmitTo(s.Log)}
	pctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	refs, err := p.repo.Branches(pctx, "sleipnir/")
	if err != nil {
		s.tell("warn", "could not inspect recovery references: "+err.Error())
		return
	}
	keep := []string{p.prefix}
	for _, ref := range refs {
		if strings.HasSuffix(ref.Name, "/_resume") {
			keep = append(keep, strings.TrimSuffix(ref.Name, "/_resume"))
		}
	}
	rep, err := sweeper.Prune(pctx, workspace.PruneOptions{Salvage: true, KeepPrefixes: keep})
	if err != nil {
		s.tell("warn", "could not clean up worktrees left by earlier sessions: "+firstLine(err.Error(), 200))
		return
	}
	var kept []string
	for _, b := range rep.BranchesKept {
		kept = append(kept, b.Branch)
	}
	for _, a := range rep.Kept {
		if a.Path != "" {
			kept = append(kept, a.Path)
		}
	}
	if len(rep.Removed) == 0 && len(kept) == 0 {
		return
	}
	msg := fmt.Sprintf("cleaned up %d worktree(s) that earlier sessions of this repository left behind", len(rep.Removed))
	if len(kept) > 0 {
		shown := kept
		if len(shown) > 3 {
			shown = shown[:3]
		}
		msg += fmt.Sprintf("; %d branch(es) or tree(s) hold work that was never merged and were kept: %s", len(kept), strings.Join(shown, ", "))
		if len(kept) > len(shown) {
			msg += fmt.Sprintf(" and %d more", len(kept)-len(shown))
		}
		msg += " (git log <branch> shows it; sleipnir never deletes it)"
	}
	s.tell("info", msg)
}

// treeCheckpoints builds the checkpoint hooks of one worker tree: a store of its own,
// rooted at the tree, so the paths it records are the project's paths. The person's
// /rewind works on the checkout's store: what the merge queue's result changes there
// is recorded in it when it is applied (swarm.Integrate).
func (s *Session) treeCheckpoints(agent, dir string) (tools.Snapshotter, func(agent, path string)) {
	st, err := checkpoint.New(filepath.Join(s.Dir, "checkpoints-trees", agent), s.Blobs, dir)
	if err != nil {
		s.tell("warn", "no separate checkpoints for "+agent+"'s worktree: "+firstLine(err.Error(), 160))
		return s.Ckpt, s.Ckpt.After // outside its root the store records absolute paths: the edit is still recorded
	}
	st.Begin(agent + " worktree")
	return st, st.After
}

// Finish ends an isolated run: the swarm stops, the verified result reaches the
// person's checkout (as uncommitted edits, or as commits with Options.Commit), the
// worker trees are retained for resume and the merge queue closes. The report
// says what happened; when the result could not be applied it names the branch that
// holds it and the one command that gets it. It is safe to call more than once (the
// report of the first call is returned again) and returns nil for a session that is
// not an isolated swarm, which it leaves running.
func (s *Session) Finish(ctx context.Context) *swarm.IntegrationReport {
	if s.Swarm == nil || s.iso == nil {
		return nil
	}
	s.mu.Lock()
	if s.finish != nil {
		rep := s.finish
		s.mu.Unlock()
		return rep
	}
	s.mu.Unlock()
	rep := s.Swarm.Finish(ctx)
	s.iso.push.Wait(ctx) // the last merge's push, before the process may exit
	s.mu.Lock()
	first := s.finish == nil
	if first {
		s.finish = rep
	}
	s.mu.Unlock()
	if first && rep != nil && !rep.Applied {
		s.tell("warn", rep.Message)
	}
	return rep
}

// progressPusher is the pusher of the integration branch, nil when swarm.push_progress
// (the push-progress plugin) is off or the checkout has no push remote.
func (s *Session) progressPusher(ctx context.Context, p *isoPlan, branch string) *progressPusher {
	if s.plugins != nil && !s.plugins.On(plugin.PushProgress) { // swarm.push_progress is a layer of the plugin's state
		return nil
	}
	if s.plugins == nil && (s.cfg == nil || s.cfg.Swarm.PushProgress == nil || !*s.cfg.Swarm.PushProgress) {
		return nil
	}
	git := commandGit(p.repo.Root())
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	remote := pushRemote(rctx, git, branch)
	if remote == "" {
		return nil
	}
	name := func(tip string) string {
		// A resumed session keeps pushing where it did before, whatever has merged since.
		if b := s.lastProgressBranch(); b != "" {
			return b
		}
		topic := s.goalObjective()
		if topic == "" && p.queue != nil { // no standing goal: the first work merged says what this is
			sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if out, err := git(sctx, "log", "--reverse", "--format=%s", p.queue.Base()+".."+tip); err == nil {
				first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
				topic = strings.Trim(strings.TrimPrefix(first, "Merge "), `"`)
			}
		}
		return progressBranch(p.prefix, topic)
	}
	hold := func() string {
		if p.queue == nil {
			return ""
		}
		hctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return snapshotSecrets(hctx, git, p.queue.Base())
	}
	return &progressPusher{git: git, remote: remote, name: name, log: s.Log, tell: s.tell, hold: hold}
}

// lastProgressBranch is the remote branch this session's log last recorded a progress
// push to ("" when there is none).
func (s *Session) lastProgressBranch() string {
	_ = s.Log.Flush()
	branch := ""
	_ = events.Scan(filepath.Join(s.Dir, "events.jsonl"), func(e events.Event) error {
		if e.Type != TypeProgressPush {
			return nil
		}
		var d struct {
			Branch string `json:"branch"`
		}
		if json.Unmarshal(e.Data, &d) == nil && d.Branch != "" {
			branch = d.Branch
		}
		return nil
	})
	return branch
}

// ignoredChecker says whether a path of the checkout is one git does not track there (perm.Config.Ignored): the trees are made from
// the commits, so a file git ignores (often a data set or other large local input the person keeps beside the project), a file
// created in the checkout after the trees were made (a research run's brief, a note the person added) and, with Commit, every
// untracked file are in the checkout and in no tree. Reading the checkout's copy of an untracked file a tree does have is harmless.
// Answers are remembered for a short while: the engine asks about every read of such a file, and a model reads the same file often.
func (p *isoPlan) ignoredChecker() func(string) bool {
	root := evalLoose(p.repo.Root())
	git := commandGit(root)
	var mu sync.Mutex
	type answer struct {
		v  bool
		at time.Time
	}
	seen := map[string]answer{}
	return func(path string) bool {
		rel, err := filepath.Rel(root, filepath.FromSlash(path))
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			return false
		}
		rel = filepath.ToSlash(rel)
		if rel == ".git" || strings.HasPrefix(rel, ".git/") {
			return false
		}
		now := time.Now()
		mu.Lock()
		a, ok := seen[rel]
		mu.Unlock()
		if ok && now.Sub(a.at) < untrackedMemo {
			return a.v
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// Exit 0: git tracks the path (or a file below it); 1: it does not; anything else (a path through a link, a broken
		// repository): not known, so refused.
		_, err = git(ctx, "ls-files", "--error-unmatch", "--", ":(literal)"+rel) // a name with [, ? or * is that name, not a pattern
		var ee *exec.ExitError
		v := errors.As(err, &ee) && ee.ExitCode() == 1
		mu.Lock()
		if len(seen) >= 4096 {
			clear(seen)
		}
		seen[rel] = answer{v, now}
		mu.Unlock()
		return v
	}
}

// untrackedMemo is how long ignoredChecker trusts an answer: a merge with Commit makes an untracked path tracked during a run.
const untrackedMemo = 30 * time.Second

// releaseIsolation undoes buildIsolation when the session could not be built.
func (s *Session) releaseIsolation() {
	p := s.iso
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if p.queue != nil {
		_ = p.queue.Close(ctx)
		if p.resume == nil {
			repo := p.repo
			_ = repo.DeleteBranch(ctx, p.queue.Branch())
			_ = repo.DeleteBranch(ctx, p.prefix+"/_base")
			_ = repo.DeleteBranch(ctx, p.prefix+"/_resume")
		}
	}
	if p.mgr != nil {
		for _, tree := range p.mgr.Trees() {
			_ = tree.Release(ctx)
		}
	}
	if p.ownsDir {
		_ = os.Remove(p.dir) // only if it is empty
	}
}

// isolationRecord fixes the original checkout, base and integration mode for every
// continuation. Recovery never derives a new base from today's dirty checkout.
type isolationRecord struct {
	Version int    `json:"version"`
	Root    string `json:"root"`
	Cwd     string `json:"cwd"`
	Dir     string `json:"dir"`
	Prefix  string `json:"prefix"`
	Base    string `json:"base"`
	Commit  bool   `json:"commit"`
	Branch  string `json:"branch"`
}

const isolationEvent = "session.isolation"
const integrationStateEvent = "swarm.integration_state"

// readIsolation reads recovery metadata strictly. A corrupt log or unsupported
// version cannot authorize modifying a previous session's worktrees.
func readIsolation(dir string) (*isolationRecord, swarm.IntegrationState, error) {
	var record *isolationRecord
	var state swarm.IntegrationState
	err := events.Scan(filepath.Join(dir, "events.jsonl"), func(e events.Event) error {
		switch e.Type {
		case isolationEvent:
			var rec isolationRecord
			if err := json.Unmarshal(e.Data, &rec); err != nil {
				return err
			}
			if rec.Version != 1 || rec.Base == "" || rec.Root == "" || rec.Cwd == "" || rec.Dir == "" || rec.Prefix == "" {
				return errors.New("unsupported or incomplete isolation recovery record")
			}
			if record != nil && *record != rec {
				return errors.New("conflicting isolation recovery records")
			}
			record = &rec
		case integrationStateEvent:
			state = swarm.IntegrationState{}
			if err := json.Unmarshal(e.Data, &state); err != nil {
				return err
			}
		}
		return nil
	})
	return record, state, err
}

// tell logs a notice and shows it through the sink.
func (s *Session) tell(level, msg string) {
	s.Log.Emit("", "notice", map[string]any{"level": level, "msg": msg})
	if s.opts.Sink != nil {
		s.opts.Sink.Notice("", level, msg)
	}
}

// evalLoose resolves symlinks in the longest existing prefix of p and appends the
// rest, so it works for paths that do not exist yet.
func evalLoose(p string) string {
	p = filepath.Clean(p)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	parent := filepath.Dir(p)
	if parent == p {
		return p
	}
	return filepath.Join(evalLoose(parent), filepath.Base(p))
}

// samePathLoose compares paths after best-effort canonicalization by evalLoose.
func samePathLoose(a, b string) bool { return evalLoose(a) == evalLoose(b) }

// inside reports whether p is dir or lies under it.
func inside(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return false
	}
	return rel == "." || filepath.IsLocal(rel)
}

// mergeBatch is the merge queue's QueueOptions.MaxBatch: swarm.merge_batch, else the queue's default.
func (s *Session) mergeBatch() int {
	if s.cfg == nil {
		return 0
	}
	return s.cfg.Swarm.MergeBatch
}
