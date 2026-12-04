package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/harden"
	"github.com/anemos-labs/sleipnir/internal/sched"
	"github.com/anemos-labs/sleipnir/internal/session"
)

func TestDaemonTickStartsWhatIsDueOnceAndRecordsHowItEnded(t *testing.T) {
	st := sched.Store{Path: filepath.Join(t.TempDir(), "schedule.json")}
	t0 := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
	for _, j := range []sched.Job{{Cron: "*/30 * * * *", Goal: "check CI"}, {Cron: "0 9 * * *", Goal: "morning summary"}} {
		if _, err := st.Add(j, t0); err != nil {
			t.Fatal(err)
		}
	}
	var started []string
	var sawRunning bool
	launch := func(_ context.Context, j sched.Job, _ time.Time) (string, string) {
		started = append(started, j.ID)
		jobs, _ := st.List()
		sawRunning = sawRunning || jobs[0].LastExit == "running" // the start is on disk before the run: a crash cannot start it twice
		return "ok", "/logs/" + j.ID + ".log"
	}
	var out bytes.Buffer
	now := t0.Add(31 * time.Minute)
	if err := daemonTick(context.Background(), st, now, launch, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Join(started, ",") != "j1" || !sawRunning {
		t.Fatalf("started %v (running recorded first: %v)", started, sawRunning)
	}
	if err := daemonTick(context.Background(), st, now.Add(time.Second), launch, &out); err != nil || len(started) != 1 {
		t.Fatalf("not twice for one slot: %v %v", started, err)
	}
	jobs, _ := st.List()
	if jobs[0].LastExit != "ok" || jobs[0].Log != "/logs/j1.log" || !jobs[0].LastRun.Equal(now) || !jobs[1].LastRun.IsZero() {
		t.Errorf("records: %+v", jobs)
	}
	var list bytes.Buffer
	if err := listJobs(&list, st, now); err != nil || !strings.Contains(list.String(), "check CI") || !strings.Contains(list.String(), "10-01 09:00") {
		t.Errorf("list: %v\n%s", err, list.String())
	}
	empty := sched.Store{Path: filepath.Join(t.TempDir(), "none.json")}
	list.Reset()
	if err := listJobs(&list, empty, now); err != nil || !strings.Contains(list.String(), "no scheduled jobs") {
		t.Errorf("empty list: %v %q", err, list.String())
	}
}

// Keys the process holds in memory (moved out of the environment at start, or stored by `sleipnir login`) are not in os.Environ, so a plain
// child of the daemon would have none: the job's environment gets them back.
func TestAJobsEnvironmentCarriesTheKeysTheProcessHolds(t *testing.T) {
	const name = "ACME_JOB_API_KEY"
	t.Setenv(name, "")
	harden.Provide(name, "sk-test-1234567890abcdef")
	t.Cleanup(func() { harden.Provide(name, "") })
	var found bool
	for _, e := range jobEnv(os.Environ()) {
		found = found || e == name+"=sk-test-1234567890abcdef"
	}
	if !found {
		t.Error("the job would start without its key")
	}
}

// `schedule add` without --cron says that --cron is missing (and that the first word looks like one, when it does) rather than that
// an empty expression is not valid; and a job that names no model, where nothing configures one, is refused: every run would fail.
func TestScheduleAddExplainsAMissingCronAndModel(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SLEIPNIR_HOME", filepath.Join(root, "state"))
	t.Setenv("SLEIPNIR_MODEL", "")
	t.Chdir(root)
	// A marker of its own, so that nothing above the temporary directory configures a model (a TMPDIR under a project would).
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := cmdSchedule(context.Background(), []string{"add", "0 9 * * *", "say hi"})
	if err == nil || !strings.Contains(err.Error(), "--cron is required") || !strings.Contains(err.Error(), `"0 9 * * *" looks like one`) {
		t.Errorf("a cron without --cron: %v", err)
	}
	err = cmdSchedule(context.Background(), []string{"add", "--cron", "0 9 * * *", "say hi"})
	if err == nil || !strings.Contains(err.Error(), "no model is configured") {
		t.Errorf("a job without a model: %v", err)
	}
	if err := cmdSchedule(context.Background(), []string{"add", "--cron", "0 9 * * *", "--model", "mock/mock-1", "say hi"}); err != nil {
		t.Errorf("a job with a model: %v", err)
	}
}

// A job a session's command adds runs no looser than that session: the session's git mode when it names none, a stricter one when
// it asks, and a looser one is refused. The person's own terminal (no session) chooses freely, and a job naming none keeps the
// configuration's mode.
func TestScheduleAddKeepsTheSessionsGitMode(t *testing.T) {
	for _, c := range []struct{ asked, session, want string }{
		{"", "", ""}, {"github", "", "github"}, {"", "local", "local"}, {"", "fork", "fork"}, {"local", "fork", "local"},
		{"fork", "fork", "fork"}, {"github", "fork", "refused"}, {"fork", "local", "refused"}, {"nope", "", "refused"},
	} {
		got, err := jobGit(c.asked, c.session)
		if err != nil {
			got = "refused"
		}
		if got != c.want {
			t.Errorf("--git %q in a %q session: %q, want %q", c.asked, c.session, got, c.want)
		}
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SLEIPNIR_HOME", filepath.Join(root, "state"))
	t.Setenv(session.GitModeVar, "local")
	t.Chdir(root)
	if err := cmdSchedule(context.Background(), []string{"add", "--cron", "@daily", "--model", "mock/mock-1", "--git", "github", "push it"}); err == nil {
		t.Error("a local session's command scheduled a github job")
	}
	if err := cmdSchedule(context.Background(), []string{"add", "--cron", "@daily", "--model", "mock/mock-1", "--sandbox", "docker", "tidy"}); err != nil {
		t.Fatal(err)
	}
	jobs, err := scheduleStore().List()
	if err != nil || len(jobs) != 1 || jobs[0].Git != "local" || jobs[0].Sandbox != "docker" {
		t.Fatalf("jobs %+v %v", jobs, err)
	}
	var list bytes.Buffer
	if err := listJobs(&list, scheduleStore(), time.Now()); err != nil || !strings.Contains(list.String(), "default, GitHub access Off (--git local), sandbox docker") {
		t.Errorf("the list does not say what the job runs with: %v\n%s", err, list.String())
	}
}

// The terminal pauses and resumes a job as the web page's Schedule does: a paused job stays listed and the daemon skips it, a resumed
// one is due again, and an unknown id is an error that names it.
func TestSchedulePauseAndResume(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("SLEIPNIR_HOME", filepath.Join(root, "state"))
	t.Chdir(root)
	if err := cmdSchedule(context.Background(), []string{"add", "--cron", "@hourly", "--model", "mock/mock-1", "tidy"}); err != nil {
		t.Fatal(err)
	}
	st := scheduleStore()
	later := time.Now().Add(3 * time.Hour)
	if err := cmdSchedule(context.Background(), []string{"pause", "j1"}); err != nil {
		t.Fatal(err)
	}
	jobs, _ := st.List()
	if len(jobs) != 1 || !jobs[0].Paused || len(sched.Due(jobs, later)) != 0 {
		t.Fatalf("after pause: %+v", jobs)
	}
	var list bytes.Buffer
	if err := listJobs(&list, st, later); err != nil || !strings.Contains(list.String(), "paused") {
		t.Errorf("the list does not say the job is paused: %v\n%s", err, list.String())
	}
	var out bytes.Buffer
	if err := pauseJob(&out, st, "j1", false, later); err != nil || !strings.Contains(out.String(), "j1: resumed; runs next at") {
		t.Fatalf("resume: %v %q", err, out.String())
	}
	jobs, _ = st.List()
	if jobs[0].Paused || len(sched.Due(jobs, later)) != 1 {
		t.Errorf("after resume: %+v", jobs)
	}
	if err := cmdSchedule(context.Background(), []string{"resume", "j9"}); err == nil || !strings.Contains(err.Error(), `"j9"`) {
		t.Errorf("an unknown job: %v", err)
	}
	if err := cmdSchedule(context.Background(), []string{"pause"}); err == nil || !strings.Contains(err.Error(), "want a job id") {
		t.Errorf("no id: %v", err)
	}
}
