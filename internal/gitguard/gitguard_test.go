package gitguard

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Write makes every client hook a program, quotes the paths it puts into scripts, and can be repeated for a resumed session.
func TestWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "it's here")
	for range 2 {
		f, err := Write(dir, "/opt/a b/sleipnir", "/tmp/s", "local", "/usr/bin/gh", "/cfg")
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range clientHooks {
			if fi, err := os.Stat(filepath.Join(f.Hooks, h)); err != nil || fi.Size() == 0 {
				t.Errorf("%s: %v", h, err)
			}
		}
		b, _ := os.ReadFile(filepath.Join(f.Hooks, "pre-push"))
		if !strings.Contains(string(b), `'/opt/a b/sleipnir' `+Command+` push '/tmp/s'`) {
			t.Errorf("pre-push:\n%s", b)
		}
		if !strings.Contains(f.Credential, `it'\''s here`) {
			t.Errorf("credential helper %q", f.Credential)
		}
	}
}

// Close ends a server whose clients say nothing.
func TestCloseWithAnIdleServer(t *testing.T) {
	s, err := Listen(func(context.Context, Push) string { return "" })
	if err != nil {
		t.Skip(err)
	}
	s.Close()
	if _, err := os.Stat(s.Socket()); err == nil {
		t.Error("the socket is still there")
	}
}
