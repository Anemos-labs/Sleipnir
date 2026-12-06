//go:build linux

package machine

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// platformLimit gives the slice limitSlice of the person's systemd user manager a ceiling of at most want (memory, no swap) and
// returns the prefix that starts a command in a transient scope of it, with half of the ceiling as the scope's own limit, and the
// ceiling the slice holds. The slice is shared by every Sleipnir process of the user: one that already holds a lower ceiling (another
// process with a larger reserve) keeps it, and this process uses it, so every process says and is held to the same number. The
// lowest ceiling set stays until the user manager ends (a log-out) or `systemctl --user set-property --runtime sleipnir-agents.slice
// MemoryMax=infinity`. systemd-run runs the command itself (its process id stays the command's), so the process group, the signals
// and the memory guard work as without it. Without systemd-run or a user manager to talk to (a container, a system without a session),
// or where a scope cannot be started, there is no hard limit.
func platformLimit(want int64) ([]string, int64, error) {
	run, err := exec.LookPath("systemd-run")
	if err != nil {
		return nil, 0, fmt.Errorf("no systemd-run: %w", err)
	}
	ctl, err := exec.LookPath("systemctl")
	if err != nil {
		return nil, 0, fmt.Errorf("no systemctl: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	held, err := setSliceCeiling(want, func(args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, ctl, append([]string{"--user"}, args...)...).CombinedOutput()
	})
	if err != nil {
		return nil, 0, err
	}
	prefix, err := scopePrefix(run, held/2, func(args []string) error { return exec.CommandContext(ctx, args[0], append(args[1:], "true")...).Run() })
	if err != nil {
		return nil, 0, err
	}
	return prefix, held, nil
}

// setSliceCeiling gives limitSlice a ceiling of at most want through ctl (systemctl --user with the arguments given) and returns the
// ceiling it holds: a lower finite one the slice already has (another Sleipnir process's) is kept.
func setSliceCeiling(want int64, ctl func(args ...string) ([]byte, error)) (int64, error) {
	held := want
	if out, err := ctl("show", "--property=MemoryMax", "--value", limitSlice); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); err == nil && n > 0 && n < held {
			held = n
		}
	}
	if out, err := ctl("set-property", "--runtime", limitSlice, "MemoryMax="+strconv.FormatInt(held, 10), "MemorySwapMax=0"); err != nil {
		return 0, fmt.Errorf("the systemd user manager did not take the ceiling: %v %s", err, out)
	}
	return held, nil
}

// scopePrefix is the prefix that starts a command in a scope of limitSlice with perCmd as its limit, the first of its forms that try
// (which runs `true` after the prefix) starts. OOMPolicy=continue lets the kernel kill the process over the limit while the rest of
// the command goes on, as after any out-of-memory kill; systemd before 253 does not take it for a scope, and there the scope is started
// without it: systemd then stops the whole command when one of its processes goes over.
func scopePrefix(run string, perCmd int64, try func(args []string) error) ([]string, error) {
	base := []string{run, "--user", "--scope", "--quiet", "--collect", "--slice=" + limitSlice,
		"-p", "MemoryMax=" + strconv.FormatInt(perCmd, 10), "-p", "MemorySwapMax=0"}
	var last error
	for _, extra := range [][]string{{"-p", "OOMPolicy=continue"}, nil} {
		p := append(append(append([]string(nil), base...), extra...), "--")
		if last = try(p); last == nil {
			return p, nil
		}
	}
	return nil, fmt.Errorf("systemd-run could not start a scope: %w", last)
}
