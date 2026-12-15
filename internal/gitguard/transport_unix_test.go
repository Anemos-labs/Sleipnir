//go:build unix

package gitguard

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCancelBlockedTransport(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Git's transport")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ssh := filepath.Join(dir, "ssh")
	pidFile := filepath.Join(dir, "pid")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\necho $$ > \"$PID_FILE\"\nexec sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", quote(ssh))
	t.Setenv("GIT_SSH_VARIANT", "ssh")
	t.Setenv("PID_FILE", pidFile)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan []string, 1)
	go func() { done <- pushHeads(ctx, "git@host.example:someone/r.git") }()
	var pid int
	for deadline := time.Now().Add(5 * time.Second); pid <= 0; {
		if time.Now().After(deadline) {
			t.Fatal("transport did not start")
		}
		time.Sleep(10 * time.Millisecond)
		b, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	cancel()
	if tips := <-done; len(tips) != 0 {
		t.Errorf("cancelled lookup returned %v", tips)
	}
	for deadline := time.Now().Add(2 * time.Second); syscall.Kill(pid, 0) == nil; {
		state, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
		if strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
			return // dead but not yet reaped
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("transport survived cancellation")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
