//go:build unix

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A start canceled while git makes the workspace's repository (here an init or commit that waits) stops it and makes no first commit.
func TestACanceledStartStopsTheGitItRuns(t *testing.T) {
	bin := t.TempDir()
	started := filepath.Join(bin, "started")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git:", err)
	}
	// the repository probes go to the real git; making the repository (init, commit) waits, as a git stuck on a lock would
	shim := "#!/bin/sh\ncase \" $* \" in *\" init \"*|*\" commit \"*) : > '" + started + "'; exec sleep 30;; esac\nexec '" + real + "' \"$@\"\n"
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
