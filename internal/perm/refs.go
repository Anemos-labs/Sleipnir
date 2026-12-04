package perm

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// movesQueuedBranch says why a git command run by a confined agent would move a local branch other than the one its tree has checked
// out, or "" when it would not. A confined agent's tree shares the repository's refs with the person's checkout and every other tree,
// so a ref write is not a file access the tree check sees: git update-ref refs/heads/<the checkout's branch> moved the person's branch
// while their files stayed behind, and their next look at git status showed every merged change undone. Only the harness moves the
// checkout's branch and the session's branches: a child's work reaches its parent by the harness's merge.
func (ev *evaluator) movesQueuedBranch(u *unit) string {
	if u.name != "git" || u.simple == nil {
		return ""
	}
	args, dir := u.simple.Args, ev.startDir()
	i := 0
	for i < len(args) {
		a := args[i]
		switch {
		case a == "-C" && i+1 < len(args):
			if filepath.IsAbs(args[i+1]) {
				dir = filepath.Clean(args[i+1])
			} else {
				dir = filepath.Join(dir, args[i+1])
			}
			i += 2
		case a == "-c" || a == "--git-dir" || a == "--work-tree" || a == "--namespace":
			i += 2
		case strings.HasPrefix(a, "-"):
			i++
		default:
			goto sub
		}
	}
	return ""
sub:
	own, _ := gitBranch(dir)
	var checkout string
	if len(ev.rs.roots) > 0 {
		checkout, _ = gitBranch(ev.rs.roots[0].lex)
	}
	// queued names a branch only the harness moves: the person's checkout's, and the session's branches (the child agents' trees,
	// all under sleipnir/). An agent's own branch is its own, unless it would lose it (move, delete).
	queued := func(ref string, losing bool) bool {
		b := strings.TrimPrefix(ref, "refs/heads/")
		if b == "" || (b == own && !losing) {
			return false
		}
		return b == checkout || strings.HasPrefix(b, "sleipnir/")
	}
	refuse := func(what, ref string) string {
		return ev.r.Agent + " may not move branch " + strings.TrimPrefix(ref, "refs/heads/") + " (" + clipText(what, 80) + "): only the " +
			"harness moves the person's checkout's branch and the session's branches, and a branch moved without its files makes " +
			"merged work look undone. A child's work reaches its parent by the harness's merge. To read a branch, name it instead of checking it out " +
			"(git show <branch>:<path>, git log <branch>, git diff <branch>); do not move it another way"
	}
	sub, rest := args[i], args[i+1:]
	ops := operands(rest)
	if sub == "update-ref" || sub == "symbolic-ref" {
		ops = operands(withoutValue(rest, "-m"))
	}
	switch sub {
	case "update-ref":
		if hasLong(rest, "--stdin") {
			return refuse("git update-ref --stdin", "refs read from stdin")
		}
		if len(ops) > 0 && strings.HasPrefix(ops[0], "refs/heads/") && queued(ops[0], hasShort(rest, "d")) {
			return refuse("git update-ref "+ops[0], ops[0])
		}
		// Through a symbolic ref, git writes the branch it points at.
		if len(ops) > 0 && !hasLong(rest, "--no-deref") {
			if t := symrefTarget(dir, ops[0]); t != "" && strings.HasPrefix(t, "refs/heads/") && queued(t, hasShort(rest, "d")) {
				return refuse("git update-ref "+ops[0]+" (pointing at "+t+")", t)
			}
		}
	case "symbolic-ref":
		if len(ops) > 1 && strings.HasPrefix(ops[0], "refs/heads/") && queued(ops[0], false) {
			return refuse("git symbolic-ref "+ops[0], ops[0])
		}
		// Pointing a ref at a branch makes a write through it move that branch: the tree's HEAD with the next commit, any other
		// with git update-ref.
		if len(ops) > 1 && queued(ops[1], false) {
			return refuse("git symbolic-ref "+ops[0]+" "+ops[1], ops[1])
		}
	case "branch":
		switch {
		case hasShort(rest, "dD") || hasLong(rest, "--delete"):
			for _, b := range ops {
				if queued(b, true) {
					return refuse("git branch -d "+b, b)
				}
			}
		case hasShort(rest, "mM") || hasLong(rest, "--move"):
			if len(ops) == 1 && queued(own, true) { // renames the tree's own branch from under it
				return refuse("git branch -m "+ops[0], own)
			}
			for k, b := range ops {
				if queued(b, k == 0) {
					return refuse("git branch -m "+strings.Join(ops, " "), b)
				}
			}
		case hasShort(rest, "cC") || hasLong(rest, "--copy"):
			// git branch -c [<old>] <new> writes <new>: the last operand, or the only one (a copy of the current branch).
			if len(ops) > 0 {
				t := ops[min(len(ops), 2)-1]
				if queued(t, false) {
					return refuse("git branch --copy "+strings.Join(ops, " "), t)
				}
			}
		case hasShort(rest, "f") || hasLong(rest, "--force"):
			if len(ops) > 0 && queued(ops[0], false) {
				return refuse("git branch -f "+ops[0], ops[0])
			}
		}
	case "checkout", "switch":
		// The tree's own branch is exempt because it is the tree's: attaching the tree to a queued branch would make that branch its
		// own for every later command, so the switch itself is refused. -b/-B/-c/-C, --create, --force-create and --orphan name a
		// branch the command creates or resets; --track creates the branch its remote-tracking start point names. Long options are
		// read as git reads them, abbreviated to any unambiguous prefix.
		created, track := false, false
		for k := 0; k < len(rest); k++ {
			a := rest[k]
			if a == "--" {
				break
			}
			if name, val, hasVal := strings.Cut(a, "="); strings.HasPrefix(a, "--") {
				switch {
				case name == "--force": // an option of its own, which git matches before any abbreviation: it creates no branch
				case longPrefix(name, "--create", "--force-create", "--orphan"):
					created = true
					if !hasVal && k+1 < len(rest) {
						val = rest[k+1]
					}
					if queued(val, true) {
						return refuse("git "+sub+" "+a+" "+val, val)
					}
				case longPrefix(name, "--track"):
					track = true
				case longPrefix(name, "--detach"):
					return ""
				}
				continue
			}
			if len(a) < 2 || a[0] != '-' {
				continue
			}
			for c := 1; c < len(a); c++ {
				if a[c] == 't' {
					track = true
				}
				if strings.IndexByte("bBcC", a[c]) >= 0 {
					created = true
					v := a[c+1:]
					if v == "" && k+1 < len(rest) {
						v = rest[k+1]
					}
					if queued(v, true) {
						return refuse("git "+sub+" "+a+" "+v, v)
					}
					break
				}
			}
		}
		// git checkout <tree-ish> -- <paths> writes files and moves no branch; for git switch, -- only ends the options.
		if created || (sub == "checkout" && slices.Contains(rest, "--")) {
			return ""
		}
		if ops := operands(rest); len(ops) > 0 {
			if queued(ops[0], false) {
				return refuse("git "+sub+" "+ops[0], ops[0])
			}
			if _, local, ok := strings.Cut(ops[0], "/"); track && ok && queued(local, true) { // origin/<name> makes <name>
				return refuse("git "+sub+" --track "+ops[0], local)
			}
		}
	case "push", "fetch":
		// git fetch writes this repository's refs whatever it fetches from; git push writes them when its destination is this
		// repository, which a path, a file:// URL or a remote configured with one can name as well as ".". A destination that is
		// not known to be another machine's is judged as this repository.
		if len(ops) < 2 || (sub == "push" && !pushMayBeLocal(dir, ops[0])) {
			return ""
		}
		if sub == "push" && (hasLong(rest, "--delete") || hasShort(rest, "d")) {
			for _, b := range ops[1:] {
				if queued(b, true) {
					return refuse("git push . --delete "+b, b)
				}
			}
		}
		for _, spec := range ops[1:] {
			j := strings.LastIndexByte(spec, ':')
			if j < 0 || j == len(spec)-1 {
				continue
			}
			dst := strings.TrimPrefix(spec[j+1:], "+")
			if sub == "push" && j == 0 && queued(dst, true) { // push . :branch deletes it
				return refuse("git push . "+spec, dst)
			}
			if strings.HasPrefix(dst, "refs/") && !strings.HasPrefix(dst, "refs/heads/") {
				continue
			}
			if queued(dst, false) {
				return refuse("git "+sub+" "+spec, dst)
			}
		}
	}
	return ""
}

