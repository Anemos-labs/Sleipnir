//go:build unix

package acp

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// startWithChild starts an agent that starts a long sleep in its process group and waits for its input to close; it returns
// the agent and the sleep's pid.
func startWithChild(t *testing.T, ctx context.Context) (*Process, int) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "pid")
	p, err := StartProcess(ctx, ProcessSpec{Command: "/bin/sh",
		Args: []string{"-c", `sleep 60 </dev/null >/dev/null 2>&1 & echo $! >"$1"; read x`, "sh", pidFile}})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		b, _ := os.ReadFile(pidFile)
		if pid, _ := strconv.Atoi(strings.TrimSpace(string(b))); pid > 0 {
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
			return p, pid
		}
	}
	t.Fatal("the agent did not start its child")
	return nil, 0
}

// gone waits for the process pid to end and fails the test when it does not.
func gone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if syscall.Kill(pid, 0) != nil {
			return
		}
	}
	t.Fatalf("the agent's child %d still runs", pid)
}

// An agent that exits when its input closes may leave what it started running (an npx wrapper's node, a language server):
// Close ends the agent's whole process group, and so does the end of the context it was started with.
func TestEndingTheAgentEndsWhatItStarted(t *testing.T) {
	p, pid := startWithChild(t, context.Background())
	_ = p.Close(5 * time.Second)
	gone(t, pid)

	ctx, cancel := context.WithCancel(context.Background())
	p, pid = startWithChild(t, ctx)
	cancel()
	<-p.Done()
	gone(t, pid)
}

// A file the agent reads is read only as far as the lines it asks for: a file too large for one answer is refused whole and
// served in parts, and a FIFO is refused at once instead of holding the request.
func TestReadTextFileIsBounded(t *testing.T) {
	root := t.TempDir()
	big := filepath.Join(root, "big.log")
	line := strings.Repeat("x", 99) + "\n"
	if err := os.WriteFile(big, []byte(strings.Repeat(line, MaxReadBytes/100+1000)), 0o600); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(root, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	cr, cw, ar, aw, closeAll := Pipe()
	defer closeAll()
	cl := NewClient(cr, cw, ClientHooks{FsRoot: root})
	agentSide := NewConn(ar, aw, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() { _ = cl.Serve(ctx) }()
	go func() { _ = agentSide.Serve(ctx) }()
	var rd ReadTextFileResponse
	if err := agentSide.Call(ctx, MethodReadTextFile, ReadTextFileRequest{Path: big}, &rd); err == nil || !strings.Contains(err.Error(), "in parts") {
		t.Fatalf("a whole read of a large file: %v (%d bytes)", err, len(rd.Content))
	}
	if err := agentSide.Call(ctx, MethodReadTextFile, ReadTextFileRequest{Path: big, Line: 50000, Limit: 2}, &rd); err != nil || rd.Content != line+line {
		t.Fatalf("a part of a large file: %v %q", err, rd.Content)
	}
	if err := agentSide.Call(ctx, MethodReadTextFile, ReadTextFileRequest{Path: fifo}, &rd); err == nil {
		t.Fatal("a FIFO was read")
	}
}
