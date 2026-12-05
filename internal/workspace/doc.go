// Package workspace gives each writing agent a private tree of its own.
//
// Two agents that edit one working tree read each other's half-finished files
// and overwrite each other's changes. The defence used here:
//
//   - Every writer gets a private tree of its own (Manager.Create): a git worktree
//     on its own branch, sharing the repository's object store, so creating one is
//     cheap; or, for a directory that is not a git repository, a copy-on-write
//     snapshot (reflink where the filesystem has it) backed by a private
//     repository, so every operation below behaves identically.
//   - The agent tree merges a child's tree into its parent's directory itself
//     (internal/tree); this package does not merge.
//
// Trust. Repositories and agents are untrusted input to the harness. All git runs
// through internal/gitx, which never lets repository configuration, attributes
// or hooks execute programs. On top of that this package guarantees that it only
// ever deletes what it created: agent ids and branch names are validated, tree
// directories must stay under Manager.Dir (symlinks are not followed), every
// tree carries a marker written into its private git directory, and Remove and
// Prune refuse anything without a matching marker and branch prefix.
//
// Interruptions. A canceled context or a crash never leaves the repository
// half-done. gitx stops git in a way that lets it remove its lock files; the
// steps whose outcome would otherwise be ambiguous (moving a branch, finishing
// the registration of a tree) run to completion on their own bounded context
// once started; and what an interrupted or crashed creation leaves behind is
// cleared by the next Create or Prune.
//
// The integration branch and tree of an older release's merge queue are still
// recognised on disk (their marker, the branch name), so that Prune and Remove
// never take them for an agent's work, and their commits count as kept.
//
// Integration with the rest of the harness (done by the session layer and
// internal/tree, not here): a tree's Path is what tools.Env.Cwd and Root should be
// for that agent, and the checkpoint store for that agent should be rooted there.
// Tree.Reset rewinds a tree to its base at the git level; it invalidates
// checkpoint records of that tree, so begin a new checkpoint after calling it.
package workspace