// operands are a git subcommand's arguments that are not options, everything after a bare -- included.
// longPrefix reports whether name, a long option as written ("--orph"), is one of opts or an abbreviation of one: git accepts any
// unambiguous prefix and matches an exact option name first, so a caller handles the exact names that are also prefixes of opts
// (--force of --force-create) before asking; an ambiguous prefix fails in git, so taking it for each option it may abbreviate
// only refuses a command git would not run.
func longPrefix(name string, opts ...string) bool {
	if len(name) < 3 {
		return false
	}
	for _, o := range opts {
		if strings.HasPrefix(o, name) {
			return true
		}
	}
	return false
}

func operands(args []string) []string {
	var out []string
	for k, a := range args {
		if a == "--" {
			return append(out, args[k+1:]...)
		}
		if !strings.HasPrefix(a, "-") {
			out = append(out, a)
		}
	}
	return out
}

// withoutValue drops each opt and the separate value that follows it (git update-ref -m <reason>), up to a bare --.
func withoutValue(args []string, opt string) []string {
	out := make([]string, 0, len(args))
	for k := 0; k < len(args); k++ {
		if args[k] == "--" {
			return append(out, args[k:]...)
		}
		if args[k] == opt {
			k++
			continue
		}
		out = append(out, args[k])
	}
	return out
}

