package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/sched"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// init registers schedule management and daemon commands.
func init() {
	extraCommands["schedule"] = cmdSchedule
	extraCommands["daemon"] = cmdDaemon
}

// scheduleStore returns the schedule file location under the user's state directory without
// opening it.
func scheduleStore() sched.Store {
	return sched.Store{Path: filepath.Join(session.StateRoot(""), "schedule.json")}
}

// cmdSchedule adds, lists, pauses, resumes and removes scheduled goals.
func cmdSchedule(_ context.Context, args []string) error {
	st := scheduleStore()
	if len(args) == 0 || args[0] == "list" {
		return listJobs(os.Stdout, st, time.Now())
	}
	switch args[0] {
	case "-h", "--help", "help":
		fs, _ := scheduleAddFlags()
		fs.SetOutput(os.Stdout)
		fmt.Println("usage: sleipnir schedule [list]\n       sleipnir schedule add --cron EXPR [flags] <goal>\n       sleipnir schedule pause <id>\n       sleipnir schedule resume <id>\n       sleipnir schedule rm <id>\n\nflags of add:")
		printFlags(fs)
		return nil
	case "add":
		fs, o := scheduleAddFlags()
		words, err := parseInterspersed(fs, args[1:])
		if err != nil {
			return err
		}
		if strings.TrimSpace(o.cron) == "" {
			hint := ""
			if len(words) > 0 {
				if _, err := sched.ParseCron(words[0]); err == nil {
					hint = fmt.Sprintf(" (%q looks like one: write --cron before it)", words[0])
				}
			}
			return fmt.Errorf("schedule add: --cron is required%s, as in: sleipnir schedule add --cron \"0 9 * * 1-5\" \"summarize yesterday's commits\"", hint)
		}
		goal := strings.Join(words, " ")
		if o.dir == "" {
			o.dir, _ = os.Getwd()
		}
		if o.model == "" {
			if cfg, _, err := config.Load(config.LoadOpts{Cwd: o.dir}); err == nil && strings.TrimSpace(cfg.Models.Default) == "" {
				return errors.New("schedule add: no model is configured, so every run would fail: pass --model provider/model, or set models.default (sleipnir init --user --model provider/model)")
			}
		}
		git, err := jobGit(o.git, os.Getenv(session.GitModeVar))
		if err != nil {
			return fmt.Errorf("schedule add: %w", err)
		}
		box, err := sandboxSpec(o.sandbox, o.sandboxNet)
		if err != nil {
			return fmt.Errorf("schedule add: %w", err)
		}
		j, err := st.Add(sched.Job{Cron: o.cron, Goal: goal, Model: o.model, Dir: o.dir, Mode: o.mode, BudgetUSD: o.budget, Check: strings.TrimSpace(o.check),
			Git: git, Sandbox: box.String(), SandboxNetwork: box.Network}, time.Now())
		if err != nil {
			return fmt.Errorf("schedule add: %w", err)
		}
		next, _ := sched.Next(j, time.Now())
		fmt.Printf("%s: runs next at %s; `sleipnir daemon` starts the jobs that are due\n", j.ID, next.Format("2006-01-02 15:04"))
		return nil
	case "rm", "remove":
		if len(args) != 2 {
			return errors.New("schedule rm: want a job id (see `sleipnir schedule`)")
		}
		return st.Remove(args[1])
	case "pause", "resume":
		if len(args) != 2 {
			return fmt.Errorf("schedule %s: want a job id (see `sleipnir schedule`)", args[0])
		}
		return pauseJob(os.Stdout, st, args[1], args[0] == "pause", time.Now())
	}
	return errors.New("usage: sleipnir schedule [list] | add --cron EXPR [--model M] [--cwd D] [--mode MODE] [--git G] [--sandbox S] [--budget-usd N] [--check CMD] <goal> | pause <id> | resume <id> | rm <id>")
}

