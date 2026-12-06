//go:build linux

package machine

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The hard ceiling as the system holds it (Linux with a systemd user manager; run with SLEIPNIR_TEST_SYSTEMD=1). The test uses a
// slice of its own, never the one the person's sessions share, and removes it after: on a 4 GiB machine one command may hold 1.5 GiB,
// and one that takes 2 GiB is killed by the kernel inside the test's slice while the machine keeps its memory.
func TestTheSystemHoldsTheHardMemoryCeiling(t *testing.T) {
	if os.Getenv("SLEIPNIR_TEST_SYSTEMD") != "1" {
		t.Skip("set SLEIPNIR_TEST_SYSTEMD=1 on a Linux desktop to try a systemd user slice")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3 to take memory with")
	}
	old := limitSlice
	limitSlice = fmt.Sprintf("sleipnir-test-%d.slice", os.Getpid())
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "--user", "stop", limitSlice).Run()
		_ = exec.Command("systemctl", "--user", "revert", limitSlice).Run() // the runtime properties the test set
		limitSlice = old
	})
	b := Fixed(Settings{MemoryReserveMB: 1024}, t.TempDir(), 4, 4<<30, nil)
	if b.MemoryPrefix() == nil {
		t.Fatalf("no hard ceiling: is a systemd user manager running? %v", b.lim.setUpLast)
	}
	if c, per, _ := b.MemoryLimits(); c != 3<<30 || per != 3<<29 {
		t.Fatalf("limits %d %d, want 3 GiB and 1.5 GiB", c, per)
	}
	run := func(args ...string) (string, error) {
		path, argv := b.MemoryCommand([]string{"PATH=" + os.Getenv("PATH")}, args[0], args[1:])
		cmd := exec.Command(path, argv...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run("python3", "-c", "b = bytearray(2 << 30); print(len(b))")
	var ee *exec.ExitError
	if strings.Contains(out, "2147483648") || !errors.As(err, &ee) {
		t.Fatalf("a command over its limit ran: %q %v", out, err)
	}
	if out, _ = run("cat", "/proc/self/cgroup"); !strings.Contains(out, limitSlice) {
		t.Errorf("the command did not run in the test's slice: %q", out)
	}
}
