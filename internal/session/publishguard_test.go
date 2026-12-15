package session_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// guardPrompt is the person's message in the publish guard's tests.
const guardPrompt = "please make the login page remember the chosen language between visits for our dutch customers"

// guardSession starts a session in the given git mode on a repository whose origin is the person's own fork on a code host, with the
// main branch already there, and runs one turn on guardPrompt. The code host is a bare repository behind a stand-in for ssh.
func guardSession(t *testing.T, git string) (*session.Session, string) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil || runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	repo, dir := newRepo(t), t.TempDir()
	host := filepath.Join(dir, "host.git")
	ssh := filepath.Join(dir, "ssh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nfor last; do :; done\nexec ${last%% *} '"+host+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", ssh)
	t.Setenv("GIT_SSH_VARIANT", "ssh")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	gitCmd(t, repo, "init", "-q", "--bare", host)
	gitCmd(t, repo, "config", "user.name", "t")
	gitCmd(t, repo, "config", "user.email", "t@t.example")
	gitCmd(t, repo, "remote", "add", "origin", "git@host.example:someone/r.git")
	gitCmd(t, repo, "push", "-q", "origin", "HEAD:refs/heads/main")
	gitCmd(t, repo, "fetch", "-q", "origin")
	gitCmd(t, repo, "checkout", "-q", "-b", "feature")
	client, model := startMock(t, func(*mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	o := opts(t, repo, client, model)
	o.Git = git
	if err := os.MkdirAll(filepath.Join(o.Home, ".config", "gh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(o.Home, ".config", "gh", "hosts.yml"), []byte("host.example:\n    user: someone\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("GH_CONFIG_DIR", "")
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.Run(context.Background(), guardPrompt); err != nil {
		t.Fatal(err)
	}
	return s, repo
}

// guarded runs a shell command as one of the session's commands would: in repo, with the session's git environment. It returns the
// output, and whether the command succeeded.
func guarded(t *testing.T, s *session.Session, repo, cmd string) (string, bool) {
	t.Helper()
	c := exec.Command("sh", "-c", cmd)
	c.Dir, c.Env = repo, append(os.Environ(), s.GitEnv()...)
	out, err := c.CombinedOutput()
	return string(out), err == nil
}

// pushes runs a command that pushes and checks whether it goes out, and for a refusal that the reason has want.
func pushes(t *testing.T, s *session.Session, repo, cmd, want string) string {
	t.Helper()
	out, ok := guarded(t, s, repo, cmd)
	if ok != (want == "") || !strings.Contains(out, want) {
		t.Errorf("%s: went out %v, want the refusal %q:\n%s", cmd, ok, want, out)
	}
	return out
}

// gitCmd runs git in dir with the test's identity.
func gitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	git(t, dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@t.example"}, args...)...)
}

// commitFile writes a file and commits it with msg.
func commitFile(t *testing.T, repo, name, body, msg string, force bool) {
	t.Helper()
	p := filepath.Join(repo, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if force {
		gitCmd(t, repo, "add", "-f", name)
	} else {
		gitCmd(t, repo, "add", name)
	}
	gitCmd(t, repo, "commit", "-qm", msg)
}

// guardCheck asks the session's permission engine about a shell command of the main agent in repo.
func guardCheck(s *session.Session, repo, cmd string) perm.Decision {
	return s.Perm.Check(context.Background(), perm.Request{Agent: session.RootAgent, Tool: "bash", Command: cmd, Cwd: repo})
}

// A push whose commit message copies a span of the person's message is refused, with a reason that names the commit and quotes
// a few words only; the same work under an impersonal message goes out. It does not matter how the push is started, or that the
// commit is made on the same line.
func TestPublishGuardRefusesAPushThatQuotesThePerson(t *testing.T) {
	s, repo := guardSession(t, perm.GitHub)
	const bad = "feat: Make the login page remember the chosen language between visits"
	out := pushes(t, s, repo, "echo x > lang.go && git add -A && git commit -qm '"+bad+"' && git push -q origin feature", "the person's words")
	if strings.Contains(out, "between visits") {
		t.Errorf("the refusal repeats more of the person's words than it needs: %s", out)
	}
	if err := os.WriteFile(filepath.Join(repo, "Makefile"), []byte("release:\n\tgit push -q origin feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, repo, "config", "alias.p", "push")
	for _, cmd := range []string{"git p origin feature", "git push origin HEAD:refs/heads/x", "git push --all origin", "make release"} {
		pushes(t, s, repo, cmd, "the person's words")
	}
	gitCmd(t, repo, "commit", "-q", "--amend", "-m", "feat(login): keep the selected language across visits")
	pushes(t, s, repo, "make release", "")
	gitCmd(t, repo, "tag", "-a", "v1", "-m", bad)
	pushes(t, s, repo, "git push --tags origin", "the message of the tag v1")
	gitCmd(t, repo, "tag", "-f", "-a", "v1", "-m", "v1")
	pushes(t, s, repo, "git push --tags origin", "")
}

// Added lines are checked as messages are, in a file of any name, beside files of any size and in what a merge adds itself.
func TestPublishGuardReadsTheWholePush(t *testing.T) {
	s, repo := guardSession(t, perm.GitHub)
	line := "Make the login page remember the chosen language between visits for our customers.\n"
	commitFile(t, repo, "docs/café \"x\".md", "# Language\n\n++ "+line, "docs: language", false)
	commitFile(t, repo, "data.json", strings.Repeat(strings.Repeat("x", 1000)+"\n", 9000), "chore: data", false)
	commitFile(t, repo, "odd.txt", strings.Repeat("a b c\n", 3000)+"\x00\n", "chore: odd", false)
	pushes(t, s, repo, "git push origin feature", "adds lines to docs/café")
	gitCmd(t, repo, "rm", "-q", "docs/café \"x\".md")
	gitCmd(t, repo, "commit", "-qm", "docs: drop")
	pushes(t, s, repo, "git push origin feature", "adds lines") // the history still has it
	gitCmd(t, repo, "reset", "-q", "--hard", "origin/main")
	commitFile(t, repo, "long.js", strings.Repeat("x", 200<<10)+" "+strings.TrimSpace(line)+strings.Repeat("y ", 200<<10), "feat: x", false)
	pushes(t, s, repo, "git push origin feature", "long.js")
	gitCmd(t, repo, "reset", "-q", "--hard", "origin/main")
	gitCmd(t, repo, "checkout", "-q", "-b", "side")
	commitFile(t, repo, "a.txt", "one\n", "feat: one", false)
	gitCmd(t, repo, "checkout", "-q", "feature")
	commitFile(t, repo, "b.txt", "two\n", "feat: two", false)
	gitCmd(t, repo, "merge", "-q", "--no-commit", "--no-ff", "side")
	commitFile(t, repo, "a.txt", line, "merge side", false)
	pushes(t, s, repo, "git push origin feature", "a.txt")
}

func TestPublishGuardPublishedAncestor(t *testing.T) {
	s, repo := guardSession(t, perm.GitHub)
	commitFile(t, repo, "old.txt", guardPrompt+"\n", guardPrompt, false)
	gitCmd(t, repo, "push", "-q", "origin", "HEAD:refs/heads/main")
	// Set the stale tracking ref explicitly, independent of Git's URL matching.
	gitCmd(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD^")
	commitFile(t, repo, "next.txt", "next\n", "feat: add next page", false)
	t.Run("unavailable lookup keeps the block", func(t *testing.T) {
		ssh := filepath.Join(t.TempDir(), "ssh")
		script := "#!/bin/sh\ncase \"$*\" in *receive-pack*) exec \"$ORIGINAL_SSH\" \"$@\";; esac\nexit 1\n"
		if err := os.WriteFile(ssh, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ORIGINAL_SSH", os.Getenv("GIT_SSH_COMMAND"))
		t.Setenv("GIT_SSH_COMMAND", ssh)
		pushes(t, s, repo, "git push origin feature", "fetch the destination branch")
	})
	commitFile(t, repo, "copy.txt", guardPrompt+"\n", "docs: copy published example", false)
	pushes(t, s, repo, "git push origin feature", "")
	commitFile(t, repo, "private.txt", "Unpublished: "+guardPrompt, "docs: notes", false)
	commitFile(t, repo, "next.txt", "updated\n", "feat: update page", false)
	pushes(t, s, repo, "git push origin HEAD:refs/heads/another", "adds lines to private.txt")
}

// Ordinary code, other people's addresses and the account's own name are not private, nor is what a remote has already.
func TestPublishGuardAllowsOrdinaryWork(t *testing.T) {
	s, repo := guardSession(t, perm.GitHub)
	public := "Make the login page remember the chosen language between visits for our customers.\n"
	commitFile(t, repo, "README.md", public, "docs: readme", false)
	gitCmd(t, repo, "push", "-q", "origin", "feature") // the person's own push
	gitCmd(t, repo, "fetch", "-q", "origin")
	gitCmd(t, repo, "mv", "README.md", "OVERVIEW.md")
	commitFile(t, repo, "x.html", "<img src=\"logo@2x.png\"> user@test.com Jane <jane@acme.io>\n", "feat: x\n\nCo-authored-by: Jane <jane@acme.io>", false)
	commitFile(t, repo, "go.mod", "module host.example/someone/r\n", "chore: module", false)
	pushes(t, s, repo, "git push origin feature", "")
	if d := guardCheck(s, repo, "gh issue create -R someone/r --title 'Crash on start' --body x"); !d.Allow {
		t.Errorf("an issue on the person's own repository: %s", d.Reason)
	}
}

// A pull request body that names the person's home directory is refused in the github mode, whatever the permission mode.
func TestPublishGuardRefusesAPullRequestBodyWithTheHomePath(t *testing.T) {
	s, repo := guardSession(t, perm.GitHub)
	home := s.Options().Home
	d := guardCheck(s, repo, "gh pr create --title 'fix: keep language' --body 'Verified with "+home+"/proj/run.sh'")
	if d.Allow || !strings.Contains(d.Reason, "home directory") {
		t.Fatalf("a PR body with the home path: allow %v (%s)", d.Allow, d.Reason)
	}
	if strings.Contains(d.Reason, home) {
		t.Errorf("the refusal repeats the home path: %s", d.Reason)
	}
	in, _ := json.Marshal(map[string]string{"title": "fix", "body": "Verified in " + home + "/proj"})
	if d := s.Perm.Check(context.Background(), perm.Request{Agent: session.RootAgent, Tool: "mcp__github__create_pull_request", Input: in}); d.Allow {
		t.Error("a pull request made with a tool server names the home path")
	}
	body := filepath.Join(repo, "body.md")
	if err := os.WriteFile(body, []byte("Found in "+home+"/x.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if d := guardCheck(s, repo, "gh pr create --title t --body-file body.md"); d.Allow || !strings.Contains(d.Reason, "home directory") {
		t.Fatalf("a PR body file with the home path: allow %v (%s)", d.Allow, d.Reason)
	}
	if d := guardCheck(s, repo, "gh issue comment 3 --body-file - <<'EOF'\nThe session "+s.ID+" found it.\nEOF"); d.Allow || !strings.Contains(d.Reason, "session id") {
		t.Fatalf("a comment naming the session: allow %v (%s)", d.Allow, d.Reason)
	}
}

// A harness record forced into a commit with git add -f, or any file the project ignores, is refused when it is pushed.
func TestPublishGuardRefusesForcedHarnessFiles(t *testing.T) {
	s, repo := guardSession(t, perm.GitHub)
	commitFile(t, repo, ".gitignore", "bin/\n", "chore: ignore build output", false)
	pushes(t, s, repo, "git push origin feature", "")
	commitFile(t, repo, ".sleipnir/research/q1/shot.png", "\x00\x01", "docs: add brief", true)
	pushes(t, s, repo, "git push origin feature", ".sleipnir/research/q1/shot.png")
	gitCmd(t, repo, "reset", "-q", "--hard", "HEAD~1")
	commitFile(t, repo, "bin/tool", "binary\n", "build: add tool", true)
	pushes(t, s, repo, "git push origin feature", "ignores")
}

// In the local mode no push leaves the machine, whatever the remote is written as and whatever runs git; a push to a repository on this
// machine, a fetch and a clone work.
func TestLocalGitModeHoldsEveryPush(t *testing.T) {
	s, repo := guardSession(t, perm.GitLocal)
	if d := guardCheck(s, repo, "git push origin feature"); d.Allow || !strings.Contains(d.Reason, "git mode is local") {
		t.Fatalf("local mode: allow %v (%s)", d.Allow, d.Reason)
	}
	commitFile(t, repo, "a.txt", "a\n", "feat: a", false)
	set := func(args ...string) { gitCmd(t, repo, append([]string{"config"}, args...)...) }
	pushes(t, s, repo, "git push origin feature", "sleipnir-git-mode-local")
	set("remote.origin.pushurl", "git@host.example:someone/r.git")
	pushes(t, s, repo, "git push origin feature", "git mode is local")
	pushes(t, s, repo, "git subtree push -P server origin x", "git mode is local")
	set("--unset", "remote.origin.pushurl")
	set("remote.origin.url", "host-work:someone/r.git")
	pushes(t, s, repo, "git push origin feature", "git mode is local")
	set("remote.origin.url", "gh:r.git")
	set("url.git@host.example:someone/.insteadOf", "gh:")
	pushes(t, s, repo, "git push origin feature", "git mode is local")

	bare := filepath.Join(t.TempDir(), "bare.git")
	gitCmd(t, repo, "init", "-q", "--bare", bare)
	pushes(t, s, repo, "git push -q "+bare+" feature && git fetch -q origin && git clone -q host-work:someone/r.git "+bare+".clone", "")
	if d := guardCheck(s, repo, "git push "+bare+" feature"); !d.Allow {
		t.Errorf("a push to a local repository: %s", d.Reason)
	}
}

// The fork mode pushes to the person's own account only.
func TestForkGitModePushesToTheFork(t *testing.T) {
	s, repo := guardSession(t, perm.GitFork)
	commitFile(t, repo, "a.txt", "a\n", "feat: a", false)
	gitCmd(t, repo, "remote", "add", "upstream", "git@host.example:upstream-org/r.git")
	gitCmd(t, repo, "config", "github.user", "upstream-org") // the repository's word does not count
	pushes(t, s, repo, "git push upstream feature", "belongs to upstream-org")
	pushes(t, s, repo, "git push origin feature", "")
}

// The session's hooks directory runs the project's own hooks: with their arguments, input and exit status, from .git/hooks or the
// project's core.hooksPath. When the session does not answer, nothing is pushed.
func TestSessionHooksRunTheProjectsOwn(t *testing.T) {
	s, repo := guardSession(t, perm.GitHub)
	hook := func(dir, name, body string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	own := filepath.Join(repo, ".git", "hooks")
	hook(own, "commit-msg", `grep -q '^ok' "$1" || { echo bad message; exit 3; }`)
	hook(own, "pre-push", `echo "args $1 $2"; cat; exit 0`)
	if out, ok := guarded(t, s, repo, "git commit -q --allow-empty -m nope"); ok || !strings.Contains(out, "bad message") {
		t.Errorf("the project's commit-msg hook did not decide: %s", out)
	}
	out, ok := guarded(t, s, repo, "git commit -q --allow-empty -m ok && git push origin feature")
	if !ok || !strings.Contains(out, "args origin git@host.example:someone/r.git") || !strings.Contains(out, "refs/heads/feature ") {
		t.Errorf("the project's pre-push hook: %s", out)
	}
	hook(filepath.Join(repo, ".husky"), "pre-commit", "echo husky; exit 1")
	gitCmd(t, repo, "config", "core.hooksPath", ".husky")
	if out, ok := guarded(t, s, repo, "git commit -q --allow-empty -m ok"); ok || !strings.Contains(out, "husky") {
		t.Errorf("the project's core.hooksPath: %s", out)
	}
	env := s.GitEnv()
	gitCmd(t, repo, "config", "--unset", "core.hooksPath")
	c := exec.Command("sh", "-c", "git -c core.hooksPath= commit -q --allow-empty -m ok; rm "+own+"/*; SOCK=x; git push origin feature")
	c.Dir, c.Env = repo, append(os.Environ(), env...)
	hooks := ""
	for _, kv := range env {
		if _, v, _ := strings.Cut(kv, "="); strings.HasSuffix(v, "hooks") {
			hooks = v
		}
	}
	b, err := os.ReadFile(filepath.Join(hooks, "pre-push"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "pre-push"), []byte(strings.Replace(string(b), "slgit", "gone", 1)), 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := c.CombinedOutput(); err == nil || !strings.Contains(string(out), "does not answer") {
		t.Errorf("a push with nobody to check it: %v %s", err, out)
	}
}

// In the local mode gh reads with the person's login, whatever runs it, and changes nothing; git still gets its password from gh.
func TestLocalGitModeLetsGhRead(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n[ \"$2\" = git-credential ] && { [ -z \"$GH_CONFIG_DIR\" ] && echo password=fake; exit; }\necho \"ran $* config=$GH_CONFIG_DIR\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	// the person's own git configuration, as gh auth setup-git writes it
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "credential.https://host.example.helper")
	t.Setenv("GIT_CONFIG_VALUE_0", "!"+filepath.Join(bin, "gh")+" auth git-credential")
	s, repo := guardSession(t, perm.GitLocal)
	if out, ok := guarded(t, s, repo, "gh pr view 3"); !ok || !strings.Contains(out, "ran pr view 3 config=\n") {
		t.Errorf("a read: %s", out)
	}
	for _, cmd := range []string{"gh pr create --fill", "gh auth token", "gh issue close 3"} {
		if out, ok := guarded(t, s, repo, cmd); ok || strings.Contains(out, "ran ") {
			t.Errorf("%s: %s", cmd, out)
		}
	}
	if out, _ := guarded(t, s, repo, filepath.Join(bin, "gh")+" pr create"); strings.Contains(out, "config=\n") {
		t.Errorf("gh by its path has the person's configuration: %s", out)
	}
	out, ok := guarded(t, s, repo, "printf 'protocol=https\\nhost=host.example\\nusername=u\\n\\n' | git credential fill")
	if !ok || !strings.Contains(out, "password=fake") {
		t.Errorf("git's password for a fetch: %s", out)
	}
}
