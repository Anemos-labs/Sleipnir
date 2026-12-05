package browser

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// startTimeout bounds the browser's start: the process running and its debugging port written. A first start on a slow or
// busy machine (fonts cached, a profile created, a D-Bus call that waits for its own timeout) can take well over half a
// minute; a variable so a test can shorten it.
var startTimeout = 90 * time.Second

// process is a running browser: the program, its private profile directory and the address of its protocol endpoint.
type process struct {
	cmd     *exec.Cmd
	profile string
	ws      string
	origin  string
	stderr  *tailBuffer
	exited  chan struct{}
}

// launchArgs are the browser's options: headless, a debugging port the system picks, a fresh profile, and everything that
// would reach the network or the person's accounts on its own turned off.
func launchArgs(profile, origin string, noSandbox bool) []string {
	args := []string{
		"--headless=new", "--remote-debugging-port=0", "--remote-debugging-address=127.0.0.1",
		"--remote-allow-origins=" + origin, "--user-data-dir=" + profile,
		"--no-first-run", "--no-default-browser-check", "--disable-default-apps", "--disable-extensions",
		"--disable-component-extensions-with-background-pages", "--disable-background-networking", "--disable-sync",
		"--disable-component-update", "--disable-domain-reliability", "--disable-client-side-phishing-detection",
		"--disable-breakpad", "--metrics-recording-only", "--no-pings", "--mute-audio", "--hide-scrollbars",
		"--password-store=basic", "--use-mock-keychain", "--disable-features=Translate,MediaRouter,OptimizationHints,AutofillServerCommunication",
		"--js-flags=--max-old-space-size=1024", "--renderer-process-limit=8", "--window-size=1280,800",
	}
	if runtime.GOOS == "linux" {
		args = append(args, "--disable-dev-shm-usage")
	}
	if noSandbox {
		args = append(args, "--no-sandbox")
	}
	return append(args, "about:blank")
}

// launch starts bin with a new profile under the system's temporary directory and waits, at most startTimeout, for its
// debugging port. A browser that cannot use its own sandbox (a container without user namespaces) is started once more
// without it, and noSandbox reports that it was.
func launch(ctx context.Context, bin string) (p *process, noSandbox bool, err error) {
	noSandbox = runtime.GOOS == "linux" && os.Geteuid() == 0 // Chrome refuses to run as root with its sandbox
	p, err = launchOnce(ctx, bin, noSandbox)
	// Only a browser that exited at its start is judged by what it printed: a hung one's output is quoted in its error too,
	// and a word in it must not turn the sandbox off.
	var exited *exitedEarly
	if err != nil && !noSandbox && runtime.GOOS == "linux" && errors.As(err, &exited) && strings.Contains(exited.out, "sandbox") {
		noSandbox = true
		p, err = launchOnce(ctx, bin, true)
	}
	return p, noSandbox, err
}

// launchOnce is one attempt of launch.
func launchOnce(ctx context.Context, bin string, noSandbox bool) (*process, error) {
	pruneProfiles()
	profile, err := os.MkdirTemp("", "sleipnir-browser-")
	if err != nil {
		return nil, err
	}
	_ = os.WriteFile(filepath.Join(profile, ownerFile), []byte(strconv.Itoa(os.Getpid())), 0o600)
	var nonce [12]byte
	_, _ = rand.Read(nonce[:])
	// an origin no page can have: only this client may open the debugging socket from a page's point of view
	origin := "http://sleipnir-" + hex.EncodeToString(nonce[:]) + ".invalid"
	cmd := exec.Command(bin, launchArgs(profile, origin, noSandbox)...)
	cmd.Dir = profile
	cmd.Env = browserEnv()
	errBuf := &tailBuffer{max: 8 << 10}
	cmd.Stdout, cmd.Stderr = errBuf, errBuf
	ownGroup(cmd)
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(profile)
		return nil, fmt.Errorf("the browser %s did not start: %w", bin, err)
	}
	p := &process{cmd: cmd, profile: profile, origin: origin, stderr: errBuf, exited: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.exited) }()
	deadline := time.NewTimer(startTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if ws, ok := readPortFile(profile); ok {
			p.ws = ws
			return p, nil
		}
		select {
		case <-tick.C:
		case <-p.exited:
			out := strings.TrimSpace(errBuf.String())
			p.stop()
			return nil, &exitedEarly{bin: bin, out: out}
		case <-deadline.C:
			out := strings.TrimSpace(errBuf.String())
			p.stop()
			if out == "" {
				return nil, fmt.Errorf("the browser %s was not ready after %s and printed nothing", bin, startTimeout)
			}
			return nil, fmt.Errorf("the browser %s was not ready after %s: %s", bin, startTimeout, clip(lastLines(out, 4), 600))
		case <-ctx.Done():
			p.stop()
			return nil, ctx.Err()
		}
	}
}

