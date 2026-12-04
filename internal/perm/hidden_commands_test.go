package perm

import (
	"context"
	"testing"
)

// Commands that bash runs but a reading of the line could miss: each is refused in bypass mode (a person would be asked in the
// others), where the same command written plainly is refused too. Harmless commands written the same ways still run.
func TestHiddenCommandsAreNotAllowedInBypass(t *testing.T) {
	f := newFixture(t)
	e := f.engine(t, Config{Mode: ModeBypass, Tmp: t.TempDir()})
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
	} {
		if got := check(cmd); got == "allow" {
			t.Errorf("%q was allowed", cmd)
		}
	}
	for _, cmd := range []string{"echo hello", "echo \"a \\\nb\"", "go test ./... \\\n  -run X",
		"find . -name '*.go' -exec grep -l TODO {} +", "ls | xargs wc -l", "alias ll='ls -l'", "[[ $n -eq 0 ]] && echo zero"} {
		if got := check(cmd); got != "allow" {
			t.Errorf("%q: %s, want allow", cmd, got)
		}
	}
}