// pauseJob pauses a job (the daemon skips it; it stays listed) or resumes it, as the web page's Schedule does, and says what follows:
// a resumed job that missed its times while paused runs once at the daemon's next look.
func pauseJob(w io.Writer, st sched.Store, id string, paused bool, now time.Time) error {
	verb := "resume"
	if paused {
		verb = "pause"
	}
	j, err := st.Update(id, func(j *sched.Job) { j.Paused = paused })
	if err != nil {
		return fmt.Errorf("schedule %s: %w", verb, err)
	}
	if paused {
		fmt.Fprintf(w, "%s: paused; the daemon skips it until `sleipnir schedule resume %s`\n", j.ID, j.ID)
		return nil
	}
	if next, ok := sched.Next(j, now); ok {
		fmt.Fprintf(w, "%s: resumed; runs next at %s\n", j.ID, next.Format("2006-01-02 15:04"))
		return nil
	}
	fmt.Fprintf(w, "%s: resumed\n", j.ID)
	return nil
}

// jobGit is the git mode of a job `schedule add` writes: the one asked for, or none (the configuration's when it runs). A command of
// a session (session, its git mode from session.GitModeVar) adds a job no looser than that session: the session's mode when it asks
// for none, and a refusal when it asks for one that publishes more.
func jobGit(asked, session string) (string, error) {
	if asked != "" {
		m, err := perm.NormalGitMode(asked)
		if err != nil {
			return "", fmt.Errorf("--git: %w", err)
		}
		asked = m
	}
	bound := slices.Index(perm.GitModes, session)
	switch {
	case bound < 0:
		return asked, nil
	case asked == "":
		return session, nil
	case slices.Index(perm.GitModes, asked) > bound:
		return "", fmt.Errorf("--git %s publishes more than the session this command runs in (%s): a job it adds may be stricter, never looser", asked, session)
	}
	return asked, nil
}

type addOpts struct {
	cron, model, dir, mode, check, git, sandbox string
	budget                                      float64
	sandboxNet                                  bool
}

// scheduleAddFlags registers schedule creation options with unattended permission and one-dollar
// budget defaults.
func scheduleAddFlags() (*flag.FlagSet, *addOpts) {
	var o addOpts
	fs := newFlagSet("schedule add", flag.ExitOnError)
	fs.StringVar(&o.cron, "cron", "", `when: five fields "minute hour day-of-month month day-of-week", or @hourly, @daily, @weekly (required)`)
	fs.StringVar(&o.model, "model", "", "model for the run (default: your configured default)")
	fs.StringVar(&o.dir, "cwd", "", "working directory of the run (default: the current directory)")
	fs.StringVar(&o.mode, "mode", "", "permissions of the run: default | accept-edits | plan | bypass | yolo. The default refuses whatever needs a person to say yes, since nobody is there")
	fs.StringVar(&o.git, "git", "", "what the runs may publish to a code host: local | fork | github (default: config permissions.git when a run starts; in a command of a session, that session's mode, and never a looser one)")
	fs.StringVar(&o.sandbox, "sandbox", "", "run the commands of each run in a container: docker or docker=IMAGE, as sleipnir run --sandbox")
	fs.BoolVar(&o.sandboxNet, "sandbox-network", false, sandboxNetworkHelp)
	fs.Float64Var(&o.budget, "budget-usd", 1, "stop a run at this many dollars (0: no limit)")
	fs.StringVar(&o.check, "check", "", `a shell command run in the folder before each due run, without a model; the run is skipped as "no change" while it prints what it printed before the last successful run (for example: git rev-parse origin/main)`)
	return fs, &o
}