// exitedEarly is a browser that exited before it was ready, with what it printed.
type exitedEarly struct {
	bin, out string
}

// Error names the browser and quotes the last lines it printed.
func (e *exitedEarly) Error() string {
	return fmt.Sprintf("the browser %s exited before it was ready: %s", e.bin, clip(lastLines(e.out, 4), 600))
}

// readPortFile reads the DevToolsActivePort file the browser writes into its profile: the port, then the path of the
// browser's websocket.
func readPortFile(profile string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(profile, "DevToolsActivePort"))
	if err != nil {
		return "", false
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) < 2 {
		return "", false
	}
	port, err := strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil || port <= 0 {
		return "", false
	}
	return "ws://127.0.0.1:" + strconv.Itoa(port) + strings.TrimSpace(lines[1]), true
}

// stop ends the browser and every process it started, waits up to five seconds for it, and removes its profile.
func (p *process) stop() {
	if p == nil {
		return
	}
	killGroup(p.cmd)
	select {
	case <-p.exited:
	case <-time.After(5 * time.Second):
	}
	for i := 0; i < 20; i++ { // a child process may still hold a file of the profile for a moment (Windows)
		if removeProfile(p.profile) == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// browserEnv is the environment of the browser: the harness's own, without the keys of the model providers and the
// credentials of tools, which a page has no use for.
func browserEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		u := strings.ToUpper(k)
		if strings.HasSuffix(u, "_API_KEY") || strings.HasSuffix(u, "_TOKEN") || strings.HasSuffix(u, "_SECRET") ||
			strings.Contains(u, "PASSWORD") || strings.HasPrefix(u, "AWS_") || u == "GH_TOKEN" || u == "GITHUB_TOKEN" {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	b   []byte
	max int
}

// Write keeps the end of what was written.
func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	t.mu.Unlock()
	return len(p), nil
}

// String is what the buffer holds.
func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(bytes.Clone(t.b))
}

// lastLines is the last n lines of s.
func lastLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

// clip cuts s to n bytes on a rune boundary, marking the cut.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n] + "…"
}

// removeProfile removes a browser's profile and the directory of the socket its SingletonSocket link points to, which the
// browser makes in the temporary directory and removes itself only when it shuts down on its own. That directory is removed only
// when it lies directly in the temporary directory.
func removeProfile(dir string) error {
	if target, err := os.Readlink(filepath.Join(dir, "SingletonSocket")); err == nil {
		sock := filepath.Dir(target)
		if sameDir(filepath.Dir(sock), os.TempDir()) && filepath.Base(sock) != filepath.Base(dir) {
			_ = os.RemoveAll(sock)
		}
	}
	return os.RemoveAll(dir)
}

// sameDir reports whether a and b name the same directory, through links too.
func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

// errClosed is the error of a manager that has been closed.
var errClosed = errors.New("the session's browser is closed")

// ownerFile names, in a profile directory, the process of the harness that started the browser.
const ownerFile = "sleipnir-owner"

// pruneProfiles removes the profile directories of browsers whose harness is gone without closing them (a crash, a kill):
// a directory whose owner process no longer runs, or that names none and is older than a day.
func pruneProfiles() {
	dirs, _ := filepath.Glob(filepath.Join(os.TempDir(), "sleipnir-browser-*"))
	for _, d := range dirs {
		b, err := os.ReadFile(filepath.Join(d, ownerFile))
		if err != nil {
			if fi, serr := os.Stat(d); serr == nil && time.Since(fi.ModTime()) > 24*time.Hour {
				_ = removeProfile(d)
			}
			continue
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid != os.Getpid() && !alive(pid) {
			_ = removeProfile(d)
		}
	}
}
