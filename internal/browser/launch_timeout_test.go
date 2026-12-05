//go:build unix

package browser

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A browser that never writes its debugging port is given up after startTimeout, and the error carries what it printed,
// which is the only clue to why it hung (a sandbox, a missing library, a D-Bus wait).
func TestABrowserThatNeverBecomesReadySaysWhatItPrinted(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fake-browser")
	script := "#!/bin/sh\necho 'Failed to connect to the bus: no such file' >&2\nexec sleep 30\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := startTimeout
	startTimeout = 500 * time.Millisecond
	t.Cleanup(func() { startTimeout = old })

	_, err := launchOnce(context.Background(), bin, true)
	if err == nil {
		t.Fatal("a browser that never wrote its port was taken as ready")
	}
	if !strings.Contains(err.Error(), "not ready after") || !strings.Contains(err.Error(), "Failed to connect to the bus") {
		t.Fatalf("the error does not say what the browser printed: %v", err)
	}
}

// A browser that hangs and prints the word "sandbox" is not started again without its sandbox: only a browser that exited at
// its start, saying its sandbox failed, is.
func TestAHungBrowserThatMentionsTheSandboxKeepsIt(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		t.Skip("the sandbox fallback applies to Linux as a user other than root")
	}
	dir := t.TempDir()
	bin, calls := filepath.Join(dir, "fake-browser"), filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$*\" >> '" + calls + "'\necho 'waiting for the sandbox helper' >&2\nexec sleep 30\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := startTimeout
	startTimeout = 500 * time.Millisecond
	t.Cleanup(func() { startTimeout = old })

	_, noSandbox, err := launch(context.Background(), bin)
	if err == nil {
		t.Fatal("a browser that never wrote its port was taken as ready")
	}
	raw, _ := os.ReadFile(calls)
	if noSandbox || strings.Contains(string(raw), "--no-sandbox") || strings.Count(string(raw), "\n") != 1 {
		t.Fatalf("a hung browser was started again without its sandbox (noSandbox %v); its calls:\n%s", noSandbox, raw)
	}
}

// A browser that exits at its start saying its sandbox failed is started once more without it.
func TestABrowserWhoseSandboxFailsIsStartedWithoutIt(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		t.Skip("the sandbox fallback applies to Linux as a user other than root")
	}
	dir := t.TempDir()
	bin, calls := filepath.Join(dir, "fake-browser"), filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$*\" >> '" + calls + "'\necho 'No usable sandbox!' >&2\nexit 1\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	_, noSandbox, err := launch(context.Background(), bin)
	if err == nil {
		t.Fatal("a browser that exited was taken as ready")
	}
	raw, _ := os.ReadFile(calls)
	if !noSandbox || !strings.Contains(string(raw), "--no-sandbox") || strings.Count(string(raw), "\n") != 2 {
		t.Fatalf("a browser whose sandbox failed was not started again without it (noSandbox %v); its calls:\n%s", noSandbox, raw)
	}
}
