package perm

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/shellparse"
)

// gitCall is a git command line taken apart: the directory its -C options lead to, its -c settings, and the subcommand on.
type gitCall struct {
	dir    string
	config []string
	args   []string
	what   string // "git push", for a call that publishes
}

// parseGit takes a git command line run in dir apart.
func parseGit(dir string, args []string) gitCall {
	g := gitCall{dir: dir}
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := ""
		if i+1 < len(args) {
			next = args[i+1]
		}
		switch {
		case a == "-C":
			if i++; filepath.IsAbs(next) {
				g.dir = next
			} else {
				g.dir = filepath.Join(g.dir, next)
			}
		case a == "-c" || a == "--config-env":
			g.config = append(g.config, next)
			i++
		case a == "--git-dir" || a == "--work-tree" || a == "--namespace" || a == "--super-prefix" || a == "--exec-path":
			g.dir = ""
			i++
		case strings.HasPrefix(a, "-"):
			if strings.HasPrefix(a, "--git-dir=") {
				g.dir = ""
			}
			if v, ok := strings.CutPrefix(a, "--config-env="); ok {
				g.config = append(g.config, v)
			}
		default:
			g.args = args[i:]
			return g
		}
	}
	return g
}

// plainGit are the subcommands that never publish and, being git's own, are never aliases: the common ones, so that they cost no
// look at the configuration.
var plainGit = map[string]bool{"add": true, "branch": true, "checkout": true, "cherry-pick": true, "clean": true, "clone": true,
	"commit": true, "config": true, "diff": true, "fetch": true, "grep": true, "init": true, "log": true, "ls-files": true,
	"merge": true, "mv": true, "pull": true, "rebase": true, "remote": true, "reset": true, "restore": true, "rev-parse": true,
	"rm": true, "show": true, "stash": true, "status": true, "switch": true, "tag": true, "worktree": true}

// gitPublishes reports whether a git command line of u sends commits or mail to another machine. An alias counts as what it stands
// for; a push to a repository on this machine, a dry run and a question for help do not publish.
func (ev *evaluator) gitPublishes(u *unit, args []string) (gitCall, bool) {
	dir := ""
	if len(u.dirs) == 1 && !u.dirsUnknown {
		dir = u.dirs[0]
	} else if len(u.dirs) == 0 && !u.dirsUnknown {
		dir = ev.startDir()
	}
	return publishing(parseGit(dir, args), ev.e.cfg.Home, 0)
}

// publishing is gitPublishes for a parsed call, depth aliases deep.
func publishing(g gitCall, home string, depth int) (gitCall, bool) {
	if len(g.args) == 0 || plainGit[g.args[0]] || slices.Contains(g.args, "--help") {
		return g, false
	}
	sub, rest := g.args[0], g.args[1:]
	ops := operands(rest)
	switch {
	case sub == "push" || sub == "send-pack" || sub == "http-push":
		g.what = "git " + sub
	case (sub == "subtree" || sub == "lfs") && len(ops) > 0 && slices.Contains(ops, "push"):
		g.what = "git " + sub + " push"
		ops = ops[slices.Index(ops, "push")+1:]
	case sub == "svn" && len(ops) > 0 && ops[0] == "dcommit", sub == "p4" && len(ops) > 0 && ops[0] == "submit":
		g.what = "git " + sub + " " + ops[0]
		return g, true
	case sub == "send-email":
		g.what = "git send-email"
		return g, !hasLong(rest, "--dry-run")
	default:
		val, ok := gitAlias(g, home, sub)
		if !ok || depth > 4 {
			return g, false
		}
		if sh, ok := strings.CutPrefix(val, "!"); ok {
			for _, c := range shellparse.Parse(sh).Commands {
				if programBase(c.Program) == "git" {
					if in, ok := publishing(parseGit(g.dir, c.Args), home, depth+1); ok {
						return in, true
					}
				}
			}
			return g, false
		}
		in := parseGit(g.dir, append(strings.Fields(val), rest...))
		in.config = append(slices.Clone(g.config), in.config...)
		return publishing(in, home, depth+1)
	}
	if hasLong(rest, "--dry-run") || sub == "push" && hasShort(rest, "n") {
		return g, false
	}
	return g, !g.staysHere(sub, rest, ops, home)
}

// skipsHooks reports whether a push would run without the hook that checks it: --no-verify, a hooksPath of its own, or settings
// included from a file (which may set one).
func (g gitCall) skipsHooks() bool {
	return slices.ContainsFunc(g.args, func(a string) bool { return len(a) > 5 && strings.HasPrefix("--no-verify", a) }) ||
		slices.ContainsFunc(g.config, func(c string) bool {
			c = strings.ToLower(c)
			return strings.HasPrefix(c, "core.hookspath") || strings.HasPrefix(c, "include")
		})
}

