//go:build unix

package browser

import (
	"context"
	"os"
	"path/filepath"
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
