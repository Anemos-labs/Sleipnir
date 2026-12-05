package shell

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anemos-labs/sleipnir/internal/executil"
)

// killReason records why the harness (rather than the command itself) ended a
// process.
type killReason int32

const (
	killNone      killReason = iota
	killTimeout              // the command ran past its deadline
	killCancel               // the calling context was cancelled (user interrupt)
	killShutdown             // Manager.Shutdown
	killRequested            // bash_kill
	killOutput               // the command produced more output than allowed
	killMemory               // the machine ran low on memory and this command used the most (Manager.guardMemory)
)

// exitStatus is how a process ended. code follows the shell convention: the
// exit code, or 128+N when the process died from signal N.
type exitStatus struct {
	code   int
	signal int
	err    error // a wait error that is not just a non-zero exit
}

// procSpec describes one process to start.
type procSpec struct {
	path   string
	args   []string
	dir    string
	env    []string
	sink   sink
	maxOut int64  // kill the command past this many raw output bytes; 0 = unlimited
	merge  bool   // give stdout and stderr one shared pipe (exact ordering, no labels)
	agent  string // the agent that ran it (Manager.EndAgent)
	job    bool   // a background job (run_in_background), which outlives its agent's run
	// command is the command as the agent wrote it, kept to name what a process it left behind came from (Manager.Strays).
	command string
}

// proc is one running shell process and the pumps draining its output.
//
// The process leads its own session (see configureCmd), so its pid is also its
// process-group id and the whole tree can be signalled at once. The pipes are
// created here rather than by exec.Cmd so that Wait never blocks on I/O: a
// backgrounded grandchild (`server &`) inherits the pipes and would otherwise
// keep a finished command hanging until it exits.
type proc struct {
	m    *Manager
	cmd  *exec.Cmd
	pid  int
	sink sink

	done      chan struct{} // closed once the leader has been reaped
	exit      exitStatus    // valid after done is closed
	pumpsDone chan struct{} // closed once stdout and stderr both reached EOF
	rfiles    []*os.File
	killCh    chan killReason

	raw    atomic.Int64 // raw bytes read
	ctrl   atomic.Int64 // control bytes dropped by the sanitizers
	maxOut int64
	grace  time.Duration
	// alive says whether a live process remains in a process group (groupAlive): a field so that a test can say how long the
	// group takes to go once it has been killed.
	alive func(pgid int) bool
	agent string // procSpec.agent
	job   bool   // procSpec.job
	// memNote says why the memory guard stopped the command (killMemory), for its result.
	memNote atomic.Pointer[string]
	// command and started name the command and when it began, for Manager.Strays.
	command string
	started time.Time
}

// startProc launches the process and its pumps. The caller must have called
// m.begin and is responsible for m.end.
func (m *Manager) startProc(sp procSpec) (*proc, error) {
	if w := m.opts.Wrap; len(w) > 0 {
		args := append(append([]string(nil), w[1:]...), sp.path)
		sp.args, sp.path = append(args, sp.args...), w[0]
	} else if pre := m.opts.Machine.MemoryPrefix(); len(pre) > 0 {
		// inside the hard memory ceiling of the agents' commands (a sandbox's wrapper keeps the commands in a container of its own)
		args := append(append([]string(nil), pre[1:]...), sp.path)
		sp.args, sp.path = append(args, sp.args...), pre[0]
	}
	cmd := exec.Command(sp.path, sp.args...)
	cmd.Dir = sp.dir
	cmd.Env = sp.env
	configureCmd(cmd)
	executil.ConfigureShell(cmd)

	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	// stdout and stderr normally get pipes of their own so that live output can
	// be labelled; the price is that two readers merge them in arrival order,
	// which can swap two writes made microseconds apart. merge trades the labels
	// for the exact order the kernel saw.
	errR, errW := outR, outW
	if !sp.merge {
		if errR, errW, err = os.Pipe(); err != nil {
			outR.Close()
			outW.Close()
			return nil, err
		}
	}
	cmd.Stdout, cmd.Stderr = outW, errW // stdin stays nil: /dev/null
	err = m.opts.Machine.Start(cmd)     // at low priority unless the person chose otherwise
	outW.Close()
	if errW != outW {
		errW.Close()
	}
	if err != nil {
		outR.Close()
		if errR != outR {
			errR.Close()
		}
		return nil, err
	}

	rfiles := []*os.File{outR}
	if errR != outR {
		rfiles = append(rfiles, errR)
	}
	p := &proc{
		m:         m,
		cmd:       cmd,
		pid:       cmd.Process.Pid,
		sink:      sp.sink,
		done:      make(chan struct{}),
		pumpsDone: make(chan struct{}),
		rfiles:    rfiles,
		killCh:    make(chan killReason, 1),
		maxOut:    sp.maxOut,
		grace:     m.opts.KillGrace,
		alive:     groupAlive,
		agent:     sp.agent,
		job:       sp.job,
		command:   sp.command,
		started:   time.Now(),
	}
	m.track(p)

	var pumps sync.WaitGroup
	pumps.Add(len(rfiles))
	go p.pump("stdout", outR, &pumps)
	if errR != outR {
		go p.pump("stderr", errR, &pumps)
	}
	go func() {
		err := cmd.Wait()
		p.exit = exitFrom(cmd.ProcessState, err)
		close(p.done)
	}()
	go func() {
		pumps.Wait()
		close(p.pumpsDone)
		<-p.done
		m.untrack(p)
	}()
	return p, nil
}

