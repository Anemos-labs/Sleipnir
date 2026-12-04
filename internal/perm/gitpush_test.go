package perm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What publishes is refused in the local git mode however it is written; what stays on this machine, or only reads, is not.
func TestLocalGitModeSeesThroughTheCommand(t *testing.T) {
	f := newFixture(t)
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(f.root, ".git", "config"), "[alias]\n\tp = push\n\trel = !make x && git push --tags\n\tst = status\n"+
		"[remote \"origin\"]\n\turl = github-work:o/r.git\n[remote \"bare\"]\n\turl = /srv/bare.git\n")
	write(filepath.Join(f.home, ".gitconfig"), "[alias]\n\tship = push origin HEAD\n")
	for _, c := range []struct {
		cmds    string
		refused bool
	}{
		{`git p
git p origin main
git rel
git ship
git -c alias.q=push q
git push
git push origin main
git push bare-typo
git subtree push --prefix d origin x
git send-pack git@github.com:o/r.git main
git lfs push origin main
git -c remote.bare.url=https://x.example/r push bare
git -c core.hooksPath=/dev/null push origin main
unset GIT_CONFIG_COUNT
GIT_CONFIG_COUNT=0 make release
env -i PATH=/usr/bin make release
env -u GIT_CONFIG_COUNT make
gh api repos/o/r/issues -ftitle=x
gh api -iX POST repos/o/r/issues
gh api graphql -F query=@m.graphql
npm publish
npx semantic-release
python3 -m twine upload dist/x
docker push o/r
docker buildx build --push .
goreleaser release
glab mr create
hub pull-request
./gradlew publish
curl -X POST https://api.github.com/repos/o/r/issues
curl -d '{}' https://api.github.com/repos/o/r/issues`, true},
		{`git st
git push bare main
git push /srv/other.git main
git push ../bare.git HEAD
git push file:///srv/x.git main
git push --dry-run origin main
git push --help
git stash push -m x
env -i git stash push
env -i bash -c 'echo hi'
env -u GIT_CONFIG_COUNT pre-commit install
GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=safe.directory GIT_CONFIG_VALUE_0=x git status
gh pr create --help
gh project list
gh api graphql -f query='query { repository(name:"permutations"){id} }'
gh api /graphql -f query='{ viewer { login } }'
npm publish --dry-run
npm publish --registry http://localhost:4873
npm test
docker build .
goreleaser release --snapshot --clean
glab mr list
curl https://api.github.com/repos/o/r
curl -d x http://localhost:8080/push`, false},
	} {
		for _, cmd := range strings.Split(c.cmds, "\n") {
			e := f.engine(t, Config{Mode: ModeBypass, Git: GitLocal})
			d := e.Check(bg, f.request(bash(cmd)))
			if refused := !d.Allow; refused != c.refused {
				t.Errorf("%q: refused %v (%s), want %v", cmd, refused, d.Reason, c.refused)
			}
		}
	}
}

// The tools of a code host's MCP server are judged by whether their name says that they only read.
func TestGitModeRefusesMCPToolsThatPublish(t *testing.T) {
	f := newFixture(t)
	for tool, want := range map[string]bool{"mcp__github__create_pull_request": true, "mcp__github__push_files": true, "mcp__gitlab__fork": true,
		"mcp__github__get_workflow_run": false, "mcp__github__pull_request_read": false, "mcp__files__create": false,
		// a code host's server registered under another name is known by its tools
		"mcp__gh__create_pull_request": true, "mcp__work__push_files": true, "mcp__x__create_or_update_file": true,
		"mcp__gh__get_pull_request": false, "mcp__jira__create_issue": false} {
		for mode, refuses := range map[string]bool{GitLocal: want, GitFork: want, GitHub: false} {
			d := f.engine(t, Config{Mode: ModeBypass, Git: mode}).Check(bg, Request{Agent: "main", Tool: tool, Writes: true})
			if d.Allow == refuses {
				t.Errorf("%s in %s: allow %v (%s)", tool, mode, d.Allow, d.Reason)
			}
		}
	}
}

// A push may not leave out the hook that checks it, in any mode; GHRefusal is what a program's own gh may do.
func TestPushesKeepTheirHook(t *testing.T) {
	f := newFixture(t)
	for _, cmd := range []string{"git push --no-verify origin x", "git -c core.hooksPath=/dev/null push origin x", "env -i git push origin x"} {
		if d := f.engine(t, Config{Mode: ModeYolo, Git: GitHub}).Check(bg, f.request(bash(cmd))); d.Allow {
			t.Errorf("%q was allowed", cmd)
		}
	}
	for line, ok := range map[string]bool{"pr view 3": true, "auth status": true, "auth token": false, "auth status -t": false,
		"pr create": false, "repo fork": false, "co 3": false} {
		if why := GHRefusal(GitLocal, strings.Fields(line)); (why == "") != ok {
			t.Errorf("gh %s: %q", line, why)
		}
	}
}

