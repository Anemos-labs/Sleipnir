package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tree"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// A request that arrives while the session starts waits for the start instead of being refused, and is answered when the start
// ends (here: it failed, so there is no session); a closed tab answers at once.
func TestARequestWaitsForTheSessionToStart(t *testing.T) {
	tab := &webTab{starting: true}
	tab.cond = sync.NewCond(&tab.mu)
	go func() {
		time.Sleep(50 * time.Millisecond)
		tab.mu.Lock()
		tab.starting = false
		tab.cond.Broadcast()
		tab.mu.Unlock()
	}()
	start := time.Now()
	if s := tab.readySession(context.Background()); s != nil {
		t.Fatalf("a failed start gave a session")
	}
	if d := time.Since(start); d < 40*time.Millisecond {
		t.Errorf("the request did not wait for the start: %v", d)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	tab.mu.Lock()
	tab.starting = true
	tab.mu.Unlock()
	if s := tab.readySession(ctx); s != nil {
		t.Fatal("a cancelled wait gave a session")
	}
	if ctx.Err() == nil {
		t.Error("readySession returned before its context ended")
	}
}

// A request that outlasts startWait while the start goes on is told to send again, not that the session did not start: a
// session of eighteen agents resumed after a container restart took six minutes to start, and a goal resumed in that time was refused three
// times as "the session did not start". A start that ended without a session still says it did not start.
func TestARequestThatOutlastsAStartIsToldItIsStillStarting(t *testing.T) {
	tab := &webTab{starting: true}
	tab.cond = sync.NewCond(&tab.mu)
	var we *wire.Error
	if err := tab.noSession(); !errors.As(err, &we) || we.Status != http.StatusServiceUnavailable || we.Code != "starting" || !strings.Contains(we.Msg, "send this again") {
		t.Errorf("a start under way = %v, want 503 starting", err)
	}
	tab.starting, tab.restarting = false, true
	if err := tab.noSession(); !errors.As(err, &we) || we.Code != "starting" {
		t.Errorf("a restart under way = %v, want starting", err)
	}
	tab.restarting = false
	if err := tab.noSession(); !errors.As(err, &we) || we.Status != http.StatusConflict || we.Code != "no_session" {
		t.Errorf("a start that ended without a session = %v, want 409 no_session", err)
	}
	tab.startErr = "no key"
	if err := tab.noSession(); !errors.As(err, &we) || we.Code != "no_session" || !strings.Contains(we.Msg, "no key") {
		t.Errorf("a failed start = %v, want no_session with the reason", err)
	}
	tab.starting, tab.closed = true, true
	if err := tab.noSession(); !errors.As(err, &we) || we.Code != "no_session" {
		t.Errorf("a closed tab = %v, want no_session", err)
	}
}

// The New session dialog starts from the delegation policy a new session would have: the configuration's agents section with
// sleipnir web's own --agents-* flags over it.
func TestTheDefaultsCarryTheDelegationPolicy(t *testing.T) {
	project := webWorld(t)
	d := (&webHostImpl{d: webDefaults{Cwd: project, Model: "heimdallm/chosen",
		Agents: session.AgentLimits{MaxConcurrent: 6, MaxDepth: 2, Models: []tree.ModelRule{{Ref: "heimdallm/cheap", Work: []string{"code", "test"}}}}}}).defaults()
	if d.Model != "heimdallm/chosen" {
		t.Errorf("--model given: the dialog's model is %q", d.Model)
	}
	a := d.Agents
	if a == nil || a.MaxConcurrent != 6 || a.MaxDepth != 2 || a.Off || len(a.Models) != 1 || a.Models[0].Model != "heimdallm/cheap" || strings.Join(a.Models[0].Work, ",") != "code,test" {
		t.Errorf("the dialog's delegation policy = %+v", a)
	}
	if off := (&webHostImpl{d: webDefaults{Cwd: project, Agents: session.AgentLimits{Off: true}}}).defaults(); off.Agents == nil || !off.Agents.Off {
		t.Errorf("--no-agents: %+v", off.Agents)
	}
}
