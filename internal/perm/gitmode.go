package perm

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Git modes (Config.Git): what a session may publish to a code host. The mode is enforced here, for every agent and in every
// permission mode (bypass and yolo included), so neither a model's command nor the harness's own delivery commands, which pass
// through the same engine, can publish more than the person chose. internal/gitguard holds it for what a command runs in turn.
const (
	// GitLocal publishes nothing: no git push, no gh command that changes anything on the host. It is the default.
	GitLocal = "local"
	// GitFork may push branches to the person's own fork but not open, merge, comment on or otherwise change pull requests, issues, releases or
	// repositories (a fork of the repository may be made).
	GitFork = "fork"
	// GitHub may push and use gh freely, as the permission mode and rules allow.
	GitHub = "github"
)

// GitModes lists the git modes in order of what they allow.
var GitModes = []string{GitLocal, GitFork, GitHub}

// GitName is the level of GitHub access a git mode gives, as the web page and /permissions name it: Off, Fork only, Full; a value
// it does not know is returned as it is.
func GitName(m string) string {
	switch m {
	case GitLocal:
		return "Off"
	case GitFork:
		return "Fork only"
	case GitHub:
		return "Full"
	}
	return m
}

// unsetGitMode is what an empty Config.Git means: GitLocal. The package's own tests of command analysis, which predate git modes,
// set it to GitHub so that they judge pushes as they always have.
var unsetGitMode = GitLocal

// NormalGitMode is a git mode as Config.Git takes it: "" is GitLocal; an unknown value is an error.
func NormalGitMode(m string) (string, error) {
	m = strings.ToLower(strings.TrimSpace(m))
	if m == "" {
		return GitLocal, nil
	}
	if !slices.Contains(GitModes, m) {
		return "", fmt.Errorf("unknown git mode %q: want %s", m, strings.Join(GitModes, ", "))
	}
	return m, nil
}

// ghGlobalWithArg are gh's options before the command that take the next word as their value.
var ghGlobalWithArg = map[string]bool{"-R": true, "--repo": true, "--hostname": true}

// words returns the operands of a command line with the options before them skipped: withArg names the options that take a value.
func words(args []string, withArg map[string]bool) []string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return args[i+1:]
		}
		if !strings.HasPrefix(a, "-") {
			return args[i:]
		}
		if strings.Contains(a, "=") {
			continue
		}
		if withArg[a] {
			i++
		}
	}
	return nil
}

// ghReads are the gh commands (command and subcommand) that only read from the host or the local machine.
var ghReads = map[string][]string{
	"pr":        {"list", "view", "diff", "checks", "status", "checkout"},
	"issue":     {"list", "view", "status"},
	"repo":      {"view", "list", "clone", "set-default"},
	"run":       {"list", "view", "watch", "download"},
	"workflow":  {"list", "view"},
	"release":   {"list", "view", "download"},
	"gist":      {"list", "view", "clone"},
	"label":     {"list"},
	"cache":     {"list"},
	"ruleset":   {"list", "view", "check"},
	"secret":    {"list"},
	"variable":  {"list", "get"},
	"auth":      {"status", "token", "setup-git", "login", "logout", "refresh", "switch"},
	"search":    nil, // every subcommand
	"browse":    nil,
	"status":    nil,
	"help":      nil,
	"version":   nil,
	"config":    nil,
	"alias":     nil,
	"extension": {"list", "search", "browse"},
	"project":   {"list", "view", "field-list", "item-list"}, "org": {"list"}, "codespace": {"list", "view", "logs"},
	"gpg-key": {"list"}, "ssh-key": {"list"}, "attestation": {"verify", "download", "trusted-root"},
}

// ghWrites reports whether a gh command line may change something on the host, and says what it is.
func ghWrites(args []string) (string, bool) {
	w := words(args, ghGlobalWithArg)
	if len(w) == 0 || slices.Contains(w, "--help") {
		return "", false // gh, gh --version, gh --help
	}
	cmd := w[0]
	if cmd == "api" {
		return ghAPIWrites(w[1:])
	}
	subs, known := ghReads[cmd]
	if known && subs == nil {
		return "", false
	}
	sub := ""
	if rest := words(w[1:], ghGlobalWithArg); len(rest) > 0 {
		sub = rest[0]
	}
	if known && slices.Contains(subs, sub) {
		return "", false
	}
	return strings.TrimSpace("gh " + cmd + " " + sub), true
}

// GHRefusal is why a git mode refuses a gh command line that a program runs, or "" when it allows it. Reads are allowed, except that
// gh auth may only say who is logged in: its other commands print or change the stored login.
func GHRefusal(mode string, args []string) string {
	if w := words(args, ghGlobalWithArg); mode != GitHub && len(w) > 0 && w[0] == "auth" && (len(w) < 2 || w[1] != "status" || hasLong(w, "--show-token") || hasShort(w, "t")) {
		return ModeRefusal(mode, "gh auth")
	}
	what, ok := ghWrites(args)
	if !ok || mode == GitHub || mode == GitFork && what == "gh repo fork" {
		return ""
	}
	return ModeRefusal(mode, what)
}

