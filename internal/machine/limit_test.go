package machine

import (
	"errors"
	"strings"
	"testing"
)

// stubLimit replaces the system's set-up for the test: it records the ceiling asked for (asked[0]) and returns prefix (or err) with
// the ceiling asked for as the one held, or asked[1] when the test sets it (a lower one another process set).
func stubLimit(t *testing.T, prefix []string, err error) *[2]int64 {
	t.Helper()
	asked := &[2]int64{}
	old := limitSetUp
	limitSetUp = func(want int64) ([]string, int64, error) {
		asked[0] = want
		if asked[1] > 0 {
			return prefix, asked[1], err
		}
		return prefix, want, err
	}
	oldCur := limitCurrent
	limitCurrent = func() (int64, bool) { return 0, false }
	t.Cleanup(func() { limitSetUp, limitCurrent = old, oldCur })
	return asked
}

// The hard ceiling of the agents' commands is the machine's memory less the reserve, one command at most half of it; it is set up
// once, and the result of a command the kernel killed under it names both numbers.
func TestTheHardMemoryCeilingIsTheMachineLessTheReserve(t *testing.T) {
	asked := stubLimit(t, []string{"wrap", "--"}, nil)
	b := Fixed(Settings{}, t.TempDir(), 24, 64<<30, nil) // reserve: 15% of 64 GiB, capped at 8 GiB
	if p := b.MemoryPrefix(); strings.Join(p, " ") != "wrap --" {
		t.Fatalf("prefix %q", p)
	}
	if asked[0] != 56<<30 {
		t.Errorf("ceiling %d GiB, want 56", asked[0]>>30)
	}
	asked[0] = 0
	b.MemoryPrefix()
	if asked[0] != 0 {
		t.Error("the ceiling was set up a second time")
	}
	if c, p, ok := b.MemoryLimits(); !ok || c != 56<<30 || p != 28<<30 {
		t.Errorf("limits %d %d %v", c, p, ok)
	}
	if n := b.MemoryKilledNote(); !strings.Contains(n, "28.0 GiB") || !strings.Contains(n, "56.0 GiB") {
		t.Errorf("note %q", n)
	}
}

// No ceiling when it is turned off, when every limit is, on a machine of unknown size, and where the system cannot hold one: the
// commands then run as they are and a killed one says nothing of a ceiling.
func TestNoHardMemoryCeilingWhereThereCanBeNone(t *testing.T) {
	asked := stubLimit(t, []string{"wrap", "--"}, nil)
	for name, b := range map[string]*Budget{
		"off":     Fixed(Settings{NoMemoryLimit: true}, t.TempDir(), 8, 16<<30, nil),
		"unknown": Fixed(Settings{}, t.TempDir(), 8, 0, nil),
		"nil":     Fixed(Settings{Unlimited: true}, t.TempDir(), 8, 16<<30, nil),
	} {
		if p := b.MemoryPrefix(); p != nil {
			t.Errorf("%s: prefix %q", name, p)
		}
	}
	if asked[0] != 0 {
		t.Error("the system was asked for a ceiling that is not wanted")
	}
	stubLimit(t, nil, errors.New("no user manager"))
	b := Fixed(Settings{}, t.TempDir(), 8, 16<<30, nil)
	if p := b.MemoryPrefix(); p != nil || b.MemoryKilledNote() != "" {
		t.Errorf("a system without a ceiling: prefix %q note %q", p, b.MemoryKilledNote())
	}
}

// The ceiling is sized on the whole machine, not on the cgroup the process that sets it runs in: every Sleipnir process gives the
// shared slice the same size, and one run under a small limit (a test, a container) does not shrink every other's.
func TestTheHardCeilingIsSizedOnTheMachine(t *testing.T) {
	asked := stubLimit(t, []string{"wrap", "--"}, nil)
	b := Fixed(Settings{}, t.TempDir(), 8, 6<<30, nil) // the process's own view: a 6 GiB cgroup
	b.host = 64 << 30                                  // the machine: 64 GiB
	b.MemoryPrefix()
	if asked[0] != 56<<30 {
		t.Errorf("ceiling %d GiB, want 56 (64 less an 8 GiB reserve), not one sized on the 6 GiB cgroup", asked[0]>>30)
	}
	if b.Reserve() != 1<<30 {
		t.Errorf("the guard's reserve is still the cgroup's (%d), want 1 GiB", b.Reserve())
	}
}

