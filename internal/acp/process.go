package acp

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Process is an external ACP agent running as a subprocess: its standard input and output are the connection.
type Process struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *tail

	once sync.Once
	done chan struct{}
	err  error
}

// ProcessSpec says how to start an external agent.
type ProcessSpec struct {
	Command string
	Args    []string
	Dir     string
	// Env is the child's whole environment; nil inherits nothing but PATH, HOME and the locale, so the parent's
	// credentials do not leak into a program that was not given them.
	Env []string
}

// StartProcess starts an external agent. The context bounds the life of the process and of what it starts.
func StartProcess(ctx context.Context, spec ProcessSpec) (*Process, error) {
	if spec.Command == "" {
		return nil, errors.New("acp: no command for the external agent")
	}
	cmd := exec.CommandContext(ctx, spec.Command, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.WaitDelay = 5 * time.Second
	setProcessGroup(cmd)
	cmd.Cancel = func() error { killProcessGroup(cmd); return nil } // the end of ctx ends what the agent started too
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	p := &Process{cmd: cmd, stdin: stdin, stdout: stdout, stderr: &tail{max: 16 << 10}, done: make(chan struct{})}
	cmd.Stderr = p.stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

// Reader is the agent's output (the client reads it).
func (p *Process) Reader() io.Reader { return p.stdout }

// Writer is the agent's input (the client writes it).
func (p *Process) Writer() io.Writer { return p.stdin }

// Stderr is the last part of what the agent wrote to its standard error.
func (p *Process) Stderr() string { return p.stderr.String() }

// Done is closed when the process has exited.
func (p *Process) Done() <-chan struct{} { return p.done }

// Close ends the agent: its input is closed, and if it has not exited within grace it is killed. What it started and left
// running in its process group is killed either way.
func (p *Process) Close(grace time.Duration) error {
	p.once.Do(func() { _ = p.stdin.Close() })
	select {
	case <-p.done:
	case <-time.After(grace):
		killProcessGroup(p.cmd)
		<-p.done
	}
	killProcessGroup(p.cmd)
	return p.err
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	max int
	buf []byte
}

// Write implements io.Writer.
func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if len(t.buf) > t.max {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-t.max:]...)
	}
	return len(b), nil
}

// String returns what was kept, as valid UTF-8.
func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.ToValidUTF8(string(t.buf), "")
}
