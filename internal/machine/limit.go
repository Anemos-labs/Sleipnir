package machine

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// A hard memory ceiling for the agents' commands. The memory guard of the shell tool (MemoryLow) looks once a second and stops the
// largest command; a command that grows faster than that, or many that grow together, can still take the machine's memory before it
// acts, and a machine out of memory swaps until nothing on it answers. Where the operating system can hold a group of processes to a
// limit, every command an agent starts runs in one such group shared by every agent of every Sleipnir process of the user, whose
// ceiling is the machine's memory less the reserve kept for the rest of it; one command may take at most half of the ceiling, so a
// single runaway does not take its siblings' share. A command over a limit is killed by the kernel inside the group, never the
// person's own programs. On Linux the group is a slice of the systemd user manager; elsewhere, and where it is not running, the
// memory guard is all there is.

// limitSlice is the systemd user slice that holds the agents' commands (a variable so that a test of the system's ceiling uses a slice
// of its own).
var limitSlice = "sleipnir-agents.slice"

// memLimit is the hard ceiling as found the first time a command starts.
type memLimit struct {
	once      sync.Once
	tried     atomic.Bool // the set-up has run (MemoryPrefix), whatever it found
	system    bool        // the limits are the shared slice's (the system's set-up), not ones a caller gave (SetMemoryLimit)
	prefix    []string    // the program and arguments that start a command inside the limits; nil: no hard limit
	ceiling   int64       // bytes every agent command together may hold
	perCmd    int64       // bytes one command may hold
	setUpLast error       // why there is no hard limit, when the system could not give one
	reach     []string    // NAME=value of the variables the prefix needs to reach the system (reachVars) as they were at set-up
	envProg   string      // the env program, which takes them away again inside the limits; "" where there is none
}

// reachVars are what systemd-run needs in its environment to reach the user manager. A command's environment may lack them (an
// environment prepared for an agent, a rollout's scrubbed one): the prefix is then given them and the command has them taken away
// again (MemoryCommand), so it sees the environment it was given.
var reachVars = []string{"XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"}

// limitSetUp gives the shared slice a ceiling of at most want and returns the prefix that runs a command in a scope of it with half of
// the ceiling as its own limit, and the ceiling the slice holds (lower than want when another process set a lower one); an error says
// why there is no hard limit here. A variable so that a test never touches the person's systemd.
var limitSetUp = platformLimit

// StubLimitSetUp replaces the system's set-up of the hard ceiling with f until the returned function is called, for the tests of
// other packages (a session's), which must never touch the person's systemd. Production code never calls it.
func StubLimitSetUp(f func(want int64) (prefix []string, held int64, err error)) (restore func()) {
	old := limitSetUp
	limitSetUp = f
	return func() { limitSetUp = old }
}

// limitCurrent reads the ceiling the shared slice holds now; a variable so that a test never asks the person's systemd.
var limitCurrent = platformCurrent

// MemoryPrefix is what goes before a command's program so that it runs inside the hard memory ceiling of the agents' commands, or nil
// where there is none (no limit chosen, an unknown machine size, a system that cannot hold one). It is found once per Budget.
func (b *Budget) MemoryPrefix() []string {
	if b == nil || !b.hard || b.host <= 0 {
		return nil
	}
	b.lim.once.Do(func() {
		defer b.lim.tried.Store(true)
		ceiling, _ := b.plannedCeiling()
		if ceiling < 1<<30 {
			return // a machine too small to give the agents a ceiling of their own: the guard decides
		}
		prefix, held, err := limitSetUp(ceiling)
		if err != nil {
			b.lim.setUpLast = err
			return
		}
		b.lim.prefix, b.lim.ceiling, b.lim.perCmd, b.lim.system = prefix, held, held/2, true
		b.lim.findReach()
	})
	return b.lim.prefix
}

// plannedCeiling is the ceiling every agent command together would have on this machine and one command's half of it, before the
// system is asked (another process may hold a lower one): the machine's memory less the reserve, at least 1 GiB kept.
func (b *Budget) plannedCeiling() (ceiling, perCommand int64) {
	ceiling = b.host - max(reserveOf(b.set, b.host), 1<<30)
	return ceiling, ceiling / 2
}

