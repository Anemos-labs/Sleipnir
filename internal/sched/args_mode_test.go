package sched

import (
	"slices"
	"testing"
	"time"
)

// A job always runs with its mode named: one with none would choose bypass for itself, nobody being there to answer.
func TestArgsAlwaysNameTheMode(t *testing.T) {
	for mode, want := range map[string]string{"": "default", "plan": "plan", "accept-edits": "accept-edits"} {
		args := Args(Job{Goal: "g", Mode: mode})
		i := slices.Index(args, "--mode")
		if i < 0 || i+1 >= len(args) || args[i+1] != want {
			t.Errorf("mode %q: %q", mode, args)
		}
	}
}

// The search ends across every clock change of a zone that moves at midnight or at an odd hour, and finds the next run.
func TestNextEndsAcrossClockChanges(t *testing.T) {
	for _, zone := range []string{"America/Santiago", "America/Havana", "Asia/Tehran", "Europe/London", "Australia/Lord_Howe"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Skipf("no zone data: %v", err)
		}
		c, err := ParseCron("30 0 * * *")
		if err != nil {
			t.Fatal(err)
		}
		start := time.Date(2026, 1, 1, 0, 0, 0, 0, loc)
		done := make(chan struct{})
		go func() {
			defer close(done)
			at := start
			for i := 0; i < 400; i++ {
				n, ok := c.Next(at)
				if !ok || !n.After(at) {
					t.Errorf("%s: Next(%v) = %v %v", zone, at, n, ok)
					return
				}
				at = n
			}
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the search did not end", zone)
		}
	}
}

// A job runs with the git mode and the sandbox it was given; one written before jobs kept them runs with the configuration's mode
// and no sandbox, as it always did.
func TestArgsCarryTheGitModeAndTheSandbox(t *testing.T) {
	args := Args(Job{Goal: "g", Git: "local", Sandbox: "docker=node:22", SandboxNetwork: true})
	i := slices.Index(args, "--git")
	if i < 0 || args[i+1] != "local" {
		t.Errorf("no --git local: %q", args)
	}
	j := slices.Index(args, "--sandbox")
	if j < 0 || args[j+1] != "docker=node:22" || !slices.Contains(args, "--sandbox-network") {
		t.Errorf("no sandbox: %q", args)
	}
	if k := slices.Index(args, "--"); k < i || k < j {
		t.Errorf("a flag after the goal: %q", args)
	}
	old := Args(Job{Goal: "g"})
	if slices.Contains(old, "--git") || slices.Contains(old, "--sandbox") {
		t.Errorf("an old job gained limits: %q", old)
	}
}

// A job is not stored with a git mode or a sandbox that its run would refuse to start with.
func TestStoreRefusesUnknownLimits(t *testing.T) {
	st := Store{Path: t.TempDir() + "/schedule.json"}
	for _, j := range []Job{{Git: "everything"}, {Sandbox: "podman"}, {SandboxNetwork: true}} {
		j.Cron, j.Goal = "@daily", "g"
		if _, err := st.Add(j, time.Now()); err == nil {
			t.Errorf("%+v was stored", j)
		}
	}
	j, err := st.Add(Job{Cron: "@daily", Goal: "g", Git: "fork", Sandbox: "docker"}, time.Now())
	if err != nil || j.Limits() != "GitHub access Fork only (--git fork), sandbox docker" {
		t.Fatalf("%+v %v", j, err)
	}
	if _, err := st.Update(j.ID, func(x *Job) { x.Git = "nope" }); err == nil {
		t.Error("an edit gave an unknown git mode")
	}
}
