package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/gitx"
)

// sleipnir web with no --cwd works in the project it was started in (a git work tree); started anywhere else (a home folder, a
// launcher's), its sessions work in the default workspace of the state directory, a git repository with a first commit made once,
// so that what the agents write is listed and diffed as in a project. --cwd always wins, and only the workspace chosen by sleipnir
// web itself is reported as such (its sessions start trusted).
func TestWebSessionsWorkInAProjectOrTheDefaultWorkspace(t *testing.T) {
	state := t.TempDir()
	t.Setenv("SLEIPNIR_HOME", state)
	plain := t.TempDir()
	t.Chdir(plain)
	got, workspace, err := webCwd("")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(state, "workspace")
	if got != want || !workspace {
		t.Fatalf("outside a project: %s %v, want %s", got, workspace, want)
	}
	if _, err := os.Stat(got); err == nil {
		t.Fatal("choosing the workspace made it: it is made once the address is bound")
	}
	if err := defaultWorkspace(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	repo, err := gitx.Open(got)
	if err != nil {
		t.Fatalf("the workspace is no repository: %v", err)
	}
	head, err := repo.Head(context.Background())
	if err != nil || head == "" {
		t.Fatalf("the workspace has no first commit: %q %v", head, err)
	}
	if err := defaultWorkspace(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	if h2, _ := repo.Head(context.Background()); h2 != head {
		t.Error("a second start made another commit")
	}
	proj := t.TempDir()
	if _, err := gitx.Init(context.Background(), proj, false); err != nil {
		t.Fatal(err)
	}
	t.Chdir(proj)
	if got, workspace, err := webCwd(""); err != nil || got != proj || workspace {
		t.Errorf("in a project: %s %v %v, want %s", got, workspace, err, proj)
	}
	if got, workspace, err := webCwd(want); err != nil || got != want || workspace {
		t.Errorf("the workspace named with --cwd: %s %v %v (it is trusted only with --trust-project)", got, workspace, err)
	}
	if got, _, err := webCwd(plain); err != nil || got != plain {
		t.Errorf("--cwd: %s %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(plain, ".git")); err == nil {
		t.Error("a folder given with --cwd was made a repository")
	}
}

// A start interrupted after the repository was made, before its first commit, is completed by the next start; a relative state
// directory gives an absolute workspace.
func TestTheDefaultWorkspaceGetsItsFirstCommitAfterAnInterruptedStart(t *testing.T) {
	base := t.TempDir()
	t.Chdir(base)
	t.Setenv("SLEIPNIR_HOME", "state")
	got, workspace, err := webCwd("")
	if err != nil || !workspace || got != filepath.Join(base, "state", "workspace") {
		t.Fatalf("a relative state directory: %s %v %v", got, workspace, err)
	}
	if _, err := gitx.Init(context.Background(), got, false); err != nil {
		t.Fatal(err)
	}
	if err := defaultWorkspace(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	repo, err := gitx.Open(got)
	if err != nil {
		t.Fatal(err)
	}
	if head, err := repo.Head(context.Background()); err != nil || head == "" {
		t.Fatalf("no first commit after the interrupted start: %q %v", head, err)
	}
}
