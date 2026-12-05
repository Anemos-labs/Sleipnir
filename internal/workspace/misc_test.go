package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/gitx"
)

func TestEmitToAdaptsAnEventLog(t *testing.T) {
	log := events.NewMemLog()
	fn := EmitTo(log)
	fn.emit(EventCommit, "be-1", "T-9", map[string]any{"tip": "abc"})
	fn.emit(EventPrune, "", "", nil)
	evs := log.All()
	if len(evs) != 2 || evs[0].Type != EventCommit || evs[0].Agent != "be-1" || !bytes.Contains(evs[0].Data, []byte(`"task":"T-9"`)) || !bytes.Contains(evs[0].Data, []byte(`"tip":"abc"`)) {
		t.Fatalf("events: %+v", evs)
	}
	if EmitTo(nil) != nil {
		t.Fatal("EmitTo(nil) should be nil")
	}
	var nilFn EventFunc
	nilFn.emit("x", "", "", nil) // a nil sink is a no-op, not a panic
}

func TestProcStatParsing(t *testing.T) {
	if runtimeGOOS() == "windows" {
		t.Skip()
	}
	// our own process: alive, with a start time where the platform can tell (/proc on
	// Linux, the kernel's process table on macOS)
	canTell := runtimeGOOS() == "linux" || runtimeGOOS() == "darwin"
	if !pidExists(os.Getpid()) {
		t.Fatal("own pid reported dead")
	}
	if pidExists(deadPID(t)) {
		t.Fatal("dead pid reported alive")
	}
	if pidExists(0) || pidExists(-1) {
		t.Fatal("invalid pids")
	}
	if canTell && procStart(os.Getpid()) == 0 {
		t.Fatal("no start time for our own process")
	}
	// a marker of a live process with matching start is alive; reused pid (start differs) is dead
	mk := &marker{PID: os.Getpid(), Start: procStart(os.Getpid()), BootID: bootID()}
	if mk.owner() != ownerAlive {
		t.Fatal("own marker not alive")
	}
	if canTell {
		mk.Start++
		if mk.owner() != ownerDead {
			t.Fatal("reused pid must read as dead")
		}
	}
	if (&marker{PID: 0}).owner() != ownerDead {
		t.Fatal("pid 0")
	}
	if (&marker{PID: os.Getpid(), BootID: "elsewhere"}).owner() != ownerUnknown {
		t.Fatal("other boot")
	}
	// another container on the same machine: same boot, different process ids
	if ns := pidNamespace(); ns != "" {
		other := &marker{PID: os.Getpid(), BootID: bootID(), PIDNS: "pid:[0]"}
		if other.owner() != ownerUnknown {
			t.Fatal("a pid from another pid namespace cannot be judged, and must not read as dead")
		}
		here := &marker{PID: os.Getpid(), BootID: bootID(), PIDNS: ns}
		if here.owner() != ownerAlive {
			t.Fatal("own pid namespace")
		}
		if self := currentSelf(); self.pidns != ns {
			t.Fatalf("currentSelf: %q, want %q", self.pidns, ns)
		}
	}
}

func TestCorruptMarkersMakeATreeForeign(t *testing.T) {
	dir := newRepo(t)
	repo := openRepo(t, dir)
	m := newManager(t, repo)
	a := mustCreate(t, m, "a")
	admin := a.repo.GitDir()
	orphan(t, a)
	for name, content := range map[string]string{
		"garbage":       "not json at all",
		"empty":         "",
		"wrong version": `{"v":99,"prefix":"sleipnir/s1","agent":"a","path":"` + a.Path + `"}`,
		"no agent":      `{"v":1,"prefix":"sleipnir/s1","path":"` + a.Path + `"}`,
		"other prefix":  `{"v":1,"prefix":"someone/else","agent":"a","path":"` + a.Path + `","pid":1}`,
		"other path":    `{"v":1,"prefix":"sleipnir/s1","agent":"a","path":"/somewhere/else","pid":1}`,
	} {
		must(t, os.WriteFile(filepath.Join(admin, markerFile), []byte(content), 0o600))
		if err := a.Remove(tctx(t), true); !errors.Is(err, ErrForeign) {
			t.Errorf("%s: Remove = %v, want ErrForeign", name, err)
		}
		fresh := &Manager{Repo: repo, Dir: m.Dir, Prefix: "sleipnir/s1", Clock: testClock()}
		rep, err := fresh.Prune(tctx(t), PruneOptions{Force: true})
		if err != nil || len(rep.Removed) != 0 || !exists(a.Path) {
			t.Errorf("%s: Prune removed a tree with a bad marker: %+v %v", name, rep, err)
		}
		if list, _ := fresh.List(tctx(t)); len(list) != 0 {
			t.Errorf("%s: List shows %+v", name, list)
		}
	}
}

