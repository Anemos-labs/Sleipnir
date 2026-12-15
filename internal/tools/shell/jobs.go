package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// EventJob is the event type emitted when a background job starts and when it
// ends.
const EventJob = "tool.job"

// JobEvent is the payload of EventJob events. Exit is nil while the job runs;
// Duration (human readable, e.g. "1.5s") and DurationMS (for machines) are only
// set once it has ended.
type JobEvent struct {
	ID          string `json:"id"`
	Agent       string `json:"agent"`
	Command     string `json:"command"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status"` // "started", "serving", "exited" or "killed"
	Exit        *int   `json:"exit,omitempty"`
	Duration    string `json:"duration,omitempty"`
	DurationMS  int64  `json:"duration_ms,omitempty"`
	// URLs are the local addresses the job's output has named so far (http://localhost:5173/), set on "serving" events: one is
	// sent each time the job names a new one, at most four per job.
	URLs []string `json:"urls,omitempty"`
}

type jobState int

const (
	jobRunning jobState = iota
	jobExited
	jobKilled
)

// job is a background command. Jobs are session-wide: any agent may read or
// kill any job, so nothing here is keyed by the starting agent except the
// per-reader cursors.
type job struct {
	id          string
	agent       string
	command     string
	description string
	started     time.Time
	p           *proc
	buf         *rolling
	emit        events.Emitter
	now         func() time.Time

	finished chan struct{} // closed once the final state is recorded and announced

	mu      sync.Mutex
	state   jobState
	reason  killReason
	exit    int
	signal  int              // the signal that ended its shell, 0 when it exited
	cursors map[string]int64 // agent -> offset already read
	urls    []string         // the local addresses its output named (urlSniffer), at most maxJobURLs
}

// snapshot reads job state, termination reason, and exit code together under the job lock.
func (j *job) snapshot() (jobState, killReason, int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.state, j.reason, j.exit
}

// statusText formats the same job snapshot used for the output metadata.
func statusText(state jobState, reason killReason, exit int) string {
	switch state {
	case jobRunning:
		return "running"
	case jobKilled:
		if reason == killTimeout {
			return "killed (timed out)"
		}
		if reason == killMemory {
			return "killed (the machine was running out of memory)"
		}
		return "killed"
	}
	return fmt.Sprintf("exited %d", exit)
}

// cursor reads an agent's next job-output offset under the job lock, defaulting to zero.
func (j *job) cursor(agent string) int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.cursors[agent]
}

// event gives every lifecycle update the same display metadata. The full command is in tool.call.
func (j *job) event(status string) JobEvent {
	return JobEvent{ID: j.id, Agent: j.agent, Command: clip(j.command, 512), Description: j.description, Status: status}
}

func (j *job) emitEvent(status string, exit *int, dur time.Duration) {
	if j.emit == nil {
		return
	}
	ev := j.event(status)
	ev.Exit = exit
	if exit != nil { // the job has ended
		ev.Duration = dur.Round(time.Millisecond).String()
		ev.DurationMS = dur.Milliseconds()
	}
	_, _ = j.emit.Emit(j.agent, EventJob, ev)
}

// emitServing announces the local addresses the running job's output has named, the newest last.
func (j *job) emitServing(urls []string) {
	if j.emit == nil {
		return
	}
	ev := j.event("serving")
	ev.URLs = urls
	_, _ = j.emit.Emit(j.agent, EventJob, ev)
}

// startJob launches command as a background job. It consumes the caller's
// Manager wait-group slot: released here on failure, by the supervisor on
// success.
func (m *Manager) startJob(env *tools.Env, sh shellInfo, command, description, dir string, timeout time.Duration) *tools.Result {
	m.mu.Lock()
	full := len(m.jobs) >= m.opts.MaxJobs && !m.hasFinishedLocked()
	m.mu.Unlock()
	if full {
		m.end()
		return fail(env, "bash: %d background jobs are already running; stop some with bash_kill first", m.opts.MaxJobs)
	}

	buf := newRolling(m.opts.JobBuffer)
	// The addresses the output names reach the job once it is registered (ready): output can arrive before that.
	var j *job
	ready := make(chan struct{})
	sniff := newURLSniffer(buf, func(u string) {
		<-ready
		j.addURL(u)
	})
	p, err := m.startProc(procSpec{
		path:    sh.path,
		args:    append(append([]string(nil), sh.flags...), command),
		dir:     dir,
		env:     m.env(env.Agent, dir),
		sink:    sniff,
		merge:   m.opts.MergeStreams,
		agent:   env.Agent,
		job:     true,
		command: command,
	})
	if err != nil {
		m.end()
		return fail(env, "bash: could not start the command: %v", err)
	}

	j = &job{
		agent:       env.Agent,
		command:     command,
		description: strings.Clone(summary(tools.SanitizeForTerminal(description), "")),
		started:     env.Now(),
		p:           p,
		buf:         buf,
		emit:        env.Emit,
		now:         env.Now,
		finished:    make(chan struct{}),
		cursors:     map[string]int64{},
	}
	m.mu.Lock()
	for len(m.jobs) >= m.opts.MaxJobs && m.evictOldestFinishedLocked() {
	}
	m.seq++
	j.id = fmt.Sprintf("job_%d", m.seq)
	m.jobs[j.id] = j
	m.order = append(m.order, j.id)
	m.mu.Unlock()

	j.emitEvent("started", nil, 0)
	close(ready) // after "started": an address is announced after the job is
	go m.superviseJob(j, timeout)

	res := env.Finish("job "+j.id+" started", false)
	res.Meta = map[string]any{"job": j.id, "pid": p.pid}
	return res
}

