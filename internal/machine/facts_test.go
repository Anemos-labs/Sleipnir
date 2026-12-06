package machine

import (
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The agents are told the machine and their share of it in plain words; the free disk is rounded to one significant figure so that
// the text, which is cached, does not change with every file written, and nothing in it varies between two looks at the same machine.
func TestTheMachineContextSaysTheMachineAndTheShare(t *testing.T) {
	stubLimit(t, []string{"wrap", "--"}, nil)
	f := Facts{OS: "linux", Arch: "amd64", OSName: "Ubuntu 24.04.1 LTS", CPU: "AMD Ryzen 9 5900X 12-Core Processor", Threads: 24,
		Memory: 64<<30 - 12345, GPUs: []string{"NVIDIA GeForce RTX 4090, 24 GiB"}, DiskFree: 237<<30 + 5}
	b := Fixed(Settings{}, t.TempDir(), 24, 64<<30, nil)
	got := b.Context(f)
	for _, want := range []string{
		"The machine: Ubuntu 24.04.1 LTS on amd64; CPU AMD Ryzen 9 5900X 12-Core Processor, 24 hardware threads; 64 GiB of memory; GPU NVIDIA GeForce RTX 4090, 24 GiB; about 200 GiB free on the disk of the project.",
		"share 18 of its 24 hardware threads: 4 builds or test runs at once, 4 workers each",
		"together they may hold 56 GiB of memory and one command 28 GiB",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "where the system can hold a ceiling") {
		t.Errorf("before the set-up the ceiling is said as planned:\n%s", got)
	}
	b.MemoryPrefix() // the set-up a session runs first: the ceiling is then the one the system holds
	if got = b.Context(f); !strings.Contains(got, "56 GiB of memory and one command 28 GiB, past which the system kills it") {
		t.Errorf("after the set-up:\n%s", got)
	}
	if again := b.Context(f); again != got {
		t.Error("the same machine gave two texts")
	}
	f.DiskFree = 241 << 30 // a few GiB written or freed: the same words
	if b.Context(f) != got {
		t.Error("a small change of the free disk changed the text")
	}
	f.GPUs, f.DiskFree, f.OSName, f.CPU = nil, 512<<20, "", ""
	got = Fixed(Settings{NoMemoryLimit: true}, t.TempDir(), 4, 8<<30, nil).Context(f)
	for _, want := range []string{"The machine: linux on amd64, 24 hardware threads", "no GPU found", "under 1 GiB free", "the largest command is stopped when less than"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if got := (*Budget)(nil).Context(f); !strings.Contains(got, "not limited") {
		t.Errorf("unlimited: %s", got)
	}
}

func TestAboutAndRounding(t *testing.T) {
	for n, want := range map[int64]string{1 << 30: "1 GiB", 7<<30 + 900<<20: "7 GiB", 58 << 30: "50 GiB", 1234 << 30: "1000 GiB"} {
		if got := about(n); got != want {
			t.Errorf("about(%d GiB) = %s, want %s", n>>30, got, want)
		}
	}
	if roundGiB(63<<30+900<<20) != 64<<30 || roundGiB(100<<20) != 1<<30 {
		t.Error("roundGiB")
	}
	if clean("  NVIDIA\x00 GeForce\n RTX  ") != "NVIDIA GeForce RTX" {
		t.Error("clean")
	}
}

// Detect gives this machine's facts without failing anywhere: the OS and architecture always, the rest as the system tells.
func TestDetectNamesThisMachine(t *testing.T) {
	f := Detect(t.TempDir())
	if f.OS == "" || f.Arch == "" || f.Threads < 1 {
		t.Errorf("facts %+v", f)
	}
}

// run stays within its limit when the program leaves a child holding its output open (nvidia-smi's helper, say): the pipes are closed
// a moment after the program exits, rather than when the child does; a program that prints and exits gives its output as before.
func TestRunIsBoundedByAChildThatHoldsItsOutput(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	if out, err := run(5*time.Second, "sh", "-c", "echo ok"); err != nil || string(out) != "ok\n" {
		t.Fatalf("a plain program: %q %v", out, err)
	}
	start := time.Now()
	_, _ = run(500*time.Millisecond, "sh", "-c", "sleep 30 & echo held")
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("run waited %v for a child that holds its output, want about its limit and a second", took)
	}
}

// Telling the agents about the machine sets nothing up: the text of a session's start (Context) asks the system nothing, so it leaves
// the shared slice alone, and the ceiling is set up by the first command (MemoryPrefix).
func TestTheMachineContextSetsUpNoCeiling(t *testing.T) {
	asked := stubLimit(t, []string{"wrap", "--"}, nil)
	b := Fixed(Settings{}, t.TempDir(), 8, 32<<30, nil)
	_ = b.Context(Facts{OS: "linux", Arch: "amd64", Threads: 8, Memory: 32 << 30, DiskFree: -1})
	if asked[0] != 0 {
		t.Fatal("the machine context set up the ceiling")
	}
	b.MemoryPrefix()
	if asked[0] == 0 {
		t.Error("the first command did not set up the ceiling")
	}
}
