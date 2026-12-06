//go:build unix

package shell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/machine"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

func TestHeavyCommandsTakeTurnsForTheMachinesSlots(t *testing.T) {
	b := machine.Fixed(machine.Settings{CPUs: 2, HeavySlots: 1}, t.TempDir(), 4, 0, nil)
	h := newHarness(t, Options{Machine: b})
	// the build says when it runs and holds its slot until the test opens the gate, so the order does not hang on timing
	running, gate := filepath.Join(h.root, "running"), filepath.Join(h.root, "gate")
	script := "#!/bin/sh\ntouch '" + running + "'\nwhile [ ! -e '" + gate + "' ]; do sleep 0.02; done\necho built\n"
	if err := os.WriteFile(filepath.Join(h.root, "build.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	openGate := func() { _ = os.WriteFile(gate, nil, 0o644) }
	defer openGate() // a failing test still lets the builds end
	first := make(chan *tools.Result, 1)
	go func() {
		res, _ := h.tryCall(context.Background(), h.env("a"), "bash", map[string]any{"command": "./build.sh"})
		first <- res
	}()
	waitFor(t, "the first build to run", time.Minute, func() bool { _, err := os.Stat(running); return err == nil })

	// a light command does not wait for the build
	if txt := mustText(t, h.bash(h.env("c"), "echo light")); strings.Contains(txt, "waited") {
		t.Errorf("a light command waited for the slot: %q", txt)
	}

	var live outLog
	env := h.env("b")
	env.Out = live.fn
	second := make(chan *tools.Result, 1)
	go func() {
		res, _ := h.tryCall(context.Background(), env, "bash", map[string]any{"command": "./build.sh"})
		second <- res
	}()
	waitFor(t, "the second build to show its wait live", time.Minute, func() bool {
		_, stderr, _ := live.get()
		return strings.Contains(stderr, "[sleipnir: waiting for a free slot")
	})
	openGate()
	if txt := mustText(t, <-second); !strings.Contains(txt, "built") || !strings.Contains(txt, "[waited ") || !strings.Contains(txt, "waiting for a free slot") {
		t.Errorf("the second build did not wait its turn:\n%s", txt)
	}
	if txt := mustText(t, <-first); strings.Contains(txt, "waited") {
		t.Errorf("the first build waited:\n%s", txt)
	}
}

func TestAWaitingCommandDoesNotHoldShutdown(t *testing.T) {
	b := machine.Fixed(machine.Settings{CPUs: 1, HeavySlots: 1}, t.TempDir(), 1, 0, nil)
	h := newHarness(t, Options{Machine: b})
	hold, err := b.Admit(context.Background(), true, nil) // another process's build
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Release()
	done := make(chan string, 1)
	go func() {
		res, _ := h.tryCall(context.Background(), h.env("a"), "bash", map[string]any{"command": "go build ./..."})
		done <- res.Text
	}()
	time.Sleep(100 * time.Millisecond)
	shut := make(chan struct{})
	go func() { h.m.Shutdown(); close(shut) }()
	select {
	case <-shut:
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown waited for a command that was waiting for a slot")
	}
	if txt := <-done; !strings.Contains(txt, "shutting down") {
		t.Errorf("result %q", txt)
	}
}

func TestCommandsAreToldHowManyWorkersTheyMayStart(t *testing.T) {
	b := machine.Fixed(machine.Settings{CPUs: 6, HeavySlots: 3}, "", 8, 0, nil)
	h := newHarness(t, Options{Machine: b})
	txt := mustText(t, h.bash(h.env("a"), "echo jobs=$SLEIPNIR_JOBS go=$GOMAXPROCS cargo=$CARGO_BUILD_JOBS flags=$GOFLAGS"))
	if !strings.Contains(txt, "jobs=2 go=2 cargo=2 flags=-p=2") {
		t.Errorf("worker counts: %q", txt)
	}
	plain := newHarness(t)
	if txt := mustText(t, plain.bash(plain.env("a"), "echo jobs=$SLEIPNIR_JOBS")); !strings.Contains(txt, "jobs=\n") && !strings.HasPrefix(txt, "jobs=\n") {
		t.Errorf("a Manager without a budget set worker counts: %q", txt)
	}
}

func TestTheMemoryGuardStopsTheCommandUsingTheMost(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("memory is read from /proc")
	}
	b := machine.Fixed(machine.Settings{MemoryReserveMB: 1024}, "", 4, 16<<30, func() (int64, bool) { return 100 << 20, true })
	b.SetMemoryLimit(nil, 0, 0) // the guard alone: no hard ceiling from the system
	h := newHarness(t, Options{Machine: b, MemoryCheck: 50 * time.Millisecond})
	small := make(chan string, 1)
	go func() {
		res, _ := h.tryCall(context.Background(), h.env("b"), "bash", map[string]any{"command": "sleep 2; echo small done"})
		small <- res.Text
	}()
	start := time.Now()
	txt := mustText(t, h.bash(h.env("a"), `x=$(head -c 150000000 /dev/zero | tr '\0' a); sleep 30; echo ${#x}`, map[string]any{"timeout": 60}))
	if !strings.Contains(txt, "[stopped by Sleipnir: the machine was running out of memory") {
		t.Fatalf("the hungry command was not stopped:\n%s", txt)
	}
	if time.Since(start) > 25*time.Second {
		t.Errorf("stopped only after %v", time.Since(start))
	}
	if got := <-small; !strings.Contains(got, "small done") {
		t.Errorf("the small command was stopped too:\n%s", got)
	}
}

// Under a hard memory ceiling every command, foreground or background, starts through the ceiling's prefix, and a command the kernel
// killed (SIGKILL from nobody of the harness's) says in its result what the ceiling is.
func TestCommandsRunUnderTheHardMemoryCeiling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script prefix")
	}
	dir := t.TempDir()
	log, wrap := filepath.Join(dir, "ran"), filepath.Join(dir, "wrap")
	if err := os.WriteFile(wrap, []byte("#!/bin/sh\necho x >> '"+log+"'\nshift\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	b := machine.Fixed(machine.Settings{}, "", 4, 16<<30, nil)
	b.SetMemoryLimit([]string{wrap, "--"}, 12<<30, 6<<30)
	h := newHarness(t, Options{Machine: b})
	res, _ := h.tryCall(context.Background(), h.env("a"), "bash", map[string]any{"command": "echo hello"})
	if !strings.Contains(res.Text, "hello") {
		t.Fatalf("the command did not run through the prefix: %q", res.Text)
	}
	res, _ = h.tryCall(context.Background(), h.env("a"), "bash", map[string]any{"command": "kill -9 $$"})
	if !strings.Contains(res.Text, "6.0 GiB") || !strings.Contains(res.Text, "12.0 GiB") {
		t.Errorf("a command killed under the ceiling does not say what it is: %q", res.Text)
	}
	if b, _ := os.ReadFile(log); strings.Count(string(b), "x") != 2 {
		t.Errorf("the prefix ran %d times for 2 commands", strings.Count(string(b), "x"))
	}
	// a background job the kernel killed says the same when it is read
	id := h.startJob(h.env("a"), "sleep 0.2; kill -9 $$")
	var out string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if out = h.output(h.env("a"), id).Text; !strings.Contains(out, "running") {
			break
		}
	}
	if !strings.Contains(out, "6.0 GiB") || !strings.Contains(out, "12.0 GiB") {
		t.Errorf("a background job killed under the ceiling does not say what it is: %q", out)
	}
}