// A command whose environment lacks what the prefix needs to reach the system (a rollout's scrubbed environment has no
// XDG_RUNTIME_DIR) starts the prefix with it and has it taken away again inside, so it sees the environment it was given; a command
// that has it, or that inherits this process's environment, starts through the prefix as it is.
func TestTheCeilingReachesTheSystemFromAScrubbedEnvironment(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/7")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/7/bus")
	stubLimit(t, []string{"wrap", "--"}, nil)
	b := Fixed(Settings{}, t.TempDir(), 4, 16<<30, nil)
	path, args := b.MemoryCommand([]string{"PATH=/bin", "XDG_RUNTIME_DIR=/x"}, "/bin/bash", []string{"-c", "true"})
	got := path + " " + strings.Join(args, " ")
	envProg := b.lim.envProg
	if envProg == "" {
		t.Skip("no env program")
	}
	want := envProg + " DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/7/bus wrap -- " + envProg + " -u DBUS_SESSION_BUS_ADDRESS -- /bin/bash -c true"
	if got != want {
		t.Fatalf("scrubbed:\n got %s\nwant %s", got, want)
	}
	path, args = b.MemoryCommand([]string{"XDG_RUNTIME_DIR=/x", "DBUS_SESSION_BUS_ADDRESS=y"}, "/bin/bash", []string{"-c", "true"})
	if got := path + " " + strings.Join(args, " "); got != "wrap -- /bin/bash -c true" {
		t.Errorf("an environment that has them: %s", got)
	}
	path, args = b.MemoryCommand(nil, "/bin/bash", nil)
	if got := path + " " + strings.Join(args, " "); got != "wrap -- /bin/bash" {
		t.Errorf("the inherited environment: %s", got)
	}
	if path, args := Fixed(Settings{NoMemoryLimit: true}, t.TempDir(), 4, 16<<30, nil).MemoryCommand([]string{}, "/bin/bash", []string{"-c"}); path != "/bin/bash" || len(args) != 1 {
		t.Errorf("no ceiling: %s %q", path, args)
	}
}

// The slice is shared by every Sleipnir process of the user: where another holds a lower ceiling, this one keeps it and says it,
// one command at most half of it.
func TestALowerCeilingAnotherProcessSetIsKept(t *testing.T) {
	asked := stubLimit(t, []string{"wrap", "--"}, nil)
	asked[1] = 32 << 30
	b := Fixed(Settings{}, t.TempDir(), 8, 64<<30, nil)
	b.MemoryPrefix()
	if c, p, ok := b.MemoryLimits(); !ok || c != 32<<30 || p != 16<<30 {
		t.Errorf("limits %d %d %v, want the 32 GiB another process set and 16 per command", c>>30, p>>30, ok)
	}
	if n := b.MemoryKilledNote(); !strings.Contains(n, "16.0 GiB") || !strings.Contains(n, "32.0 GiB") {
		t.Errorf("note %q", n)
	}
	// another process lowers the shared ceiling later: the note of a command killed now says the one in force
	limitCurrent = func() (int64, bool) { return 12 << 30, true }
	if n := b.MemoryKilledNote(); !strings.Contains(n, "12.0 GiB on this machine") || !strings.Contains(n, "one command may hold 12.0 GiB") {
		t.Errorf("after another process lowered the ceiling: %q", n)
	}
}

// The note of a killed command asks the system for the shared slice's ceiling only when the system holds it: a ceiling the caller
// gave (SetMemoryLimit) never reaches the person's systemd.
func TestTheKilledNoteAsksTheSystemOnlyForItsOwnCeiling(t *testing.T) {
	stubLimit(t, []string{"wrap", "--"}, nil)
	var asked int
	limitCurrent = func() (int64, bool) { asked++; return 0, false }

	given := Fixed(Settings{}, t.TempDir(), 8, 64<<30, nil)
	given.SetMemoryLimit([]string{"wrap", "--"}, 8<<30, 4<<30)
	if given.MemoryKilledNote() == "" {
		t.Fatal("no note under a given ceiling")
	}
	if asked != 0 {
		t.Errorf("a caller's ceiling asked the system %d times, want 0", asked)
	}

	system := Fixed(Settings{}, t.TempDir(), 8, 64<<30, nil)
	system.MemoryPrefix()
	system.MemoryKilledNote()
	if asked != 1 {
		t.Errorf("the system's ceiling asked the system %d times, want 1", asked)
	}
}