// ModeRefusal says why a git mode refuses what.
func ModeRefusal(mode, what string) string {
	if mode == GitFork {
		return fmt.Sprintf("git mode is fork: branches may be pushed to the person's fork, but %s publishes something else. The person can choose the github mode (--git github, or permissions.git) to allow it", what)
	}
	return fmt.Sprintf("git mode is local: nothing leaves this machine, and %s would publish. Commit locally; the person can choose the fork or github mode (--git, or permissions.git) to allow it", what)
}

// gitModeRefusal is why the session's git mode refuses u, or "" when it allows it.
func (ev *evaluator) gitModeRefusal(u *unit) string {
	mode := ev.e.cfg.Git
	if u.tool {
		if what, ok := mcpPublishes(ev.r.Tool); ok && mode != GitHub {
			return ModeRefusal(mode, what)
		}
		return ""
	}
	if u.simple == nil {
		return ""
	}
	if why := skipsGuard(u.simple); why != "" {
		return why
	}
	prog, args := programBase(u.simple.Program), u.simple.Args
	if prog == "" && u.simple.Program != "" && mode != GitHub {
		// a program whose name is computed ("$(command -v git)") is judged as git and as gh: what it would publish as either is refused
		if g, ok := publishing(parseGit(ev.startDir(), args), ev.e.cfg.Home, 0); ok || g.what != "" && g.skipsHooks() {
			return ModeRefusal(mode, "a command whose program is computed and that runs "+g.what)
		}
		if what, ok := ghWrites(args); ok {
			return ModeRefusal(mode, "a command whose program is computed and that runs "+what)
		}
	}
	switch prog {
	case "git":
		if why := unseenAlias(u.simple, args); why != "" && mode != GitHub {
			return why
		}
		g, ok := ev.gitPublishes(u, args)
		if g.what != "" && g.skipsHooks() { // a push that looks local too: where it goes may be rewritten
			return g.what + " may not skip the hooks here: one of them checks what is published. Leave out --no-verify, core.hooksPath and include"
		}
		if !ok {
			return ""
		}
		if mode == GitLocal || mode == GitFork && g.what == "git send-email" {
			return ModeRefusal(mode, g.what)
		}
		return ""
	case "gh":
		if what, ok := ghWrites(args); ok && mode != GitHub && !(mode == GitFork && what == "gh repo fork") {
			return ModeRefusal(mode, what)
		}
		return ""
	}
	if what, ok := releases(prog, args); ok && mode != GitHub {
		return ModeRefusal(mode, what)
	}
	return ""
}

// GitMode is the session's git mode (Config.Git, normalized).
func (e *Engine) GitMode() string { return e.cfg.Git }

// mutationRE finds a GraphQL mutation in a query.
var mutationRE = regexp.MustCompile(`\bmutation\b\s*[\w({@]`)

// shortOption splits a cluster of one-letter options at the first that takes a value (one of withArg): that option and its value.
func shortOption(a, withArg string) (name, val string, hasVal bool) {
	for i := 1; i < len(a); i++ {
		if strings.IndexByte(withArg, a[i]) >= 0 {
			v := strings.TrimPrefix(a[i+1:], "=")
			return "-" + a[i:i+1], v, v != ""
		}
	}
	return a, "", false
}

// ghAPIWrites reports whether a gh api call may change something: a GraphQL mutation, a method other than GET or HEAD, or fields
// with no method (gh then sends a POST). A GraphQL query given on the command line is a read, though gh POSTs it.
func ghAPIWrites(args []string) (string, bool) {
	endpoint, method, fields, unseen := "", "", false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, val, hasVal := strings.Cut(a, "=")
		if len(a) > 2 && a[0] == '-' && a[1] != '-' { // -iX POST, -XPOST, -ftitle=x
			name, val, hasVal = shortOption(a, "XfFHqtp")
		}
		switch {
		case name == "-X" || name == "--method":
			if !hasVal && i+1 < len(args) {
				i++
				val = args[i]
			}
			method = strings.ToUpper(val)
		case name == "-f" || name == "-F" || name == "--field" || name == "--raw-field" || name == "--input":
			fields = true
			if !hasVal && i+1 < len(args) {
				i++
				val = args[i]
			}
			if _, v, _ := strings.Cut(val, "="); name == "--input" || strings.HasPrefix(v, "@") {
				unseen = true
			}
		case name == "-H" || name == "--header" || name == "-q" || name == "--jq" || name == "-t" || name == "--template" ||
			name == "--hostname" || name == "--cache" || name == "-p" || name == "--preview":
			if !hasVal {
				i++
			}
		case !strings.HasPrefix(a, "-") && endpoint == "":
			endpoint = a
		}
	}
	if strings.Trim(endpoint, "/") == "graphql" {
		if unseen || slices.ContainsFunc(args, mutationRE.MatchString) {
			return "a GraphQL mutation", true
		}
		return "", false
	}
	switch {
	case method != "" && method != "GET" && method != "HEAD":
		return "gh api " + method, true
	case method == "" && fields:
		return "gh api with fields (a POST)", true
	}
	return "", false
}