// superviseJob waits for the job to end (killing it on deadline, kill request
// or shutdown), records the outcome and announces it.
func (m *Manager) superviseJob(j *job, timeout time.Duration) {
	defer m.end()
	reason := j.p.supervise(context.Background(), timeout)
	j.p.waitPumps(m.opts.DrainGrace)
	st, _ := j.p.status()

	j.mu.Lock()
	j.exit = st.code
	j.signal = st.signal
	j.reason = reason
	if reason != killNone {
		j.state = jobKilled
	} else {
		j.state = jobExited
	}
	status := "exited"
	if j.state == jobKilled {
		status = "killed"
	}
	j.mu.Unlock()

	code := st.code
	j.emitEvent(status, &code, j.now().Sub(j.started))
	close(j.finished)
}

// job reads a background job pointer under the manager lock, returning nil for unknown IDs.
func (m *Manager) job(id string) *job {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.jobs[id]
}

// unknownJob explains a bad id, listing the known ones so the model can retry
// without another round trip.
func (m *Manager) unknownJob(env *tools.Env, id string) *tools.Result {
	m.mu.Lock()
	ids := append([]string(nil), m.order...)
	m.mu.Unlock()
	sort.Slice(ids, func(i, k int) bool { return jobNum(ids[i]) < jobNum(ids[k]) })
	if len(ids) == 0 {
		return fail(env, "no job %q: no background jobs have been started", clip(id, 40))
	}
	if len(ids) > 10 {
		ids = ids[len(ids)-10:]
	}
	return fail(env, "no job %q; known jobs: %s", clip(id, 40), strings.Join(ids, ", "))
}

// authorize gates access to a job that another agent started. Jobs are shared
// by the whole session so that a parent agent can watch a child's test run, but
// "shared" must not mean "outside the permission engine": a read-only reviewer
// must not read a writer's output (test logs, secrets) or kill its verification
// run. An agent's own jobs need no further approval, since it already had
// permission to start them.
func (m *Manager) authorize(ctx context.Context, env *tools.Env, c *tools.Call, j *job, tool string, writes bool) *tools.Result {
	if j.agent == env.Agent {
		return nil
	}
	verb := "read the output of"
	if writes {
		verb = "kill"
	}
	dec := env.Perm.Check(ctx, perm.Request{
		Agent:   env.Agent,
		Role:    env.Role,
		Tool:    tool,
		Input:   c.Input,
		Summary: fmt.Sprintf("%s %s, started by %s (%s)", verb, j.id, j.agent, clip(firstLine(j.command), 80)),
		Writes:  writes,
	})
	if dec.Allow {
		return nil
	}
	if dec.Reason != "" {
		return fail(env, "permission denied: %s", dec.Reason)
	}
	return fail(env, "permission denied")
}

// jobNum parses the numeric suffix used to sort job IDs, returning zero when no number is parsed.
func jobNum(id string) int {
	var n int
	fmt.Sscanf(id, "job_%d", &n)
	return n
}

// clip limits a string by bytes, removes invalid UTF-8 from the clipped prefix, and appends an
// ellipsis.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// evictable reports whether a job can be forgotten: it has ended and nothing it
// started still holds its output pipes (such a stray keeps producing output the
// model may yet want to read, and bash_kill can still stop it).
func (j *job) evictable() bool {
	st, _, _ := j.snapshot()
	return st != jobRunning && j.p.pumpsFinished()
}

// hasFinishedLocked reports whether any job can be evicted; the caller must hold the manager lock.
func (m *Manager) hasFinishedLocked() bool {
	for _, j := range m.jobs {
		if j.evictable() {
			return true
		}
	}
	return false
}

