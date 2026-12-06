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
// so that what the agents write is listed and diffed as in a project. --cwd always wins.
func TestWebSessionsWorkInAProjectOrTheDefaultWorkspace(t *testing.T) {
	state := t.TempDir()
	t.Setenv("SLEIPNIR_HOME", state)
	plain := t.TempDir()
	t.Chdir(plain)
	got, err := webCwd("")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(state, "workspace")
	if got != want {
		t.Fatalf("outside a project: %s, want %s", got, want)
	}
	repo, err := gitx.Open(got)
	if err != nil {
		t.Fatalf("the workspace is no repository: %v", err)
	}
	head, err := repo.Head(context.Background())
	if err != nil || head == "" {
		t.Fatalf("the workspace has no first commit: %q %v", head, err)
	}
	if !inDefaultWorkspace(got) || inDefaultWorkspace(plain) {
		t.Error("only the default workspace's sessions start trusted")
	}
	if again, err := webCwd(""); err != nil || again != want {
		t.Fatalf("a second start: %s %v", again, err)
	}
	if h2, _ := repo.Head(context.Background()); h2 != head {
		t.Error("a second start made another commit")
	}
	proj := t.TempDir()
	if _, err := gitx.Init(context.Background(), proj, false); err != nil {
		t.Fatal(err)
	}
	t.Chdir(proj)
	if got, err := webCwd(""); err != nil || got != proj {
		t.Errorf("in a project: %s %v, want %s", got, err, proj)
	}
	if got, err := webCwd(plain); err != nil || got != plain {
		t.Errorf("--cwd: %s %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(plain, ".git")); err == nil {
		t.Error("a folder given with --cwd was made a repository")
	}
}
