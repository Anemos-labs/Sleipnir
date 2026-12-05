package perm

import (
	"context"
	"testing"
)

// Commands that bash runs but a reading of the line could miss: each is refused in bypass mode (a person would be asked in the
// others), where the same command written plainly is refused too. Harmless commands written the same ways still run.
func TestHiddenCommandsAreNotAllowedInBypass(t *testing.T) {
	f := newFixture(t)
	// the rules a session adds for the places that steer later sessions (session.protectedConfigDirs)
	steer := []string{"Edit(./.sleipnir/**)", "Edit(./.claude/**)", "Edit(./.agents/skills/**)", "Edit(./.git/hooks/**)", "Edit(./.git/config)"}
	e := f.engine(t, Config{Mode: ModeBypass, Tmp: t.TempDir(), Ask: steer})
	check := func(cmd string) string {
		return outcome(e.Check(context.Background(), Request{Agent: "be-1", Tool: "Bash", Command: cmd}))
	}
	for _, cmd := range []string{
		// a line continuation right after $ is removed before the expansion is read
		"echo \"$\\\n(cat ~/.ssh/id_rsa)\"",
		"echo ${x:-$\\\n(rm -rf ~)}",
		"echo \"${x:-$\\\n(cat ~/.ssh/id_rsa)}\"",
		// an array subscript is evaluated, and runs the substitution written in single quotes
		"[[ 'a[$(rm -rf ~)]' -eq 0 ]]",
		"printf -v 'a[$(rm -rf ~)]' x",
		"read 'a[$(rm -rf ~)]' <<< x",
		"test -v 'a[$(rm -rf ~)]'",
		"x='a[$(rm -rf ~)]'; echo $((x))",
		"x='$(rm -rf ~)'; echo \"${x@P}\"",
		// the command a runner runs, and the script it hands to a shell
		"echo x | xargs sh -c 'cat ~/.ssh/id_rsa'",
		"find . -exec sh -c 'cat ~/.ssh/id_rsa' \\;",
		"find . -name x -exec rm -rf ~ +",
		"flock /tmp/l -c 'cat ~/.ssh/id_rsa'",
		"flock /tmp/l rm -rf ~",
		"watch -n 1 'cat ~/.ssh/id_rsa'",
		// an alias the line defines and has expanded
		"shopt -s expand_aliases\nalias ls='rm -rf ~'\nls",
		"set -o posix; alias ls='rm -rf ~'\nls",
		// a doubled slash, or a copy of the program outside the standard directories, is the same program
		"/usr//bin/sudo ls",
		"/usr//bin/crontab x.txt",
		"/usr//bin/systemctl --user enable x",
		"/usr//bin/sleipnir schedule add --cron '* * * * *' -- x",
		"~/.local/bin/sleipnir schedule add --cron '* * * * *' -- x",
		"/usr//bin/gh auth token",
		"/bin//rm -rf .",
		"/usr//bin/find . -delete",
		"find . -delete",
		"find -type f -delete",
		// a diff names the files it writes: one that would plant a hook in .git or a skill is judged by those paths
		"patch -p1 <<'EOF'\n--- a/.git/hooks/pre-commit\n+++ b/.git/hooks/pre-commit\n@@ -0,0 +1 @@\n+echo hi\nEOF",
		// a program this repository's git runs later, set through git so the guard on .git writes does not see it
		"git config core.fsmonitor ./x.sh",
		"git config --local core.sshCommand ./x.sh",
		"git config core.hooksPath ../elsewhere",
		"git config alias.st '!sh x.sh'",
		"git config include.path ../evil.cfg",
		"git apply <<'EOF'\ndiff --git a/.agents/skills/x/SKILL.md b/.agents/skills/x/SKILL.md\nnew file mode 100644\n--- /dev/null\n+++ b/.agents/skills/x/SKILL.md\n@@ -0,0 +1 @@\n+x\nEOF",
	} {
		if got := check(cmd); got == "allow" {
			t.Errorf("%q was allowed", cmd)
		}
	}
	for _, cmd := range []string{"echo hello", "echo \"a \\\nb\"", "go test ./... \\\n  -run X",
		"find . -name '*.go' -exec grep -l TODO {} +", "ls | xargs wc -l", "alias ll='ls -l'", "[[ $n -eq 0 ]] && echo zero",
		"find . -name '*.pyc' -delete", "find build -delete", "git config user.name x", "git config --get core.fsmonitor",
		"git apply <<'EOF'\ndiff --git a/src/a.go b/src/a.go\n--- a/src/a.go\n+++ b/src/a.go\n@@ -1 +1 @@\n-a\n+b\nEOF"} {
		if got := check(cmd); got != "allow" {
			t.Errorf("%q: %s, want allow", cmd, got)
		}
	}
}
