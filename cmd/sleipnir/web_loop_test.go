package main

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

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
