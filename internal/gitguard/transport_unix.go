//go:build unix

package gitguard

import (
	"os/exec"
	"syscall"
)

// cancelTransportTree isolates the read-only lookup so cancellation stops
// its SSH and proxy processes without signalling the push that started it.
func cancelTransportTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
