package sched

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/harden"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// JobTimeout bounds one run: a stuck run must not hold the daemon, and so every job after it, for ever.
const JobTimeout = time.Hour

// errNotDue is a job that stopped being due between the listing of a pass and its start.
var errNotDue = errors.New("no longer due")

// Tick starts every job that is due at now, one after another, recording each start before the run so that a crash cannot start it
// twice, and how it ended after. A job with a change check (Job.Check) runs only when the check printed something new; otherwise its
// slot is recorded as "no change" (or "check failed: ...") and nothing is launched. launch runs one job and says how it ended (an exit text, and the log file it wrote); logw receives
// one line when a job starts and one when it ends. A job removed while it ran is not recorded again. The caller holds the daemon lock.
func Tick(ctx context.Context, st Store, now time.Time, launch func(context.Context, Job, time.Time) (exit, log string), logw io.Writer) error {
	jobs, err := st.List()
	if err != nil {
		return err
	}
	for _, listed := range Due(jobs, now) {
		if ctx.Err() != nil {
			return nil
		}
		// the list is as it was when the pass began, and a run before this one can take an hour: the job is claimed as it is in the
		// file now. One paused, removed or started elsewhere since (Run now on the page, another daemon) is not started, and an
		// edited one runs with what it says now.
		j, err := st.update(listed.ID, func(x *Job) error {
			if len(Due([]Job{*x}, now)) == 0 {
				return errNotDue
			}
			x.LastRun, x.LastExit = now, "running"
			return nil
		})
		if errors.Is(err, ErrNoJob) || errors.Is(err, errNotDue) {
			continue
		}
		if err != nil {
			return err
		}
		run, sum, skipped := gate(ctx, j)
		if !run {
			if err := record(st, j.ID, func(x *Job) { x.LastExit = skipped }); err != nil {
				return err
			}
			fmt.Fprintf(logw, "sleipnir daemon: %s skipped: %s\n", j.ID, tools.SanitizeForTerminal(skipped))
			continue
		}
		fmt.Fprintf(logw, "sleipnir daemon: %s starts: %s\n", j.ID, tools.SanitizeForTerminal(strings.Join(strings.Fields(j.Goal), " ")))
		exit, log := launch(ctx, j, now)
		if err := record(st, j.ID, func(x *Job) {
			x.LastExit, x.Log = exit, log
			// the value is kept only when the run did its work, and only for the check that printed it: a failed run is tried
			// again at the next slot, and a check edited while the run went is looked at afresh
			if sum != "" && exit == "ok" && x.Check == j.Check {
				x.CheckSum = sum
			}
		}); err != nil {
			// the run is over whatever the file says: the jobs after it still start, and a "running" left in the file goes stale
			// (Due) once no run could still be going
			fmt.Fprintf(logw, "sleipnir daemon: %s ended: %s (not recorded: %v)\n", j.ID, exit, err)
			continue
		}
		fmt.Fprintf(logw, "sleipnir daemon: %s ended: %s\n", j.ID, exit)
	}
	return nil
}

// Record changes the run records of one job in the file as it is now (a person may have added or removed others since); a job that
// was removed in the meantime is no error.
func Record(st Store, id string, f func(*Job)) error { return record(st, id, f) }

// record is Record.
func record(st Store, id string, f func(*Job)) error {
	_, err := st.update(id, func(j *Job) error { f(j); return nil })
	if errors.Is(err, ErrNoJob) {
		return nil // removed while it ran
	}
	return err
}

// JobEnv is env with the provider keys that the harness took out of it at start (harden.MoveKeys) put back: the environment a child
// Sleipnir gets where its keys cannot be passed on an inherited pipe (PassKeys does this on Windows only; a child's environment is
// readable by every same-user process on Linux). No key is ever in an argument list.
func JobEnv(env []string) []string {
	for _, name := range harden.Held() {
		env = append(env, name+"="+harden.Secret(name))
	}
	return env
}

// Args is the argument list of a job's run, after the program's name: a headless `run` with the job's model, directory, mode, git
// mode, sandbox and budget, and the goal after "--". A job with no git mode runs with the configuration's. It is not --quiet: the
// run's log keeps what it did (each tool call), its answer, and the closing line with its cost and the session it can be resumed from.
func Args(j Job) []string {
	args := []string{"run"}
	if j.Model != "" {
		args = append(args, "--model", j.Model)
	}
	if j.Dir != "" {
		args = append(args, "--cwd", j.Dir)
	}
	// The mode is always given: a run with none and nobody to answer it would choose bypass for itself, and a job is scheduled
	// under the policy it says (empty is the default mode).
	mode := j.Mode
	if mode == "" {
		mode = "default"
	}
	args = append(args, "--mode", mode)
	if j.Git != "" {
		args = append(args, "--git", j.Git)
	}
	if j.Sandbox != "" {
		args = append(args, "--sandbox", j.Sandbox)
		if j.SandboxNetwork {
			args = append(args, "--sandbox-network")
		}
	}
	if j.BudgetUSD > 0 {
		args = append(args, "--budget-usd", fmt.Sprint(j.BudgetUSD))
	}
	return append(args, "--", j.Goal)
}

// LogDir is the directory of the jobs' logs: schedule-logs beside the job file.
func (s Store) LogDir() string { return filepath.Join(filepath.Dir(s.Path), "schedule-logs") }

// LogFile is the log of one run of a job started at now, in the directory logs.
func LogFile(logs string, j Job, now time.Time) string {
	return filepath.Join(logs, j.ID+"-"+now.Format("20060102-150405")+".log")
}

// RunJob runs one job as a child process of self (Args, environment env, stdin closed, the held keys passed by PassKeys and never in
// env), writing its output to a new log file in logs, and says how it ended: "ok", "timed out after 1h0m0s", "interrupted" (ctx
// ended), or the error of the process. out, when not nil, receives the output too.
func RunJob(ctx context.Context, self, logs string, j Job, now time.Time, env []string, out io.Writer) (exit, log string) {
	if err := os.MkdirAll(logs, 0o700); err != nil {
		return "no log directory: " + err.Error(), ""
	}
	log = LogFile(logs, j, now)
	f, err := os.OpenFile(log, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "no log file: " + err.Error(), ""
	}
	defer f.Close()
	rctx, cancel := context.WithTimeout(ctx, JobTimeout)
	defer cancel()
	cmd := exec.CommandContext(rctx, self, Args(j)...)
	cmd.Env = env
	var w io.Writer = f
	if out != nil {
		w = io.MultiWriter(f, out)
	}
	cmd.Stdout, cmd.Stderr = w, w
	started := PassKeys(cmd)
	err = cmd.Start()
	started(err)
	if err == nil {
		err = cmd.Wait()
	}
	switch {
	case err == nil:
		return "ok", log
	case rctx.Err() == context.DeadlineExceeded:
		return "timed out after " + JobTimeout.String(), log
	case ctx.Err() != nil:
		return "interrupted", log
	default:
		return err.Error(), log
	}
}
