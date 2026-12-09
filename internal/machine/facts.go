package machine

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Facts are what an agent is told about the machine its commands run on: enough to choose a build, a test run or a model that fits
// (how many cores, how much memory and disk, which GPU), never a value that names the person or the session.
type Facts struct {
	OS       string   // runtime.GOOS
	Arch     string   // runtime.GOARCH
	OSName   string   // the release ("Ubuntu 24.04.1 LTS", "macOS 15.2"); "" when unknown
	CPU      string   // the processor's model name; "" when unknown
	Threads  int      // the hardware threads of the machine
	Memory   int64    // bytes of memory of the machine; 0 when unknown
	GPUs     []string // each GPU with its memory when known ("NVIDIA GeForce RTX 4090, 24 GiB")
	DiskFree int64    // bytes free on the file system of the directory asked about; -1 when unknown
}

var (
	factsOnce sync.Once
	facts     Facts
)

// Detect finds the facts of this machine, with the free space of the file system that holds dir. Everything but the free space is
// looked up once per process (a GPU query runs a program, nvidia-smi, for at most a few seconds).
func Detect(dir string) Facts {
	factsOnce.Do(func() {
		facts = Facts{OS: runtime.GOOS, Arch: runtime.GOARCH, Threads: runtime.NumCPU(), DiskFree: -1}
		facts.OSName, facts.CPU, facts.Memory = platformFacts()
		facts.GPUs = gpus()
	})
	f := facts
	f.GPUs = append([]string(nil), facts.GPUs...)
	if n, ok := diskFree(dir); ok {
		f.DiskFree = n
	}
	return f
}

// Context is the text that tells every agent of a session about the machine and the share of it their commands have, in a few
// lines. It asks the system nothing: the memory ceiling it names is the one set up (MemoryPrefix, which the first command runs), or,
// before any set-up, the planned one, said as such. Its numbers that change while the machine runs (the free disk) are rounded to one significant figure, so that the text,
// which is part of the cached prompt, stays the same from one session to the next unless something really changed. b may be nil
// (resources.unlimited).
func (b *Budget) Context(f Facts) string {
	var sb strings.Builder
	osName := f.OS
	if f.OSName != "" {
		osName = f.OSName
	}
	fmt.Fprintf(&sb, "The machine: %s on %s", osName, f.Arch)
	if f.CPU != "" {
		fmt.Fprintf(&sb, "; CPU %s", f.CPU)
	}
	if f.Threads > 0 {
		fmt.Fprintf(&sb, ", %d hardware threads", f.Threads)
	}
	if f.Memory > 0 {
		fmt.Fprintf(&sb, "; %s of memory", Bytes(roundGiB(f.Memory)))
	}
	if len(f.GPUs) > 0 {
		fmt.Fprintf(&sb, "; GPU %s", strings.Join(f.GPUs, "; "))
	} else {
		sb.WriteString("; no GPU found")
	}
	switch {
	case f.DiskFree >= 1<<30:
		fmt.Fprintf(&sb, "; about %s free on the disk of the project", about(f.DiskFree))
	case f.DiskFree >= 0:
		sb.WriteString("; under 1 GiB free on the disk of the project")
	}
	sb.WriteString(".\n")
	if b == nil {
		sb.WriteString("The agents' commands are not limited (resources.unlimited).")
		return sb.String()
	}
	fmt.Fprintf(&sb, "The agents' commands share %d of its %d hardware threads: %d builds or test runs at once, %d workers each ($SLEIPNIR_JOBS)", b.cpus, b.total, b.slots, b.jobs)
	if ceiling, per, ok := b.MemoryLimits(); ok {
		fmt.Fprintf(&sb, "; together they may hold %s of memory and one command %s, past which the system kills it", Bytes(roundGiB(ceiling)), Bytes(roundGiB(per)))
	} else if ceiling, per := b.plannedCeiling(); b.hard && b.host > 0 && !b.lim.tried.Load() && ceiling >= 1<<30 {
		fmt.Fprintf(&sb, "; where the system can hold a ceiling (Linux with a systemd user manager), together they may hold %s of memory and one command %s", Bytes(roundGiB(ceiling)), Bytes(roundGiB(per)))
	} else if b.reserve > 0 {
		fmt.Fprintf(&sb, "; the largest command is stopped when less than %s of memory is free", Bytes(b.reserve/2))
	}
	sb.WriteString(". A job that needs more (a large model, a big build) should say so rather than start.")
	return sb.String()
}

// roundGiB rounds n bytes to whole GiB (at least 1), so that a size the system reports a few bytes differently each time reads the same.
func roundGiB(n int64) int64 {
	g := (n + 1<<29) >> 30
	return max(g, 1) << 30
}

// about is n bytes (at least 1 GiB) in GiB rounded down to one significant figure: "200 GiB" for 237, "7 GiB" for 7.9.
func about(n int64) string {
	g := n >> 30
	step := int64(1)
	for step*10 <= g {
		step *= 10
	}
	return strconv.FormatInt(g/step*step, 10) + " GiB"
}

// gpus lists the machine's GPUs: NVIDIA's from nvidia-smi with their memory, then what the platform lists beside them
// (platformGPUs), so that a machine with an NVIDIA card and another vendor's lists both.
func gpus() []string {
	var l []string
	if out, err := run(3*time.Second, "nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits"); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(out))
		for sc.Scan() {
			name, mib, _ := strings.Cut(sc.Text(), ",")
			name = clean(name)
			if name == "" {
				continue
			}
			if n, err := strconv.ParseInt(strings.TrimSpace(mib), 10, 64); err == nil && n > 0 {
				name += ", " + Bytes(roundGiB(n<<20))
			}
			l = append(l, name)
		}
	}
	return append(l, platformGPUs(len(l) > 0)...)
}

// run runs a program for at most d and returns what it printed.
func run(d time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second // a child the program left holding its output open does not hold the caller past the limit
	return cmd.Output()
}

// clean makes a name read from the system one line of at most 80 printable characters.
func clean(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)), " ")
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}
