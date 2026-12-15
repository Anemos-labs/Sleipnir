// Package gitguard holds a session's git mode below the permission check: the files a session's git and gh use (a hooks directory,
// a gh that only reads, a credential helper that only answers), the helper command those files run, and the socket on which the
// helper asks the session whether a push may go out.
package gitguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/perm"
)

// Command is the first argument that makes the program run as the helper (Main). It is no command a person types.
const Command = "__git-guard"

// Push is a push that git is about to make.
type Push struct {
	Dir    string // the directory git runs its hook in: the top of the work tree
	Remote string // the remote's name, or its address when it has none
	URL    string // the address git connects to
	Refs   []Ref
	// Heads asks the hook for current destination tips once, only when local
	// tracking information would cause a refusal. The session never runs SSH.
	Heads func() []string `json:"-"`
}

// Ref is one ref of a push, as git's pre-push hook is told it. An all-zero LocalOID deletes the remote ref.
type Ref struct{ Local, LocalOID, Remote, RemoteOID string }

// Server answers the helper for one session.
type Server struct {
	l    net.Listener
	dir  string
	stop context.CancelFunc
	wg   sync.WaitGroup
}

// Listen starts a server; check returns why a push is refused, or "". Close ends it.
func Listen(check func(context.Context, Push) string) (*Server, error) {
	// A socket's path is short on every system, and a session's own directory may not be.
	dir, err := os.MkdirTemp("", "slgit")
	if err == nil && len(dir) > 80 {
		os.Remove(dir)
		dir, err = os.MkdirTemp("/tmp", "slgit")
	}
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{l: l, dir: dir, stop: cancel}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer c.Close()
				// a connection that says nothing ends with the session
				end := context.AfterFunc(ctx, func() { c.Close() })
				defer end()
				var p Push
				dec, enc := json.NewDecoder(c), json.NewEncoder(c)
				if dec.Decode(&p) != nil {
					return
				}
				p.Heads = func() []string {
					if c.SetReadDeadline(time.Now().Add(15*time.Second)) != nil {
						return nil
					}
					var tips []string
					// An older helper must interpret the intermediate reply as refusal.
					if enc.Encode(answer{ReadHeads: true, Why: "cannot verify remote history"}) != nil || dec.Decode(&tips) != nil {
						return nil
					}
					return tips
				}
				_ = enc.Encode(answer{Why: check(ctx, p)})
			}()
		}
	}()
	return s, nil
}

// answer is the server's reply: why the push is refused, or "".
type answer struct {
	Why       string
	ReadHeads bool
}

// Socket is the path the helper connects to.
func (s *Server) Socket() string { return s.l.Addr().String() }

// Close ends the server and waits for the checks that run.
func (s *Server) Close() {
	s.stop()
	s.l.Close()
	s.wg.Wait()
	os.RemoveAll(s.dir)
}

// Main is the helper command: "push SOCKET REMOTE URL" with the refs on standard input, as a pre-push hook gets them, or
// "gh MODE PROGRAM CONFIG ARGS...", a gh that runs only what the git mode allows. It returns the exit status.
func Main(args []string) int {
	switch {
	case len(args) == 4 && args[0] == "push":
		if err := askPush(args[1], args[2], args[3]); err != nil {
			fmt.Fprintln(os.Stderr, "sleipnir: push refused:", err)
			return 1
		}
		return 0
	case len(args) >= 4 && args[0] == "gh":
		return runGH(args[1], args[2], args[3], args[4:])
	}
	fmt.Fprintln(os.Stderr, "sleipnir: bad git guard call")
	return 1
}

// askPush asks the session on socket about the push of a pre-push hook; any failure to get an answer is a refusal.
func askPush(socket, remote, url string) error {
	in, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	p := Push{Remote: remote, URL: url}
	if p.Dir, err = os.Getwd(); err != nil {
		return err
	}
	for _, ln := range strings.Split(strings.TrimSpace(string(in)), "\n") {
		if f := strings.Fields(ln); len(f) == 4 {
			p.Refs = append(p.Refs, Ref{f[0], f[1], f[2], f[3]})
		}
	}
	c, err := net.Dial("unix", socket)
	if err != nil {
		return errors.New("the session that checks pushes does not answer")
	}
	defer c.Close()
	var a answer
	dec, enc := json.NewDecoder(c), json.NewEncoder(c)
	if err := enc.Encode(p); err != nil {
		return err
	}
	if err := dec.Decode(&a); err != nil {
		return errors.New("the session that checks pushes ended")
	}
	if a.ReadHeads {
		a = answer{}
		if enc.Encode(pushHeads(context.Background(), url)) != nil || dec.Decode(&a) != nil || a.ReadHeads {
			return errors.New("the session could not verify remote history")
		}
	}
	if a.Why != "" {
		return errors.New(a.Why)
	}
	return nil
}

// pushHeads runs only in the pre-push helper, with the pushing command's
// transport and permissions, never in the session process. Use Git's actual
// push URL, not a remote name that might read a different fetch repository.
func pushHeads(ctx context.Context, url string) []string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--heads", "--", url)
	cancelTransportTree(cmd)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=")
	cmd.WaitDelay = time.Second
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil
	}
	const limit = 4 << 20
	stop := context.AfterFunc(ctx, func() { pipe.Close() })
	defer stop()
	b, err := io.ReadAll(io.LimitReader(pipe, limit+1))
	pipe.Close()
	if cmd.Wait() != nil || err != nil || len(b) > limit {
		return nil
	}
	var tips []string
	for line := range strings.SplitSeq(string(b), "\n") {
		if oid, ref, ok := strings.Cut(line, "\t"); ok && strings.HasPrefix(ref, "refs/heads/") {
			tips = append(tips, oid)
		}
	}
	return tips
}

// runGH runs gh, the person's own program, with their configuration directory (config, "" for gh's default) when the mode allows args.
func runGH(mode, gh, config string, args []string) int {
	if why := perm.GHRefusal(mode, args); why != "" {
		fmt.Fprintln(os.Stderr, "sleipnir:", why)
		return 1
	}
	cmd := exec.Command(gh, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GH_CONFIG_DIR=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if config != "" {
		cmd.Env = append(cmd.Env, "GH_CONFIG_DIR="+config)
	}
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return max(ee.ExitCode(), 1)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sleipnir:", err)
		return 127
	}
	return 0
}