// PlannedMemoryLimits are the ceiling every agent command together would have on this machine and one command's limit, before the
// system is asked; ok is false where no ceiling is wanted (memory_limit off, an unknown machine size, one too small for a ceiling).
func (b *Budget) PlannedMemoryLimits() (ceiling, perCommand int64, ok bool) {
	if b == nil || !b.hard || b.host <= 0 {
		return 0, 0, false
	}
	ceiling, perCommand = b.plannedCeiling()
	return ceiling, perCommand, ceiling >= 1<<30
}

// MemoryCommand is the program and arguments that run path with args inside the hard memory ceiling when its environment is env (nil:
// this process's), or path and args as they are where there is no ceiling. A variable the ceiling's prefix needs to reach the system
// and env lacks is given to the prefix alone: the command runs through the env program, which takes it away again.
func (b *Budget) MemoryCommand(env []string, path string, args []string) (string, []string) {
	pre := b.MemoryPrefix()
	if len(pre) == 0 {
		return path, args
	}
	var give, take []string
	if env != nil {
		for _, kv := range b.lim.reach {
			k := kv[:strings.IndexByte(kv, '=')+1]
			if !hasVar(env, k) {
				give, take = append(give, kv), append(take, "-u", k[:len(k)-1])
			}
		}
	}
	out := append([]string(nil), pre[1:]...)
	if len(give) == 0 || b.lim.envProg == "" {
		return pre[0], append(append(out, path), args...)
	}
	out = append(append(give, pre...), b.lim.envProg)
	out = append(append(append(out, take...), "--", path), args...)
	return b.lim.envProg, out
}

// findReach keeps the variables of this process the prefix needs to reach the system (reachVars), and the env program that takes
// them away from a command that was not given them.
func (l *memLimit) findReach() {
	envProg, err := exec.LookPath("env")
	if err != nil {
		return
	}
	l.envProg = envProg
	for _, k := range reachVars {
		if v, ok := os.LookupEnv(k); ok {
			l.reach = append(l.reach, k+"="+v)
		}
	}
}

// hasVar reports whether env sets the variable whose NAME= is k.
func hasVar(env []string, k string) bool {
	for _, kv := range env {
		if strings.HasPrefix(kv, k) {
			return true
		}
	}
	return false
}

// SetMemoryLimit gives b a hard ceiling the caller set up itself, prefix starting a command inside it (nil: none), in place of the
// system's: for tests and simulations, as Fixed is, so that they never touch the person's systemd.
func (b *Budget) SetMemoryLimit(prefix []string, ceiling, perCommand int64) {
	if b == nil {
		return
	}
	b.lim.once.Do(func() {})
	b.lim.tried.Store(true)
	b.lim.prefix, b.lim.ceiling, b.lim.perCmd = prefix, ceiling, perCommand
	b.lim.reach, b.lim.envProg = nil, ""
	if prefix != nil {
		b.lim.findReach()
	}
}

// MemoryLimits are the hard ceiling of every agent command together and of one, in bytes, once a command has started (MemoryPrefix);
// ok is false where there is none.
func (b *Budget) MemoryLimits() (ceiling, perCommand int64, ok bool) {
	if b == nil || b.lim.prefix == nil {
		return 0, 0, false
	}
	return b.lim.ceiling, b.lim.perCmd, true
}

// MemoryKilledNote is what a command's result says when the kernel killed it (SIGKILL) while it ran under the hard ceiling: it may have
// gone over its own limit or the agents' together. "" where there is no ceiling.
func (b *Budget) MemoryKilledNote() string {
	ceiling, per, ok := b.MemoryLimits()
	if !ok {
		return ""
	}
	// the slice is shared: another process may have lowered its ceiling since this one set up, and the note says the one in force
	if b.lim.system {
		if now, ok := limitCurrent(); ok && now < ceiling {
			ceiling, per = now, min(per, now)
		}
	}
	return fmt.Sprintf("[killed: if it ran out of memory, one command may hold %s and the agents' commands together %s on this machine; run less at once, or a build with fewer workers]", gib(per), gib(ceiling))
}

// gib is n bytes in GiB with one decimal.
func gib(n int64) string { return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GiB" }
