//go:build unix

package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// OpenContext stops the version probe of a git binary when its context is canceled, and the cancellation is not remembered as the
// binary's fault: the next probe runs again.
func TestACanceledOpenStopsTheVersionProbe(t *testing.T) {
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	git := filepath.Join(dir, "slow-git")
	if err := os.WriteFile(git, []byte("#!/bin/sh\n: > '"+started+"'\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	begin := time.Now()
	go func() { _, err := OpenContext(ctx, dir, WithGitPath(git)); done <- err }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the version probe never started")
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("a canceled open: %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the canceled probe ran on")
	}
	if el := time.Since(begin); el > 10*time.Second {
		t.Errorf("the canceled open took %v", el)
	}
	if _, cached := versionCache.Load(git); cached {
		t.Error("the cancellation was remembered as the binary's version check")
	}
}