func TestManagerOverALinkedWorktree(t *testing.T) {
	// the user runs the harness from a linked worktree of their own repository
	dir := newRepo(t)
	userWT := filepath.Join(t.TempDir(), "user-worktree")
	rawGit(t, dir, "worktree", "add", "-q", "-b", "feature", userWT)
	repo := openRepo(t, userWT)
	if !repo.IsLinked() {
		t.Fatal("not linked")
	}
	m := newManager(t, repo)
	a := mustCreate(t, m, "a")
	edit(t, a, "README.md", "# from a linked worktree\n")
	if _, err := a.Commit(tctx(t), "linked"); err != nil {
		t.Fatal(err)
	}
	if readFile(t, filepath.Join(userWT, "README.md")) != "# project\n" || readFile(t, filepath.Join(dir, "README.md")) != "# project\n" {
		t.Fatal("a checkout of the user's was touched")
	}
	must(t, a.Remove(tctx(t), true))
	list, _ := m.List(tctx(t))
	for _, i := range list {
		if strings.Contains(i.Path, "user-worktree") {
			t.Fatal("the user's worktree was listed as ours")
		}
	}
}

// TestManagersInSeveralProcessesShareARepository re-executes the test binary as
// child processes that each create trees, commit and remove them in the same
// repository at the same time: git's own lock files are what stands between them.
func TestManagersInSeveralProcessesShareARepository(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns processes")
	}
	skipWithoutUnix(t)
	if os.Getenv("SLEIPNIR_WORKSPACE_CHILD") != "" {
		return
	}
	dir := newRepo(t)
	trees := t.TempDir()
	const procs, perProc = 4, 6
	var wg sync.WaitGroup
	outs := make([][]byte, procs)
	errs := make([]error, procs)
	for i := 0; i < procs; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestWorkspaceChildProcess$", "-test.count=1")
			cmd.Env = append(fixtureEnv(t.TempDir()),
				"SLEIPNIR_WORKSPACE_CHILD=1", "SLEIPNIR_CHILD_REPO="+dir, "SLEIPNIR_CHILD_DIR="+filepath.Join(trees, fmt.Sprintf("p%d", i)),
				fmt.Sprintf("SLEIPNIR_CHILD_ID=%d", i), fmt.Sprintf("SLEIPNIR_CHILD_N=%d", perProc))
			outs[i], errs[i] = cmd.CombinedOutput()
		}()
	}
	wg.Wait()
	for i := range outs {
		if errs[i] != nil {
			t.Fatalf("child %d: %v\n%s", i, errs[i], outs[i])
		}
	}
	// the repository is consistent and nothing was left behind
	rawGit(t, dir, "fsck", "--no-dangling")
	repo := openRepo(t, dir)
	wts, _ := repo.Worktrees(tctx(t))
	if len(wts) != 1 {
		t.Fatalf("worktrees left: %+v", wts)
	}
	if br, _ := repo.Branches(tctx(t), "sleipnir/"); len(br) != 0 {
		t.Fatalf("branches left: %+v", br)
	}
}

func TestWorkspaceChildProcess(t *testing.T) {
	if os.Getenv("SLEIPNIR_WORKSPACE_CHILD") == "" {
		t.Skip("helper for TestManagersInSeveralProcessesShareARepository")
	}
	repo, err := gitx.Open(os.Getenv("SLEIPNIR_CHILD_REPO"), gitx.WithHermeticConfig(), gitx.WithLockWait(30_000_000_000))
	if err != nil {
		t.Fatal(err)
	}
	id := os.Getenv("SLEIPNIR_CHILD_ID")
	var n int
	fmt.Sscanf(os.Getenv("SLEIPNIR_CHILD_N"), "%d", &n)
	m := &Manager{Repo: repo, Dir: os.Getenv("SLEIPNIR_CHILD_DIR"), Prefix: "sleipnir/proc" + id, Clock: testClock()}
	for i := 0; i < n; i++ {
		tr, err := m.Create(tctx(t), fmt.Sprintf("w-%d", i), CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		edit(t, tr, "work.txt", fmt.Sprintf("proc %s worker %d\n", id, i))
		if _, err := tr.Commit(tctx(t), "work"); err != nil {
			t.Fatal(err)
		}
		if err := tr.Remove(tctx(t), true); err != nil {
			t.Fatal(err)
		}
	}
}
