//go:build linux

package machine

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"time"
)

// platformLimit gives the slice limitSlice of the person's systemd user manager the ceiling (memory and no swap) and returns the
// prefix that starts a command in a transient scope of it with perCmd as the scope's own limit. systemd-run runs the command itself
// (its process id stays the command's), so the process group, the signals and the memory guard work as without it. Without systemd-run
// or a user manager to talk to (a container, a system without a session), there is no hard limit.
func platformLimit(ceiling, perCmd int64) ([]string, error) {
	run, err := exec.LookPath("systemd-run")
	if err != nil {
		return nil, fmt.Errorf("no systemd-run: %w", err)
	}
	ctl, err := exec.LookPath("systemctl")
	if err != nil {
		return nil, fmt.Errorf("no systemctl: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	set := exec.CommandContext(ctx, ctl, "--user", "set-property", "--runtime", limitSlice,
		"MemoryMax="+strconv.FormatInt(ceiling, 10), "MemorySwapMax=0")
	if out, err := set.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("the systemd user manager did not take the ceiling: %v %s", err, out)
	}
	// OOMPolicy=continue: the kernel kills the process over the limit and the rest of the command goes on, as after any out-of-memory
	// kill; systemd's default would stop the whole scope, the shell that ran the command included.
	return []string{run, "--user", "--scope", "--quiet", "--collect", "--slice=" + limitSlice,
		"-p", "MemoryMax=" + strconv.FormatInt(perCmd, 10), "-p", "MemorySwapMax=0", "-p", "OOMPolicy=continue", "--"}, nil
}
