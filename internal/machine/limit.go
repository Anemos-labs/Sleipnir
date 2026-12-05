package machine

import (
	"fmt"
	"strconv"
	"sync"
)

// A hard memory ceiling for the agents' commands. The memory guard of the shell tool (MemoryLow) looks once a second and stops the
// largest command; a command that grows faster than that, or many that grow together, can still take the machine's memory before it
// acts, and a machine out of memory swaps until nothing on it answers. Where the operating system can hold a group of processes to a
// limit, every command an agent starts runs in one such group shared by every agent of every Sleipnir process of the user, whose
// ceiling is the machine's memory less the reserve kept for the rest of it; one command may take at most half of the ceiling, so a
// single runaway does not take its siblings' share. A command over a limit is killed by the kernel inside the group, never the
// person's own programs. On Linux the group is a slice of the systemd user manager; elsewhere, and where it is not running, the
// memory guard is all there is.

// limitSlice is the systemd user slice that holds the agents' commands.
const limitSlice = "sleipnir-agents.slice"

// memLimit is the hard ceiling as found the first time a command starts.
type memLimit struct {
	once      sync.Once
	prefix    []string // the program and arguments that start a command inside the limits; nil: no hard limit
	ceiling   int64    // bytes every agent command together may hold
	perCmd    int64    // bytes one command may hold
	setUpLast error    // why there is no hard limit, when the system could not give one
}

// limitSetUp sets the slice's ceiling and returns the prefix that runs a command in a scope of the slice with perCmd as its own
// limit; an error says why there is no hard limit here. A variable so that a test never touches the person's systemd.
var limitSetUp = platformLimit

// MemoryPrefix is what goes before a command's program so that it runs inside the hard memory ceiling of the agents' commands, or nil
// where there is none (no limit chosen, an unknown machine size, a system that cannot hold one). It is found once per Budget.
func (b *Budget) MemoryPrefix() []string {
	if b == nil || !b.hard || b.host <= 0 {
		return nil
	}
	b.lim.once.Do(func() {
		ceiling := b.host - max(reserveOf(b.set, b.host), 1<<30)
		if ceiling < 1<<30 {
			return // a machine too small to give the agents a ceiling of their own: the guard decides
		}
		per := ceiling / 2
		prefix, err := limitSetUp(ceiling, per)
		if err != nil {
			b.lim.setUpLast = err
			return
		}
		b.lim.prefix, b.lim.ceiling, b.lim.perCmd = prefix, ceiling, per
	})
	return b.lim.prefix
}

// SetMemoryLimit gives b a hard ceiling the caller set up itself, prefix starting a command inside it (nil: none), in place of the
// system's: for tests and simulations, as Fixed is, so that they never touch the person's systemd.
func (b *Budget) SetMemoryLimit(prefix []string, ceiling, perCommand int64) {
	if b == nil {
		return
	}
	b.lim.once.Do(func() {})
	b.lim.prefix, b.lim.ceiling, b.lim.perCmd = prefix, ceiling, perCommand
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
	return fmt.Sprintf("[killed: if it ran out of memory, one command may hold %s and the agents' commands together %s on this machine; run less at once, or a build with fewer workers]", gib(per), gib(ceiling))
}

// gib is n bytes in GiB with one decimal.
func gib(n int64) string { return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GB" }