// evictOldestFinishedLocked forgets the oldest job that can be forgotten.
func (m *Manager) evictOldestFinishedLocked() bool {
	for i, id := range m.order {
		if j := m.jobs[id]; j != nil && j.evictable() {
			delete(m.jobs, id)
			m.order = append(m.order[:i:i], m.order[i+1:]...)
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- bash_output

type outputTool struct{ m *Manager }

// ArgSynonyms lets tool-name aliases use the same job identifier as bash_output.
func (*outputTool) ArgSynonyms() map[string]string { return map[string]string{"job_id": "id"} }

func (*outputTool) Spec() core.ToolSpec {
	return core.ToolSpec{
		Name: "bash_output",
		Description: "Read output from a background bash job. Returns what the job has printed since the byte offset `since` " +
			"(or since your last read when omitted), its status (running, exited N, killed) and the next offset. " +
			"Set wait to block up to that many seconds (at most 120) until the job prints something new or ends, instead of reading again and again.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"id":{"type":"string","description":"Job id returned by bash, e.g. job_1"},` +
			`"since":{"type":"integer","description":"Byte offset to read from; omit to continue from your last read"},` +
			`"wait":{"type":"integer","description":"Seconds to wait, at most 120"}},` +
			`"required":["id"]}`),
		ReadOnly: true,
	}
}

// jobID accepts job_id only when id is absent, never when the explicit target is invalid.
func (a *args) jobID(extra ...string) (string, error) {
	key := "id"
	if _, explicit := a.m[key]; !explicit {
		key = "job_id"
		if _, alias := a.m[key]; !alias {
			if _, typo := a.m["job"]; typo {
				return "", fmt.Errorf(`use "id" instead of "job" for the background job ID`)
			}
			return "", a.missing("id", append(extra, "id", "job_id")...)
		}
	}
	id, _, err := a.str(key)
	if err != nil {
		return "", err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return "", fmt.Errorf("field %q must be a non-empty string", key)
	}
	return id, nil
}

func (t *outputTool) Run(ctx context.Context, c *tools.Call) (*tools.Result, error) {
	if c.Env == nil {
		c.Env = &tools.Env{}
	}
	env := c.Env.Defaults()
	a, err := parseArgs(c.Input)
	if err != nil {
		return fail(env, "bash_output: %v", err), nil
	}
	id, err := a.jobID("since", "wait")
	if err != nil {
		return fail(env, "bash_output: %v", err), nil
	}
	since, hasSince, err := a.num("since")
	if err != nil {
		return fail(env, "bash_output: %v", err), nil
	}
	if hasSince && since < 0 {
		return fail(env, "bash_output: field \"since\" must not be negative"), nil
	}
	if hasSince && since != math.Trunc(since) {
		return fail(env, `bash_output: field "since" must be an integer byte offset`), nil
	}
	wait, _, err := a.num("wait")
	if err != nil {
		return fail(env, "bash_output: %v", err), nil
	}
	if wait < 0 {
		return fail(env, "bash_output: field \"wait\" must not be negative"), nil
	}

	j := t.m.job(id)
	if j == nil {
		return t.m.unknownJob(env, id), nil
	}
	if denied := t.m.authorize(ctx, env, c, j, "bash_output", false); denied != nil {
		return denied, nil
	}
	var from int64
	if hasSince {
		from = int64(math.Min(since, 9e18))
	} else if wait > 0 {
		from = j.cursor(env.Agent)
	}
	if wait > 0 {
		// an offset past the end waits for the next byte, not for that many, and the read below must return that byte
		from = min(from, j.buf.total())
		j.awaitOutput(ctx, from, time.Duration(math.Min(wait, maxOutputWait.Seconds())*float64(time.Second)))
	}
	// Sample before reading: an exit after the read could have final bytes
	// beyond next. Report running in that case so the caller reads again.
	j.mu.Lock()
	state, reason, exit, signal := j.state, j.reason, j.exit, j.signal
	// Another read may have consumed the bytes that woke us. Claim the
	// unread range atomically unless the caller explicitly requested replay.
	if !hasSince {
		from = j.cursors[env.Agent]
	}
	data, dropped, next := j.buf.read(from)
	j.cursors[env.Agent] = next
	j.mu.Unlock()

	var sb strings.Builder
	if dropped > 0 {
		fmt.Fprintf(&sb, "[%d bytes of earlier output were dropped from the job's buffer]\n", dropped)
	}
	if text := strings.TrimRight(tidyOutput(string(data)), "\n"); text != "" {
		sb.WriteString(text)
		sb.WriteByte('\n')
	} else if state == jobRunning && wait <= 0 {
		sb.WriteString("(no new output; set wait to block until it prints or ends)\n")
	} else {
		sb.WriteString("(no new output)\n")
	}
	fmt.Fprintf(&sb, "[%s %s; next offset %d]", j.id, statusText(state, reason, exit), next)
	if state != jobRunning {
		if n := selfKillNote(j.command, signal, reason); n != "" {
			sb.WriteString("\n" + n)
		}
		if (signal == 9 || exit == 137) && reason == killNone { // a SIGKILL nobody of the harness's sent
			if n := t.m.opts.Machine.MemoryKilledNote(); n != "" {
				sb.WriteString("\n" + n)
			}
		}
	}

	res := env.Finish(sb.String(), false)
	res.Meta = map[string]any{"job": j.id, "running": state == jobRunning, "next": next}
	if state != jobRunning {
		res.Meta["exit_code"] = exit
		if state == jobKilled {
			res.Meta["stopped"] = true
		}
	}
	return res, nil
}

// maxOutputWait bounds bash_output's wait, so one call cannot hold an agent for longer than a couple of minutes.
const maxOutputWait = 2 * time.Minute

// outputPoll is how often awaitOutput looks for new bytes in the job's buffer.
const outputPoll = 100 * time.Millisecond

// awaitOutput blocks until the job's buffer holds bytes past offset from, the job ends, ctx is done or d has passed, whichever
// comes first. It returns at once when there is already output past from or the job has ended. from must not be past the
// buffer's end (Run clamps it), or it would wait for that many bytes.
func (j *job) awaitOutput(ctx context.Context, from int64, d time.Duration) {
	deadline := time.NewTimer(d)
	defer deadline.Stop()
	tick := time.NewTicker(outputPoll)
	defer tick.Stop()
	for j.buf.total() <= from {
		select {
		case <-j.finished:
			return
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		case <-tick.C:
		}
	}
}

// ------------------------------------------------------------------ bash_kill

type killTool struct{ m *Manager }

// ArgSynonyms lets tool-name resolution recognize stop calls using job_id.
func (*killTool) ArgSynonyms() map[string]string { return map[string]string{"job_id": "id"} }

// Spec declares the background-job termination tool and its required job-ID input.
func (*killTool) Spec() core.ToolSpec {
	return core.ToolSpec{
		Name: "bash_kill",
		Description: "Stop a background bash job and all of its child processes (SIGTERM, then SIGKILL after 2 seconds). " +
			"Safe to call on a job that has already ended.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"id":{"type":"string","description":"Job id returned by bash, e.g. job_1"}},"required":["id"]}`),
	}
}

func (t *killTool) Run(ctx context.Context, c *tools.Call) (*tools.Result, error) {
	if c.Env == nil {
		c.Env = &tools.Env{}
	}
	env := c.Env.Defaults()
	a, err := parseArgs(c.Input)
	if err != nil {
		return fail(env, "bash_kill: %v", err), nil
	}
	id, err := a.jobID()
	if err != nil {
		return fail(env, "bash_kill: %v", err), nil
	}
	m := t.m
	j := m.job(id)
	if j == nil {
		return m.unknownJob(env, id), nil
	}
	if denied := m.authorize(ctx, env, c, j, "bash_kill", true); denied != nil {
		return denied, nil
	}

	state, _, exit := j.snapshot()
	if state != jobRunning {
		verb := "exited"
		if state == jobKilled {
			verb = "killed"
		}
		text := fmt.Sprintf("job %s already %s (exit code %d)", j.id, verb, exit)
		if !j.p.pumpsFinished() {
			// The leader is gone but something it started still holds the
			// output pipes: that is what "kill the job" means now.
			j.p.killTree()
			text += "; stopped leftover processes it had started"
		}
		res := env.Finish(text, false)
		res.Meta = map[string]any{"job": j.id, "exit_code": exit}
		if state == jobKilled {
			res.Meta["stopped"] = true
		}
		return res, nil
	}

	j.p.requestKill(killRequested)
	wait := time.NewTimer(m.opts.KillGrace + 8*time.Second)
	defer wait.Stop()
	select {
	case <-j.finished:
	case <-wait.C:
	case <-ctx.Done():
	}
	state, _, exit = j.snapshot()
	if state == jobRunning {
		return fail(env, "bash_kill: sent SIGTERM and SIGKILL to %s but it has not exited yet", j.id), nil
	}
	res := env.Finish(fmt.Sprintf("job %s killed (exit code %d)", j.id, exit), false)
	res.Meta = map[string]any{"job": j.id, "exit_code": exit}
	if state == jobKilled {
		res.Meta["stopped"] = true
	}
	return res, nil
}
