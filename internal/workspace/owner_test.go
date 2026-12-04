package workspace

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/gitx"
)

// With an owner, the commits of the trees are the person's and the agent rides
// along as a trailer; the message keeps its own trailers in one block.
func TestOwnerAuthorsTheCommits(t *testing.T) {
	skipWithoutUnix(t)
	dir := newRepo(t)
	repo := openRepo(t, dir)
	m := newManager(t, repo)
	m.Owner = gitx.Author{Name: "Ada Lovelace", Email: "ada@example.com"}
	a := mustCreate(t, m, "fe-1")
	edit(t, a, "a.txt", "a\n")
	head, err := a.Commit(tctx(t), "Add a\n\nSleipnir-Task: T1")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := repo.CommitInfo(tctx(t), head)
	if c.Author.Name != "Ada Lovelace" || c.Author.Email != "ada@example.com" || c.Committer.Email != "ada@example.com" {
		t.Fatalf("the agent's commit is not the owner's: %+v", c)
	}
	if c.Subject != "Add a" || c.Body != "Sleipnir-Task: T1\nSleipnir-Agent: fe-1" {
		t.Fatalf("message %q / %q", c.Subject, c.Body)
	}
}

func TestUserIdentity(t *testing.T) {
	skipWithoutUnix(t)
	dir := newRepo(t)
	repo := openRepo(t, dir)
	rawGit(t, dir, "config", "user.name", "Ada Lovelace")
	rawGit(t, dir, "config", "user.email", "ada@example.com")
	a, ok, err := repo.UserIdentity(tctx(t))
	if err != nil || !ok || a.Name != "Ada Lovelace" || a.Email != "ada@example.com" {
		t.Fatalf("identity %+v %v %v", a, ok, err)
	}
}
