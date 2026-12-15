package session_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/session"
)

// verifyScript is the project's verifier: the number in count.txt must be the number of
// lines in list.txt, and shared.txt must not hold conflict markers. Two changes that are
// each right on their own can be wrong together.
const verifyScript = `want=$(cat count.txt)
have=$(wc -l < list.txt | tr -d ' ')
if [ "$want" != "$have" ]; then echo "FAIL: count.txt says $want but list.txt has $have lines"; exit 1; fi
if grep -q '<<<<<<<' shared.txt; then echo "FAIL: conflict markers in shared.txt"; exit 1; fi
echo OK
`

// isoRepo makes the small project the isolation tests work on (under git, one commit).
func isoRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"README.md":  "# demo\n",
		"shared.txt": "line one\nline two\nline three\n",
		"list.txt":   "alpha\nbeta\n",
		"count.txt":  "2\n",
		"verify.sh":  verifyScript,
		"sub/keep":   "kept\n",
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "init"}} {
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Skipf("git unavailable: %v %s", err, out)
		}
	}
	return dir
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimRight(string(out), "\n")
}

// ProbeRepo says what the New session dialog needs of a repository: commits, branch, cleanliness, and a bare repository for what it is.
func TestProbeRepo(t *testing.T) {
	ctx := context.Background()
	repo := isoRepo(t)
	p := session.ProbeRepo(ctx, repo)
	if !p.Probed || p.Bare || !p.HasCommits || p.Branch == "" || p.Detached || !p.Clean {
		t.Errorf("a clean repository: %+v", p)
	}
	if err := os.WriteFile(filepath.Join(repo, "new.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "checkout", "-q", "--detach")
	if p := session.ProbeRepo(ctx, repo); !p.Probed || p.Clean || !p.Detached {
		t.Errorf("an untracked file on a detached HEAD: %+v", p)
	}
	empty := t.TempDir()
	git(t, empty, "init", "-q")
	if p := session.ProbeRepo(ctx, empty); !p.Probed || p.HasCommits {
		t.Errorf("no commit yet: %+v", p)
	}
	bare := t.TempDir()
	git(t, bare, "init", "-q", "--bare")
	if p := session.ProbeRepo(ctx, bare); !p.Probed || !p.Bare {
		t.Errorf("a bare repository: %+v", p)
	}
	// TMPDIR can be inside a checkout. Stop Git's upward discovery at a
	// dangling gitfile so the empty directory cannot inherit that checkout.
	boundary := t.TempDir()
	if err := os.WriteFile(filepath.Join(boundary, ".git"), []byte("gitdir: missing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(boundary, "plain")
	if err := os.Mkdir(plain, 0o700); err != nil {
		t.Fatal(err)
	}
	if p := session.ProbeRepo(ctx, plain); p.Probed {
		t.Errorf("not a repository: %+v", p)
	}
}
