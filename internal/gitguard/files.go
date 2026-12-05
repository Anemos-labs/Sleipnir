package gitguard

import (
	"os"
	"path/filepath"
	"strings"
)

// clientHooks are the hooks git runs on the side that commits, fetches and pushes. A core.hooksPath replaces all of them.
var clientHooks = []string{"applypatch-msg", "pre-applypatch", "post-applypatch", "pre-commit", "pre-merge-commit",
	"prepare-commit-msg", "commit-msg", "post-commit", "pre-rebase", "post-checkout", "post-merge", "pre-push",
	"reference-transaction", "pre-auto-gc", "post-rewrite", "sendemail-validate", "post-index-change", "p4-changelist",
	"p4-prepare-changelist", "p4-post-changelist", "p4-pre-submit"}

// projectHook runs the project's own hook of the same name: what git would run without the session's core.hooksPath, which comes
// from GIT_CONFIG_COUNT.
const projectHook = `#!/bin/sh
hook=$(GIT_CONFIG_COUNT=0 git rev-parse --git-path hooks 2>/dev/null)/${0##*/}
[ -x "$hook" ] && [ "$hook" != "$0" ] || exit 0
exec "$hook" "$@"
`

// prePush asks the session, then runs the project's own pre-push hook on the same input.
const prePush = `#!/bin/sh
refs=$(cat; echo .)
refs=${refs%.}
printf %s "$refs" | HELPER push SOCKET "$1" "$2" || exit 1
hook=$(GIT_CONFIG_COUNT=0 git rev-parse --git-path hooks 2>/dev/null)/pre-push
[ -x "$hook" ] && [ "$hook" != "$0" ] || exit 0
printf %s "$refs" | "$hook" "$@"
`

// ghShim is the gh of a session that may not change everything on a host.
const ghShim = `#!/bin/sh
exec HELPER gh MODE PROGRAM CONFIG "$@"
`

// credentialHelper answers git's question for a password with the person's gh login. It stores and erases nothing.
const credentialHelper = `#!/bin/sh
[ "$1" = get ] || exit 0
CONFIG
exec PROGRAM auth git-credential get
`

// Files are the files Write made.
type Files struct {
	Hooks      string // for core.hooksPath
	Bin        string // for the front of PATH: holds gh
	Credential string // for credential.<url>.helper (a shell command)
	GHConfig   string // an empty directory for GH_CONFIG_DIR
}

// Write makes the files of a session in dir. helper is the program that runs Main, socket the server's, mode the git mode, gh the
// person's gh ("" when there is none) and config their GH_CONFIG_DIR ("" when unset).
func Write(dir, helper, socket, mode, gh, config string) (Files, error) {
	f := Files{Hooks: filepath.Join(dir, "hooks"), Bin: filepath.Join(dir, "bin"), Credential: filepath.Join(dir, "credential"), GHConfig: filepath.Join(dir, "gh")}
	for _, d := range []string{f.Hooks, f.Bin, f.GHConfig} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return Files{}, err
		}
	}
	run := quote(helper) + " " + Command
	set := "unset GH_CONFIG_DIR"
	if config != "" {
		set = "GH_CONFIG_DIR=" + quote(config) + "; export GH_CONFIG_DIR"
	}
	files := map[string]string{}
	if gh != "" {
		files[filepath.Join(f.Bin, "gh")] = strings.NewReplacer("HELPER", run, "MODE", mode, "PROGRAM", quote(gh), "CONFIG", quote(config)).Replace(ghShim)
		files[f.Credential] = strings.NewReplacer("PROGRAM", quote(gh), "CONFIG", set).Replace(credentialHelper)
	}
	one := filepath.Join(dir, "hook")
	if err := os.WriteFile(one, []byte(projectHook), 0o700); err != nil {
		return Files{}, err
	}
	for _, h := range clientHooks {
		name := filepath.Join(f.Hooks, h)
		if h == "pre-push" {
			continue
		}
		if _, err := os.Stat(name); err != nil && os.Link(one, name) != nil { // one file: every session has them
			files[name] = projectHook
		}
	}
	files[filepath.Join(f.Hooks, "pre-push")] = strings.NewReplacer("HELPER", run, "SOCKET", quote(socket)).Replace(prePush)
	for name, text := range files {
		if err := os.WriteFile(name, []byte(text), 0o700); err != nil {
			return Files{}, err
		}
	}
	f.Credential = "!" + quote(f.Credential)
	return f, nil
}

// quote is s as one word of a POSIX shell.
func quote(s string) string { return "'" + strings.ReplaceAll(filepath.ToSlash(s), "'", `'\''`) + "'" }