// staysHere reports whether a push is known to go to a repository on this machine: a path, or a remote whose addresses are paths.
func (g gitCall) staysHere(sub string, rest, ops []string, home string) bool {
	if slices.ContainsFunc(g.config, func(c string) bool {
		c = strings.ToLower(c)
		return strings.HasPrefix(c, "remote.") || strings.HasPrefix(c, "url.") || strings.HasPrefix(c, "branch.") || strings.HasPrefix(c, "include")
	}) {
		return false
	}
	dest := ""
	for i, a := range rest { // an option's separate value is no operand, and --repo names the destination
		if v, ok := strings.CutPrefix(a, "--repo="); ok {
			dest = v
		}
		if i+1 < len(rest) && (a == "--repo" || a == "-o" || a == "--push-option" || a == "--receive-pack" || a == "--exec" || a == "--prefix" || a == "-P") {
			if a == "--repo" {
				dest = rest[i+1]
			}
			if k := slices.Index(ops, rest[i+1]); k >= 0 {
				ops = slices.Delete(slices.Clone(ops), k, k+1)
			}
		}
	}
	if len(ops) > 0 {
		dest = ops[0]
	}
	path := dest != "" && !remoteURL(dest) && (dest[0] == '.' || dest[0] == '~' || strings.ContainsAny(dest, "/\\") || strings.HasPrefix(dest, "file:"))
	if path && rewrites(g, home, dest) {
		return false
	}
	top := g.top()
	if top == "" {
		return path
	}
	if dest != "" {
		urls, ok := remoteURLs(top, dest)
		if len(urls) == 0 || !ok {
			return path
		}
		return !slices.ContainsFunc(urls, remoteURL)
	}
	common, _ := gitCommonDir(top)
	found := false
	for _, e := range readGitConfig(filepath.Join(common, "config")) {
		switch {
		case e.section == "include" || e.section == "includeif" || e.section == "url":
			return false
		case e.section == "remote" && (e.key == "url" || e.key == "pushurl"):
			if found = true; remoteURL(e.value) {
				return false
			}
		case e.section == "branch" && (e.key == "remote" || e.key == "pushremote") && remoteURL(e.value):
			return false
		}
	}
	return found
}

// rewrites reports whether git may send a push to dest somewhere else than dest names: an insteadOf or pushInsteadOf of the
// person's or the repository's configuration starts it, or one of those files includes another (which may hold such a rule).
func rewrites(g gitCall, home, dest string) bool {
	files := []string{filepath.Join(home, ".config", "git", "config"), filepath.Join(home, ".gitconfig")}
	if top := g.top(); top != "" {
		if common, found := gitCommonDir(top); found {
			files = append(files, filepath.Join(common, "config"))
		}
	}
	for _, f := range files {
		for _, e := range readGitConfig(f) {
			switch {
			case e.section == "include" || e.section == "includeif":
				return true
			case e.section == "url" && (e.key == "insteadof" || e.key == "pushinsteadof") && e.value != "" && strings.HasPrefix(dest, e.value):
				return true
			}
		}
	}
	return false
}

// top is the work tree around the call's directory, "" when there is none or it is not known.
func (g gitCall) top() string {
	if g.dir == "" {
		return ""
	}
	for d := g.dir; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		if d == filepath.Dir(d) {
			return ""
		}
	}
}

// gitAlias is what name stands for as a git alias: in the call's own settings, the repository's configuration or the person's.
func gitAlias(g gitCall, home, name string) (string, bool) {
	val, ok := "", false
	for _, c := range g.config {
		if k, v, _ := strings.Cut(c, "="); strings.EqualFold(k, "alias."+name) {
			val, ok = v, true
		}
	}
	if ok {
		return val, true
	}
	files := []string{filepath.Join(home, ".config", "git", "config"), filepath.Join(home, ".gitconfig")}
	if top := g.top(); top != "" {
		if common, found := gitCommonDir(top); found {
			files = append(files, filepath.Join(common, "config"))
		}
	}
	for _, f := range files {
		for _, e := range readGitConfig(f) {
			if e.section == "alias" && strings.EqualFold(e.key, name) {
				val, ok = e.value, true
			}
		}
	}
	return val, ok
}

// gitSetting is one line of a git configuration file; section and key are lower-case.
type gitSetting struct{ section, name, key, value string }

// readGitConfig reads a git configuration file, includes not followed (nil when it cannot be read).
func readGitConfig(file string) []gitSetting {
	b, err := readGitMeta(file)
	if err != nil {
		return nil
	}
	var out []gitSetting
	var section, name string
	for _, ln := range strings.Split(string(b), "\n") {
		ln = strings.TrimSpace(ln)
		if strings.HasPrefix(ln, "[") {
			head, rest, _ := strings.Cut(ln[1:], "]")
			section, name, _ = strings.Cut(head, " ")
			section, name, ln = strings.ToLower(section), strings.Trim(name, `"`), strings.TrimSpace(rest)
		}
		if ln == "" || ln[0] == '#' || ln[0] == ';' {
			continue
		}
		k, v, _ := strings.Cut(ln, "=")
		out = append(out, gitSetting{section, name, strings.ToLower(strings.TrimSpace(k)), strings.Trim(strings.TrimSpace(v), `"`)})
	}
	return out
}

