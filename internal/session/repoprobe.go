package session

import (
	"context"

	"github.com/anemos-labs/sleipnir/internal/gitx"
)

// RepoProbe is what a folder's git repository says about starting a session in it: Bare (no work tree), HasCommits (a commit
// child agents' worktrees can start from), Branch (the checked-out branch, "" when HEAD is detached: Detached), and Clean (nothing
// staged, modified or untracked). Probed is false when git could not be asked (no git, a timeout): the other fields then say
// nothing.
type RepoProbe struct {
	Probed     bool
	Bare       bool
	HasCommits bool
	Branch     string
	Detached   bool
	Clean      bool
}

// ProbeRepo asks git about the repository at dir, which the caller found to be one (its root, or a bare repository), and writes nothing.
func ProbeRepo(ctx context.Context, dir string) RepoProbe {
	repo, err := gitx.Open(dir)
	if err != nil {
		return RepoProbe{}
	}
	if repo.IsBare() {
		return RepoProbe{Probed: true, Bare: true}
	}
	st, err := repo.Status(ctx)
	if err != nil {
		return RepoProbe{}
	}
	return RepoProbe{Probed: true, HasCommits: st.Head != "", Branch: st.Branch, Detached: st.Detached || st.Branch == "", Clean: st.Clean()}
}
