//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A hang-up (the terminal window closed, the connection lost) ends the chat as SIGTERM does: the command the turn was running is
// stopped with it rather than left running with no session, and the session records its end.
func TestE2EChatHangUpEndsTheSessionAndItsCommands(t *testing.T) {
	m := startModel(t)
	m.on("@hang", runs("echo $$ > shell.pid; exec sleep 300"))
	w := newWorld(t, m.url())
	u := startUI(t, w, "--mode", "bypass")
	u.send("@hang")
	pidFile := filepath.Join(w.project, "shell.pid")
	deadline := time.Now().Add(e2eGuard)
	var pid int
	for pid == 0 {
		if b, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		if time.Now().After(deadline) {
			t.Fatalf("the command did not start:\n%s", u.visible())
		}
		time.Sleep(10 * time.Millisecond)
	}
	u.signal(syscall.SIGHUP)
	u.exited(0)
	u.endReason("interrupted")
	if err := syscall.Kill(pid, 0); err == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Error("the turn's command was left running after the hang-up")
	}
}
