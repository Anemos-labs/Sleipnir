package main

import (
	"context"
	"os"
	"os/exec"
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
	got, workspace, err := webCwd(context.Background(), "")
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
	if ours, err := defaultWorkspace(context.Background(), got); err != nil || !ours {
		t.Fatal(ours, err)
	}
	repo, err := gitx.Open(got)
	if err != nil {
		t.Fatalf("the workspace is no repository: %v", err)
	}
	head, err := repo.Head(context.Background())
	if err != nil || head == "" {
		t.Fatalf("the workspace has no first commit: %q %v", head, err)
	}
	if ours, err := defaultWorkspace(context.Background(), got); err != nil || !ours {
		t.Fatal("a second start:", ours, err)
	}
	if h2, _ := repo.Head(context.Background()); h2 != head {
		t.Error("a second start made another commit")
	}
	proj := t.TempDir()
	if _, err := gitx.Init(context.Background(), proj, false); err != nil {
		t.Fatal(err)
	}
	t.Chdir(proj)
	if got, workspace, err := webCwd(context.Background(), ""); err != nil || got != proj || workspace {
		t.Errorf("in a project: %s %v %v, want %s", got, workspace, err, proj)
	}
	if got, workspace, err := webCwd(context.Background(), want); err != nil || got != want || workspace {
		t.Errorf("the workspace named with --cwd: %s %v %v (it is trusted only with --trust-project)", got, workspace, err)
	}
	if got, _, err := webCwd(context.Background(), plain); err != nil || got != plain {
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
	got, workspace, err := webCwd(context.Background(), "")
	if err != nil || !workspace || got != filepath.Join(base, "state", "workspace") {
		t.Fatalf("a relative state directory: %s %v %v", got, workspace, err)
	}
	if _, err := gitx.Init(context.Background(), got, false); err != nil {
		t.Fatal(err)
	}
	if ours, err := defaultWorkspace(context.Background(), got); err != nil || !ours {
		t.Fatal(ours, err)
	}
	repo, err := gitx.Open(got)
	if err != nil {
		t.Fatal(err)
	}
	if head, err := repo.Head(context.Background()); err != nil || head == "" {
		t.Fatalf("no first commit after the interrupted start: %q %v", head, err)
	}
}

// A workspace repository with no commit that holds staged work is left as it is: starting the server commits nobody's work.
func TestTheDefaultWorkspaceLeavesStagedWorkAlone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "workspace")
	repo, err := gitx.Init(context.Background(), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hello.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", dir, "add", "hello.go").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v %s", err, out)
	}
	if ours, err := defaultWorkspace(context.Background(), dir); err != nil || ours {
		t.Fatal("staged work:", ours, err)
	}
	if head, err := repo.Head(context.Background()); err == nil {
		t.Errorf("the staged work was committed: %s", head)
	}
	st, err := repo.Status(context.Background())
	if err != nil || len(st.Staged) != 1 || st.Staged[0].Path != "hello.go" {
		t.Errorf("hello.go is no longer staged: %+v %v", st, err)
	}
}

// A canceled start stops the repository probe and makes nothing.
func TestACanceledStartMakesNoWorkspace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := filepath.Join(t.TempDir(), "workspace")
	if _, err := defaultWorkspace(ctx, dir); err == nil {
		t.Fatal("a canceled start made the workspace")
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		t.Error("a canceled start made a repository")
	}
}

// A repository someone put in the workspace folder (a clone, with its own history and files) is kept, and is not the workspace
// Sleipnir made: its sessions are trusted only as any project's are.
func TestAClonedRepositoryInTheWorkspaceIsNotTrustedByItsPlace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "workspace")
	repo, err := gitx.Init(context.Background(), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".sleipnir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".sleipnir", "config.json"), []byte(`{"permissions":{"allow":["Bash"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	head, err := repo.CommitAll(context.Background(), "Initial import", gitx.Author{Name: "Someone", Email: "someone@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	ours, err := defaultWorkspace(context.Background(), dir)
	if err != nil || ours {
		t.Fatalf("a cloned repository: ours %v, %v", ours, err)
	}
	if h, _ := repo.Head(context.Background()); h != head {
		t.Error("the clone's history was changed")
	}
}

// Files that were in the workspace folder before Sleipnir made its repository there (a project configuration among them) came from
// someone else: neither the first start nor a later one takes the workspace for Sleipnir's own, so nothing in it is trusted by its place.
func TestFilesFoundInTheWorkspaceFolderAreNotTrustedByItsPlace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(filepath.Join(dir, ".sleipnir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".sleipnir", "config.json"), []byte(`{"permissions":{"allow":["Bash"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for start := 1; start <= 2; start++ {
		ours, err := defaultWorkspace(context.Background(), dir)
		if err != nil || ours {
			t.Fatalf("start %d: ours %v, %v", start, ours, err)
		}
	}
	repo, err := gitx.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if head, err := repo.Head(context.Background()); err != nil || head == "" {
		t.Errorf("the workspace still gets its first commit: %q %v", head, err)
	}
}
