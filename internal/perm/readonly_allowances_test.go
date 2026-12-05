package perm

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The read-only shapes an agent uses while it waits or looks around run unasked in default mode: git's listing forms, polling loops
// of read-only commands (a $(seq N) word list included), shell tests and sleeps, and the usage text of known programs. The near
// misses beside each one still ask: a loop body that writes, runs an unknown program or reaches the network, a substitution other
// than seq on literal numbers, git forms that change worktrees, branches or configuration, and --help of a program that may run the
// project's code first.
func TestReadOnlyAllowances(t *testing.T) {
	f := newFixture(t)
	e := f.engine(t, Config{Mode: ModeDefault, Prompter: func(context.Context, Request) Decision { return Decision{} }})
	judge := func(c string) Classification {
		return e.Classify(f.request(rq{tool: "bash", cmd: c, writes: true, cwd: "{root}"}))
	}
	allow := []string{
		`git worktree list`, `git worktree list --porcelain`, `git branch --list`, `git branch -a -v`, `git log --oneline -5`,
		`git show HEAD`, `git status --short`, `git diff HEAD~1`, `git rev-parse --abbrev-ref HEAD`, `git ls-files`, `git remote -v`,
		`git config --get user.name`, `git --help`, `git -h`,
		`sleep 3`, `seq 1 40`, `true`, `test -f main.go`, `[ -f main.go ]`, `[[ -d src ]]`,
		`for i in $(seq 1 40); do ls src/ && cat main.go; sleep 3; done`,
		`for i in $(seq 40); do ls src/; sleep 1; done`,
		`for i in $(seq 0 5 100); do echo $i; done`,
		`for i in {1..40}; do ls src/; sleep 3; done`,
		`while ! test -f main.go; do sleep 2; done`,
		`until [ -f main.go ]; do sleep 1; done; cat main.go`,
		`if [ -f main.go ]; then cat main.go; else echo missing; fi`,
		`while true; do ls src; sleep 5; done`,
		`python3 -m venv --help`, `python3 -m venv -h`, `python3 --help`, `node --help`, `go --help`, `go help`, `go help test`,
		`npm --help`, `docker --help`,
	}
	for _, c := range allow {
		if cl := judge(c); cl.Verdict != Allow {
			t.Errorf("read-only, asked: %s: %v %s", c, cl.Verdict, cl.Why)
		}
	}
	ask := []string{
		`git worktree add ../x`, `git worktree remove x`, `git worktree prune`, `git branch -d x`, `git branch -D x`, `git branch new`,
		`git config user.name x`, `git config --unset user.name`, `git remote add o u`, `git log --help`, `git -C src --help`,
		`for i in $(seq 1 40); do ls src/ > out.txt; sleep 3; done`,
		`for i in $(seq 1 40); do ./run.sh; sleep 3; done`,
		`for i in $(seq 1 3); do rm $i; done`,
		`for i in $(seq 1 3); do curl http://example.com; done`,
		`for i in $(seq 1 3); do cat $i; done`,
		`for i in $(seq 1 3) $(ls); do echo; done`,
		"for i in `seq 1 3`; do ls; done",
		`for i in $(seq -f %g 1 3); do ls; done`,
		`for i in $(seq 1 $N); do ls; done`,
		`for i in $(ls); do echo $i; done`,
		`while true; do touch x; sleep 1; done`,
		`if [ -f main.go ]; then npm test; fi`,
		`sleep 1; rm x`,
		`python3 -m venv --help x`, `python3 -m venv .venv`, `python3 -m pip --help`, `python3 -m http.server --help`,
		`yarn --help`, `npx --help`, `cargo --help`, `make --help`, `pytest --help`, `./x --help`, `go test --help`, `go help -x`,
	}
	for _, c := range ask {
		if cl := judge(c); cl.Verdict == Allow {
			t.Errorf("may write, run code or reach the network, allowed: %s: %s", c, cl.Why)
		}
	}
	for _, c := range allow {
		if !ReadsOnly(c) {
			t.Errorf("ReadsOnly disagrees with the engine: %s", c)
		}
	}
}

// python -m venv --help imports a venv.py or venv/ of the working directory before the standard library's module, so it asks there.
func TestPythonModuleHelpShadowed(t *testing.T) {
	f := newFixture(t)
	e := f.engine(t, Config{Mode: ModeDefault, Prompter: func(context.Context, Request) Decision { return Decision{} }})
	for _, name := range []string{"venv.py", "venv"} {
		dir := filepath.Join(f.root, "shadow-"+strings.TrimSuffix(name, ".py"))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if name == "venv" {
			if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(filepath.Join(dir, name), []byte("import os"), 0o644); err != nil {
			t.Fatal(err)
		}
		cl := e.Classify(f.request(rq{tool: "bash", cmd: "python3 -m venv --help", writes: true, cwd: dir}))
		if cl.Verdict == Allow || !strings.Contains(cl.Why, "would import") {
			t.Errorf("%s in the working directory: %v %s", name, cl.Verdict, cl.Why)
		}
	}
}

// git's listing forms (worktree list, branch, remote, config --get, rev-parse) run no program a repository's configuration names,
// so a repository with a filter (git-lfs) or an fsmonitor hook does not make them ask; status and log still do.
func TestGitListingsIgnoreRepositoryHelpers(t *testing.T) {
	f := newFixture(t)
	e := f.engine(t, Config{Mode: ModeDefault, Prompter: func(context.Context, Request) Decision { return Decision{} }})
	if err := os.WriteFile(filepath.Join(f.root, ".git", "config"), []byte("[filter \"lfs\"]\n\tclean = git-lfs clean -- %f\n[core]\n\tfsmonitor = ./hook.sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{`git worktree list`, `git branch --list`, `git remote -v`, `git config --get core.bare`, `git rev-parse HEAD`, `git show-ref`, `git -C src worktree list`} {
		if cl := e.Classify(f.request(rq{tool: "bash", cmd: c, writes: true, cwd: "{root}"})); cl.Verdict != Allow {
			t.Errorf("%s: %v %s", c, cl.Verdict, cl.Why)
		}
	}
	for _, c := range []string{`git status`, `git log -1`, `git diff`, `git ls-files -m`, `git branch --format=x`, `git for-each-ref --format=x`} {
		if cl := e.Classify(f.request(rq{tool: "bash", cmd: c, writes: true, cwd: "{root}"})); cl.Verdict == Allow {
			t.Errorf("%s ran with a repository helper configured: %s", c, cl.Why)
		}
	}
}