// A command whose environment was prepared without what the ceiling's prefix needs to reach the system (a rollout's: no
// XDG_RUNTIME_DIR) still runs inside the ceiling, and sees the environment it was given, not the variable the prefix was handed.
func TestAScrubbedCommandStillRunsUnderTheCeiling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script prefix")
	}
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/7")
	dir := t.TempDir()
	wrap := filepath.Join(dir, "wrap")
	if err := os.WriteFile(wrap, []byte("#!/bin/sh\n[ -n \"$XDG_RUNTIME_DIR\" ] || { echo 'Failed to connect to bus'; exit 1; }\nshift\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	b := machine.Fixed(machine.Settings{}, "", 4, 16<<30, nil)
	b.SetMemoryLimit([]string{wrap, "--"}, 12<<30, 6<<30)
	h := newHarness(t, Options{Machine: b, BaseEnv: []string{"PATH=" + os.Getenv("PATH"), "PREPARED=1"}})
	res, _ := h.tryCall(context.Background(), h.env("a"), "bash", map[string]any{"command": "echo \"run:${XDG_RUNTIME_DIR:-none}:$PREPARED\""})
	if !strings.Contains(res.Text, "run:none:1") {
		t.Fatalf("the scrubbed command: %q", res.Text)
	}
}

// The hard ceiling as the system holds it (Linux with a systemd user manager; run with SLEIPNIR_TEST_SYSTEMD=1, which changes the
// person's sleipnir-agents.slice for the test and lifts it after): on a 4 GiB machine one command may hold 1.5 GiB, and one that takes
// 2 GiB is killed by the kernel, with the note, while the machine keeps its memory.
func TestTheSystemHoldsTheHardMemoryCeiling(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("SLEIPNIR_TEST_SYSTEMD") != "1" {
		t.Skip("set SLEIPNIR_TEST_SYSTEMD=1 on a Linux desktop to try the systemd user slice")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3 to take memory with")
	}
	// the slice is shared with any running Sleipnir session: its limits are put back as they were, not lifted
	was, err := exec.Command("systemctl", "--user", "show", "--property=MemoryMax", "--property=MemorySwapMax", "sleipnir-agents.slice").Output()
	if err != nil {
		t.Skipf("no systemd user manager: %v", err)
	}
	t.Cleanup(func() {
		args := []string{"--user", "set-property", "--runtime", "sleipnir-agents.slice"}
		for _, l := range strings.Fields(string(was)) {
			if k, v, ok := strings.Cut(l, "="); ok && (k == "MemoryMax" || k == "MemorySwapMax") && v != "" {
				args = append(args, k+"="+v)
			}
		}
		if out, err := exec.Command("systemctl", args...).CombinedOutput(); err != nil {
			t.Errorf("the slice's limits were not put back (%s): %v %s", was, err, out)
		}
	})
	b := machine.Fixed(machine.Settings{MemoryReserveMB: 1024}, "", 4, 4<<30, nil)
	if b.MemoryPrefix() == nil {
		t.Fatal("no hard ceiling: is a systemd user manager running?")
	}
	// 1.5 GiB per command, or half of a lower ceiling a running session holds on the shared slice
	_, per, _ := b.MemoryLimits()
	h := newHarness(t, Options{Machine: b})
	res, _ := h.tryCall(context.Background(), h.env("a"), "bash", map[string]any{"command": "python3 -c 'b = bytearray(2 << 30); print(len(b))'"})
	if want := strconv.FormatFloat(float64(per)/(1<<30), 'f', 1, 64) + " GiB"; strings.Contains(res.Text, "2147483648") || !strings.Contains(res.Text, want) {
		t.Fatalf("a command over its limit (%s): %q", want, res.Text)
	}
	res, _ = h.tryCall(context.Background(), h.env("a"), "bash", map[string]any{"command": "cat /proc/self/cgroup"})
	if !strings.Contains(res.Text, "sleipnir-agents.slice") {
		t.Errorf("the command did not run in the slice: %q", res.Text)
	}
}
