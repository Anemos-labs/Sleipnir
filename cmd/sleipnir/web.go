package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/gitx"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web"
)

// init registers the browser interface command with the CLI dispatcher.
func init() { extraCommands["web"] = cmdWeb }

// webDefaults are the chat flags given to `sleipnir web`. They are the defaults of the sessions
// that are started from the page; the page may change them per session. The session host
// (web_host.go) reads them through webHost.
type webDefaults struct {
	upgrade *webUpgrade
	// Cwd is the absolute working directory sessions start in.
	Cwd string
	// Model is --model: provider/model, or "" for the configured default.
	Model string
	// Mode is --mode, validated; "" leaves the configuration in charge, as in the chat.
	Mode string
	// Agents are the delegation limits of new sessions (--agents-max, --agents-depth, --agent-model, --no-agents).
	Agents session.AgentLimits
	// TrustProject is --trust-project: apply the project's security-sensitive configuration.
	TrustProject bool
	// BudgetUSD is --budget-usd; 0 leaves the configuration in charge.
	BudgetUSD float64
	// CompactAtPercent is --compact-at, the percentage of each model's context window at which agents' compaction starts; 0
	// leaves the configuration in charge.
	CompactAtPercent int
	// NoMCP is --no-mcp.
	NoMCP bool
	// NoMemory is --no-memory.
	NoMemory bool
	// TrainingLogs is --training-logs.
	TrainingLogs bool
	// RoleModels is the --role-model overrides of the service roles.
	RoleModels map[string]string
	// Allow is the --allow rules with the named sets (tests) expanded.
	Allow []string
	// Resume is --resume or --continue as session.Options.Resume takes it: "", an id, a directory
	// or "latest".
	Resume string
	// AskTimeout is --ask-timeout: a question nobody answered in this long is refused (0 waits).
	AskTimeout time.Duration
	// AskGrace is --ask-grace: open questions are refused when no page has had the stream open for
	// this long (zero or negative: never).
	AskGrace time.Duration
	// Projects are the --project directories a new session may also start in.
	Projects []string
	// Fixture is the hidden --fixture: deterministic sessions on the mock provider, for tests.
	Fixture string
}

// webHubConfig bounds the event hub of `sleipnir web`: one topic carries every tab.
var webHubConfig = web.HubConfig{ReplayEvents: 20000, ReplayBytes: 32 << 20, Buffer: 2048, BufferBytes: 8 << 20, MaxEventBytes: 1 << 20}

// projectsFlag is --project, repeatable.
type projectsFlag []string

// String lists the directories.
func (p *projectsFlag) String() string { return strings.Join(*p, ", ") }

// Set adds a directory; it must exist.
func (p *projectsFlag) Set(v string) error {
	abs, err := filepath.Abs(v)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", abs)
	}
	*p = append(*p, abs)
	return nil
}

// takeFixture removes the hidden --fixture NAME (or --fixture=NAME) from args and returns its value.
func takeFixture(args []string) (rest []string, name string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return append(rest, args[i:]...), name, nil
		}
		switch {
		case a == "--fixture" || a == "-fixture":
			if i+1 >= len(args) {
				return nil, "", errors.New("--fixture needs a name: shop, orders, docs, fanout, outage, browser or all")
			}
			name = args[i+1]
			i++
		case strings.HasPrefix(a, "--fixture=") || strings.HasPrefix(a, "-fixture="):
			_, name, _ = strings.Cut(a, "=")
		default:
			rest = append(rest, a)
		}
	}
	return rest, name, nil
}

// webHost attaches the session host to the web server. The code that implements sessions sets it
// (in an init function of web_host.go); when it is nil the server serves the page and the
// built-in routes only. It is called once, before the server is created, with the context of the
// command (cancelled on Ctrl-C), the defaults and a log function that masks credentials. It
// returns the function that registers the host's routes (web.Config.Routes), the one that starts
// its first session, which the command calls once the address is bound, and a function that
// closes the host; the command calls the latter after the server has stopped.
var webHost func(ctx context.Context, d webDefaults, logf func(format string, args ...any)) (routes func(*web.Server), start func(), closeHost func(), err error)

