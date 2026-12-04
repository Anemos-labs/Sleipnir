package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// gitShim writes an executable wrapper around the real git. body runs before the
// real git is exec'd (it may exit instead); $D is the wrapper's own directory, for
// flags and evidence, and $REAL is the real git.
func gitShim(t *testing.T, body string) (path, dir string) {
	t.Helper()
	skipWithoutUnix(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	dir = t.TempDir()
	script := "#!/bin/sh\n" +
		"D=$(dirname \"$0\")\n" +
		"REAL='" + realGit + "'\n" +
		body + "\n" +
		"exec \"$REAL\" \"$@\"\n"
	path = filepath.Join(dir, "git-shim")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, dir
}
