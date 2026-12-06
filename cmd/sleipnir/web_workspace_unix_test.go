//go:build unix

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A start canceled while git runs in the workspace (here a git that waits) stops it and makes no first commit.
func TestACanceledStartStopsTheGitItRuns(t *testing.T) {
	bin := t.TempDir()
	started := filepath.Join(bin, "started")
	shim := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'git version 2.45.0'; exit 0; fi\n: > '" + started + "'\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := filepath.Join(t.TempDir(), "workspace")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := defaultWorkspace(ctx, dir); done <- err }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("git never ran")
		}
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a canceled start made the workspace")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the git of a canceled start ran on")
	}
}