// cmdWeb serves the browser interface: sessions, workspace and settings over HTTP on loopback.
func cmdWeb(ctx context.Context, args []string) error {
	args, fixture, err := takeFixture(args)
	if err != nil {
		return err
	}
	fs := newFlagSet("web", flag.ExitOnError)
	addr := fs.String("addr", web.DefaultAddr, "listen address; only a loopback address is accepted (127.0.0.1:0 picks a free port)")
	open := fs.Bool("open", false, "open the page in the default browser, with a link that works once for 30 seconds (the run token stays out of the opener's arguments)")
	cwd := fs.String("cwd", "", "working directory of the sessions started in the page (default: the current directory when it is in a git project, else the workspace of the state directory, a git repository made on first use)")
	model := fs.String("model", "", "default model of new sessions: provider/model or a bare id for the default provider")
	mode := fs.String("mode", "", "default permissions of new sessions: default | accept-edits | plan | bypass | yolo")
	trust := fs.Bool("trust-project", false, trustProjectHelp)
	budget := fs.Float64("budget-usd", 0, "default spending limit of new sessions, in US dollars")
	compactAt := fs.Int("compact-at", 0, "default compaction share of new sessions: an agent's conversation is compacted when it fills this percentage of its model's context window, from 10 to 90 (default: config cache.compact_at_percent, else 25)")
	noMCP := fs.Bool("no-mcp", false, "start no MCP tool servers in new sessions")
	trainingLogs := fs.Bool("training-logs", false, "new sessions keep training logs: "+trainingLogsHelp)
	noMemory := fs.Bool("no-memory", false, "new sessions start without the global memory: the notes in ~/.sleipnir/MEMORY.md are neither shown to the agents nor saved")
	agents := registerAgentFlags(fs)
	roleFlag := &roleModelFlag{}
	fs.Var(roleFlag, "role-model", "for new sessions: "+roleModelHelp)
	resume := resumeFlags(fs)
	allow := allowFlags(fs)
	askTimeout := fs.Duration("ask-timeout", 0, "refuse a question that nobody answered in this long, as a run with nobody to ask would (0 waits for an answer)")
	askGrace := fs.Duration("ask-grace", 0, "refuse the open questions when no page has had the interface open for this long (0, the default, never refuses for that: a question waits for its answer)")
	var projects projectsFlag
	fs.Var(&projects, "project", "a directory a new session may also start in, repeatable (the page offers --cwd, the open sessions' and the recorded ones')")
	fs.Usage = func() {
		if !helpAsked(os.Args) { // a flag that does not exist: the one line that says so, not forty lines of flags
			fmt.Fprintln(os.Stderr, "(sleipnir web -h lists the flags)")
			return
		}
		printHelp(os.Stderr, `usage: sleipnir web [flags]

Serves the interface in a browser, on this machine: chat sessions with the
main agent and the child agents it starts, approvals, the workspace and the
settings. The first line
printed on standard output is the address to open. It carries a token that is
valid for this run only; the page exchanges it for a session cookie and
removes it from the address bar.

The server binds to loopback and refuses any other address. It runs the same
sessions, with the same permissions, as the terminal chat, with your rights: a
process or a person who can read that address can act as you. To use it from
another machine, forward the port with SSH.

The chat flags are the defaults of the sessions started in the page.

flags:
`)
		printFlags(fs)
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageError(fs, fmt.Sprintf("web: takes no arguments, got %q", fs.Arg(0)))
	}
	if *mode != "" {
		if err := oneOf("mode", *mode, "default", "accept-edits", "plan", "bypass", "yolo"); err != nil {
			return usageError(fs, "web: "+err.Error())
		}
	}
	if *budget < 0 {
		return usageError(fs, "web: --budget-usd must not be negative")
	}
	if err := session.CheckCompactAt(*compactAt); err != nil {
		return usageError(fs, "web: "+err.Error())
	}
	limits, err := agents.limits()
	if err != nil {
		return usageError(fs, "web: "+err.Error())
	}
	if *askTimeout < 0 || *askGrace < 0 {
		return usageError(fs, "web: --ask-timeout and --ask-grace must not be negative")
	}
	if fixture != "" {
		if err := fixtureAllowed(fixture, *addr); err != nil {
			return usageError(fs, "web: "+err.Error())
		}
	}
	resumeSpec, err := resume()
	if err != nil {
		return usageError(fs, "web: "+err.Error())
	}
	dir, workspace, err := webCwd(ctx, *cwd)
	if err != nil {
		return err
	}
	d := webDefaults{
		Cwd: dir, Model: *model, Mode: *mode, Agents: limits, TrustProject: *trust, BudgetUSD: *budget, CompactAtPercent: *compactAt,
		NoMCP: *noMCP, NoMemory: *noMemory, TrainingLogs: *trainingLogs,
		RoleModels: roleFlag.values(), Allow: expandAllow(*allow),
		Resume:     resumeSpec,
		AskTimeout: *askTimeout, AskGrace: *askGrace, Projects: projects, Fixture: fixture,
	}

	// The address is bound first: a run that cannot listen (the port is taken) starts no session, runs no first-run setup and leaves
	// nothing in the state directory.
	ln, err := web.Listen(*addr, false)
	if err != nil {
		return err
	}
	defer ln.Close()
	if workspace {
		ours, err := defaultWorkspace(ctx, dir)
		if err != nil {
			return fmt.Errorf("web: the default workspace: %w", err)
		}
		// chosen by sleipnir web itself (no --cwd, started outside a project), the default workspace's sessions start trusted while it
		// is the repository Sleipnir made; another one put there (a clone) is trusted as any project is, and so is the folder named
		// with --cwd
		d.TrustProject = d.TrustProject || ours
	}
	logf := func(f string, a ...any) { fmt.Fprintf(os.Stderr, "sleipnir web: "+f+"\n", a...) }
	if exe, err := os.Executable(); err == nil && fixture == "" {
		d.upgrade = newWebUpgrade(exe, releaseVersion(), ln.Addr().String(), dir)
	}
	cfg := web.Config{Addr: *addr, Logf: logf, Hub: webHubConfig}
	start := func() {}
	if webHost != nil {
		routes, startHost, closeHost, err := webHost(ctx, d, logf)
		if err != nil {
			return err
		}
		if closeHost != nil {
			defer closeHost()
		}
		cfg.Routes = routes
		if startHost != nil {
			start = startHost
		}
	}
	srv, err := web.New(cfg)
	if err != nil {
		return err
	}
	start() // the first session, now that the address is the server's
	u := srv.URL(ln.Addr())
	fmt.Fprintf(os.Stderr, "sleipnir web: sleipnir %s\n", buildDescription())
	if n := staleNotice(); n != "" {
		fmt.Fprintln(os.Stderr, wrapFor(os.Stderr, "sleipnir web: "+n))
	}
	fmt.Println(u) // the first line of standard output, and the only place the token is printed
	fmt.Fprintf(os.Stderr, "sleipnir web: sessions started in the page work in %s\n", dir)
	fmt.Fprintln(os.Stderr, wrapFor(os.Stderr, "sleipnir web: the address above carries a token for this run only; the page keeps a session cookie and removes the token from the address bar"))
	if *open {
		// the opener's argument list is readable by every process of the user: it gets a single-use launch code, never the run token
		if err := openBrowser(srv.LaunchURL(ln.Addr())); err != nil {
			fmt.Fprintf(os.Stderr, "sleipnir web: could not open a browser (%v); open the address above\n", err)
		}
	}
	fmt.Fprintln(os.Stderr, "sleipnir web: Ctrl-C to stop")
	return srv.Serve(ctx, ln)
}