// pump drains one pipe, sanitizing as it goes. It runs until EOF, which only
// arrives once every process holding the write end (including strays that
// outlive the command) has exited, or until closeReaders.
func (p *proc) pump(stream string, r *os.File, wg *sync.WaitGroup) {
	defer wg.Done()
	defer r.Close()
	var san sanitizer
	buf := make([]byte, 32<<10)
	var out []byte
	for {
		n, err := r.Read(buf)
		if n > 0 {
			before := san.ctrl
			out = san.feed(out[:0], buf[:n])
			p.ctrl.Add(san.ctrl - before)
			total := p.raw.Add(int64(n))
			if len(out) > 0 {
				p.sink.write(stream, out)
			}
			if p.maxOut > 0 && total > p.maxOut {
				p.requestKill(killOutput)
			}
		}
		if err != nil {
			break
		}
	}
	if out = san.flush(out[:0]); len(out) > 0 {
		p.sink.write(stream, out)
	}
}

// requestKill asks the supervisor to terminate the process tree. It never
// blocks and is harmless once the process has ended.
func (p *proc) requestKill(r killReason) {
	select {
	case p.killCh <- r:
	default:
	}
}

// supervise waits for the leader to exit, ending it first if the deadline
// passes, ctx is cancelled, the Manager shuts down, or a kill is requested.
// timeout <= 0 means no deadline.
func (p *proc) supervise(ctx context.Context, timeout time.Duration) killReason {
	var expire <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		expire = t.C
	}
	reason := killNone
	select {
	case <-p.done:
	case <-expire:
		reason = killTimeout
	case <-ctx.Done():
		reason = killCancel
	case <-p.m.stop:
		reason = killShutdown
	case r := <-p.killCh:
		reason = r
	}
	if reason != killNone {
		p.killTree()
	}
	<-p.done
	return reason
}

// killTree stops the whole process group: SIGTERM for an orderly exit, then
// SIGKILL after the grace period for whatever ignored it. It waits for the
// group, not just the leader: a child that ignores SIGTERM outlives a leader
// that obeyed it, and must not be left running.
func (p *proc) killTree() {
	termGroup(p.pid)
	grace := time.NewTimer(p.grace)
	defer grace.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if p.leaderDone() && !p.alive(p.pid) {
			return
		}
		select {
		case <-grace.C:
			killGroup(p.pid)
			p.awaitGroupGone()
			return
		case <-tick.C:
		}
	}
}

// awaitGroupGone waits, after a SIGKILL, until the leader has been reaped and no live process is left in the group. SIGKILL cannot be
// caught or ignored, but it is not instant: a member that was still dying when killTree returned was running after the Shutdown, the
// timeout or the kill that was to end it, in a directory about to be removed or holding a port about to be used again (the leader's
// being reaped says nothing of the others, which are not its children). The wait is bounded, for a process that cannot be killed
// (one stuck in the kernel) must not hold the harness with it.
func (p *proc) awaitGroupGone() {
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for !(p.leaderDone() && !p.alive(p.pid)) {
		select {
		case <-deadline.C:
			return
		case <-tick.C:
		}
	}
}

// leaderDone polls process-leader completion without blocking.
func (p *proc) leaderDone() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// pumpsFinished polls stdout/stderr pump completion without blocking.
func (p *proc) pumpsFinished() bool {
	select {
	case <-p.pumpsDone:
		return true
	default:
		return false
	}
}

// status reports how the leader ended; ok is false while it is still running
// (or could not be reaped after SIGKILL).
func (p *proc) status() (exitStatus, bool) {
	select {
	case <-p.done:
		return p.exit, true
	default:
		return exitStatus{code: -1}, false
	}
}

// closeReaders force-closes the read ends of the pipes, ending the pumps even
// if a stray process still holds the write ends.
func (p *proc) closeReaders() {
	for _, f := range p.rfiles {
		f.Close()
	}
}

// drainCeiling bounds how long a finished command whose process group is gone waits for its readers (waitPumps).
const drainCeiling = 2 * time.Second

// waitPumps gives the pumps a moment to drain what the process wrote just before exiting. When grace passes and a process of
// the group is still alive, a background process keeps the pipes open, and waitPumps returns false (the result must not wait for
// it). When none is, every write end is closed and EOF is on its way: only the readers are behind, as they are on a loaded
// machine, so it waits for them, up to drainCeiling, rather than lose what the command printed. Where the group cannot be probed
// (probesGroup), grace is all it waits.
func (p *proc) waitPumps(grace time.Duration) bool {
	if p.pumpsFinished() {
		return true
	}
	t := time.NewTimer(grace)
	defer t.Stop()
	select {
	case <-p.pumpsDone:
		return true
	case <-t.C:
	}
	if !probesGroup || p.alive(p.pid) {
		return false
	}
	c := time.NewTimer(drainCeiling)
	defer c.Stop()
	select {
	case <-p.pumpsDone:
		return true
	case <-c.C:
		return false
	}
}
