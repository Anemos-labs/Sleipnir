//go:build !unix

package gitguard

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"time"
)

// cancelTransportTree stops the Windows transport tree before falling back
// to the command's own cancellation if taskkill is unavailable.
func cancelTransportTree(cmd *exec.Cmd) {
	if runtime.GOOS == "windows" {
		cmd.Cancel = func() error {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_ = exec.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
			return cmd.Process.Kill()
		}
	}
}
