package main

import (
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

func TestGoalClearPublishesBeforeNotification(t *testing.T) {
	log, err := events.Open(t.TempDir(), "clear")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	s := &session.Session{Log: log}
	var g goalLoop
	g.set(s, goal.New("check builds"))
	ch, cancel := log.Subscribe(1)
	defer cancel()
	// Delivery is buffered. Capture state at emission too, so the test
	// detects a stale goal even if the subscriber runs after Clear returns.
	log.SetClock(func() time.Time {
		if g.State() != nil {
			t.Error("goal still visible while recording the clear event")
		}
		return time.Now()
	})
	if err := g.Clear(s); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-ch:
		if e.Type != "goal.state" || string(e.Data) != `{"goal":null}` || g.State() != nil {
			t.Fatalf("unexpected clear notification: %s %s, goal: %v", e.Type, e.Data, g.State())
		}
	default:
		t.Fatal("missing clear notification")
	}
}

func TestLoopControlsLeaveFiniteGoalsAlone(t *testing.T) {
	for _, control := range []string{"pause", "resume", "stop", "clear", "status"} {
		if arg := loopArg(control, goal.New("check builds")); arg != "" {
			t.Errorf("/loop %s would run /goal %s", control, arg)
		}
	}
}

func TestWebLoopContinuesAndStops(t *testing.T) {
	for _, input := range []string{"/loop check builds", "loop forever: check builds"} {
		t.Run(input, func(t *testing.T) {
			_, base := newWebModel(t, sayScript("finished"))
			r := newWebRig(t, soloDefaults(webWorld(t)), base)
			tab := r.ready("")
			path := "/api/sessions/" + tab.ID
			if input[0] == '/' {
				r.json("POST", path+"/command", wire.CommandRequest{Line: input}, 200, nil)
			} else {
				r.json("POST", path+"/messages", wire.MessageRequest{Text: input}, 200, nil)
			}
			r.waitEv(tab.ID, "goal", map[string]any{"loop": true, "s": "active", "turns": float64(2)})
			r.json("POST", path+"/command", wire.CommandRequest{Line: "/loop status"}, 200, nil)
			turns := r.h.tab(tab.ID).goals.State().Turns
			r.waitEv(tab.ID, "goal", map[string]any{"loop": true, "s": "active", "turns": float64(turns + 3)})
			r.json("POST", path+"/command", wire.CommandRequest{Line: "/loop stop"}, 200, nil)
			r.waitEv(tab.ID, "goal", map[string]any{"s": "cleared"})
			if g := r.h.tab(tab.ID).goals.State(); g != nil {
				t.Fatal(g)
			}
		})
	}
}