// pushMayBeLocal reports whether the destination of git push, run in dir, may be a repository on this machine (and so this one,
// whose refs every tree shares): ".", a path, a file:// URL, or a remote whose configured URL is one of those or cannot be read.
// Only a URL of another scheme or an scp-like host:path is known to be elsewhere.
func pushMayBeLocal(dir, dest string) bool {
	if remoteURL(dest) {
		return false
	}
	if dest == "." || dest == ".." || strings.ContainsAny(dest, "/\\") || strings.HasPrefix(dest, "file:") {
		return true
	}
	urls, ok := remoteURLs(dir, dest)
	if !ok || len(urls) == 0 {
		return true
	}
	for _, u := range urls {
		if !remoteURL(u) {
			return true
		}
	}
	return false
}

// RemoteURL reports whether an address git pushes to is on another machine.
func RemoteURL(s string) bool { return remoteURL(s) }

// remoteURL reports whether s names a repository on another machine: a URL of a scheme other than file, or an scp-like
// [user@]host:path.
func remoteURL(s string) bool {
	if len(s) >= 5 && strings.EqualFold(s[:5], "file:") {
		return false
	}
	if scheme, _, ok := strings.Cut(s, "://"); ok {
		return scheme != ""
	}
	host, rest, ok := strings.Cut(s, ":")
	if !ok || host == "" || strings.ContainsAny(host, "/\\") {
		return false
	}
	// C:\repo and C:/repo are Windows paths; x:owner/repo is a host named x (git reads it so on every system but Windows)
	return len(host) > 1 || rest != "" && rest[0] != '/' && rest[0] != '\\'
}

// remoteURLs reads the url and pushurl of remote name from the configuration of the repository at dir. ok is false when it cannot
// be established: no readable configuration, an include (which may set the URL elsewhere), or an insteadOf rewrite.
func remoteURLs(dir, name string) (urls []string, ok bool) {
	common, found := gitCommonDir(dir)
	if !found {
		return nil, false
	}
	b, err := readGitMeta(filepath.Join(common, "config"))
	if err != nil {
		return nil, false
	}
	section := ""
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		lower := strings.ToLower(line)
		if strings.Contains(lower, "insteadof") || strings.HasPrefix(lower, "[include") {
			return nil, false
		}
		if strings.HasPrefix(line, "[") {
			section = line
			continue
		}
		if section != `[remote "`+name+`"]` {
			continue
		}
		k, v, has := strings.Cut(line, "=")
		if k = strings.ToLower(strings.TrimSpace(k)); has && (k == "url" || k == "pushurl") {
			urls = append(urls, strings.Trim(strings.TrimSpace(v), `"`))
		}
	}
	return urls, true
}

// symrefTarget follows ref through the symbolic refs of the repository at dir and returns the ref it ends at, or "" when ref is not
// a symbolic ref there (HEAD is the tree's own, and judged by what it names).
func symrefTarget(dir, ref string) string {
	common, ok := gitCommonDir(dir)
	if !ok || ref == "HEAD" || !strings.HasPrefix(ref, "refs/") {
		return ""
	}
	cur := ""
	for n := 0; n < 5; n++ {
		if strings.Contains(ref, "..") {
			return cur
		}
		b, err := readGitMeta(filepath.Join(common, filepath.FromSlash(ref)))
		if err != nil {
			return cur
		}
		next, sym := strings.CutPrefix(strings.TrimSpace(string(b)), "ref: ")
		if !sym {
			return cur
		}
		ref, cur = next, next
	}
	return cur
}

// gitCommonDir finds the git directory that holds the shared configuration and refs of the repository at dir, or of the linked
// worktree at dir (its .git file names its own directory, whose commondir names the shared one).
func gitCommonDir(dir string) (string, bool) {
	_, common, ok := gitDirs(dir)
	return common, ok
}

// gitDirs is gitCommonDir that also returns the worktree's own git directory (its .git directory, or where its .git file points).
func gitDirs(dir string) (own, common string, ok bool) {
	g := filepath.Join(dir, ".git")
	fi, err := os.Stat(g)
	if err != nil {
		return "", "", false
	}
	if fi.IsDir() {
		// a .git directory may still name a common directory of its own (commondir), and git then reads that one's configuration
		own = g
	} else {
		b, err := readGitMeta(g)
		if err != nil || !strings.HasPrefix(string(b), "gitdir:") {
			return "", "", false
		}
		own = strings.TrimSpace(strings.TrimPrefix(string(b), "gitdir:"))
		if !filepath.IsAbs(own) {
			own = filepath.Join(dir, own)
		}
		own = filepath.Clean(own)
	}
	c, err := readGitMeta(filepath.Join(own, "commondir"))
	if err != nil {
		return own, own, true
	}
	common = strings.TrimRight(string(c), "\r\n") // git strips line endings only: a blank ends a directory name
	if !filepath.IsAbs(common) {
		base := own
		if r, err := filepath.EvalSymlinks(own); err == nil {
			base = r // git reads commondir relative to the real directory: ../common past a linked .git is beside its target
		}
		common = filepath.Join(base, common)
	}
	return own, filepath.Clean(common), true
}
