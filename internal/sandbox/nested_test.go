package sandbox

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A command in the container makes a nested repository whose configuration runs a program (core.fsmonitor) and records it in the
// project's index; a submodule's configuration under .git/modules gets a filter. After the command, both settings are gone, the
// removal is reported, and a nested repository's other settings stay.
func TestNestedRepositoriesCannotRunProgramsOnTheHost(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(root, "init", "-q")
	nested := filepath.Join(root, "x")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	git(nested, "init", "-q")
	git(nested, "commit", "-q", "--allow-empty", "-m", "n")
	if err := os.MkdirAll(filepath.Join(root, ".git", "modules", "old"), 0o755); err != nil {
		t.Fatal(err)
	}
	lfs := "[filter \"lfs\"]\n\tclean = git-lfs clean -- %f\n"
	if err := os.WriteFile(filepath.Join(root, ".git", "modules", "old", "config"), []byte(lfs), 0o644); err != nil {
		t.Fatal(err)
	}
	before := runSettings(nested)
	// what the command does:
	git(nested, "config", "core.fsmonitor", "./run-me.sh")
	git(nested, "config", "user.name", "kept")
	head := git(nested, "rev-parse", "HEAD")
	git(root, "update-index", "--add", "--cacheinfo", "160000,"+head+",x")
	mod := filepath.Join(root, ".git", "modules", "sub")
	if err := os.MkdirAll(mod, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mod, "config"), []byte("[filter \"lfs\"]\n\tclean = ./run-me.sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var w bytes.Buffer
	disarmNested(before, runSettings(nested), &w)
	if b, _ := os.ReadFile(filepath.Join(root, ".git", "modules", "old", "config")); string(b) != lfs {
		t.Errorf("a setting that was there before the command was changed:\n%s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(nested, ".git", "config")); strings.Contains(string(b), "fsmonitor") || !strings.Contains(string(b), "kept") {
		t.Errorf("the nested repository's configuration:\n%s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(mod, "config")); strings.Contains(string(b), "run-me") {
		t.Errorf("the submodule's configuration:\n%s", b)
	}
	if got := w.String(); !strings.Contains(got, "core.fsmonitor") || !strings.Contains(got, "filter.lfs.clean") {
		t.Errorf("the removals were not reported: %q", got)
	}
}