var (
	cleanEnvRE = regexp.MustCompile(`(^|[\s/])env\s+(-\S+\s+)*(-i\S*|-|--ignore-environment)(\s|$)`)
	dropsEnvRE = regexp.MustCompile(`(^|[\s/])env\s(.*\s)?(-u|--unset)[ =]?GIT_CONFIG`)
	publishRE  = regexp.MustCompile(`(?i)push|publish|release|deploy`)
	guardEnvRE = regexp.MustCompile(`^GIT_CONFIG_(COUNT|KEY|VALUE|PARAMETERS)`)
)

// setsVariables are the shell's builtins that set or remove a variable named among their words (printf with -v, read, mapfile).
var setsVariables = map[string]bool{"unset": true, "export": true, "declare": true, "typeset": true, "readonly": true, "local": true,
	"read": true, "printf": true, "mapfile": true, "readarray": true, "getopts": true}

// unseenConfig are the variables that make git read settings from somewhere the engine does not look (another global or system
// file, another repository, another home).
var unseenConfig = regexp.MustCompile(`^(GIT_CONFIG(_GLOBAL|_SYSTEM)?|GIT_DIR|GIT_COMMON_DIR|HOME|XDG_CONFIG_HOME)=`)

// gitBuiltins are git's own commands that plainGit does not list: never aliases.
var gitBuiltins = map[string]bool{"am": true, "apply": true, "archive": true, "bisect": true, "blame": true, "bundle": true,
	"cat-file": true, "check-attr": true, "check-ignore": true, "cherry": true, "describe": true, "diff-files": true,
	"diff-index": true, "diff-tree": true, "difftool": true, "for-each-ref": true, "format-patch": true, "fsck": true, "gc": true,
	"hash-object": true, "help": true, "lfs": true, "ls-remote": true, "ls-tree": true, "maintenance": true, "merge-base": true,
	"mergetool": true, "name-rev": true, "notes": true, "prune": true, "push": true, "range-diff": true, "reflog": true,
	"repack": true, "rev-list": true, "send-email": true, "send-pack": true, "shortlog": true, "show-ref": true,
	"sparse-checkout": true, "submodule": true, "subtree": true, "symbolic-ref": true, "update-index": true, "update-ref": true,
	"var": true, "version": true, "whatchanged": true, "write-tree": true}

// unseenAlias is why a git command is refused whose subcommand may be an alias from settings the engine cannot read (an included
// file, another global file, repository or home): what it stands for, a push without its hook among them, is not known. "" otherwise.
func unseenAlias(s *shellparse.Simple, args []string) string {
	g := parseGit("", args)
	if len(g.args) == 0 || plainGit[g.args[0]] || gitBuiltins[g.args[0]] {
		return ""
	}
	elsewhere := slices.ContainsFunc(s.Env, unseenConfig.MatchString) || slices.ContainsFunc(args, func(a string) bool {
		return a == "--git-dir" || strings.HasPrefix(a, "--git-dir=")
	}) || slices.ContainsFunc(g.config, func(c string) bool { return strings.HasPrefix(strings.ToLower(c), "include") })
	if !elsewhere { // the settings the engine reads may define it differently from those git will
		return ""
	}
	return "git " + g.args[0] + " may be an alias from settings this cannot read (another configuration file, repository or home), so what it runs is not known here. Run the command it stands for"
}

// skipsGuard is why a command that takes the session's git settings out of its environment is refused, or "": a push that it or what
// it runs makes would not be checked. Installing the project's hooks needs them out (a hook manager refuses while core.hooksPath is
// set), and a git command that does not push may set its own.
func skipsGuard(s *shellparse.Simple) string {
	prog := programBase(s.Program)
	own := slices.ContainsFunc(s.Env, guardEnvRE.MatchString) || dropsEnvRE.MatchString(s.Raw) ||
		setsVariables[prog] && slices.ContainsFunc(s.Args, guardEnvRE.MatchString)
	words := strings.Join(append([]string{prog}, s.Args...), " ")
	push := publishRE.MatchString(words)
	if g := parseGit("", s.Args); prog == "git" && len(g.args) > 0 && plainGit[g.args[0]] {
		push = false // git stash push
	}
	switch {
	case own && (prog == "git" && !push || prog != "git" && len(s.Args) > 0 && s.Args[0] == "install"):
		return ""
	case own, push && cleanEnvRE.MatchString(s.Raw):
		return "this takes away the git settings that check what is published. Run it with the environment as it is; to install the project's git hooks, use env -u GIT_CONFIG_COUNT with the hook manager's install command"
	}
	return ""
}
