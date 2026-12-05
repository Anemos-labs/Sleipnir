package tools

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/harden"
	"github.com/anemos-labs/sleipnir/internal/sched"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// addJob adds a job through the route, confirmed.
func (rg *rig) addJob(body wire.JobRequest) wire.ScheduleJob {
	rg.t.Helper()
	w := rg.do(req{method: "POST", path: "/api/schedule/jobs", body: body, header: map[string]string{"X-Confirm": rg.confirm("job.add")}})
	if w.Code != http.StatusCreated {
		rg.t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	return decode[wire.ScheduleJob](rg.t, w)
}

func TestScheduleAddEditPauseRemove(t *testing.T) {
	rg := newRig(t, nil)
	good := wire.JobRequest{Cron: "0 9 * * 1-5", Goal: "summarise the open issues", Dir: rg.project, Mode: "plan", BudgetUSD: 1, Model: "openai/gpt-x"}
	if w := rg.do(req{method: "POST", path: "/api/schedule/jobs", body: good}); w.Code != http.StatusPreconditionRequired {
		t.Fatalf("add without a confirmation: %d", w.Code)
	}
	file := filepath.Join(rg.project, "a-file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		mut  func(*wire.JobRequest)
		st   int
		code string
	}{
		"bad cron":       {func(j *wire.JobRequest) { j.Cron = "every day" }, 400, "bad_cron"},
		"no goal":        {func(j *wire.JobRequest) { j.Goal = "  " }, 400, "empty"},
		"budget":         {func(j *wire.JobRequest) { j.BudgetUSD = -1 }, 400, "bad_budget"},
		"yolo":           {func(j *wire.JobRequest) { j.Mode = "yolo" }, 403, "dangerous_mode"},
		"bypass":         {func(j *wire.JobRequest) { j.Mode = "bypass" }, 403, "dangerous_mode"},
		"odd mode":       {func(j *wire.JobRequest) { j.Mode = "chaos" }, 400, "bad_mode"},
		"no folder":      {func(j *wire.JobRequest) { j.Dir = filepath.Join(rg.state, "no", "such") }, 404, "no_dir"},
		"a file":         {func(j *wire.JobRequest) { j.Dir = file }, 404, "no_dir"},
		"relative":       {func(j *wire.JobRequest) { j.Dir = "proj" }, 400, "bad_path"},
		"flag model":     {func(j *wire.JobRequest) { j.Model = "--yolo" }, 400, "bad_flags"},
		"two-line check": {func(j *wire.JobRequest) { j.Check = "git fetch\nrm -rf ." }, 400, "bad_check"},
		"long check":     {func(j *wire.JobRequest) { j.Check = strings.Repeat("x", 1001) }, 400, "bad_check"},
	} {
		body := good
		tc.mut(&body)
		w := rg.do(req{method: "POST", path: "/api/schedule/jobs", body: body, header: map[string]string{"X-Confirm": rg.confirm("job.add")}})
		if w.Code != tc.st || errCode(w) != tc.code {
			t.Errorf("%s: %d %s, want %d %s", name, w.Code, w.Body.String(), tc.st, tc.code)
		}
	}
	j := rg.addJob(good)
	if j.ID != "j1" || j.Next == "" || j.Mode != "plan" || j.Model != "openai/gpt-x" || j.Created == "" {
		t.Errorf("added %+v", j)
	}
	// "default" is stored as such: a job with no mode would choose bypass when it runs with nobody to answer.
	noMode := good
	noMode.Mode = ""
	if j2 := rg.addJob(noMode); j2.Mode != "default" {
		t.Errorf("a job without a mode was stored as %q", j2.Mode)
	} else if w := rg.do(req{method: "DELETE", path: "/api/schedule/jobs/" + j2.ID, header: map[string]string{"X-Confirm": rg.confirm("job.remove")}}); w.Code >= 300 {
		t.Fatalf("removing the extra job: %d %s", w.Code, w.Body.String())
	}
	edit := good
	edit.Goal, edit.Cron = "summarise the closed issues", "@daily"
	if w := rg.do(req{method: "PUT", path: "/api/schedule/jobs/j1", body: edit}); w.Code != http.StatusPreconditionRequired {
		t.Errorf("edit without a confirmation: %d", w.Code)
	}
	if w := rg.do(req{method: "PUT", path: "/api/schedule/jobs/j1", body: edit, header: map[string]string{"X-Confirm": rg.confirm("job.add")}}); w.Code != http.StatusForbidden {
		t.Errorf("edit with another scope's confirmation: %d", w.Code)
	}
	w := rg.do(req{method: "PUT", path: "/api/schedule/jobs/j1", body: edit, header: map[string]string{"X-Confirm": rg.confirm("job.edit:j1")}})
	if e := decode[wire.ScheduleJob](t, w); w.Code != 200 || e.Goal != edit.Goal || e.Cron != "@daily" || e.ID != "j1" {
		t.Errorf("edit: %d %s", w.Code, w.Body.String())
	}
	if w := rg.do(req{method: "PUT", path: "/api/schedule/jobs/j9", body: edit, header: map[string]string{"X-Confirm": rg.confirm("job.edit:j9")}}); w.Code != 404 {
		t.Errorf("edit a job that is not there: %d", w.Code)
	}
	w = rg.do(req{method: "POST", path: "/api/schedule/jobs/j1/pause", body: map[string]bool{"paused": true}})
	if p := decode[wire.ScheduleJob](t, w); !p.Paused || p.Next != "" {
		t.Errorf("paused: %s", w.Body.String())
	}
	// resuming sets the job to run unattended again: it needs the confirmation of its own scope
	if w := rg.do(req{method: "POST", path: "/api/schedule/jobs/j1/pause", body: map[string]bool{"paused": false}}); w.Code != http.StatusPreconditionRequired {
		t.Errorf("resume without a confirmation: %d", w.Code)
	}
	if w := rg.do(req{method: "POST", path: "/api/schedule/jobs/j1/pause", body: map[string]bool{"paused": false}, header: map[string]string{"X-Confirm": rg.confirm("job.edit:j1")}}); w.Code != http.StatusForbidden {
		t.Errorf("resume with another scope's confirmation: %d", w.Code)
	}
	view := decode[wire.ScheduleView](t, rg.do(req{method: "GET", path: "/api/schedule"}))
	if len(view.Jobs) != 1 || !view.Jobs[0].Paused || view.Daemon.Owner != "none" || view.Daemon.Running {
		t.Errorf("view %+v", view)
	}
	jobs, _ := sched.Store{Path: filepath.Join(rg.state, "schedule.json")}.List()
	if len(jobs) != 1 || !jobs[0].Paused || jobs[0].Goal != edit.Goal {
		t.Errorf("the file: %+v", jobs)
	}
	for path, st := range map[string]int{"/api/schedule/jobs/x1": 400, "/api/schedule/jobs/j1": 200, "/api/schedule/jobs/j1 ": 400} {
		if strings.HasSuffix(path, " ") {
			continue
		}
		if w := rg.do(req{method: "DELETE", path: path}); w.Code != st {
			t.Errorf("DELETE %s: %d", path, w.Code)
		}
	}
	if w := rg.do(req{method: "DELETE", path: "/api/schedule/jobs/j1"}); w.Code != 404 {
		t.Errorf("removed twice: %d", w.Code)
	}
}

// The person chooses a job's git mode and sandbox on the page; an edit that leaves them out keeps the job's own (a job a session
// added keeps the session's limits), and a job written before jobs kept them shows none.
func TestScheduleKeepsTheGitModeAndTheSandbox(t *testing.T) {
	rg := newRig(t, nil)
	local, box, on := "local", "docker=node:22", true
	good := wire.JobRequest{Cron: "@daily", Goal: "tidy", Dir: rg.project, Model: "openai/gpt-x", BudgetUSD: 1, Git: &local, Sandbox: &box, SandboxNetwork: &on}
	for code, mut := range map[string]func(*wire.JobRequest){
		"bad_git":      func(j *wire.JobRequest) { s := "everything"; j.Git = &s },
		"bad_sandbox":  func(j *wire.JobRequest) { s := "podman"; j.Sandbox = &s },
		"bad_sandbox ": func(j *wire.JobRequest) { s := ""; j.Sandbox = &s }, // the network with no sandbox
	} {
		body := good
		mut(&body)
		w := rg.do(req{method: "POST", path: "/api/schedule/jobs", body: body, header: map[string]string{"X-Confirm": rg.confirm("job.add")}})
		if w.Code != 400 || errCode(w) != strings.TrimSpace(code) {
			t.Errorf("%s: %d %s", code, w.Code, w.Body.String())
		}
	}
	j := rg.addJob(good)
	if j.Git != "local" || j.Sandbox != box || !j.SandboxNetwork {
		t.Fatalf("added %+v", j)
	}
	edit := good
	edit.Goal, edit.Git, edit.Sandbox, edit.SandboxNetwork = "tidy more", nil, nil, nil
	w := rg.do(req{method: "PUT", path: "/api/schedule/jobs/" + j.ID, body: edit, header: map[string]string{"X-Confirm": rg.confirm("job.edit:" + j.ID)}})
	if e := decode[wire.ScheduleJob](t, w); w.Code != 200 || e.Git != "local" || e.Sandbox != box || !e.SandboxNetwork {
		t.Errorf("an edit that left them out: %d %s", w.Code, w.Body.String())
	}
	github, none := "github", ""
	edit.Git, edit.Sandbox = &github, &none
	edit.SandboxNetwork = new(bool)
	w = rg.do(req{method: "PUT", path: "/api/schedule/jobs/" + j.ID, body: edit, header: map[string]string{"X-Confirm": rg.confirm("job.edit:" + j.ID)}})
	if e := decode[wire.ScheduleJob](t, w); w.Code != 200 || e.Git != "github" || e.Sandbox != "" {
		t.Errorf("the person's choice: %d %s", w.Code, w.Body.String())
	}
	jobs, _ := sched.Store{Path: filepath.Join(rg.state, "schedule.json")}.List()
	if len(jobs) != 1 || jobs[0].Git != "github" || jobs[0].Sandbox != "" {
		t.Errorf("the file: %+v", jobs)
	}
}

func TestCronCheck(t *testing.T) {
	rg := newRig(t, nil)
	if c := decode[wire.CronCheck](t, rg.do(req{method: "GET", path: "/api/schedule/next?cron=0+9+*+*+1-5"})); !c.OK || len(c.Next) != len("2006-01-02T15:04:05") {
		t.Errorf("valid: %+v", c)
	}
	if c := decode[wire.CronCheck](t, rg.do(req{method: "GET", path: "/api/schedule/next?cron=61+*+*+*+*"})); c.OK || c.Err == "" {
		t.Errorf("invalid: %+v", c)
	}
	if c := decode[wire.CronCheck](t, rg.do(req{method: "GET", path: "/api/schedule/next?cron=" + strings.Repeat("1", 200)})); c.OK {
		t.Errorf("too long: %+v", c)
	}
}

// Run now runs the job as the daemon would (its flags, the held keys, its log), records how it ended, and refuses a second start.
func TestRunNowStreamsAndRecords(t *testing.T) {
	t.Setenv("SLEIPNIR_MODEL", "mock/mock-1") // the configured model of a job that names none
	const name, key = "TOOLSTEST_API_KEY", "sk-test-tools-0123456789abcdefghijk"
	t.Setenv(name, "")
	harden.Provide(name, key)
	t.Cleanup(func() { harden.Provide(name, "") })
	rg := newRig(t, nil, "TOOLS_FAKE_SLEEP=1500ms")
	rg.addJob(wire.JobRequest{Cron: "@daily", Goal: "check CI", Dir: rg.project, BudgetUSD: 2})
	w := rg.do(req{method: "POST", path: "/api/schedule/jobs/j1/run"})
	started := decode[wire.RunStarted](t, w)
	if w.Code != http.StatusAccepted || !strings.Contains(started.Cmdline, "run --cwd") {
		t.Fatalf("run now: %d %s", w.Code, w.Body.String())
	}
	if w := rg.do(req{method: "POST", path: "/api/schedule/jobs/j1/run"}); w.Code != http.StatusConflict || errCode(w) != "running" {
		t.Errorf("a second start: %d %s", w.Code, w.Body.String())
	}
	if j := decode[wire.ScheduleView](t, rg.do(req{method: "GET", path: "/api/schedule"})).Jobs[0]; j.LastExit != "running" || j.LastRun == "" {
		t.Errorf("the start is recorded before the run: %+v", j)
	}
	frames := rg.waitRun(started.ID)
	var text strings.Builder
	var end *wire.RunResult
	for _, f := range frames {
		for _, l := range f.Lines {
			text.WriteString(l.T + "\n")
		}
		if f.Result != nil {
			end = f.Result
		}
	}
	if end == nil || end.Exit != 0 || !strings.Contains(text.String(), "argv: run|--cwd|"+rg.project+"|--mode|default|--budget-usd|2|--|check CI") {
		t.Fatalf("output %q end %+v", text.String(), end)
	}
	if !strings.Contains(text.String(), "key seen: [redacted]") || strings.Contains(text.String(), key) {
		t.Errorf("the job gets the key, the page does not: %q", text.String())
	}
	jobs, _ := sched.Store{Path: filepath.Join(rg.state, "schedule.json")}.List()
	if jobs[0].LastExit != "ok" || jobs[0].Log == "" {
		t.Errorf("recorded %+v", jobs[0])
	}
	b, err := os.ReadFile(jobs[0].Log)
	if err != nil || !strings.Contains(string(b), "argv: run|--cwd") {
		t.Errorf("the log %q %v", b, err)
	}
	if !strings.Contains(string(b), key) {
		t.Error("the job's own log file is its raw output (as the daemon's): the masking is for the page")
	}
	lg := decode[wire.JobLog](t, rg.do(req{method: "GET", path: "/api/schedule/jobs/j1/log"}))
	if lg.Job != "j1" || lg.Exit != "ok" || !strings.Contains(lg.Text, "argv: run") || strings.Contains(lg.Text, key) || !strings.HasPrefix(lg.File, "~/") {
		t.Errorf("log route %+v", lg)
	}
	if w := rg.do(req{method: "POST", path: "/api/schedule/jobs/j7/run"}); w.Code != 404 {
		t.Errorf("no such job: %d", w.Code)
	}
}

// The page's daemon holds the schedule's lock: a daemon of another process is reported and cannot be stopped from here, and two
// daemons never run.
func TestDaemonStartStopAndTheLock(t *testing.T) {
	rg := newRig(t, nil)
	st := sched.Store{Path: filepath.Join(rg.state, "schedule.json")}
	w := rg.do(req{method: "POST", path: "/api/schedule/daemon", body: map[string]string{"action": "start", "every": "1m"}})
	d := decode[wire.DaemonState](t, w)
	if w.Code != 200 || !d.Running || d.Owner != "here" || d.Every != "1m0s" {
		t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	if _, _, err := sched.Lock(st.LockPath()); err == nil {
		t.Fatal("a second daemon took the lock")
	}
	if w := rg.do(req{method: "POST", path: "/api/schedule/daemon", body: map[string]string{"action": "start"}}); w.Code != 200 {
		t.Errorf("start twice: %d", w.Code)
	}
	w = rg.do(req{method: "POST", path: "/api/schedule/daemon", body: map[string]string{"action": "stop"}})
	if d := decode[wire.DaemonState](t, w); d.Running || d.Owner != "none" {
		t.Errorf("stop: %s", w.Body.String())
	}
	unlock, _, err := sched.Lock(st.LockPath()) // another daemon (as far as the page can tell)
	if err != nil {
		t.Fatal(err)
	}
	if v := decode[wire.ScheduleView](t, rg.do(req{method: "GET", path: "/api/schedule"})); v.Daemon.Owner != "external" || v.Daemon.PID != os.Getpid() || v.Daemon.Every != "" {
		t.Errorf("external: %+v", v.Daemon)
	}
	for _, action := range []string{"start", "stop", "once"} {
		if w := rg.do(req{method: "POST", path: "/api/schedule/daemon", body: map[string]string{"action": action}}); w.Code != 409 || errCode(w) != "external" {
			t.Errorf("%s with another daemon: %d %s", action, w.Code, w.Body.String())
		}
	}
	unlock()
	for name, b := range map[string]map[string]string{"action": {"action": "restart"}, "every": {"action": "start", "every": "1ms"}} {
		if w := rg.do(req{method: "POST", path: "/api/schedule/daemon", body: b}); w.Code != 400 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
}

// "Run what is due" starts the due jobs once, as `sleipnir daemon --once` does, and lets the lock go.
func TestDaemonOnceRunsWhatIsDue(t *testing.T) {
	t.Setenv("SLEIPNIR_MODEL", "mock/mock-1") // the configured model of a job that names none
	var later atomic.Int64
	rg := newRig(t, func(o *Options) { o.Now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) } })
	rg.addJob(wire.JobRequest{Cron: "@hourly", Goal: "due", Dir: rg.project})
	later.Store(int64(48 * time.Hour)) // two days on: the job is due
	if w := rg.do(req{method: "POST", path: "/api/schedule/daemon", body: map[string]string{"action": "once"}}); w.Code != 200 {
		t.Fatalf("once: %d %s", w.Code, w.Body.String())
	}
	st := sched.Store{Path: filepath.Join(rg.state, "schedule.json")}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		jobs, _ := st.List()
		if len(jobs) == 1 && jobs[0].LastExit == "ok" && !rg.daemonRunning() {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	jobs, _ := st.List()
	if jobs[0].LastExit != "ok" || jobs[0].Log == "" {
		t.Fatalf("the due job: %+v", jobs[0])
	}
	if _, held := sched.Probe(st.LockPath()); held {
		t.Error("the lock is still held after one look")
	}
}

// daemonRunning reports whether the page's daemon runs.
func (rg *rig) daemonRunning() bool {
	return decode[wire.ScheduleView](rg.t, rg.do(req{method: "GET", path: "/api/schedule"})).Daemon.Owner == "here"
}

// A bypass or yolo job (one a terminal scheduled) is not run from the page: the daemon runs it, a click does not.
func TestRunNowRefusesADangerousJob(t *testing.T) {
	rg := newRig(t, nil)
	st := sched.Store{Path: filepath.Join(rg.state, "schedule.json")}
	if _, err := st.Add(sched.Job{Cron: "@daily", Goal: "anything", Dir: rg.project, Mode: "yolo"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if w := rg.do(req{method: "POST", path: "/api/schedule/jobs/j1/run"}); w.Code != http.StatusForbidden || errCode(w) != "dangerous_mode" {
		t.Errorf("run now of a yolo job: %d %s", w.Code, w.Body.String())
	}
	if kids := children(); len(kids) > 0 {
		t.Errorf("it started %v", kids)
	}
}

// A budget left out is the CLI's US$1 for a new job and the job's own for an edit; an explicit 0 is no limit, and a job with no
// limit can be edited without giving one.
func TestJobBudgetDefaultsLikeTheCLI(t *testing.T) {
	t.Setenv("SLEIPNIR_MODEL", "mock/mock-1") // the configured model of a job that names none
	rg := newRig(t, nil)
	add := func(body string) wire.ScheduleJob {
		w := rg.do(req{method: "POST", path: "/api/schedule/jobs", raw: body, header: map[string]string{"X-Confirm": rg.confirm("job.add")}})
		if w.Code != http.StatusCreated {
			t.Fatalf("add %s: %d %s", body, w.Code, w.Body.String())
		}
		return decode[wire.ScheduleJob](t, w)
	}
	if j := add(`{"cron":"@daily","goal":"g","dir":"` + rg.project + `"}`); j.BudgetUSD != 1 {
		t.Errorf("left out: %v", j.BudgetUSD)
	}
	free := add(`{"cron":"@daily","goal":"g","dir":"` + rg.project + `","budgetUsd":0}`)
	if free.BudgetUSD != 0 {
		t.Errorf("explicit 0: %v", free.BudgetUSD)
	}
	w := rg.do(req{method: "PUT", path: "/api/schedule/jobs/" + free.ID, raw: `{"cron":"@hourly","goal":"g2","dir":"` + rg.project + `"}`,
		header: map[string]string{"X-Confirm": rg.confirm("job.edit:" + free.ID)}})
	if e := decode[wire.ScheduleJob](t, w); w.Code != 200 || e.BudgetUSD != 0 || e.Cron != "@hourly" {
		t.Errorf("edit without a budget: %d %s", w.Code, w.Body.String())
	}
}

// A job may run in any folder that exists, not only in a project of the page: adding it (and editing it) needs the confirmation of its
// own scope either way.
func TestAJobMayRunInAnyFolderThatExists(t *testing.T) {
	t.Setenv("SLEIPNIR_MODEL", "mock/mock-1") // the configured model of a job that names none
	rg := newRig(t, nil)
	elsewhere := t.TempDir()
	j := rg.addJob(wire.JobRequest{Cron: "@daily", Goal: "tidy", Dir: elsewhere, Mode: "plan", BudgetUSD: 1})
	if j.Dir != elsewhere {
		t.Errorf("the job runs in %q, want %q", j.Dir, elsewhere)
	}
	edit := wire.JobRequest{Cron: "@weekly", Goal: "tidy up", Dir: rg.project, Mode: "plan", BudgetUSD: 1}
	if w := rg.do(req{method: "PUT", path: "/api/schedule/jobs/" + j.ID, body: edit, header: map[string]string{"X-Confirm": rg.confirm("job.edit:" + j.ID)}}); w.Code != 200 {
		t.Errorf("moving it into the project: %d %s", w.Code, w.Body.String())
	}
}

// A folder the server cannot look at is not said to be missing: a job in it is refused for that.
func TestAJobFolderThatCannotBeLookedAtIsNotSaidToBeMissing(t *testing.T) {
	rg := newRig(t, nil)
	loop := filepath.Join(rg.project, "loop")
	if err := os.Symlink("loop", loop); err != nil {
		t.Skipf("no links here: %v", err)
	}
	w := rg.do(req{method: "POST", path: "/api/schedule/jobs", body: wire.JobRequest{Cron: "@daily", Goal: "tidy", Dir: loop, Mode: "plan", BudgetUSD: 1}, header: map[string]string{"X-Confirm": rg.confirm("job.add")}})
	if w.Code != http.StatusForbidden || errCode(w) != "unreadable" {
		t.Errorf("a link that loops as a job's folder: %d %s", w.Code, w.Body.String())
	}
}

// A job that names no model, where nothing configures one, is refused when it is added: every run of it would fail. Naming a model adds it.
func TestAJobWithoutAnyModelIsRefused(t *testing.T) {
	rg := newRig(t, nil)
	t.Setenv("SLEIPNIR_MODEL", "")
	body := `{"cron":"@daily","goal":"g","dir":"` + rg.project + `"}`
	w := rg.do(req{method: "POST", path: "/api/schedule/jobs", raw: body, header: map[string]string{"X-Confirm": rg.confirm("job.add")}})
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"code":"model"`) {
		t.Fatalf("a job without a model = %d %s, want 422 model", w.Code, w.Body.String())
	}
	body = `{"cron":"@daily","goal":"g","dir":"` + rg.project + `","model":"mock/mock-1"}`
	w = rg.do(req{method: "POST", path: "/api/schedule/jobs", raw: body, header: map[string]string{"X-Confirm": rg.confirm("job.add")}})
	if w.Code != http.StatusCreated {
		t.Errorf("a job with a model = %d %s", w.Code, w.Body.String())
	}
}

// TestAJobsCheckIsKeptAndAnEditForgetsWhatItSaw: the change check is stored with the job and shown, and an edit that changes it
// clears the value the old check printed, so the new check's first look runs the job.
func TestAJobsCheckIsKeptAndAnEditForgetsWhatItSaw(t *testing.T) {
	rg := newRig(t, nil)
	body := wire.JobRequest{Cron: "@hourly", Goal: "triage new issues", Dir: rg.project, Mode: "plan", BudgetUSD: 1, Model: "openai/gpt-x", Check: " git rev-parse HEAD "}
	if j := rg.addJob(body); j.Check != "git rev-parse HEAD" {
		t.Fatalf("added %+v", j)
	}
	st := sched.Store{Path: filepath.Join(rg.state, "schedule.json")}
	if _, err := st.Update("j1", func(j *sched.Job) { j.CheckSum = "seen" }); err != nil {
		t.Fatal(err)
	}
	same := body
	same.Goal = "triage the new issues"
	rg.do(req{method: "PUT", path: "/api/schedule/jobs/j1", body: same, header: map[string]string{"X-Confirm": rg.confirm("job.edit:j1")}})
	if jobs, _ := st.List(); jobs[0].CheckSum != "seen" {
		t.Errorf("an edit that kept the check forgot its value: %+v", jobs[0])
	}
	same.Check = "git ls-remote origin refs/heads/main"
	w := rg.do(req{method: "PUT", path: "/api/schedule/jobs/j1", body: same, header: map[string]string{"X-Confirm": rg.confirm("job.edit:j1")}})
	if e := decode[wire.ScheduleJob](t, w); e.Check != same.Check {
		t.Errorf("edit: %d %s", w.Code, w.Body.String())
	}
	if jobs, _ := st.List(); jobs[0].CheckSum != "" {
		t.Errorf("a changed check kept the old value: %+v", jobs[0])
	}
}

// A single pass says so in its state (the page then promises no later start); the loop and its JSON do not carry the field.
func TestDaemonStateSaysASinglePass(t *testing.T) {
	s := &service{o: Options{Every: time.Minute}}
	s.daemon = &daemon{every: 5 * time.Second, once: true}
	st := s.daemonState()
	b, _ := json.Marshal(st)
	if !st.Running || !st.Once || st.Owner != "here" || !strings.Contains(string(b), `"once":true`) {
		t.Errorf("a single pass = %s", b)
	}
	s.daemon = &daemon{every: 5 * time.Second}
	st = s.daemonState()
	b, _ = json.Marshal(st)
	if !st.Running || st.Once || strings.Contains(string(b), `"once"`) {
		t.Errorf("the loop = %s", b)
	}
	// with no daemon (a pass that ended, or none started) the state is stopped and carries no once
	w := newRig(t, nil).do(req{method: "GET", path: "/api/schedule"})
	if d := decode[wire.ScheduleView](t, w).Daemon; d.Running || d.Once || d.Owner != "none" || strings.Contains(w.Body.String(), `"once"`) {
		t.Errorf("stopped = %+v", d)
	}
}
