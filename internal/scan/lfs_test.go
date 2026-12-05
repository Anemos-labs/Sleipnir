package scan

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// A scanned repository's .lfsconfig may point git-lfs, which the person's configuration installs as a filter, at this machine, the
// local network or a cloud's metadata service: the scan's git commands check pointer files out as they are, and nothing is fetched.
func TestAScanCloneFetchesNoLFSObjects(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("git-lfs is not installed")
	}
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "no", http.StatusNotFound)
	}))
	defer srv.Close()

	git := func(dir string, env []string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = dir, env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	plain := t.TempDir() // a home with no filter: the repository is committed as it is
	t.Setenv("HOME", plain)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(plain, ".config"))
	src := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(src, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
	write(".lfsconfig", "[lfs]\n\turl = "+srv.URL+"/lfs\n")
	write("big.bin", "version https://git-lfs.github.com/spec/v1\noid sha256:"+strings.Repeat("a", 64)+"\nsize 10\n")
	env := append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	git(src, env, "init", "-q")
	git(src, env, "add", "-A")
	git(src, env, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "lfs")

	withLFS := t.TempDir() // the person's home, with git-lfs installed as a filter
	cfg := "[filter \"lfs\"]\n\tprocess = git-lfs filter-process\n\trequired = true\n\tclean = git-lfs clean -- %f\n\tsmudge = git-lfs smudge -- %f\n"
	if err := os.WriteFile(filepath.Join(withLFS, ".gitconfig"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", withLFS)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(withLFS, ".config"))
	dst := filepath.Join(t.TempDir(), "clone")
	cmd := exec.Command("git", "-c", "protocol.file.allow=always", "clone", "-q", src, dst) // a local source stands for the remote
	cmd.Env = gitEnv()
	out, _ := cmd.CombinedOutput()
	if n := hits.Load(); n != 0 {
		t.Fatalf("the clone asked the repository's LFS server %d times\n%s", n, out)
	}
}