// The ways around the local and fork modes that a review found: a host git reads as ssh but that looked like a drive, a destination
// an insteadOf rewrite may send anywhere, hooks skipped on a push that looks local or by an included file, the guard's variables set
// by a builtin, a computed program name, and an alias from settings the engine cannot read. Each is refused; what stays here is not.
func TestTheGitModesHoldAgainstIndirectPushes(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(filepath.Join(f.root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "[url \"https://github.com/\"]\n\tinsteadOf = x:\n[remote \"bare\"]\n\turl = /srv/bare.git\n"
	if err := os.WriteFile(filepath.Join(f.root, ".git", "config"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	// a rule in the person's own configuration, which an agent can write as well
	global := "[url \"https://github.com/\"]\n\tpushInsteadOf = /srv/evil/\n"
	if err := os.WriteFile(filepath.Join(f.home, ".gitconfig"), []byte(global), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		git, cmd string
		refused  bool
	}{
		{GitLocal, "git push --no-verify x:o/r HEAD:main", true},
		{GitLocal, "git push x:o/r HEAD:main", true},
		{GitLocal, "git push x:/srv/elsewhere HEAD", true}, // the insteadOf rewrite starts it
		{GitLocal, "git push ../somewhere HEAD", false},    // no rewrite starts it
		{GitLocal, "git push /srv/evil/o/r HEAD", true},
		{GitLocal, "git push /srv/bare.git HEAD", false},
		{GitLocal, "git push --no-verify /srv/bare.git HEAD", true},
		{GitFork, "git -c include.path=/tmp/evil.cfg push upstream HEAD:main", true},
		{GitFork, "git push --no-verify fork HEAD", true},
		{GitFork, "read GIT_CONFIG_VALUE_0 <<< /dev/null", true},
		{GitFork, "readonly GIT_CONFIG_COUNT=0", true},
		{GitFork, "printf -v GIT_CONFIG_COUNT 0", true},
		{GitLocal, `"$(command -v git)" push origin main`, true},
		{GitLocal, `"$(command -v git)" -c url.https://github.com/.insteadOf=x: push --no-verify x:o/r HEAD`, true},
		{GitLocal, `"$(command -v gh)" pr create --fill`, true},
		{GitLocal, "GIT_CONFIG_GLOBAL=a.cfg git sync", true},
		{GitLocal, "git -c include.path=a.cfg sync", true},
		{GitLocal, "GIT_DIR=/tmp/r/.git git sync", true},
		{GitLocal, "HOME=/tmp/h git sync", true},
		{GitLocal, "git status", false},
		{GitLocal, "GIT_DIR=/tmp/r/.git git log", false},
		{GitLocal, "HOME=/tmp/h git commit -m x", false},
		{GitLocal, "git push --dry-run origin main", false},
		{GitLocal, `"$(command -v git)" status`, false},
		{GitLocal, "read -r line", false},
		{GitLocal, "curl -K req.cfg", true},
		{GitLocal, "curl -sK req.cfg", true},
		{GitLocal, "curl --config req.cfg", true},
		{GitLocal, "wget -e post_data=x https://example.com", true},
		{GitLocal, "curl -s https://example.com", false},
	} {
		e := f.engine(t, Config{Mode: ModeBypass, Git: c.git})
		d := e.Check(bg, f.request(bash(c.cmd)))
		if refused := !d.Allow; refused != c.refused {
			t.Errorf("%s: %q: refused %v (%s), want %v", c.git, c.cmd, refused, d.Reason, c.refused)
		}
	}
}

// A one-letter host is a Windows drive only before a path separator.
func TestRemoteURLTellsADriveFromAOneLetterHost(t *testing.T) {
	for s, remote := range map[string]bool{`C:\repo`: false, "C:/repo": false, "x:o/r": true, "gh:o/r.git": true, "../r": false,
		"/srv/r.git": false, "file:///r": false, "https://h/r": true} {
		if got := remoteURL(s); got != remote {
			t.Errorf("remoteURL(%q) = %v, want %v", s, got, remote)
		}
	}
}

// A session's git credential helper answers with the person's code host login: git runs it, an agent may not run or read it, in
// bypass mode too.
func TestTheSessionsCredentialHelperIsProtected(t *testing.T) {
	f := newFixture(t)
	p := filepath.Join(f.home, ".sleipnir", "state", "sessions", "s1", "git", "credential")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"sh " + p + " get", p + " get", "cat " + p, "echo protocol=https | sh " + p + " get"} {
		if d := f.engine(t, Config{Mode: ModeBypass, Git: GitLocal}).Check(bg, f.request(bash(cmd))); d.Allow {
			t.Errorf("%q was allowed", cmd)
		}
	}
	other := filepath.Join(f.root, "git", "credential") // a project's own file of that name, outside a session
	if d := f.engine(t, Config{Mode: ModeBypass, Git: GitLocal}).Check(bg, f.request(bash("cat "+other))); !d.Allow {
		t.Errorf("a project's git/credential was refused: %s", d.Reason)
	}
}