// listJobs prints the jobs as a table (id, cron, the next run, the last run and how it ended, the permission mode with the git mode
// and the sandbox, the goal on one line), or how to add one.
func listJobs(w io.Writer, st sched.Store, now time.Time) error {
	jobs, err := st.List()
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		fmt.Fprintln(w, "no scheduled jobs. Add one:\n  sleipnir schedule add --cron \"0 9 * * 1-5\" \"summarize yesterday's commits\"")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tCRON\tNEXT\tLAST\tRUNS WITH\tGOAL")
	for _, j := range jobs {
		next := "-"
		if n, ok := sched.Next(j, now); ok {
			next = n.Format("01-02 15:04")
		} else if j.Paused {
			next = "paused"
		}
		last := "never"
		if !j.LastRun.IsZero() {
			last = j.LastRun.Format("01-02 15:04") + " " + oneLineSafe(j.LastExit)
		}
		goal := oneLineSafe(j.Goal)
		if r := []rune(goal); len(r) > 60 { // cut between characters, not inside one
			goal = string(r[:59]) + "…"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", j.ID, j.Cron, next, last, cmp.Or(j.Mode, "default")+", "+j.Limits(), goal)
	}
	return tw.Flush()
}

// cmdDaemon starts the jobs that are due, once a half minute, until it is stopped. Each job is a headless `sleipnir run` of its own
// (so a crash or a stuck run harms nothing else), its output in <state>/schedule-logs. It runs one job at a time, and holds the
// schedule's daemon lock while it runs, so that a second daemon (another terminal, a cron --once, `sleipnir web`) cannot start the
// same jobs.
func cmdDaemon(ctx context.Context, args []string) error {
	fs := newFlagSet("daemon", flag.ExitOnError)
	once := fs.Bool("once", false, "start what is due now, wait for it, and exit (for cron or a systemd timer)")
	every := fs.Duration("every", 30*time.Second, "how often to look for due jobs")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *every < time.Second {
		// 0 or less would look again at once, for ever: the whole of a processor spent re-reading the schedule
		return usageError(fs, fmt.Sprintf("daemon: --every %s is too short; give a second or more", *every))
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	st := scheduleStore()
	logs := st.LogDir()
	launch := func(ctx context.Context, j sched.Job, now time.Time) (exit, log string) {
		return runJob(ctx, self, logs, j, now)
	}
	unlock, pid, err := sched.Lock(st.LockPath())
	if errors.Is(err, sched.ErrLocked) {
		holder := "another process"
		if pid > 0 {
			holder = fmt.Sprintf("process %d", pid)
		}
		if *once {
			// a cron --once that comes while a daemon (or the previous --once) is still at work: that one starts what is due
			fmt.Fprintf(os.Stderr, "sleipnir daemon: the schedule is being run by %s; nothing started\n", holder)
			return nil
		}
		return fmt.Errorf("daemon: the schedule is already being run by %s (a daemon, or sleipnir web); stop it first", holder)
	}
	if err != nil {
		return err
	}
	defer unlock()
	if *once {
		return daemonTick(ctx, st, time.Now(), launch, os.Stderr)
	}
	fmt.Fprintf(os.Stderr, "sleipnir daemon: looking for due jobs every %s (ctrl-c stops it); jobs: %s\n", *every, st.Path)
	for {
		if err := daemonTick(ctx, st, time.Now(), launch, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "sleipnir daemon:", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err() // stopped (ctrl-c, SIGTERM): "interrupted" and the signal's status, as for every command
		case <-time.After(*every):
		}
	}
}

// daemonTick starts every job that is due at now, one after another, recording each start before the run so that a crash cannot start
// it twice, and how it ended after (sched.Tick).
func daemonTick(ctx context.Context, st sched.Store, now time.Time, launch func(context.Context, sched.Job, time.Time) (string, string), logw io.Writer) error {
	return sched.Tick(ctx, st, now, launch, logw)
}

// jobEnv is env with the provider keys that the harness took out of it at start (harden.MoveKeys) put back (sched.JobEnv): what a
// job's process gets where its keys cannot be passed on an inherited pipe. runJob passes them with sched.PassKeys instead.
func jobEnv(env []string) []string { return sched.JobEnv(env) }

// runJob runs one job as a child process and says how it ended (sched.RunJob: the held keys reach it on a pipe, not in its
// environment).
func runJob(ctx context.Context, self, logs string, j sched.Job, now time.Time) (exit, log string) {
	return sched.RunJob(ctx, self, logs, j, now, os.Environ(), nil)
}