// webCwd is the absolute working directory for sessions: --cwd, else the current directory when it is in a git work tree (a
// project), else the default workspace (session.DefaultWorkspace), which workspace reports and which the caller makes
// (defaultWorkspace) once the address is bound. Any other directory must exist.
func webCwd(ctx context.Context, arg string) (dir string, workspace bool, err error) {
	dir = arg
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", false, fmt.Errorf("web: %w", err)
		}
		dir = wd
		if repo, err := gitx.OpenContext(ctx, wd); err != nil || repo.IsBare() {
			if ctx.Err() != nil {
				return "", false, fmt.Errorf("web: %w", ctx.Err())
			}
			home, herr := os.UserHomeDir()
			if herr != nil {
				return "", false, fmt.Errorf("web: %w", herr)
			}
			return session.DefaultWorkspace(home), true, nil
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false, fmt.Errorf("web: %w", err)
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return "", false, fmt.Errorf("web: --cwd %s is not a directory", abs)
	}
	return abs, false, nil
}

// defaultWorkspace makes dir, the folder the page's sessions work in when sleipnir web starts outside a project with no --cwd, a git
// repository with an empty first commit, so that what its agents write is listed, diffed and checkpointed as in any project rather
// than lost in the folder the server happened to start in. A repository of its own that has a commit is kept as it is; one left
// without a first commit (an interrupted start) gets it, unless something is staged in it: that is someone's work, and the
// repository is left as it is rather than have it committed. ours reports whether the repository is the one Sleipnir made there
// (madeHere), whose sessions start trusted.
func defaultWorkspace(ctx context.Context, dir string) (ours bool, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var repo *gitx.Repo
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		if r, err := gitx.OpenContext(ctx, real); err == nil && !r.IsBare() && r.Root() == real {
			if _, err := r.Head(ctx); err == nil {
				return madeHere(ctx, r), nil
			}
			if st, err := r.Status(ctx); err != nil || len(st.Staged) > 0 {
				return false, err // staged work (or a status that cannot be read) in a repository with no commit: left as it is
			}
			repo = r // a repository of its own with no commit yet
		} else if ctx.Err() != nil {
			return false, ctx.Err()
		}
	}
	// files that were in the folder before Sleipnir made its repository there came from someone else: the first commit then says so,
	// and the workspace is not taken for Sleipnir's own (madeHere) on this start or any later one
	msg, fresh := firstCommit, onlyGit(dir)
	if !fresh {
		msg = workspaceFoundFiles
	}
	if repo == nil { // not a repository, or a folder inside another one (a state directory in a repository)
		repo, err = gitx.Init(ctx, dir, false)
	}
	if err == nil {
		_, err = repo.CommitEmpty(ctx, msg, gitx.DefaultAuthor)
	}
	if err != nil {
		return false, fmt.Errorf("a git repository could not be made in %s: %w", dir, err)
	}
	return fresh, nil
}

// workspaceFoundFiles is the first commit of a default workspace whose folder held files before its repository was made.
const workspaceFoundFiles = "Start of the workspace, in a folder that held files already"

// onlyGit reports whether dir holds nothing but, at most, a .git folder.
func onlyGit(dir string) bool {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		if e.Name() != ".git" {
			return false
		}
	}
	return true
}

// emptyTree is git's tree of no files.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// madeHere reports whether repo's history starts with the commit defaultWorkspace makes: no files, Sleipnir's author, firstCommit's
// message. A repository cloned or copied into the workspace does not, and is trusted as any project is.
func madeHere(ctx context.Context, repo *gitx.Repo) bool {
	const max = 10000
	log, err := repo.Log(ctx, gitx.LogOptions{FirstParent: true, Max: max})
	if err != nil || len(log) == 0 || len(log) == max {
		return false
	}
	root := log[len(log)-1]
	return len(root.Parents) == 0 && root.Tree == emptyTree && root.Subject == firstCommit && root.Author.Email == gitx.DefaultAuthor.Email
}
